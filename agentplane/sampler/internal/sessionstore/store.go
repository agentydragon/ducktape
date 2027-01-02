package sessionstore

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"github.com/agentydragon/ducktape/agentplane/journal/eventblock"
	"github.com/agentydragon/ducktape/agentplane/postgres"
	"github.com/agentydragon/ducktape/agentplane/postgres/lease"
	eventpb "github.com/agentydragon/ducktape/agentplane/proto/event"
	eventlogpb "github.com/agentydragon/ducktape/agentplane/proto/event_log"
	sessionpb "github.com/agentydragon/ducktape/agentplane/proto/session"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/codemetrics"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/conversationstate"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/eventcodec"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/samplermetrics"
	samplersettings "github.com/agentydragon/ducktape/agentplane/sampler/internal/settings"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/sqlcdb"
	"github.com/agentydragon/ducktape/agentplane/sampler/protocol"
	"github.com/agentydragon/ducktape/agentplane/sampler/samplerconfig"
	"github.com/google/uuid"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"
)

const (
	// OutboxChannel is also named by the cursor publications in sqlcdb/journal.sql.
	OutboxChannel = "central_sampler_outbox"
	WorkChannel   = "central_sampler_work"
	TurnChannel   = "central_sampler_turn"
	// ActivityChannel is published by the triggers in 00081_activity_wakeups.sql.
	ActivityChannel = "central_sampler_activity"
)

// Store owns the central sampler's durable conversation, Session and evidence records.
type Store struct {
	db                         *sql.DB
	operationTimeout           time.Duration
	providerProgressCoalescing time.Duration
	providerRetry              providerRetryPolicy
	workingSetBytes            int
	workingSetEntries          int
	eventBlockProfile          eventblock.Profile
	idleJournalPacker          *atomic.Pointer[eventblock.Packer]
	// now dates the model-visible environment context.
	now func() time.Time
}

// NewReader opens a Store for a tool that only reads. It has no provider timing, so it must not run a
// provider attempt.
func NewReader(db *sql.DB, operationTimeout time.Duration) *Store {
	return New(db, operationTimeout, &samplersettings.Settings{Settings: &samplerconfig.Settings{}})
}

// New takes provider timing, buffer limits and journal writes from settings.
func New(db *sql.DB, operationTimeout time.Duration, settings *samplersettings.Settings) *Store {
	return &Store{
		db: db, operationTimeout: operationTimeout, now: time.Now,
		workingSetBytes:            settings.Buffers().WorkingSetBytes,
		workingSetEntries:          settings.Buffers().WorkingSetEntries,
		providerProgressCoalescing: settings.ProviderProgressLeaseCoalescing(),
		providerRetry: providerRetryPolicy{
			backoff: settings.ProviderRetry(), window: settings.ProviderRetryWindow(),
		},
		eventBlockProfile: settings.PackingProfile(),
		idleJournalPacker: new(atomic.Pointer[eventblock.Packer]),
	}
}

func (s *Store) DB() *sql.DB { return s.db }

func (s *Store) transaction(ctx context.Context, operation string, f func(context.Context, *sql.Tx) error) error {
	return s.transactionWithTiming(ctx, operation, nil, nil, f)
}

func (s *Store) transactionWithTiming(ctx context.Context, operation string, flushed *time.Time, databaseTiming *postgres.NamedTransactionTiming, f func(context.Context, *sql.Tx) error) error {
	ctx, cancel := context.WithTimeout(ctx, s.operationTimeout)
	defer cancel()
	ctx, finishMetrics := samplermetrics.TrackTransaction(ctx, operation)
	var phases transactionPhases
	ctx = postgres.WithSlowTransactionAttributes(ctx, phases.logAttributes)
	journalBatch := &transactionJournalBatch{store: s, sessions: make(map[string]*Session)}
	transaction := func(tx *sql.Tx) error {
		ctx := context.WithValue(ctx, transactionJournalBatchKey{}, journalBatch)
		ctx = context.WithValue(ctx, transactionPhasesKey{}, &phases)
		if err := f(ctx, tx); err != nil {
			return err
		}
		err := journalBatch.flush(ctx, tx)
		if flushed != nil {
			*flushed = time.Now()
		}
		return err
	}
	var observe func(postgres.NamedTransactionTiming)
	if databaseTiming != nil {
		observe = func(timing postgres.NamedTransactionTiming) { *databaseTiming = timing }
	}
	start := time.Now()
	err := postgres.NamedTransactionWithTiming(ctx, s.db, sql.TxOptions{}, operation, transaction, observe)
	if codemetrics.IsTransaction(operation) {
		metricErr := err
		var lost *LostOwnershipError
		if errors.As(err, &lost) {
			metricErr = lease.ErrLost
		}
		codemetrics.Transaction(ctx, operation, start, metricErr)
	}
	finishMetrics(err == nil)
	phases.recordMetrics(ctx, operation, err)
	return err
}

func notifyWork(ctx context.Context, tx *sql.Tx) error {
	return postgres.Notify(ctx, tx, WorkChannel, "")
}

func marshal(value any) (string, error) {
	if raw, ok := value.(json.RawMessage); ok && raw != nil {
		if !json.Valid(raw) || !utf8.Valid(raw) {
			return "", errors.New("invalid raw JSON payload")
		}
		return string(raw), nil
	}
	encoded, err := json.Marshal(value)
	return string(encoded), err
}

// pendingIntentColumns decodes the nullable ID/kind pair used by conversation readers.
type pendingIntentColumns struct {
	id   sql.NullString
	kind sql.NullString
}

func (cols pendingIntentColumns) value() (*PendingIntent, error) {
	if !cols.id.Valid && !cols.kind.Valid {
		return nil, nil
	}
	pending := PendingIntent{ID: cols.id.String, Kind: PendingIntentKind(cols.kind.String)}
	if err := pending.Validate(); err != nil {
		return nil, err
	}
	return &pending, nil
}

func loadConversationItems(ctx context.Context, tx *sql.Tx, conversation *Conversation) error {
	return loadConversationContexts(ctx, tx, conversation, true)
}

// Executor recovery first checks the original transcript for pending calls.
// It only needs the compacted context when a notice can be appended immediately.
func loadConversationContexts(ctx context.Context, tx *sql.Tx, conversation *Conversation, includeActive bool) error {
	store := newContentDB(ctx, tx)
	if conversation.Transcript == nil {
		if checkpoint := turnCheckpoint(ctx); checkpoint != nil {
			source := "empty"
			if snapshot := checkpoint.snapshot.Load(); snapshot != nil {
				source = snapshot.source
				if conversation.reuseNativeContexts(snapshot.conversation) {
					samplermetrics.TurnCheckpointLookup(ctx, source, true)
					return nil
				}
			}
			samplermetrics.TurnCheckpointLookup(ctx, source, false)
		}
		conversation.executionSnapshots = map[protocol.Context]*conversationstate.ExecutionSnapshot{}
		conversation.storedContexts = map[protocol.Context]contextCheckpoint{}
		var err error
		conversation.Transcript, err = conversation.loadNativeContext(ctx, tx, store, conversation.transcriptContextID, conversation.transcriptControl, true)
		if err != nil {
			return err
		}
	}
	if includeActive && conversation.ActiveContext == nil && conversation.activeControl != nil {
		var err error
		conversation.ActiveContext, err = conversation.loadNativeContext(ctx, tx, store, conversation.activeContextID, conversation.activeControl, false)
		return err
	}
	return nil
}

// ownership is a conversation's sampler lease. Its generation also keys the owner's interrupts and processes.
var ownership = lease.Table{
	Name: "sampler_conversation", Key: []string{"id"}, Holder: "owner", Until: "lease_until", Generation: "generation",
}

func (o Owner) lease() (lease.Lease, error) {
	token, err := uuid.Parse(o.Token)
	if err != nil {
		return lease.Lease{}, fmt.Errorf("owner token must be a UUID: %w", err)
	}
	return lease.Lease{Key: []any{o.ConversationID}, Holder: token, Generation: int64(o.Generation)}, nil
}

// fenceOwner fails with *LostOwnershipError unless owner holds the conversation's live lease, and otherwise holds
// the conversation locked to the end of tx.
func fenceOwner(ctx context.Context, tx *sql.Tx, owner Owner) error {
	held, err := owner.lease()
	if err != nil {
		return err
	}
	started := time.Now()
	err = ownership.Fence(ctx, tx, held)
	recordTransactionPhase(ctx, conversationLock, started)
	if errors.Is(err, lease.ErrLost) {
		return &LostOwnershipError{}
	}
	return err
}

// scanConversation reads conversationFields from the lease fence.
func scanConversation(row *lease.FencedRow) (*Conversation, error) {
	var r sqlcdb.GetConversationRow
	if err := row.Scan(&r.ID, &r.Generation, &r.Owner, &r.PendingIntentID, &r.PendingIntentKind, &r.Stopped, &r.ExecutorSession,
		&r.TranscriptContextID, &r.ActiveContextID, &r.TranscriptControlProto, &r.ActiveControlProto, &r.Instructions, &r.ContextTokens,
		&r.ExecutorShell, &r.EnvironmentContextProto, &r.Api, &r.CurrentAdoptionID); err != nil {
		return nil, err
	}
	return conversationFrom(r)
}

// conversationFields are the columns of sqlcdb.GetConversationRow, in order.
var conversationFields = []string{
	"id", "generation", "owner", "pending_intent_id", "pending_intent_kind", "stopped",
	"executor_session", "transcript_context_id", "active_context_id", "transcript_control_proto", "active_control_proto",
	"instructions", "context_tokens", "executor_shell", "environment_context_proto", "api", "current_adoption_id",
}

// conversationResult converts a row read with the columns of GetConversation.
func conversationResult(row sqlcdb.GetConversationRow, err error) (*Conversation, error) {
	if err != nil {
		return nil, err
	}
	return conversationFrom(row)
}

func conversationFrom(row sqlcdb.GetConversationRow) (*Conversation, error) {
	conversation := Conversation{
		ID: row.ID, Generation: int(row.Generation), Owner: row.Owner, Stopped: row.Stopped,
		ExecutorSession: optionalString(row.ExecutorSession), Instructions: row.Instructions,
		ExecutorShell: optionalString(row.ExecutorShell), API: protocol.APIStyle(row.Api),
		currentAdoptionID: deref(row.CurrentAdoptionID), transcriptContextID: deref(row.TranscriptContextID),
		activeContextID: deref(row.ActiveContextID), transcriptControl: &conversationstate.ContextControl{},
	}
	if err := proto.Unmarshal(row.TranscriptControlProto, conversation.transcriptControl); err != nil {
		return nil, err
	}
	// NULL means no active context; an empty control is stored as zero bytes.
	if row.ActiveControlProto != nil {
		conversation.activeControl = &conversationstate.ContextControl{}
		if err := proto.Unmarshal(row.ActiveControlProto, conversation.activeControl); err != nil {
			return nil, err
		}
	}
	if row.EnvironmentContextProto != nil {
		conversation.EnvironmentContext = &conversationstate.EnvironmentContext{}
		if err := proto.Unmarshal(row.EnvironmentContextProto, conversation.EnvironmentContext); err != nil {
			return nil, err
		}
	}
	if row.ContextTokens.Valid {
		value := int(row.ContextTokens.Int32)
		conversation.ContextTokens = &value
	}
	var err error
	pending := pendingIntentColumns{id: nullString(row.PendingIntentID), kind: nullString(row.PendingIntentKind)}
	if conversation.Pending, err = pending.value(); err != nil {
		return nil, err
	}
	return &conversation, nil
}

func optionalString(value sql.NullString) *string {
	if !value.Valid {
		return nil
	}
	return &value.String
}

func nullString(value *string) sql.NullString {
	if value == nil {
		return sql.NullString{}
	}
	return sql.NullString{String: *value, Valid: true}
}

func deref(value *string) string {
	if value == nil {
		return ""
	}
	return *value
}

func lockOwner(ctx context.Context, tx *sql.Tx, owner Owner) (*Conversation, error) {
	row, err := lockOwnerWithContextRefs(ctx, tx, owner)
	if err != nil {
		return nil, err
	}
	if err := loadConversationItems(ctx, tx, row); err != nil {
		return nil, err
	}
	return row, nil
}

func ownerReadError(err error) error {
	switch {
	case errors.Is(err, lease.ErrNoRow):
		return &LostOwnershipError{Reason: "conversation no longer exists"}
	case errors.Is(err, lease.ErrLost):
		return &LostOwnershipError{}
	default:
		return fmt.Errorf("select sampler_conversation row FOR UPDATE: %w", err)
	}
}

func lockOwnerWithContextRefs(ctx context.Context, tx *sql.Tx, owner Owner) (*Conversation, error) {
	held, err := owner.lease()
	if err != nil {
		return nil, err
	}
	started := time.Now()
	row, err := scanConversation(ownership.FenceRow(ctx, tx, held, conversationFields...))
	recordTransactionPhase(ctx, conversationLock, started)
	if err != nil {
		return nil, ownerReadError(err)
	}
	return row, nil
}

// lockOwnerField reads a single conversation column under the lease fence.
// Host setup runs outside the turn checkpoint and needs no transcript items.
func lockOwnerField(ctx context.Context, tx *sql.Tx, owner Owner, column string, dest any) error {
	held, err := owner.lease()
	if err != nil {
		return err
	}
	started := time.Now()
	err = ownership.FenceRow(ctx, tx, held, column).Scan(dest)
	recordTransactionPhase(ctx, conversationLock, started)
	if err != nil {
		return ownerReadError(err)
	}
	return nil
}

// lockOwnerHeader fences an owner while reading the mutable fields needed by header-only paths.
// Provider and protocol stream events must not decode the retained transcript.
func lockOwnerHeader(ctx context.Context, tx *sql.Tx, owner Owner) (*Conversation, error) {
	var (
		conversation Conversation
		currentOwner sql.NullString
		pending      pendingIntentColumns
	)
	held, err := owner.lease()
	if err != nil {
		return nil, err
	}
	started := time.Now()
	err = ownership.FenceRow(ctx, tx, held, "id", "generation", "owner", "pending_intent_id", "pending_intent_kind", "stopped", "api").Scan(
		&conversation.ID, &conversation.Generation, &currentOwner, &pending.id, &pending.kind, &conversation.Stopped, &conversation.API,
	)
	recordTransactionPhase(ctx, conversationLock, started)
	if err != nil {
		return nil, ownerReadError(err)
	}
	if currentOwner.Valid {
		conversation.Owner = &currentOwner.String
	}
	if conversation.Pending, err = pending.value(); err != nil {
		return nil, err
	}
	return &conversation, nil
}

func lockSessionHeader(ctx context.Context, tx *sql.Tx, sessionID string) (*Conversation, *Session, error) {
	if err := flushPendingJournalBeforeSessionRead(ctx, tx, sessionID); err != nil {
		return nil, nil, err
	}
	q := sqlcdb.New(tx)
	started := time.Now()
	locked, err := q.LockSessionConversation(ctx, sessionID)
	recordTransactionPhase(ctx, conversationLock, started)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil, protocol.ErrMissing
	}
	conversation, err := conversationResult(sqlcdb.GetConversationRow(locked), err)
	if err != nil {
		return nil, nil, err
	}
	started = time.Now()
	row, err := q.LockSession(ctx, sessionID)
	recordTransactionPhase(ctx, sessionLock, started)
	session, err := sessionResult(sqlcdb.GetSessionRow(row), err)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil, protocol.ErrMissing
	}
	return conversation, session, err
}

func lockSessionForConversation(ctx context.Context, tx *sql.Tx, sessionID, conversationID string) (*Session, error) {
	if err := flushPendingJournalBeforeSessionRead(ctx, tx, sessionID); err != nil {
		return nil, err
	}
	started := time.Now()
	row, err := sqlcdb.New(tx).LockConversationSession(ctx, sessionID, conversationID)
	recordTransactionPhase(ctx, sessionLock, started)
	session, err := sessionResult(sqlcdb.GetSessionRow(row), err)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, protocol.ErrMissing
	}
	return session, err
}

// lockOwnedSession takes the conversation lease fence before locking its Session row.
func lockOwnedSession(ctx context.Context, tx *sql.Tx, owner Owner, sessionID string) (*Session, error) {
	if err := fenceOwner(ctx, tx, owner); err != nil {
		return nil, err
	}
	return lockSessionForConversation(ctx, tx, sessionID, owner.ConversationID)
}

// sessionResult converts a row read with the columns of GetSession.
func sessionResult(row sqlcdb.GetSessionRow, err error) (*Session, error) {
	if err != nil {
		return nil, err
	}
	return &Session{
		ID: row.ID, ConversationID: row.ConversationID, OwnerKey: row.OwnerKey, Configuration: row.Configuration,
		Model: row.Model, Effort: row.Effort, SourceID: row.SourceID, Cursor: uint64(row.Cursor),
		ActiveTurn: optionalString(row.ActiveTurn), ActiveCommand: optionalString(row.ActiveCommand),
		WorkspacePrepared: row.WorkspacePrepared, SetupState: sessionpb.SetupState(row.SetupState),
		SetupStarted: row.SetupStarted, Blocked: row.Blocked, BlockedReason: optionalString(row.BlockedReason),
		awaitingNativeRecoveryTurn: row.AwaitingNativeRecoveryTurn,
	}, nil
}

func (s *Store) appendEvent(ctx context.Context, tx *sql.Tx, session *Session, event *eventpb.Event) (*eventlogpb.EventEntry, error) {
	batch := journalBatchFromContext(ctx)
	if batch != nil {
		if err := batch.prepareAppend(ctx, tx, session); err != nil {
			return nil, err
		}
	}
	session.Cursor++
	event.At = timestamppb.Now()
	entry := &eventlogpb.EventEntry{
		Cursor: session.Cursor,
		Origin: &eventlogpb.EventOrigin{SourceId: session.SourceID, Sequence: session.Cursor},
		Event:  event,
	}
	wire, err := proto.MarshalOptions{Deterministic: true}.Marshal(entry)
	if err != nil {
		return nil, err
	}
	wire, err = eventcodec.Encode(wire)
	if err != nil {
		return nil, err
	}
	if batch != nil || session.pendingJournal != nil {
		if session.pendingJournal == nil {
			session.pendingJournal = make([][]byte, 0, 4)
		}
		session.pendingJournal = append(session.pendingJournal, wire)
		if batch != nil {
			batch.sessions[session.ID] = session
		}
		return entry, nil
	}
	session.pendingJournal = [][]byte{wire}
	return entry, s.flushJournal(ctx, tx, session)
}

// Install every event before publishing the cursor and the transactional wakeup.
func (s *Store) flushJournal(ctx context.Context, tx *sql.Tx, session *Session) error {
	rows := session.pendingJournal
	session.pendingJournal = nil
	if len(rows) > 0 {
		through := session.Cursor - uint64(len(rows))
		written, err := s.writeLiveJournalBlocks(ctx, tx, session, through, rows)
		if err != nil {
			return err
		}
		if written == session.Cursor {
			if err := publishJournalCursor(ctx, session.ID, func(notify bool) error {
				return sqlcdb.New(tx).PublishJournalCursor(ctx, int32(session.Cursor), session.ID, notify)
			}); err != nil {
				return err
			}
		} else if err := insertJournalRows(ctx, tx, session, written, rows[written-through:]); err != nil {
			return err
		}
	}
	if batch := journalBatchFromContext(ctx); batch != nil {
		delete(batch.sessions, session.ID)
	}
	return nil
}

func insertJournalRows(ctx context.Context, tx *sql.Tx, session *Session, through uint64, rows [][]byte) error {
	for len(rows) > 0 {
		n := journalBatchPrefix(rows, eventblock.MaxEntries, journalInsertParameterBytes)
		if err := insertJournalRowBatch(ctx, tx, session, through, rows[:n]); err != nil {
			return err
		}
		through += uint64(n)
		rows = rows[n:]
	}
	return nil
}

func insertJournalRowBatch(ctx context.Context, tx *sql.Tx, session *Session, through uint64, rows [][]byte) error {
	q := sqlcdb.New(tx)
	// Avoid pq.ByteaArray's hexadecimal expansion for a single large row.
	single := len(rows) == 1
	if through+uint64(len(rows)) != session.Cursor {
		if single {
			return q.InsertJournalEvent(ctx, session.ID, int64(through), rows[0])
		}
		return q.InsertJournalEvents(ctx, session.ID, int64(through), rows)
	}
	// The final standalone insert shares the cursor update statement.
	return publishJournalCursor(ctx, session.ID, func(notify bool) error {
		if single {
			return q.AppendJournalEventAndPublish(ctx, sqlcdb.AppendJournalEventAndPublishParams{
				Cursor: int32(session.Cursor), SessionID: session.ID, Notify: notify, Through: int64(through), Entry: rows[0],
			})
		}
		return q.AppendJournalEventsAndPublish(ctx, sqlcdb.AppendJournalEventsAndPublishParams{
			Cursor: int32(session.Cursor), SessionID: session.ID, Notify: notify, Through: int64(through), Entries: rows,
		})
	})
}

// The first cursor write per Session also notifies OutboxChannel in the same
// statement. PostgreSQL delivers the wakeup only when the transaction commits.
func publishJournalCursor(ctx context.Context, sessionID string, publish func(notify bool) error) error {
	batch := journalBatchFromContext(ctx)
	notify := batch == nil || !batch.notified[sessionID]
	if err := publish(notify); err != nil {
		return err
	}
	if batch != nil && notify {
		if batch.notified == nil {
			batch.notified = make(map[string]bool)
		}
		batch.notified[sessionID] = true
	}
	return nil
}

const journalInsertParameterBytes = eventblock.MaxBytes / 2

func journalBatchPrefix(rows [][]byte, maxEntries, maxBytes int) int {
	if maxEntries < 1 {
		maxEntries = 1
	}
	if maxBytes < 1 {
		maxBytes = 1
	}
	n, totalBytes := 0, 0
	for n < len(rows) && n < maxEntries {
		rowBytes := len(rows[n])
		if n > 0 && rowBytes > maxBytes-totalBytes {
			break
		}
		totalBytes += rowBytes
		n++
		// One large row still progresses as a standalone group.
		if totalBytes >= maxBytes {
			break
		}
	}
	return n
}

type blockReadLimits = eventblock.Limits
