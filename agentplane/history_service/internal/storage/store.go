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

	"github.com/agentydragon/ducktape/agentplane/history_service/internal/sqlcdb"

	identitypb "github.com/agentydragon/ducktape/agentplane/proto/identity"

	historypb "github.com/agentydragon/ducktape/agentplane/history_service/api/history_servicepb"
	"github.com/agentydragon/ducktape/agentplane/journal/eventblock"
	"github.com/agentydragon/ducktape/agentplane/postgres"
	eventlogpb "github.com/agentydragon/ducktape/agentplane/proto/event_log"
	sessionpb "github.com/agentydragon/ducktape/agentplane/proto/session"
	"github.com/agentydragon/ducktape/agentplane/proto/sessionplacement"
	"github.com/google/uuid"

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
	// ErrEntryTooLarge means one retained entry exceeds a requested byte-bounded page.
	ErrEntryTooLarge = errors.New("session history entry exceeds page byte limit")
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

// Identity writers are pinned by UID. Account and service writers retain
// their original authentication contracts.
func sameWriter(a, b Writer) bool {
	if x, ok := a.(IdentityWriter); ok {
		y, ok := b.(IdentityWriter)
		return ok && x.UID != "" && x.UID == y.UID
	}
	return a == b
}

// Identity is an Identity incarnation in the policy namespace.
type Identity struct{ Name, UID string }

func (i Identity) valid() bool { return i.UID != "" }

// Environment is optional attribution to an execution environment. A UID is recorded with a Name;
// legacy rows may hold only a Name, and a central Session may have no environment attribution.
type Environment struct{ Name, UID string }

// ReadScope limits retained reads to exact execution Identities, or
// explicitly to all Sessions for an existing Pod-bound backend reader. The zero value denies every
// Session.
type ReadScope struct {
	uids []string
	all  bool
}

// OwnedByIdentity returns a scope for the Sessions recorded as executing as exactly one Identity
// incarnation. An incomplete identity yields a scope that denies reads.
func OwnedByIdentity(identity Identity) ReadScope {
	if !identity.valid() {
		return ReadScope{}
	}
	return ReadScope{uids: []string{identity.UID}}
}

// OwnedByIdentities selects the recorded Identity UIDs. Labels are not authority.
func OwnedByIdentities(owners []Identity) ReadScope {
	var uids []string
	for _, owner := range owners {
		if !owner.valid() {
			return ReadScope{}
		}
		uids = append(uids, owner.UID)
	}
	return ReadScope{uids: uids}
}

// AllSessions returns the explicit unfiltered scope used only by configured Pod-bound backend readers.
func AllSessions() ReadScope { return ReadScope{all: true} }

// Bind treats a nil scope as unrestricted and an empty scope as no access.
func (scope *ReadScope) Bind() (bool, []string) {
	if scope == nil || scope.all {
		return true, nil
	}
	return false, scope.uids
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

// Options controls writes and Follow reads. Every reader supports packed entries regardless of these flags.
type Options struct {
	BlockReadLimits eventblock.Limits
	FollowLimits    FollowLimits
	EventPackers    map[historypb.EventKind]*eventblock.Packer
	AppendMetrics   *AppendMetrics
	SettleDeltas    bool
	// SamplerServiceActor is the exact writer allowed to protect journal entries.
	SamplerServiceActor string
}

func NewStore(db *sql.DB, options Options) *Store {
	return &Store{db: db, options: options}
}

// WithReadScope returns a read-only view whose SQL reads are scoped before they page or project.
func (s *Store) WithReadScope(scope ReadScope) *Store {
	copy := *s
	copy.readScope = &scope
	return &copy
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
	environmentName   *string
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
	if sessionID != binding.sessionID || !sameWriter(row.writer, binding.writer) {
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
	lockHistoryRow, err := sqlcdb.New(tx).LockHistory(ctx, sessionID)
	row.exporterGeneration = lockHistoryRow.ExporterGeneration
	row.sourceID = lockHistoryRow.SourceID
	row.lastCursor = uint64(lockHistoryRow.LastCursor)
	row.protectedThrough = uint64(lockHistoryRow.ProtectedThrough)
	row.feedState = lockHistoryRow.FeedState
	row.environmentUID = lockHistoryRow.EnvironmentUID
	row.environmentName = lockHistoryRow.EnvironmentName
	if errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("%w: %s", ErrNotFound, sessionID)
	}
	if err != nil {
		return nil, err
	}
	// history_writer_one_kind keeps at most one writer kind per row.
	switch {
	case lockHistoryRow.WriterUID != nil:
		row.writer = ServiceAccountWriter{Namespace: *lockHistoryRow.WriterNamespace, Name: *lockHistoryRow.WriterName, UID: *lockHistoryRow.WriterUID}
	case lockHistoryRow.WriterIdentityUID != nil:
		row.writer = IdentityWriter{Identity{Name: *lockHistoryRow.WriterIdentityName, UID: *lockHistoryRow.WriterIdentityUID}}
	case lockHistoryRow.WriterServiceURI != nil:
		row.writer = ServiceWriter{SPIFFEID: *lockHistoryRow.WriterServiceURI}
	}
	if lockHistoryRow.ExecutionIdentityUID != nil {
		row.executionIdentity = &Identity{Name: *lockHistoryRow.ExecutionIdentityName, UID: *lockHistoryRow.ExecutionIdentityUID}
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
	if !writer.valid() || environment.UID == "" {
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
	if writer.SPIFFEID == "" || environment.Name != "" && environment.UID == "" {
		return Checkpoint{}, ErrInvalidArgument
	}
	return s.bindWriter(ctx, sessionID, writer, environment, identity)
}

// writerColumns are writer_{namespace,name,uid}, writer_identity_{name,uid}, and writer_service_uri.
func writerColumns(writer Writer) []*string {
	switch writer := writer.(type) {
	case ServiceAccountWriter:
		return []*string{&writer.Namespace, &writer.Name, &writer.UID, nil, nil, nil}
	case IdentityWriter:
		return []*string{nil, nil, nil, &writer.Name, &writer.UID, nil}
	case ServiceWriter:
		return []*string{nil, nil, nil, nil, nil, &writer.SPIFFEID}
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
		q := sqlcdb.New(tx)

		created := false
		changed := false
		var environmentUIDValue, environmentNameValue *string
		if environmentUID != "" {
			environmentUIDValue = &environmentUID
		}
		if name != "" {
			environmentNameValue = &name
		}
		var executionIdentityName, executionIdentityUID *string
		if identity != nil {
			executionIdentityName, executionIdentityUID = &identity.Name, &identity.UID
		}
		exists, err := q.HistoryExists(ctx, sessionID)
		if err != nil {
			return err
		}
		// Only a first push takes the session lock, so a reconnecting writer never waits on another's.
		if !exists {
			if err := q.LockWriter(ctx, int64(sessionLock)); err != nil {
				return err
			}
			result, err := q.InsertHistory(ctx, sqlcdb.InsertHistoryParams{
				ID:                    sessionID,
				WriterNamespace:       written[0],
				WriterName:            written[1],
				WriterUID:             written[2],
				EnvironmentUID:        environmentUIDValue,
				EnvironmentName:       environmentNameValue,
				WriterIdentityName:    written[3],
				WriterIdentityUID:     written[4],
				WriterServiceURI:      written[5],
				ExecutionIdentityName: executionIdentityName,
				ExecutionIdentityUID:  executionIdentityUID,
			})
			if err != nil {
				return err
			}
			inserted := result
			created = inserted == 1
		}
		row, err := lockRow(ctx, tx, sessionID)
		if err != nil {
			return err
		}
		if identity != nil && (row.executionIdentity == nil || row.executionIdentity.UID != identity.UID) {
			// A later announcement cannot assign an owner to an existing unassociated row.
			return fmt.Errorf("%w: %s", ErrExecutionIdentityMismatch, sessionID)
		}
		switch {
		case row.writer == nil:
			if err := q.BindWriter(ctx, sqlcdb.BindWriterParams{
				ID:                 sessionID,
				WriterNamespace:    written[0],
				WriterName:         written[1],
				WriterUID:          written[2],
				EnvironmentUID:     environmentUIDValue,
				EnvironmentName:    environmentNameValue,
				WriterIdentityName: written[3],
				WriterIdentityUID:  written[4],
				WriterServiceURI:   written[5],
			}); err != nil {
				return err
			}
			row.environmentUID = optionalString(environmentUID)
			changed = true
		case !sameWriter(row.writer, writer):
			return fmt.Errorf("%w: %s", ErrWriterMismatch, sessionID)
		}
		var generation int64
		if binding := s.nativeWriter; binding != nil {
			if binding.sessionID != sessionID || !sameWriter(binding.writer, writer) || binding.environmentUID != environmentUID {
				return ErrWriterMismatch
			}
			generation = binding.generation
		}
		if generation < row.exporterGeneration {
			return ErrEnvironmentMismatch
		}
		if generation > row.exporterGeneration {
			if err := q.AdvanceExporter(ctx, sqlcdb.AdvanceExporterParams{
				ID: sessionID, ExporterGeneration: generation, EnvironmentName: &name, EnvironmentUID: &environmentUID,
			}); err != nil {
				return err
			}
			row.environmentUID = optionalString(environmentUID)
			row.environmentName = environmentNameValue
			changed = true
		}
		if row.writer != nil && sameWriter(row.writer, writer) {
			switch {
			case row.environmentUID == nil && row.environmentName != nil && name != "" && *row.environmentName != name:
				return fmt.Errorf("%w: %s", ErrEnvironmentMismatch, sessionID)
			case environmentUID != "" && (row.environmentUID == nil ||
				(*row.environmentUID == environmentUID && row.environmentName == nil && name != "")):
				// A sealed transfer clears the old name. Only a matching writer
				// authenticated for the new UID may supply its replacement.
				if err := q.BindEnvironment(ctx, sessionID, &environmentUID, environmentNameValue); err != nil {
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
	all, uids := s.readScope.Bind()
	q := sqlcdb.New(s.db)
	var opened []RecordedSession
	if all {
		rows, err := q.RecordedSessions(ctx, int64(afterPosition), int32(limit))
		if err != nil {
			return nil, err
		}
		for _, r := range rows {
			opened = append(opened, RecordedSession{SessionID: r.ID, Position: uint64(r.RecordedPosition)})
		}
	} else {
		// Use a per-scope ordinal so watch cursors never reveal gaps from other sessions.
		rows, err := q.OwnedSessions(ctx, int64(afterPosition), int32(limit), uids)
		if err != nil {
			return nil, err
		}
		for _, r := range rows {
			opened = append(opened, RecordedSession{SessionID: r.ID, Position: uint64(r.RecordedPosition)})
		}
	}
	return opened, nil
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
					replay, err = readReplayPage(ctx, s.options.BlockReadLimits, tx, sessionID, entries[i:], opening)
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
				if err := settlePending(ctx, s.options.BlockReadLimits, tx, sessionID, opening, row.protectedThrough, appended, measured); err != nil {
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
			if err := sqlcdb.New(tx).AppendCursor(ctx, sessionID, row.sourceID, int64(row.lastCursor)); err != nil {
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
func readReplayPage(ctx context.Context, readLimits blockReadLimits, tx *sql.Tx, sessionID uuid.UUID, requested []*eventlogpb.EventEntry, opening uint64) ([]replayEvent, error) {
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
	retained, err := loadEntries(ctx, readLimits, tx, sessionID, references)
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
	rows, err := sqlcdb.New(tx).MissingCursors(ctx, sessionID, missing)
	if err != nil {
		return nil, err
	}

	for _, missingCursorsRow := range rows {
		cursor := uint64(missingCursorsRow)
		page[cursor-first].unstored = true
	}
	return page, nil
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
		if err := sqlcdb.New(tx).RecordFeedState(ctx, sessionID, row.feedState); err != nil {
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
			executionIdentity.GetUid() != row.executionIdentity.UID:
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
		p := next.GetAttached().GetSpec().GetPlacement()
		if p != nil && sessionplacement.TargetUID(p) == "" {
			return conflict("invalid attachment placement")
		}
		serialized, err := marshal(next)
		if err != nil {
			return err
		}
		if bytes.Equal(row.feedState, serialized) {
			return nil
		}
		if err := sqlcdb.New(tx).RecordFeedState(ctx, sessionID, serialized); err != nil {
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
		previousPlacement := sameExceptHarness.GetSpec().GetPlacement()
		incomingPlacement := next.GetAttached().GetSpec().GetPlacement()
		for _, p := range []*sessionpb.SessionPlacement{previousPlacement, incomingPlacement} {
			if p != nil && sessionplacement.TargetUID(p) == "" {
				return conflict("invalid attachment placement")
			}
		}
		sameExceptHarness.HarnessState = next.GetAttached().GetHarnessState()
		// A later incarnation announces again at the cursor the earlier one ended at.
		sameExceptHarness.IncarnationUid = next.GetAttached().IncarnationUid
		if next.GetAttached().GetExporterGeneration() > prior.GetAttached().GetExporterGeneration() && previousPlacement.GetEnvironmentHosted() != nil && incomingPlacement.GetEnvironmentHosted() != nil {
			sameExceptHarness.ExporterGeneration = next.GetAttached().GetExporterGeneration()
			sameExceptHarness.HarnessStoreUid = next.GetAttached().GetHarnessStoreUid()
			previousPlacement.GetEnvironmentHosted().EnvironmentUid = incomingPlacement.GetEnvironmentHosted().GetEnvironmentUid()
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
	// Internal readers must be able to fold every committed entry, even one larger than an RPC page.
	return s.readWindows(ctx, sessionID, pageRequest{limit: limit, maxBytes: math.MaxInt, kinds: kinds}, afterWindow(afterCursor))
}

// afterWindow selects every cursor after afterCursor.
func afterWindow(afterCursor uint64) func(*sql.Tx, uint64) ([]cursorWindow, error) {
	return func(_ *sql.Tx, last uint64) ([]cursorWindow, error) {
		if afterCursor > last {
			return nil, invalid("cursor beyond stored prefix")
		}
		return []cursorWindow{{first: afterCursor + 1, last: last}}, nil
	}
}

// ReadSelectedPage reads the window a ReadSessionEvents request selects.
func (s *Store) ReadSelectedPage(ctx context.Context, sessionID uuid.UUID, request *historypb.ReadSessionEventsRequest) (*historypb.ReadSessionEventsResponse, error) {
	if err := validView(request.GetView()); err != nil {
		return nil, err
	}
	maxBytes := int(request.GetMaxBytes())
	if maxBytes > maxReadPageBytes {
		return nil, invalid("history page")
	}
	if maxBytes == 0 {
		maxBytes = maxReadPageBytes
	}
	page := pageRequest{limit: int(request.GetLimit()), maxBytes: maxBytes, kinds: request.GetKinds(), view: request.GetView()}
	switch selected := request.GetSelect().(type) {
	case nil:
		page.forwardCursor = true
		return s.readWindows(ctx, sessionID, page, afterWindow(0))
	case *historypb.ReadSessionEventsRequest_AfterCursor:
		page.forwardCursor = true
		return s.readWindows(ctx, sessionID, page, afterWindow(selected.AfterCursor))
	case *historypb.ReadSessionEventsRequest_BeforeCursor:
		page.reverse = true
		return s.readWindows(ctx, sessionID, page, func(tx *sql.Tx, last uint64) ([]cursorWindow, error) {
			return beforeWindow(ctx, s.options.BlockReadLimits, tx, sessionID, last, selected.BeforeCursor, page)
		})
	case *historypb.ReadSessionEventsRequest_Turns:
		return s.readWindows(ctx, sessionID, page, func(tx *sql.Tx, last uint64) ([]cursorWindow, error) {
			return turnWindows(ctx, s.options.BlockReadLimits, tx, sessionID, last, selected.Turns.GetTurnIds())
		})
	case *historypb.ReadSessionEventsRequest_Items:
		return s.readWindows(ctx, sessionID, page, func(tx *sql.Tx, last uint64) ([]cursorWindow, error) {
			return itemWindows(ctx, s.options.BlockReadLimits, tx, sessionID, last, selected.Items, page.kinds)
		})
	case *historypb.ReadSessionEventsRequest_Commands:
		return s.readWindows(ctx, sessionID, page, func(tx *sql.Tx, last uint64) ([]cursorWindow, error) {
			return commandWindows(ctx, s.options.BlockReadLimits, tx, sessionID, last, selected.Commands, page.kinds)
		})
	default:
		return nil, invalid("history page selection")
	}
}

// pageRequest is what a page read applies in every window.
type pageRequest struct {
	limit         int
	maxBytes      int
	kinds         []historypb.EventKind
	view          *historypb.ViewFilter
	reverse       bool
	forwardCursor bool
}

// Leave room for page metadata under the default 4 MiB gRPC receive limit.
const maxReadPageBytes = 3 << 20

// requests reports whether the request's kinds select the entry.
func (r pageRequest) requests(entry *eventlogpb.EventEntry) bool {
	return r.requestsKind(historypb.EventKind(observationNumber(entry)))
}

func (r pageRequest) requestsKind(kind historypb.EventKind) bool {
	return len(r.kinds) == 0 || slices.Contains(r.kinds, kind)
}

// beforeWindow is the window holding the newest limit entries below before that the request keeps.
func beforeWindow(ctx context.Context, readLimits blockReadLimits, tx *sql.Tx, sessionID uuid.UUID, last, before uint64, page pageRequest) ([]cursorWindow, error) {
	if before == 0 || before > last+1 {
		return nil, invalid("cursor beyond stored prefix")
	}
	if !page.view.GetSkipSupersededDeltas() {
		references, err := eventReferences(ctx, tx, sessionID, 0, before-1, page.kinds, page.limit+1, true)
		if err != nil {
			return nil, err
		}
		entries, err := loadEntries(ctx, readLimits, tx, sessionID, references)
		if err != nil {
			return nil, err
		}
		var selected []eventReference
		var selectedEntries []*eventlogpb.EventEntry
		usedBytes := 0
		for i, reference := range references {
			if len(selected) == page.limit {
				break
			}
			size := proto.Size(entries[i]) + 6
			if usedBytes+size > page.maxBytes {
				if usedBytes == 0 && size > page.maxBytes {
					return nil, fmt.Errorf("%w: cursor %d is %d bytes (limit %d)", ErrEntryTooLarge, reference.cursor, size, page.maxBytes)
				}
				break
			}
			selected = append(selected, reference)
			selectedEntries = append(selectedEntries, entries[i])
			usedBytes += size
		}
		first := before
		if len(selected) > 0 {
			first = selected[len(selected)-1].cursor
		}
		if len(selected) == len(references) && len(references) <= page.limit {
			first = 1
		}
		slices.Reverse(selectedEntries)
		return []cursorWindow{{first: first, last: before - 1, read: selectedEntries, moreBefore: len(selected) < len(references)}}, nil
	}
	// Walking back meets each completion before the deltas it supersedes, so one pass decides both.
	scanKinds := page.kinds
	if len(scanKinds) > 0 {
		scanKinds = append(slices.Clone(scanKinds), completionKinds...)
	}
	known := newSupersession(tx, sessionID, before-1)
	var kept []*eventlogpb.EventEntry
	usedBytes := 0
	moreBefore := false
	batch := max(page.limit, windowScanPage)
	for upper := before - 1; upper > 0 && len(kept) < page.limit; {
		references, err := eventReferences(ctx, tx, sessionID, 0, upper, scanKinds, batch, true)
		if err != nil {
			return nil, err
		}
		entries, err := loadEntries(ctx, readLimits, tx, sessionID, references)
		if err != nil {
			return nil, err
		}
		for _, entry := range entries {
			known.record(entry)
			if page.requests(entry) && !known.superseded(entry) {
				size := proto.Size(entry) + 6
				if size > page.maxBytes {
					return nil, fmt.Errorf("%w: cursor %d is %d bytes (limit %d)", ErrEntryTooLarge, entry.GetCursor(), size, page.maxBytes)
				}
				if usedBytes+size > page.maxBytes {
					moreBefore = true
					break
				}
				usedBytes += size
				if kept = append(kept, entry); len(kept) == page.limit {
					moreBefore = true
					break
				}
			}
		}
		if len(references) < batch {
			break
		}
		upper = references[len(references)-1].cursor - 1
	}
	slices.Reverse(kept)
	first := uint64(1)
	if len(kept) == page.limit {
		first = kept[0].GetCursor()
	}
	return []cursorWindow{{first: first, last: before - 1, read: kept, moreBefore: moreBefore}}, nil
}

// cursorWindow is an inclusive range of cursors a page reads; first > last is empty.
type cursorWindow struct {
	first, last uint64
	moreBefore  bool
	// kinds replaces the request's kinds when set.
	kinds []historypb.EventKind
	// keeps, when set, drops the entries it rejects.
	keeps func(*eventlogpb.EventEntry) bool
	// read, when set, holds the window's whole page, already read and filtered.
	read []*eventlogpb.EventEntry
}

// windowScanPage bounds the references read at once from a window whose entries are filtered after loading.
const windowScanPage = 256

// windowEntries reads up to limit of a window's entries, and reports whether matching entries of the window remain.
func windowEntries(ctx context.Context, readLimits blockReadLimits, tx *sql.Tx, sessionID uuid.UUID, window cursorWindow, page pageRequest, limit, maxBytes int, budget *viewBudget) ([]*eventlogpb.EventEntry, bool, error) {
	var entries []*eventlogpb.EventEntry
	usedBytes := 0
	appendBounded := func(candidates []*eventlogpb.EventEntry) (bool, error) {
		for _, entry := range candidates {
			size := proto.Size(entry) + 6 // repeated-message tag and length
			if usedBytes+size > maxBytes {
				if usedBytes == 0 && size > page.maxBytes {
					return true, fmt.Errorf("%w: cursor %d is %d bytes (limit %d)", ErrEntryTooLarge, entry.GetCursor(), size, page.maxBytes)
				}
				return true, nil
			}
			entries = append(entries, entry)
			usedBytes += size
		}
		return false, nil
	}
	if window.read != nil {
		candidates, _, err := budget.apply(ctx, readLimits, tx, sessionID, window.read, limit)
		if err != nil {
			return nil, false, err
		}
		cut, err := appendBounded(candidates)
		return entries, cut, err
	}
	kinds := page.kinds
	if window.kinds != nil {
		kinds = window.kinds
	}
	filtered := window.keeps != nil || page.view.GetSkipSupersededDeltas() || budget.cutsDeltas()
	var superseded *supersession
	if page.view.GetSkipSupersededDeltas() {
		superseded = newSupersession(tx, sessionID, window.last)
	}
	for after := window.first - 1; ; {
		// One reference past the page tells a cut page from one that holds the rest of the window.
		batch := limit - len(entries) + 1
		if filtered {
			batch = max(batch, windowScanPage)
		}
		references, err := eventReferences(ctx, tx, sessionID, after, window.last, kinds, batch, false)
		if err != nil {
			return nil, false, err
		}
		more := len(references) == batch
		if !filtered && more {
			references = references[:limit]
		}
		loaded, err := loadEntries(ctx, readLimits, tx, sessionID, references)
		if err != nil {
			return nil, false, err
		}
		if window.keeps != nil {
			loaded = slices.DeleteFunc(loaded, func(entry *eventlogpb.EventEntry) bool { return !window.keeps(entry) })
		}
		if superseded != nil {
			if loaded, err = superseded.drop(ctx, readLimits, loaded); err != nil {
				return nil, false, err
			}
		}
		kept, stopped, err := budget.apply(ctx, readLimits, tx, sessionID, loaded, limit-len(entries))
		if err != nil {
			return nil, false, err
		}
		cut, err := appendBounded(kept)
		if err != nil {
			return nil, false, err
		}
		if cut || stopped {
			return entries, true, nil
		}
		if !more || !filtered {
			return entries, more, nil
		}
		after = references[len(references)-1].cursor
	}
}

func pageEntryBytes(entries []*eventlogpb.EventEntry) int {
	used := 0
	for _, entry := range entries {
		used += proto.Size(entry) + 6
	}
	return used
}

// readWindows reads up to limit matching entries across ascending, disjoint windows from one snapshot, with each
// window's settlements and removals.
func (s *Store) readWindows(ctx context.Context, sessionID uuid.UUID, request pageRequest, windowsAt func(*sql.Tx, uint64) ([]cursorWindow, error)) (*historypb.ReadSessionEventsResponse, error) {
	limit, kinds := request.limit, request.kinds
	if limit < 1 || limit > 1000 || request.maxBytes < 1 {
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
		q := sqlcdb.New(tx)
		all, uids := s.readScope.Bind()
		v, err := q.VisibleFeed(ctx, sessionID, all, uids)
		if errors.Is(err, sql.ErrNoRows) {
			return fmt.Errorf("%w: %s", ErrNotFound, sessionID)
		}
		if err != nil {
			return err
		}
		lastCursor := uint64(v.LastCursor)
		windows, err := windowsAt(tx, lastCursor)
		if err != nil {
			return err
		}
		page = &historypb.ReadSessionEventsResponse{LastCursor: lastCursor}
		budget := newBudget(request.view)
		settled := map[uint64]bool{}
		removed := map[uint64]bool{}
		// The cursor the first window holding entries starts after.
		var contextStart uint64
		for _, window := range windows {
			remaining := limit - len(page.Entries)
			remainingBytes := request.maxBytes - pageEntryBytes(page.Entries)
			if remaining == 0 || remainingBytes <= 0 {
				break
			}
			if window.first > window.last {
				continue
			}
			budget.startRun(window.first)
			entries, cut, err := windowEntries(ctx, s.options.BlockReadLimits, tx, sessionID, window, request, remaining, remainingBytes, budget)
			if err != nil {
				return err
			}
			if err := canonicalizeHTTPBodyEntries(entries); err != nil {
				return err
			}
			if len(page.Entries) == 0 && len(entries) > 0 {
				contextStart = window.first - 1
			}
			page.Entries = append(page.Entries, entries...)
			through := window.first - 1
			if len(entries) > 0 {
				through = entries[len(entries)-1].Cursor
			}
			if len(kinds) == 0 {
				settlements, err := readSettlements(ctx, tx, sessionID, window.first-1, through)
				if err != nil {
					return err
				}
				for _, settlement := range settlements {
					if !settled[settlement.GetCompletionCursor()] {
						settled[settlement.GetCompletionCursor()] = true
						page.Settlements = append(page.Settlements, settlement)
					}
				}
			}
			// A page that holds the rest of the window reaches its end, where the last cursors may be removed ones.
			removalWindowEnd := window.last
			if cut {
				removalWindowEnd = through
			}
			intervals, err := q.RemovedRanges(ctx, sessionID, int64(removalWindowEnd), int64(window.first-1))
			if err != nil {
				return err
			}
			for _, r := range intervals {
				if !removed[uint64(r.FirstCursor)] {
					removed[uint64(r.FirstCursor)] = true
					page.Removed = append(page.Removed, &historypb.CursorRange{First: uint64(r.FirstCursor), Last: uint64(r.LastCursor)})
				}
			}
			if cut {
				if len(page.Entries) > 0 {
					if request.reverse {
						page.NextBeforeCursor = proto.Uint64(page.Entries[0].GetCursor())
					} else if request.forwardCursor {
						page.NextAfterCursor = proto.Uint64(page.Entries[len(page.Entries)-1].GetCursor())
					}
				}
				break
			}
		}
		if request.reverse && len(page.Entries) > 0 && len(windows) > 0 && windows[0].moreBefore {
			page.NextBeforeCursor = proto.Uint64(page.Entries[0].GetCursor())
		}
		page.Cuts = budget.takeCuts()
		if request.view.GetWindowContext() && len(page.Entries) > 0 {
			state, _, err := windowState(ctx, s.options.BlockReadLimits, tx, sessionID, contextStart)
			if err != nil {
				return err
			}
			contextEntries, _, err := contextDependencies(ctx, s.options.BlockReadLimits, tx, sessionID, request, nil, state, page.Entries, page.Entries[len(page.Entries)-1].GetCursor())
			if err != nil {
				return err
			}
			contextBudget := newBudget(request.view)
			if contextEntries, _, err = contextBudget.apply(ctx, s.options.BlockReadLimits, tx, sessionID, contextEntries, len(contextEntries)); err != nil {
				return err
			}
			page.Context = &historypb.WindowContext{Entries: contextEntries, Cuts: contextBudget.takeCuts()}
		}
		if v.FeedState != nil {
			page.FeedState = &historypb.SessionFeedState{}
			if err := proto.Unmarshal(v.FeedState, page.FeedState); err != nil {
				return err
			}
		}
		return nil
	})
	return page, err
}

// visibleLastCursor scopes the read and fixes its upper bound in the same snapshot.
// An inaccessible Session is indistinguishable from an absent one.
func (s *Store) visibleLastCursor(ctx context.Context, tx *sql.Tx, sessionID uuid.UUID) (uint64, error) {
	var last uint64
	all, uids := s.readScope.Bind()
	v, err := sqlcdb.New(tx).VisibleCursor(ctx, sessionID, all, uids)
	last = uint64(v)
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
	q := sqlcdb.New(tx)
	rows, err := q.SequenceChunk(ctx, sessionID, sequences, int64(lastCursor))
	if err != nil {
		return err
	}
	candidates := make([]*eventReference, len(sequences))
	index := 0
	for _, sequenceChunkRow := range rows {
		sequence := sequenceChunkRow.Sequence
		unstored := sequenceChunkRow.Unstored.Bool
		if index >= len(sequences) || sequence != sequences[index] {
			return fmt.Errorf("sequence query disagrees at position %d", index)
		}
		reads[readIndexes[index]].Unstored = unstored
		if sequenceChunkRow.Cursor != 0 {
			candidates[index] = &eventReference{cursor: uint64(sequenceChunkRow.Cursor), kind: historypb.EventKind(sequenceChunkRow.Kind), size: int(sequenceChunkRow.Size)}
		}
		index++
	}

	if index != len(sequences) {
		return fmt.Errorf("sequence query returned %d rows, want %d", index, len(sequences))
	}
	// At most two neighboring blocks per requested cursor and packed kind. DISTINCT shares a
	// block's metadata across requests; loadEntries likewise decompresses each selected block once.
	blocks, err := q.SequenceBlocks(ctx, sqlcdb.SequenceBlocksParams{
		SessionID:  sessionID,
		Sequences:  sequences,
		LastCursor: int64(lastCursor),
		Kinds:      readableKinds,
	})
	if err != nil {
		return err
	}
	for _, sequenceBlocksRow := range blocks {
		block := &blockReference{uint64(sequenceBlocksRow.FirstCursor), int(sequenceBlocksRow.StoredBytes)}
		kind := historypb.EventKind(sequenceBlocksRow.Kind)
		cursors := sequenceBlocksRow.Cursors
		sizes := sequenceBlocksRow.Sizes
		if len(cursors) != len(sizes) {
			return fmt.Errorf("event block index lengths disagree")
		}
		for index, sequence := range sequences {
			position, _ := slices.BinarySearch(cursors, sequence)
			if position == len(cursors) || uint64(cursors[position]) > lastCursor {
				continue
			}
			if previous := candidates[index]; previous == nil || uint64(cursors[position]) < previous.cursor {
				candidates[index] = &eventReference{uint64(cursors[position]), kind, int(sizes[position]), block}
			}
		}
	}

	var references []eventReference
	var indexes []int
	for index, candidate := range candidates {
		if candidate != nil {
			references = append(references, *candidate)
			indexes = append(indexes, index)
		}
	}
	entries, err := loadEntries(ctx, s.options.BlockReadLimits, tx, sessionID, references)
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
	rows, err := sqlcdb.New(tx).Settlements(ctx, sessionID, int64(afterCursor), int64(through))
	if err != nil {
		return nil, err
	}

	var settlements []*historypb.SettledDeltas
	for _, payload := range rows {
		settled := &historypb.SettledDeltas{}
		if err := proto.Unmarshal(payload, settled); err != nil {
			return nil, err
		}
		settlements = append(settlements, settled)
	}
	return settlements, nil
}

// ReadObservations seeks a bounded metadata window in the retained prefix, including deleted Environments.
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
		intervals, err := sqlcdb.New(tx).SettledRanges(ctx, sessionID, int64(highCursor), int64(lowCursor))
		for _, r := range intervals {
			page.Settled = append(page.Settled, &historypb.CursorRange{First: uint64(r.FirstCursor), Last: uint64(r.LastCursor)})
		}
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
func settlePending(ctx context.Context, readLimits blockReadLimits, tx *sql.Tx, id uuid.UUID, opening, protectedThrough uint64, pending []pendingEvent, measured *appendMeasurements) error {
	for i, event := range pending {
		settled, err := settlementForCompletion(ctx, readLimits, tx, id, event.entry, pending[:i])
		if err != nil {
			return err
		}
		if settled == nil || OverlapsProtection(settled, protectedThrough) {
			continue
		}
		if err := recordSettlement(ctx, readLimits, tx, id, settled, measured); err != nil {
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

func settlementForCompletion(ctx context.Context, readLimits blockReadLimits, tx *sql.Tx, sessionID uuid.UUID, completion *eventlogpb.EventEntry, pending []pendingEvent) (*historypb.SettledDeltas, error) {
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
			earlier, err := entriesBefore(ctx, readLimits, tx, sessionID, upper, pageSize-len(batch))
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
func entriesBefore(ctx context.Context, readLimits blockReadLimits, tx *sql.Tx, sessionID uuid.UUID, cursor uint64, limit int) ([]*eventlogpb.EventEntry, error) {
	references, err := eventReferences(ctx, tx, sessionID, 0, cursor-1, nil, limit, true)
	if err != nil {
		return nil, err
	}
	return loadEntries(ctx, readLimits, tx, sessionID, references)
}

// OverlapsProtection keeps the entire item if settlement would remove any
// protected delta or its linked native frame. Partial settlements are invalid.
func OverlapsProtection(settled *historypb.SettledDeltas, through uint64) bool {
	return slices.ContainsFunc(settled.GetRanges(), func(r *historypb.CursorRange) bool { return r.First <= through })
}

func recordSettlement(ctx context.Context, readLimits blockReadLimits, tx *sql.Tx, sessionID uuid.UUID, settled *historypb.SettledDeltas, measured *appendMeasurements) error {
	q := sqlcdb.New(tx)
	payload, err := marshal(settled)
	if err != nil {
		return err
	}
	if err := q.InsertSettlement(ctx, sessionID, int64(settled.GetCompletionCursor()), payload); err != nil {
		return err
	}
	for _, cursorRange := range settled.GetRanges() {
		if err := q.SettleRange(ctx, sqlcdb.SettleRangeParams{
			SessionID:        sessionID,
			FirstCursor:      int64(cursorRange.GetFirst()),
			LastCursor:       int64(cursorRange.GetLast()),
			CompletionCursor: int64(settled.GetCompletionCursor()),
		}); err != nil {
			return err
		}
	}
	return deleteEventRangesObserved(ctx, readLimits, tx, sessionID, settled.Ranges, measured)
}

type blockReadLimits = eventblock.Limits
