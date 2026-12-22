// Package storage keeps each Session's committed Event prefix, with the settlement and
// removal records that account for entries no longer stored.
package storage

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"math"
	"slices"
	"time"

	identitypb "github.com/agentydragon/ducktape/agentplane/proto/identity"

	"github.com/agentydragon/ducktape/agentplane/eventblock"
	historypb "github.com/agentydragon/ducktape/agentplane/history_service/api/history/history_servicepb"
	"github.com/agentydragon/ducktape/agentplane/postgres"
	eventlogpb "github.com/agentydragon/ducktape/agentplane/proto/event_log"
	sessionpb "github.com/agentydragon/ducktape/agentplane/proto/session"
	"github.com/google/uuid"
	"github.com/lib/pq"
	"google.golang.org/protobuf/proto"
)

const (
	// ChannelHistory is notified when raw Session history committed.
	ChannelHistory = "agentplane_session_history_changes"
	// ChannelSessions is notified when a Session was recorded.
	ChannelSessions = "agentplane_history_sessions"

	// sessionLock is held from drawing a Session's session position to commit, so positions become
	// visible in order.
	sessionLock = 0x534F504E
)

var (
	// ErrConflict means an entry or snapshot skips or disagrees with what is already stored.
	ErrConflict = errors.New("history conflict")
	// ErrNotFound means the Session has no history.
	ErrNotFound = errors.New("session history not found")
	// ErrWriterMismatch means the Session is bound to another writer.
	ErrWriterMismatch = errors.New("session is bound to another writer")
	// ErrEnvironmentMismatch means the Session is pinned to another environment incarnation.
	ErrEnvironmentMismatch = errors.New("session is bound to another environment")
	// ErrExecutionIdentityMismatch means a Session's immutable execution Identity is absent or differs.
	ErrExecutionIdentityMismatch = errors.New("session execution Identity does not match retained identity")
	// ErrInvalidArgument means the request names a page the store cannot serve.
	ErrInvalidArgument = errors.New("invalid session history request")
)

// Writer is who a Session's ingress pushes come from: a ServiceAccountWriter or an IdentityWriter.
// Each UID tells apart a subject recreated under the same name.
type Writer interface{ isWriter() }

// ServiceAccountWriter is an Environment Runtime or central sampler authenticated as a ServiceAccount.
type ServiceAccountWriter struct{ Namespace, Name, UID string }

// ServiceWriter is a first-party component authenticated by its exact service SPIFFE ID.
// It deliberately does not manufacture a Kubernetes account identity.
type ServiceWriter struct{ SPIFFEID string }

// IdentityWriter is an Environment Runtime whose workload credential names an Identity incarnation.
type IdentityWriter struct{ Identity }

func (ServiceAccountWriter) isWriter() {}
func (ServiceWriter) isWriter()        {}
func (IdentityWriter) isWriter()       {}

// Identity is an Identity incarnation in the policy namespace.
type Identity struct{ Name, UID string }

func (i Identity) valid() bool { return i.Name != "" && i.UID != "" }

// Environment is optional attribution to an execution environment. A UID is recorded with a Name;
// legacy rows may hold only a Name, and a central Session may have no environment attribution.
type Environment struct{ Name, UID string }

// ReadScope limits retained reads to exact execution Identities, or
// explicitly to all Sessions for an existing Pod-bound backend reader. The zero value denies every
// Session.
type ReadScope struct {
	identities []Identity
	all        bool
}

// OwnedByIdentity returns a scope for the Sessions recorded as executing as exactly one Identity
// incarnation. An incomplete identity yields a scope that denies reads.
func OwnedByIdentity(identity Identity) ReadScope {
	if !identity.valid() {
		return ReadScope{}
	}
	return ReadScope{identities: []Identity{identity}}
}

// OwnedByIdentities matches exact pairs, never the cross product of names and UIDs.
func OwnedByIdentities(owners []Identity) ReadScope {
	for _, owner := range owners {
		if !owner.valid() {
			return ReadScope{}
		}
	}
	return ReadScope{identities: owners}
}

// AllSessions returns the explicit unfiltered scope used only by configured Pod-bound backend readers.
func AllSessions() ReadScope { return ReadScope{all: true} }

// Predicate returns a SQL predicate and its parameters for a session_history alias. The alias is a
// source constant, never request data. firstArgument is the first free PostgreSQL bind number.
func (scope ReadScope) Predicate(alias string, firstArgument int) (string, []any) {
	if scope.all {
		return "TRUE", nil
	}
	if firstArgument < 1 || len(scope.identities) == 0 {
		return "FALSE", nil
	}
	if len(scope.identities) == 1 {
		owner := scope.identities[0]
		return fmt.Sprintf("%s.execution_identity_name = $%d AND %s.execution_identity_uid = $%d", alias, firstArgument, alias, firstArgument+1), []any{owner.Name, owner.UID}
	}
	names, uids := make([]string, 0, len(scope.identities)), make([]string, 0, len(scope.identities))
	for _, owner := range scope.identities {
		names = append(names, owner.Name)
		uids = append(uids, owner.UID)
	}
	return fmt.Sprintf("(%s.execution_identity_name, %s.execution_identity_uid::text) IN (SELECT * FROM unnest($%d::text[], $%d::text[]))", alias, alias, firstArgument, firstArgument+1), []any{pq.Array(names), pq.Array(uids)}
}

type Checkpoint struct {
	Cursor uint64
	// SnapshotCursor is the cursor in the last committed Session announcement.
	SnapshotCursor uint64
	// Seal is the seal at Cursor, once committed: nothing more is accepted from its own incarnation.
	Seal *sessionpb.Sealed
}

type RecordedSession struct {
	SessionID uuid.UUID
	Position  uint64
}

type SequenceRead struct {
	Sequence  uint64
	NextEntry *eventlogpb.EventEntry
	Unstored  bool
}

type SequenceReadPage struct {
	LastCursor uint64
	Reads      []SequenceRead
}

type Store struct {
	db           *sql.DB
	options      Options
	readScope    *ReadScope
	nativeWriter *nativeBinding
}

// Options controls writes and online History repacking. Every reader supports packed entries regardless of these flags.
type Options struct {
	EventPackers       map[historypb.EventKind]*eventblock.Packer
	AppendMetrics      *AppendMetrics
	RepackBlocksPerTxn int
	RepackBatchBudget  time.Duration
	RepackLockWait     time.Duration
	SettleDeltas       bool
	// SamplerServiceActor is the exact writer allowed to protect journal entries.
	SamplerServiceActor string
}

func NewStore(db *sql.DB, options Options) *Store {
	if options.RepackBlocksPerTxn <= 0 {
		options.RepackBlocksPerTxn = DefaultRepackBlocksPerTxn
	}
	if options.RepackLockWait == 0 {
		options.RepackLockWait = DefaultRepackLockWait
	}
	if options.RepackBatchBudget <= 0 {
		options.RepackBatchBudget = DefaultRepackBatchBudget
	}
	return &Store{db: db, options: options}
}

// WithReadScope returns a read-only view whose SQL reads are scoped before they page or project.
func (s *Store) WithReadScope(scope ReadScope) *Store {
	copy := *s
	copy.readScope = &scope
	return &copy
}

func (s *Store) sessionPredicate(alias string, firstArgument int) (string, []any) {
	if s.readScope == nil {
		return "TRUE", nil
	}
	return s.readScope.Predicate(alias, firstArgument)
}

// notify keys the wakeup by Session, so a follower wakes only for its own Session's commits.
func notify(ctx context.Context, tx *sql.Tx, channel string, sessionID uuid.UUID) error {
	return postgres.Notify(ctx, tx, channel, sessionID.String())
}

func conflict(format string, args ...any) error {
	return fmt.Errorf("%w: %s", ErrConflict, fmt.Sprintf(format, args...))
}

func invalid(detail string) error { return fmt.Errorf("%w: %s", ErrInvalidArgument, detail) }

func marshal(message proto.Message) ([]byte, error) {
	return proto.MarshalOptions{Deterministic: true}.Marshal(message)
}

type historyRow struct {
	exporterGeneration int64
	sourceID           *string
	lastCursor         uint64
	protectedThrough   uint64
	feedState          []byte
	// writer is nil while no push has bound the Session.
	writer            Writer
	environmentUID    *string
	executionIdentity *Identity
}

type nativeBinding struct {
	generation     int64
	sessionID      uuid.UUID
	writer         IdentityWriter
	environmentUID string
}

// ForNativeStream scopes subsequent journal mutations to the authenticated
// binding. A stream can outlive the binding it acquired at announcement.
func (s Store) ForNativeStream(id uuid.UUID, writer IdentityWriter, environment Environment) *Store {
	s.nativeWriter = &nativeBinding{sessionID: id, writer: writer, environmentUID: environment.UID}
	return &s
}

// ForPlacedStream is used only after the control plane has authorized this
// host for the generation. An older stream cannot rebind after a newer one.
func (s Store) ForPlacedStream(id uuid.UUID, writer IdentityWriter, environment Environment, generation int64) *Store {
	s.nativeWriter = &nativeBinding{sessionID: id, writer: writer, environmentUID: environment.UID, generation: generation}
	return &s
}

// Check under the same row lock as the write. Revalidating workload
// credentials alone does not prove that this Session is still placed here.
func (s *Store) lockJournal(ctx context.Context, tx *sql.Tx, sessionID uuid.UUID) (*historyRow, error) {
	row, err := lockRow(ctx, tx, sessionID)
	if err != nil || s.nativeWriter == nil {
		return row, err
	}
	binding := s.nativeWriter
	if sessionID != binding.sessionID || row.writer != binding.writer {
		return nil, ErrWriterMismatch
	}
	if row.exporterGeneration != binding.generation || row.environmentUID == nil || *row.environmentUID != binding.environmentUID {
		return nil, ErrEnvironmentMismatch
	}
	return row, nil
}

// lockRow reads and locks the Session's history row.
func lockRow(ctx context.Context, tx *sql.Tx, sessionID uuid.UUID) (*historyRow, error) {
	var row historyRow
	var namespace, name, uid *string
	var serviceURI *string
	var identityName, identityUID, executionIdentityName, executionIdentityUID *string
	err := tx.QueryRowContext(ctx, `SELECT exporter_generation, source_id, last_cursor, protected_through, feed_state, writer_namespace, writer_name, writer_uid, writer_service_uri, environment_uid,
		writer_identity_name, writer_identity_uid, execution_identity_name, execution_identity_uid
		FROM session_history WHERE id = $1 FOR UPDATE`, sessionID).
		Scan(&row.exporterGeneration, &row.sourceID, &row.lastCursor, &row.protectedThrough, &row.feedState, &namespace, &name, &uid, &serviceURI, &row.environmentUID,
			&identityName, &identityUID, &executionIdentityName, &executionIdentityUID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("%w: %s", ErrNotFound, sessionID)
	}
	if err != nil {
		return nil, err
	}
	// history_writer_one_kind keeps at most one writer kind per row.
	switch {
	case uid != nil:
		row.writer = ServiceAccountWriter{Namespace: *namespace, Name: *name, UID: *uid}
	case identityUID != nil:
		row.writer = IdentityWriter{Identity{Name: *identityName, UID: *identityUID}}
	case serviceURI != nil:
		row.writer = ServiceWriter{SPIFFEID: *serviceURI}
	}
	if executionIdentityUID != nil {
		row.executionIdentity = &Identity{Name: *executionIdentityName, UID: *executionIdentityUID}
	}
	return &row, nil
}

func (row *historyRow) checkpoint() (Checkpoint, error) {
	checkpoint := Checkpoint{Cursor: row.lastCursor}
	if row.feedState == nil {
		return checkpoint, nil
	}
	var feed historypb.SessionFeedState
	if err := proto.Unmarshal(row.feedState, &feed); err != nil {
		return Checkpoint{}, err
	}
	checkpoint.Seal = feed.GetSealed()
	checkpoint.SnapshotCursor = feed.GetAttached().GetLastCursor()
	return checkpoint, nil
}

// BindWriter binds the Session to a ServiceAccount writer if it has no writer yet, creating its row;
// any other writer is refused. Of two concurrent first writers, the row lock lets one bind and
// refuses the other. The account is writer provenance and establishes no execution owner.
func (s *Store) BindWriter(ctx context.Context, sessionID uuid.UUID, writer ServiceAccountWriter, environmentUID string) (Checkpoint, error) {
	return s.bindWriter(ctx, sessionID, writer, Environment{Name: writer.Name, UID: environmentUID}, nil)
}

// BindIdentityWriter is BindWriter for an Environment Runtime authenticated as an Identity, pinned to the
// environment that owns its workload credential. identity, the Identity the Dispatcher recorded the Session as
// executing as, is retained independently of writer provenance.
func (s *Store) BindIdentityWriter(ctx context.Context, sessionID uuid.UUID, writer IdentityWriter, environment Environment, identity *Identity) (Checkpoint, error) {
	if !writer.valid() || environment.Name == "" || environment.UID == "" {
		return Checkpoint{}, ErrInvalidArgument
	}
	return s.bindWriter(ctx, sessionID, writer, environment, identity)
}

// BindSamplerWriter retains the producer identity independently of its fixed execution target.
func (s *Store) BindSamplerWriter(ctx context.Context, sessionID uuid.UUID, writer ServiceAccountWriter, environment Environment, identity *Identity) (Checkpoint, error) {
	if environment.Name == "" || environment.UID == "" {
		return Checkpoint{}, ErrInvalidArgument
	}
	return s.bindWriter(ctx, sessionID, writer, environment, identity)
}

// BindServiceWriter retains a component's exact certificate identity and the separately authenticated
// execution Identity. Environment attribution is optional and never establishes the Session's read scope.
func (s *Store) BindServiceWriter(ctx context.Context, sessionID uuid.UUID, writer ServiceWriter, environment Environment, identity *Identity) (Checkpoint, error) {
	if writer.SPIFFEID == "" || environment.Name == "" && environment.UID != "" {
		return Checkpoint{}, ErrInvalidArgument
	}
	return s.bindWriter(ctx, sessionID, writer, environment, identity)
}

// writerColumns are writer_{namespace,name,uid}, writer_identity_{name,uid}, and writer_service_uri.
func writerColumns(writer Writer) []any {
	switch writer := writer.(type) {
	case ServiceAccountWriter:
		return []any{writer.Namespace, writer.Name, writer.UID, nil, nil, nil}
	case IdentityWriter:
		return []any{nil, nil, nil, writer.Name, writer.UID, nil}
	case ServiceWriter:
		return []any{nil, nil, nil, nil, nil, writer.SPIFFEID}
	default:
		panic(fmt.Sprintf("unknown writer %T", writer))
	}
}

func (s *Store) bindWriter(ctx context.Context, sessionID uuid.UUID, writer Writer, environment Environment, identity *Identity) (Checkpoint, error) {
	if identity != nil && !identity.valid() {
		return Checkpoint{}, ErrInvalidArgument
	}
	name, environmentUID := environment.Name, environment.UID
	written := writerColumns(writer)
	var checkpoint Checkpoint
	err := postgres.NamedTransaction(ctx, s.db, sql.TxOptions{}, "history.bind_writer", func(tx *sql.Tx) error {
		created := false
		changed := false
		var environmentUIDValue, environmentNameValue any
		if environmentUID != "" {
			environmentUIDValue = environmentUID
		}
		if name != "" {
			environmentNameValue = name
		}
		var executionIdentityName, executionIdentityUID any
		if identity != nil {
			executionIdentityName, executionIdentityUID = identity.Name, identity.UID
		}
		var exists bool
		if err := tx.QueryRowContext(ctx, "SELECT EXISTS (SELECT 1 FROM session_history WHERE id = $1)", sessionID).Scan(&exists); err != nil {
			return err
		}
		// Only a first push takes the session lock, so a reconnecting writer never waits on another's.
		if !exists {
			if _, err := tx.ExecContext(ctx, "SELECT pg_advisory_xact_lock($1)", sessionLock); err != nil {
				return err
			}
			result, err := tx.ExecContext(ctx, `INSERT INTO session_history
				(id, writer_namespace, writer_name, writer_uid, environment_name, environment_uid,
				writer_identity_name, writer_identity_uid, writer_service_uri, execution_identity_name, execution_identity_uid, source_id, last_cursor)
				VALUES ($1, $2, $3, $4, $6, $5, $7, $8, $9, $10, $11, NULL, 0) ON CONFLICT DO NOTHING`,
				sessionID, written[0], written[1], written[2], environmentUIDValue, environmentNameValue,
				written[3], written[4], written[5], executionIdentityName, executionIdentityUID)
			if err != nil {
				return err
			}
			inserted, err := result.RowsAffected()
			if err != nil {
				return err
			}
			created = inserted == 1
		}
		row, err := lockRow(ctx, tx, sessionID)
		if err != nil {
			return err
		}
		if identity != nil && (row.executionIdentity == nil || *row.executionIdentity != *identity) {
			// A later announcement cannot assign an owner to an existing unassociated row.
			return fmt.Errorf("%w: %s", ErrExecutionIdentityMismatch, sessionID)
		}
		switch {
		case row.writer == nil:
			if _, err := tx.ExecContext(ctx, `UPDATE session_history SET writer_namespace = $2, writer_name = $3, writer_uid = $4,
				environment_name = COALESCE(environment_name, $6), environment_uid = $5,
				writer_identity_name = $7, writer_identity_uid = $8, writer_service_uri = $9
				WHERE id = $1`, sessionID, written[0], written[1], written[2], environmentUIDValue, environmentNameValue,
				written[3], written[4], written[5]); err != nil {
				return err
			}
			row.environmentUID = optionalString(environmentUID)
			changed = true
		case row.writer != writer:
			return fmt.Errorf("%w: %s", ErrWriterMismatch, sessionID)
		}
		var generation int64
		if binding := s.nativeWriter; binding != nil {
			if binding.sessionID != sessionID || binding.writer != writer || binding.environmentUID != environmentUID {
				return ErrWriterMismatch
			}
			generation = binding.generation
		}
		if generation < row.exporterGeneration {
			return ErrEnvironmentMismatch
		}
		if generation > row.exporterGeneration {
			if _, err := tx.ExecContext(ctx, "UPDATE session_history SET exporter_generation=$2,environment_name=$3,environment_uid=$4 WHERE id=$1", sessionID, generation, name, environmentUID); err != nil {
				return err
			}
			row.environmentUID = optionalString(environmentUID)
			changed = true
		}
		if row.writer != nil && row.writer == writer {
			switch {
			case row.environmentUID == nil && environmentUID != "":
				if _, err := tx.ExecContext(ctx, `UPDATE session_history SET environment_uid = $2 WHERE id = $1`, sessionID, environmentUID); err != nil {
					return err
				}
				row.environmentUID = optionalString(environmentUID)
				changed = true
			case row.environmentUID != nil && *row.environmentUID != environmentUID:
				// A service writer may reconnect without optional environment attribution.
				// Existing account and Identity writers retain their exact environment fence.
				if _, serviceWriter := writer.(ServiceWriter); !serviceWriter || environmentUID != "" {
					return fmt.Errorf("%w: %s", ErrEnvironmentMismatch, sessionID)
				}
			}
		}
		if created {
			if err := notify(ctx, tx, ChannelHistory, sessionID); err != nil {
				return err
			}
			if err := notify(ctx, tx, ChannelSessions, sessionID); err != nil {
				return err
			}
		} else if changed {
			if err := notify(ctx, tx, ChannelHistory, sessionID); err != nil {
				return err
			}
		}
		checkpoint, err = row.checkpoint()
		return err
	})
	return checkpoint, err
}

func optionalString(value string) *string {
	if value == "" {
		return nil
	}
	return &value
}

// RecordedSessions returns up to limit Sessions recorded after afterPosition, in recording order.
func (s *Store) RecordedSessions(ctx context.Context, afterPosition uint64, limit int) ([]RecordedSession, error) {
	if afterPosition > math.MaxInt64 || limit < 1 || limit > 1000 {
		return nil, invalid("recorded Session page")
	}
	predicate, scopeArgs := s.sessionPredicate("h", 2)
	args := append([]any{afterPosition}, scopeArgs...)
	args = append(args, limit)
	query := fmt.Sprintf(`SELECT h.id, h.recorded_position FROM session_history h
		WHERE h.recorded_position > $1 AND %s ORDER BY h.recorded_position LIMIT $%d`, predicate, len(args))
	if s.readScope != nil && !s.readScope.all {
		// The persisted session position is global. Return an ordinal over only the caller's
		// retained Sessions so a normal watch cursor does not reveal foreign session gaps.
		query = fmt.Sprintf(`WITH owned AS (
			SELECT h.id, row_number() OVER (ORDER BY h.recorded_position) AS position
			FROM session_history h WHERE %s
		)
		SELECT owned.id, owned.position FROM owned
		WHERE owned.position > $1 ORDER BY owned.position LIMIT $%d`, predicate, len(args))
	}
	rows, err := s.db.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var opened []RecordedSession
	for rows.Next() {
		var session RecordedSession
		if err := rows.Scan(&session.SessionID, &session.Position); err != nil {
			return nil, err
		}
		opened = append(opened, session)
	}
	return opened, rows.Err()
}

// pendingEvent is one validated cursor in the uncommitted suffix. Settlement
// can clear a slot without changing the cursor offsets of later entries.
type pendingEvent struct {
	entry     *eventlogpb.EventEntry
	payload   []byte
	kind      historypb.EventKind
	wireBytes int64
}

// Append replays exact duplicates or extends the prefix, serializing concurrent writers by Session ID,
// and returns the Session's last cursor. Validation, settlement of the items the batch completes, and
// the new checkpoint commit together; on any error the entire batch rolls back. An empty batch is a checkpoint read, not an inferred writer high-water mark.
func (s *Store) Append(ctx context.Context, sessionID uuid.UUID, entries []*eventlogpb.EventEntry) (uint64, error) {
	return s.AppendWithTrigger(ctx, sessionID, entries, AppendTriggerUnknown)
}

// AppendWithTrigger is Append with the bounded ingress condition that ended the batch.
func (s *Store) AppendWithTrigger(ctx context.Context, sessionID uuid.UUID, entries []*eventlogpb.EventEntry, trigger AppendTrigger) (uint64, error) {
	var lastCursor uint64
	var measured *appendMeasurements
	if s.options.AppendMetrics != nil {
		measured = &appendMeasurements{}
	}
	err := postgres.NamedTransaction(ctx, s.db, sql.TxOptions{}, "history.append", func(tx *sql.Tx) error {
		row, err := s.lockJournal(ctx, tx, sessionID)
		if err != nil {
			return err
		}
		if measured != nil {
			measured.writer = appendWriterMetricLabel(s, row.writer)
		}
		opening := row.lastCursor
		var appended []pendingEvent
		var replay []replayEvent
		for i, entry := range entries {
			cursor, sourceID := entry.GetCursor(), entry.GetOrigin().GetSourceId()
			if cursor == 0 || sourceID == "" || entry.GetOrigin().GetSequence() != cursor {
				return conflict("invalid journal origin at %d", cursor)
			}
			if row.sourceID != nil && *row.sourceID != sourceID {
				return conflict("source changed at %d", cursor)
			}
			storedEntry, err := canonicalHTTPBodyEntry(entry)
			if err != nil {
				return err
			}
			if cursor <= opening {
				if len(replay) == 0 {
					replay, err = readReplayPage(ctx, tx, sessionID, entries[i:], opening)
					if err != nil {
						return err
					}
				}
				if err := checkReplay(replay[0], storedEntry); err != nil {
					return err
				}
				replay = replay[1:]
				continue
			}
			if cursor <= row.lastCursor {
				if err := compareReplay(appended[cursor-opening-1].entry, storedEntry); err != nil {
					return err
				}
				continue
			}
			if cursor != row.lastCursor+1 {
				return conflict("expected %d, received %d", row.lastCursor+1, cursor)
			}
			payload, err := marshal(storedEntry)
			if err != nil {
				return err
			}
			row.sourceID, row.lastCursor = &sourceID, cursor
			appended = append(appended, pendingEvent{
				entry: storedEntry, payload: payload, kind: historypb.EventKind(observationNumber(storedEntry)),
				wireBytes: int64(proto.Size(entry)),
			})
		}
		if len(appended) > 0 {
			if measured != nil {
				measured.entries = int64(len(appended))
				for _, event := range appended {
					measured.wireBytes += event.wireBytes
				}
			}
			if s.options.SettleDeltas {
				if err := settlePending(ctx, tx, sessionID, opening, row.protectedThrough, appended, measured); err != nil {
					return err
				}
			}
			for _, event := range appended {
				if event.entry == nil {
					measured.addStorageEvent(event.kind, storageOperationSettledFresh, 1)
				}
			}
			if err := s.writeEvents(ctx, tx, sessionID, appended, measured); err != nil {
				return err
			}
			if _, err := tx.ExecContext(ctx, "UPDATE session_history SET source_id = $2, last_cursor = $3 WHERE id = $1",
				sessionID, *row.sourceID, row.lastCursor); err != nil {
				return err
			}
			if err := notify(ctx, tx, ChannelHistory, sessionID); err != nil {
				return err
			}
		}
		lastCursor = row.lastCursor
		return nil
	})
	s.options.AppendMetrics.record(ctx, trigger, measured, err == nil)
	return lastCursor, err
}

type replayEvent struct {
	entry    *eventlogpb.EventEntry
	unstored bool
}

// readReplayPage covers a run of consecutive requested cursors in the committed
// prefix. A jump or repeated cursor starts a new page, so replay never expands
// a sparse request into a payload read for the intervening cursors.
func readReplayPage(ctx context.Context, tx *sql.Tx, sessionID uuid.UUID, requested []*eventlogpb.EventEntry, opening uint64) ([]replayEvent, error) {
	first := requested[0].GetCursor()
	last, sourceID := first, requested[0].GetOrigin().GetSourceId()
	for _, entry := range requested[1:min(len(requested), eventblock.MaxEntries)] {
		cursor, origin := entry.GetCursor(), entry.GetOrigin()
		if cursor != last+1 || cursor > opening || origin.GetSourceId() != sourceID || origin.GetSequence() != cursor {
			break
		}
		last = cursor
	}
	references, err := eventReferences(ctx, tx, sessionID, first-1, last, nil, int(last-first+1), false)
	if err != nil {
		return nil, err
	}
	// Limit retained payloads using the storage index. Even a small incoming
	// mismatch can name a large stored event. Always allow the first entry.
	var size int
	for i, reference := range references {
		if i > 0 && size+reference.size > eventblock.MaxBytes {
			last = reference.cursor - 1
			references = references[:i]
			break
		}
		size += reference.size
	}
	retained, err := loadEntries(ctx, tx, sessionID, references)
	if err != nil {
		return nil, err
	}
	page := make([]replayEvent, last-first+1)
	for _, entry := range retained {
		page[entry.GetCursor()-first].entry = entry
	}
	var missing []int64
	for i, event := range page {
		if event.entry == nil {
			missing = append(missing, int64(first)+int64(i))
		}
	}
	if len(missing) == 0 {
		return page, nil
	}
	rows, err := tx.QueryContext(ctx, `SELECT missing.cursor FROM unnest($2::bigint[]) AS missing(cursor)
		WHERE EXISTS (
			SELECT 1 FROM session_event_settled_range
			WHERE session_id = $1 AND first_cursor <= missing.cursor AND last_cursor >= missing.cursor
		) OR EXISTS (
			SELECT 1 FROM session_event_removed_range
			WHERE session_id = $1 AND first_cursor <= missing.cursor AND last_cursor >= missing.cursor
		)`, sessionID, pq.Array(missing))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var cursor uint64
		if err := rows.Scan(&cursor); err != nil {
			return nil, err
		}
		page[cursor-first].unstored = true
	}
	return page, rows.Err()
}

// checkReplay accepts equality or a cursor whose exact payload was settled or removed.
func checkReplay(stored replayEvent, entry *eventlogpb.EventEntry) error {
	if stored.unstored {
		return nil
	}
	return compareReplay(stored.entry, entry)
}

func compareReplay(stored, entry *eventlogpb.EventEntry) error {
	if !proto.Equal(stored, entry) && !sameHTTPBodyReplay(stored, entry) {
		return conflict("conflicting entry at %d", entry.GetCursor())
	}
	return nil
}

// TransferSealedNative changes the writer address without reopening the journal.
// Only a trusted placement writer may call this after verifying host retirement
// and the destination volume. A seal alone is not proof of either.
func (s *Store) TransferSealedNative(ctx context.Context, id uuid.UUID, owner Identity, previousUID string, destination Environment, seal *sessionpb.Sealed) error {
	if !owner.valid() || previousUID == "" || destination.Name == "" || destination.UID == "" ||
		destination.UID == previousUID || seal.GetIncarnationUid() == "" {
		return ErrInvalidArgument
	}
	return postgres.NamedTransaction(ctx, s.db, sql.TxOptions{}, "history.transfer_native", func(tx *sql.Tx) error {
		row, err := lockRow(ctx, tx, id)
		if err != nil {
			return err
		}
		if row.exporterGeneration != 0 {
			return ErrEnvironmentMismatch
		}
		if row.executionIdentity == nil || *row.executionIdentity != owner || row.writer != (IdentityWriter{owner}) {
			return ErrWriterMismatch
		}
		if row.environmentUID == nil || (*row.environmentUID != previousUID && *row.environmentUID != destination.UID) {
			return ErrEnvironmentMismatch
		}
		var feed historypb.SessionFeedState
		if err := proto.Unmarshal(row.feedState, &feed); err != nil {
			return err
		}
		host := feed.GetAttached().GetSpec().GetPlacement().GetEnvironmentHosted().GetEnvironment()
		if host.GetUid() != *row.environmentUID || !proto.Equal(seal, feed.GetSealed()) || seal.GetCursor() != row.lastCursor {
			return conflict("native journal does not end at the expected host seal")
		}
		// A lost reply can be retried until the successor opens the journal.
		if *row.environmentUID == destination.UID {
			if host.GetName() != destination.Name {
				return ErrEnvironmentMismatch
			}
			return nil
		}
		// The successor announces at the same cursor. Update only the placement
		// in the current snapshot; prior events and the seal remain intact.
		host.Name, host.Uid = destination.Name, destination.UID
		data, err := marshal(&feed)
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE session_history SET environment_name=$2,
			environment_uid=$3, feed_state=$4 WHERE id=$1`, id, destination.Name, destination.UID, data); err != nil {
			return err
		}
		if err := notify(ctx, tx, ChannelSessions, id); err != nil {
			return err
		}
		return notify(ctx, tx, ChannelHistory, id)
	})
}

// ReopenSealed drops the seal of an earlier incarnation so incarnationUID can continue the journal.
//
// Only a seal that names a different incarnation (or none) is dropped, and only when it ends the
// committed history and the announced snapshot is not behind it; the same incarnation's seal is left as
// it is, which also makes a repeat a no-op.
func (s *Store) ReopenSealed(ctx context.Context, sessionID uuid.UUID, incarnationUID string, announcedCursor uint64) (Checkpoint, error) {
	var checkpoint Checkpoint
	err := postgres.NamedTransaction(ctx, s.db, sql.TxOptions{}, "history.reopen_sealed", func(tx *sql.Tx) error {
		row, err := s.lockJournal(ctx, tx, sessionID)
		if err != nil {
			return err
		}
		if checkpoint, err = row.checkpoint(); err != nil {
			return err
		}
		seal := checkpoint.Seal
		if seal == nil || (seal.IncarnationUid != nil && seal.GetIncarnationUid() == incarnationUID) {
			return nil
		}
		if seal.GetCursor() != row.lastCursor || announcedCursor < seal.GetCursor() {
			return conflict("the continuation does not follow the seal")
		}
		var feed historypb.SessionFeedState
		if err := proto.Unmarshal(row.feedState, &feed); err != nil {
			return err
		}
		feed.Sealed = nil
		if row.feedState, err = marshal(&feed); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, "UPDATE session_history SET feed_state = $2 WHERE id = $1", sessionID, row.feedState); err != nil {
			return err
		}
		if err := notify(ctx, tx, ChannelHistory, sessionID); err != nil {
			return err
		}
		checkpoint, err = row.checkpoint()
		return err
	})
	return checkpoint, err
}

// RecordFeedState records only a covered writer snapshot; delayed copiers cannot rewind it or drop a seal.
func (s *Store) RecordFeedState(ctx context.Context, sessionID uuid.UUID, feed *historypb.SessionFeedState) error {
	return postgres.NamedTransaction(ctx, s.db, sql.TxOptions{}, "history.record_feed_state", func(tx *sql.Tx) error {
		row, err := s.lockJournal(ctx, tx, sessionID)
		if err != nil {
			return err
		}
		next := proto.CloneOf(feed)
		if next.GetAttached() == nil || next.GetAttached().GetSessionId() != sessionID.String() {
			return conflict("feed snapshot does not match the bound Session")
		}
		if next.GetAttached().GetLastCursor() > row.lastCursor {
			return conflict("feed snapshot is ahead of committed history")
		}
		// Session ownership is Identity-only. Writer provenance cannot assign an execution owner
		// to a previously unassociated Session through a later snapshot.
		executionIdentity := next.GetAttached().GetExecutionIdentity()
		switch {
		case row.executionIdentity == nil && executionIdentity != nil:
			return fmt.Errorf("%w: %s", ErrExecutionIdentityMismatch, sessionID)
		case row.executionIdentity != nil && executionIdentity == nil:
			next.GetAttached().ExecutionIdentity = &identitypb.Identity{Name: row.executionIdentity.Name, Uid: row.executionIdentity.UID}
		case row.executionIdentity != nil && executionIdentity != nil &&
			(executionIdentity.GetName() != row.executionIdentity.Name || executionIdentity.GetUid() != row.executionIdentity.UID):
			return fmt.Errorf("%w: %s", ErrExecutionIdentityMismatch, sessionID)
		}
		if next.GetSealed() != nil && next.GetSealed().GetCursor() != row.lastCursor {
			return conflict("seal does not end the committed history")
		}
		if row.feedState != nil {
			var prior historypb.SessionFeedState
			if err := proto.Unmarshal(row.feedState, &prior); err != nil {
				return err
			}
			if err := mergeFeedState(next, &prior); err != nil {
				return err
			}
		}
		serialized, err := marshal(next)
		if err != nil {
			return err
		}
		if bytes.Equal(row.feedState, serialized) {
			return nil
		}
		if _, err := tx.ExecContext(ctx, "UPDATE session_history SET feed_state = $2 WHERE id = $1", sessionID, serialized); err != nil {
			return err
		}
		return notify(ctx, tx, ChannelHistory, sessionID)
	})
}

// mergeFeedState folds the stored snapshot prior into next: a stored seal is sticky, and an older or
// same-cursor snapshot cannot replace a newer one.
func mergeFeedState(next, prior *historypb.SessionFeedState) error {
	if prior.GetSealed() != nil {
		if next.GetSealed() != nil && !proto.Equal(next.GetSealed(), prior.GetSealed()) {
			return conflict("conflicting seals")
		}
		next.Sealed = proto.CloneOf(prior.GetSealed())
	}
	switch priorCursor := prior.GetAttached().GetLastCursor(); {
	case next.GetAttached().GetLastCursor() < priorCursor:
		next.Attached = proto.CloneOf(prior.GetAttached())
	case next.GetAttached().GetLastCursor() == priorCursor && !proto.Equal(next.GetAttached(), prior.GetAttached()):
		sameExceptHarness := proto.CloneOf(prior.GetAttached())
		sameExceptHarness.HarnessState = next.GetAttached().GetHarnessState()
		// A later incarnation announces again at the cursor the earlier one ended at.
		sameExceptHarness.IncarnationUid = next.GetAttached().IncarnationUid
		if next.GetAttached().GetExporterGeneration() > prior.GetAttached().GetExporterGeneration() && sameExceptHarness.GetSpec().GetPlacement().GetEnvironmentHosted() != nil {
			sameExceptHarness.ExporterGeneration = next.GetAttached().GetExporterGeneration()
			sameExceptHarness.HarnessStoreUid = next.GetAttached().GetHarnessStoreUid()
			sameExceptHarness.GetSpec().GetPlacement().GetEnvironmentHosted().Environment = next.GetAttached().GetSpec().GetPlacement().GetEnvironmentHosted().GetEnvironment()
		}
		if !proto.Equal(sameExceptHarness, next.GetAttached()) {
			return conflict("conflicting attachment snapshots at one cursor")
		}
		nextState, priorState := next.GetAttached().GetHarnessState(), prior.GetAttached().GetHarnessState()
		switch {
		case nextState == priorState:
		case prior.GetSealed() == nil && priorState == sessionpb.HarnessState_HARNESS_STATE_STOPPED &&
			nextState == sessionpb.HarnessState_HARNESS_STATE_RUNNING:
			// Resume can be confirmed before HarnessStarted advances the journal.
		case priorState == sessionpb.HarnessState_HARNESS_STATE_RUNNING &&
			nextState == sessionpb.HarnessState_HARNESS_STATE_STOPPED:
			// Stops have journal entries. A stopped snapshot at the same cursor after Resume belongs to
			// the previous run.
			next.Attached = proto.CloneOf(prior.GetAttached())
		default:
			return conflict("conflicting attachment snapshots at one cursor")
		}
	}
	return nil
}

// ReadPage reads the prefix watermark and lifecycle from the same history-row snapshot.
func (s *Store) ReadPage(ctx context.Context, sessionID uuid.UUID, afterCursor uint64, limit int) (*historypb.ReadSessionEventsResponse, error) {
	return s.ReadPageKinds(ctx, sessionID, afterCursor, limit, nil)
}

// ReadFoldPage returns the canonical event representation. The fold ignores
// boundary records.
func (s *Store) ReadFoldPage(ctx context.Context, sessionID uuid.UUID, afterCursor uint64, limit int) (*historypb.ReadSessionEventsResponse, error) {
	return s.ReadPageKinds(ctx, sessionID, afterCursor, limit, nil)
}

// ReadPageKinds filters before loading raw entries or decompressing blocks.
func (s *Store) ReadPageKinds(ctx context.Context, sessionID uuid.UUID, afterCursor uint64, limit int, kinds []historypb.EventKind) (*historypb.ReadSessionEventsResponse, error) {
	if limit < 1 || limit > 1000 {
		return nil, invalid("history page")
	}
	for _, kind := range kinds {
		if !validEventKind(kind) {
			return nil, invalid("history event kind")
		}
	}
	// Settlement replaces entries with their range in one commit. A page must never see both.
	var page *historypb.ReadSessionEventsResponse
	err := postgres.Transaction(ctx, s.db, postgres.SnapshotOptions(), func(tx *sql.Tx) error {
		var lastCursor uint64
		var feedState []byte
		predicate, scopeArgs := s.sessionPredicate("h", 2)
		args := append([]any{sessionID}, scopeArgs...)
		err := tx.QueryRowContext(ctx, "SELECT h.last_cursor, h.feed_state FROM session_history h WHERE h.id = $1 AND "+predicate, args...).
			Scan(&lastCursor, &feedState)
		if errors.Is(err, sql.ErrNoRows) {
			return fmt.Errorf("%w: %s", ErrNotFound, sessionID)
		}
		if err != nil {
			return err
		}
		if afterCursor > lastCursor {
			return invalid("cursor beyond stored prefix")
		}
		page = &historypb.ReadSessionEventsResponse{LastCursor: lastCursor}
		through := afterCursor
		references, err := eventReferences(ctx, tx, sessionID, afterCursor, lastCursor, kinds, limit, false)
		if err != nil {
			return err
		}
		if page.Entries, err = loadEntries(ctx, tx, sessionID, references); err != nil {
			return err
		}
		if err := canonicalizeHTTPBodyEntries(page.Entries); err != nil {
			return err
		}
		if len(page.Entries) > 0 {
			through = page.Entries[len(page.Entries)-1].Cursor
		}
		if len(kinds) == 0 {
			if page.Settlements, err = readSettlements(ctx, tx, sessionID, afterCursor, through); err != nil {
				return err
			}
		}
		// A short page reaches the end of the prefix, where the last cursors may be removed ones.
		removalWindowEnd := lastCursor
		if len(page.Entries) == limit {
			removalWindowEnd = through
		}
		page.Removed, err = readRanges(ctx, tx, `SELECT first_cursor, last_cursor FROM session_event_removed_range
			WHERE session_id = $1 AND first_cursor <= $3 AND last_cursor > $2 ORDER BY first_cursor`,
			sessionID, afterCursor, removalWindowEnd)
		if err != nil {
			return err
		}
		if feedState != nil {
			page.FeedState = &historypb.SessionFeedState{}
			return proto.Unmarshal(feedState, page.FeedState)
		}
		return nil
	})
	return page, err
}

// visibleLastCursor scopes the read and fixes its upper bound in the same snapshot.
// An inaccessible Session is indistinguishable from an absent one.
func (s *Store) visibleLastCursor(ctx context.Context, tx *sql.Tx, sessionID uuid.UUID) (uint64, error) {
	var last uint64
	predicate, scopeArgs := s.sessionPredicate("h", 2)
	args := append([]any{sessionID}, scopeArgs...)
	err := tx.QueryRowContext(ctx, "SELECT h.last_cursor FROM session_history h WHERE h.id = $1 AND "+predicate, args...).Scan(&last)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, fmt.Errorf("%w: %s", ErrNotFound, sessionID)
	}
	return last, err
}

// ReadSequences reads the next retained entry at each sequence from one retained-history snapshot,
// with at most batchSize requested sequences in each SQL query.
func (s *Store) ReadSequences(ctx context.Context, sessionID uuid.UUID, sequences []uint64, batchSize int) (SequenceReadPage, error) {
	if len(sequences) == 0 || batchSize < 1 {
		return SequenceReadPage{}, invalid("sequence read page")
	}
	for _, sequence := range sequences {
		if sequence == 0 {
			return SequenceReadPage{}, invalid("sequence read page")
		}
	}
	var page SequenceReadPage
	err := postgres.Transaction(ctx, s.db, postgres.SnapshotOptions(), func(tx *sql.Tx) error {
		var err error
		if page.LastCursor, err = s.visibleLastCursor(ctx, tx, sessionID); err != nil {
			return err
		}
		page.Reads = make([]SequenceRead, len(sequences))
		var retained []int64
		var retainedIndexes []int
		for i, sequence := range sequences {
			page.Reads[i].Sequence = sequence
			if sequence <= page.LastCursor {
				retained = append(retained, int64(sequence))
				retainedIndexes = append(retainedIndexes, i)
			}
		}
		if len(retained) == 0 {
			return nil
		}
		for start := 0; start < len(retained); start += batchSize {
			end := min(start+batchSize, len(retained))
			if err := s.readSequenceChunk(ctx, tx, sessionID, page.LastCursor, retained[start:end], retainedIndexes[start:end], page.Reads); err != nil {
				return err
			}
		}
		return nil
	})
	return page, err
}

func (s *Store) readSequenceChunk(ctx context.Context, tx *sql.Tx, sessionID uuid.UUID, lastCursor uint64, sequences []int64, readIndexes []int, reads []SequenceRead) error {
	rows, err := tx.QueryContext(ctx, `SELECT requested.sequence, candidate.cursor, candidate.kind, candidate.size,
			EXISTS (SELECT FROM session_event_settled_range r
				WHERE r.session_id=$1 AND r.first_cursor<=requested.sequence AND r.last_cursor>=requested.sequence)
			OR EXISTS (SELECT FROM session_event_removed_range r
				WHERE r.session_id=$1 AND r.first_cursor<=requested.sequence AND r.last_cursor>=requested.sequence)
		FROM unnest($2::bigint[]) WITH ORDINALITY AS requested(sequence,position)
		LEFT JOIN LATERAL (
			SELECT cursor,kind,octet_length(payload) AS size FROM session_event
			WHERE session_id=$1 AND cursor>=requested.sequence AND cursor<=$3 ORDER BY cursor LIMIT 1
		) candidate ON true ORDER BY requested.position`, sessionID, pq.Array(sequences), lastCursor)
	if err != nil {
		return err
	}
	candidates := make([]*eventReference, len(sequences))
	index := 0
	for rows.Next() {
		var sequence int64
		var cursor, kind, size sql.NullInt64
		var unstored bool
		if err := rows.Scan(&sequence, &cursor, &kind, &size, &unstored); err != nil {
			rows.Close()
			return err
		}
		if index >= len(sequences) || sequence != sequences[index] {
			rows.Close()
			return fmt.Errorf("sequence query disagrees at position %d", index)
		}
		reads[readIndexes[index]].Unstored = unstored
		if cursor.Valid {
			candidates[index] = &eventReference{cursor: uint64(cursor.Int64), kind: historypb.EventKind(kind.Int64), size: int(size.Int64)}
		}
		index++
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return err
	}
	rows.Close()
	if index != len(sequences) {
		return fmt.Errorf("sequence query returned %d rows, want %d", index, len(sequences))
	}
	// At most two neighboring blocks per requested cursor and packed kind. DISTINCT shares a
	// block's metadata across requests; loadEntries likewise decompresses each selected block once.
	rows, err = tx.QueryContext(ctx, `SELECT DISTINCT b.first_cursor,b.kind,b.cursors,b.sizes
		FROM unnest($2::bigint[]) requested(sequence) CROSS JOIN unnest($4::integer[]) requested_kind(kind)
		CROSS JOIN LATERAL (
			(SELECT first_cursor,kind,cursors,sizes FROM session_event_block
				WHERE session_id=$1 AND kind=requested_kind.kind AND first_cursor<=requested.sequence
				ORDER BY first_cursor DESC LIMIT 1)
			UNION ALL
			(SELECT first_cursor,kind,cursors,sizes FROM session_event_block
				WHERE session_id=$1 AND kind=requested_kind.kind AND first_cursor>requested.sequence AND first_cursor<=$3
				ORDER BY first_cursor LIMIT 1)
		) b`, sessionID, pq.Array(sequences), lastCursor, pq.Array(readableKinds))
	if err != nil {
		return err
	}
	for rows.Next() {
		var first uint64
		var kind historypb.EventKind
		var cursors, sizes pq.Int64Array
		if err := rows.Scan(&first, &kind, &cursors, &sizes); err != nil {
			rows.Close()
			return err
		}
		if len(cursors) != len(sizes) {
			rows.Close()
			return fmt.Errorf("event block index lengths disagree")
		}
		for index, sequence := range sequences {
			position, _ := slices.BinarySearch(cursors, sequence)
			if position == len(cursors) || uint64(cursors[position]) > lastCursor {
				continue
			}
			if previous := candidates[index]; previous == nil || uint64(cursors[position]) < previous.cursor {
				candidates[index] = &eventReference{uint64(cursors[position]), kind, int(sizes[position]), &first}
			}
		}
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return err
	}
	rows.Close()
	var references []eventReference
	var indexes []int
	for index, candidate := range candidates {
		if candidate != nil {
			references = append(references, *candidate)
			indexes = append(indexes, index)
		}
	}
	entries, err := loadEntries(ctx, tx, sessionID, references)
	if err != nil {
		return err
	}
	if err := canonicalizeHTTPBodyEntries(entries); err != nil {
		return err
	}
	for index, entry := range entries {
		reads[readIndexes[indexes[index]]].NextEntry = entry
	}
	return nil
}

// readSettlements returns every settlement whose completion entry or settled range falls in the window
// after afterCursor and through through, in completion order.
func readSettlements(ctx context.Context, tx *sql.Tx, sessionID uuid.UUID, afterCursor, through uint64) ([]*historypb.SettledDeltas, error) {
	rows, err := tx.QueryContext(ctx, `SELECT payload FROM session_event_settlement
		WHERE session_id = $1 AND completion_cursor IN (
			SELECT completion_cursor FROM session_event_settled_range
				WHERE session_id = $1 AND first_cursor <= $3 AND last_cursor > $2
			UNION
			SELECT completion_cursor FROM session_event_settlement
				WHERE session_id = $1 AND completion_cursor > $2 AND completion_cursor <= $3)
		ORDER BY completion_cursor`, sessionID, afterCursor, through)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var settlements []*historypb.SettledDeltas
	for rows.Next() {
		var payload []byte
		if err := rows.Scan(&payload); err != nil {
			return nil, err
		}
		settled := &historypb.SettledDeltas{}
		if err := proto.Unmarshal(payload, settled); err != nil {
			return nil, err
		}
		settlements = append(settlements, settled)
	}
	return settlements, rows.Err()
}

func readRanges(ctx context.Context, tx *sql.Tx, query string, args ...any) ([]*historypb.CursorRange, error) {
	rows, err := tx.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var ranges []*historypb.CursorRange
	for rows.Next() {
		cursorRange := &historypb.CursorRange{}
		if err := rows.Scan(&cursorRange.First, &cursorRange.Last); err != nil {
			return nil, err
		}
		ranges = append(ranges, cursorRange)
	}
	return ranges, rows.Err()
}

// ReadObservations seeks a bounded metadata window in the retained prefix, including deleted Sandboxes.
// Neither bound selects the tail; observations ascend by cursor.
func (s *Store) ReadObservations(ctx context.Context, sessionID uuid.UUID, before, after *uint64, limit int) (*historypb.ReadSessionObservationsResponse, error) {
	if limit < 1 || limit > 200 || (before != nil && after != nil) ||
		(before != nil && *before > math.MaxInt64) || (after != nil && *after > math.MaxInt64) {
		return nil, invalid("observation page")
	}
	page := &historypb.ReadSessionObservationsResponse{}
	err := postgres.Transaction(ctx, s.db, postgres.SnapshotOptions(), func(tx *sql.Tx) error {
		var err error
		if page.LastCursor, err = s.visibleLastCursor(ctx, tx, sessionID); err != nil {
			return err
		}
		// Both queries use the same (lowCursor, highCursor] window.
		lowCursor, highCursor := uint64(0), page.LastCursor
		if after != nil {
			lowCursor = *after
		}
		if before != nil {
			if *before == 0 {
				return nil
			}
			highCursor = min(highCursor, *before-1)
		}
		if lowCursor >= highCursor {
			return nil
		}
		references, err := eventReferences(ctx, tx, sessionID, lowCursor, highCursor, nil, limit, after == nil)
		if err != nil {
			return err
		}
		for _, reference := range references {
			page.Observations = append(page.Observations, &historypb.SessionObservation{Cursor: reference.cursor, Kind: reference.kind})
		}
		if after == nil {
			slices.Reverse(page.Observations)
		}
		// Only a full page stops at the last observation reached in the
		// requested direction. A short page also covers any leading or trailing
		// gaps, even when every entry in the window was removed.
		if len(page.Observations) == limit {
			if after == nil {
				lowCursor = page.Observations[0].Cursor - 1
			} else {
				highCursor = page.Observations[limit-1].Cursor
			}
		}
		page.Settled, err = readRanges(ctx, tx, `SELECT first_cursor, last_cursor FROM (
				SELECT first_cursor, last_cursor FROM session_event_settled_range
					WHERE session_id = $1 AND first_cursor <= $2 AND last_cursor > $3
				UNION ALL
				SELECT first_cursor, last_cursor FROM session_event_removed_range
					WHERE session_id = $1 AND first_cursor <= $2 AND last_cursor > $3) ranges
			ORDER BY first_cursor, last_cursor`, sessionID, highCursor, lowCursor)
		return err
	})
	if err != nil {
		return nil, err
	}
	return page, nil
}

// observationNumber stores the Event.observation field number for FollowSession's indexed reads.
// Zero represents an entry without an observation.
func observationNumber(entry *eventlogpb.EventEntry) int32 {
	event := entry.GetEvent().ProtoReflect()
	if field := event.WhichOneof(event.Descriptor().Oneofs().ByName("observation")); field != nil {
		return int32(field.Number())
	}
	return 0
}

// settlementSpanLimit bounds how far back an item's start may lie before the item is kept whole rather
// than read in one transaction.
const settlementSpanLimit = 20_000

// Settle against the same logical prefix as a reader would see after inserting
// the batch. Earlier completions can leave gaps in both the stored and pending
// parts. No new delta needs to hit disk just to be removed in this transaction.
func settlePending(ctx context.Context, tx *sql.Tx, id uuid.UUID, opening, protectedThrough uint64, pending []pendingEvent, measured *appendMeasurements) error {
	for i, event := range pending {
		settled, err := settlementForCompletion(ctx, tx, id, event.entry, pending[:i])
		if err != nil {
			return err
		}
		if settled == nil || OverlapsProtection(settled, protectedThrough) {
			continue
		}
		if err := recordSettlement(ctx, tx, id, settled, measured); err != nil {
			return err
		}
		for _, r := range settled.Ranges {
			if r.Last > opening {
				first := max(r.First, opening+1)
				clear(pending[first-opening-1 : r.Last-opening])
			}
		}
	}
	return nil
}

// SettlementForCompletion checks the stored span ending at completion without changing history.
// Callers applying its result must serialize with the Session's append path in the same transaction.
func SettlementForCompletion(ctx context.Context, tx *sql.Tx, sessionID uuid.UUID, completion *eventlogpb.EventEntry) (*historypb.SettledDeltas, error) {
	return settlementForCompletion(ctx, tx, sessionID, completion, nil)
}

func settlementForCompletion(ctx context.Context, tx *sql.Tx, sessionID uuid.UUID, completion *eventlogpb.EventEntry, pending []pendingEvent) (*historypb.SettledDeltas, error) {
	item := completionTarget(completion)
	if item == nil {
		return nil, nil
	}
	span := []*eventlogpb.EventEntry{completion}
	var floor uint64
	started := false
	for upper := completion.GetCursor(); !started || upper > floor; {
		// Fill exactly the same reverse pages as the stored-only scan so the
		// settlement limit does not depend on append batch boundaries.
		const pageSize = 256
		var batch []*eventlogpb.EventEntry
		for len(pending) > 0 && len(batch) < pageSize {
			last := len(pending) - 1
			if entry := pending[last].entry; entry != nil {
				batch = append(batch, entry)
			}
			pending = pending[:last]
		}
		if len(batch) < pageSize {
			earlier, err := entriesBefore(ctx, tx, sessionID, upper, pageSize-len(batch))
			if err != nil {
				return nil, err
			}
			batch = append(batch, earlier...)
		}
		if len(batch) == 0 || len(span)+len(batch) > settlementSpanLimit {
			return nil, nil
		}
		for _, stored := range batch {
			if started && stored.Cursor < floor {
				break
			}
			span = append(span, stored)
			if id, isStart := startedItem(stored); !started && isStart && id == item.itemID {
				// The item's native start frame precedes its derived ItemStarted.
				floor, started = slices.Min(append([]uint64{stored.Cursor}, stored.GetEvent().GetSourceSequences()...)), true
			}
		}
		upper = batch[len(batch)-1].Cursor
	}
	slices.Reverse(span)
	return settle(span), nil
}

// entriesBefore returns up to limit stored entries below cursor, nearest first.
func entriesBefore(ctx context.Context, tx *sql.Tx, sessionID uuid.UUID, cursor uint64, limit int) ([]*eventlogpb.EventEntry, error) {
	references, err := eventReferences(ctx, tx, sessionID, 0, cursor-1, nil, limit, true)
	if err != nil {
		return nil, err
	}
	return loadEntries(ctx, tx, sessionID, references)
}

// OverlapsProtection keeps the entire item if settlement would remove any
// protected delta or its linked native frame. Partial settlements are invalid.
func OverlapsProtection(settled *historypb.SettledDeltas, through uint64) bool {
	return slices.ContainsFunc(settled.GetRanges(), func(r *historypb.CursorRange) bool { return r.First <= through })
}

// RecordSettlement stores settled and deletes the entries in its ranges.
func RecordSettlement(ctx context.Context, tx *sql.Tx, sessionID uuid.UUID, settled *historypb.SettledDeltas) error {
	return recordSettlement(ctx, tx, sessionID, settled, nil)
}

func recordSettlement(ctx context.Context, tx *sql.Tx, sessionID uuid.UUID, settled *historypb.SettledDeltas, measured *appendMeasurements) error {
	payload, err := marshal(settled)
	if err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, "INSERT INTO session_event_settlement (session_id, completion_cursor, payload) VALUES ($1, $2, $3)",
		sessionID, settled.GetCompletionCursor(), payload); err != nil {
		return err
	}
	for _, cursorRange := range settled.GetRanges() {
		if _, err := tx.ExecContext(ctx, `INSERT INTO session_event_settled_range (session_id, first_cursor, last_cursor, completion_cursor)
			VALUES ($1, $2, $3, $4)`, sessionID, cursorRange.GetFirst(), cursorRange.GetLast(), settled.GetCompletionCursor()); err != nil {
			return err
		}
	}
	return deleteEventRangesObserved(ctx, tx, sessionID, settled.Ranges, measured)
}
