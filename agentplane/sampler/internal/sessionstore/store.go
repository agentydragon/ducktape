package sessionstore

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync/atomic"
	"time"
	"unicode/utf8"

	"github.com/agentydragon/ducktape/agentplane/eventblock"
	"github.com/agentydragon/ducktape/agentplane/postgres"
	"github.com/agentydragon/ducktape/agentplane/postgres/lease"
	eventpb "github.com/agentydragon/ducktape/agentplane/proto/event"
	eventlogpb "github.com/agentydragon/ducktape/agentplane/proto/event_log"
	sessionpb "github.com/agentydragon/ducktape/agentplane/proto/session"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/environmentcontext"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/eventcodec"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/samplermetrics"
	samplersettings "github.com/agentydragon/ducktape/agentplane/sampler/internal/settings"
	"github.com/agentydragon/ducktape/agentplane/sampler/protocol"
	"github.com/agentydragon/ducktape/agentplane/sampler/samplerconfig"
	"github.com/google/uuid"
	"github.com/lib/pq"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"
)

const (
	OutboxChannel = "central_sampler_outbox"
	WorkChannel   = "central_sampler_work"
	TurnChannel   = "central_sampler_turn"
)

type rowScanner interface {
	Scan(dest ...any) error
}

// Store owns the central sampler's durable conversation, Session and evidence records.
type Store struct {
	db                         *sql.DB
	operationTimeout           time.Duration
	providerProgressCoalescing time.Duration
	providerRetry              providerRetryPolicy
	eventBlockV2Writes         bool
	eventBlockProfile          eventblock.Profile
	idleJournalPacker          *atomic.Pointer[eventblock.Packer]
	contextSourceWrites        bool
	// now dates the model-visible environment context.
	now func() time.Time
}

// New uses the default provider timing when settings is nil.
func New(db *sql.DB, operationTimeout time.Duration, settings *samplersettings.Settings) *Store {
	if settings == nil {
		settings = &samplersettings.Settings{Settings: &samplerconfig.Settings{}}
	}
	return &Store{
		db: db, operationTimeout: operationTimeout, now: time.Now,
		providerProgressCoalescing: settings.ProviderProgressLeaseCoalescing(),
		providerRetry: providerRetryPolicy{
			initialBackoff: settings.ProviderRetryInitialBackoff(), maxBackoff: settings.ProviderRetryMaxBackoff(),
			window: settings.ProviderRetryWindow(),
		},
		eventBlockV2Writes:  settings.GetEventBlockV2Writes(),
		eventBlockProfile:   settings.PackingProfile(),
		idleJournalPacker:   new(atomic.Pointer[eventblock.Packer]),
		contextSourceWrites: settings.GetContextSourceWrites(),
	}
}

func (s *Store) DB() *sql.DB { return s.db }

const sessionColumns = `id, conversation_id, COALESCE(service_spiffe_id, account_uid), configuration, model, effort,
	source_id, cursor, active_turn, active_command, workspace_prepared, setup_state, setup_started, blocked, blocked_reason,
	awaiting_native_recovery_turn`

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
	err := postgres.NamedTransactionWithTiming(ctx, s.db, sql.TxOptions{}, operation, transaction, observe)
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

func decodeMap(raw []byte) (map[string]any, error) {
	if len(raw) == 0 || bytes.Equal(raw, []byte("null")) {
		return nil, nil
	}
	var value map[string]any
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	if err := decoder.Decode(&value); err != nil {
		return nil, err
	}
	return value, nil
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
		conversation.executionSnapshots = map[protocol.Context]*modelExecutionSnapshot{}
		conversation.storedContexts = map[protocol.Context]contextCheckpoint{}
		var err error
		conversation.Transcript, err = conversation.loadNativeContext(ctx, tx, store, conversation.transcriptContextID, conversation.transcriptControl, true)
		if err != nil {
			return err
		}
	}
	if includeActive && conversation.ActiveContext == nil && len(conversation.activeControl) > 0 {
		var err error
		conversation.ActiveContext, err = conversation.loadNativeContext(ctx, tx, store, conversation.activeContextID, conversation.activeControl, false)
		return err
	}
	return nil
}

func nullableString(value *string) any {
	if value == nil {
		return nil
	}
	return *value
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

func scanConversation(row rowScanner) (*Conversation, error) {
	var (
		conversation      Conversation
		owner             sql.NullString
		pending           pendingIntentColumns
		executor          sql.NullString
		adoptionID        sql.NullString
		transcriptID      sql.NullString
		activeID          sql.NullString
		transcriptControl []byte
		activeControl     []byte
		instructions      sql.NullString
		contextTokens     sql.NullInt64
		shell             sql.NullString
		environment       []byte
	)
	if err := row.Scan(&conversation.ID, &conversation.Generation, &owner, &pending.id, &pending.kind,
		&conversation.Stopped, &executor, &transcriptID, &activeID, &transcriptControl, &activeControl, &instructions, &contextTokens, &shell, &environment, &conversation.API, &adoptionID); err != nil {
		return nil, err
	}
	if shell.Valid {
		conversation.ExecutorShell = &shell.String
	}
	if len(environment) != 0 {
		conversation.EnvironmentContext = &environmentcontext.Context{}
		if err := json.Unmarshal(environment, conversation.EnvironmentContext); err != nil {
			return nil, err
		}
	}
	if owner.Valid {
		conversation.Owner = &owner.String
	}
	if executor.Valid {
		conversation.ExecutorSession = &executor.String
	}
	if instructions.Valid {
		conversation.Instructions = &instructions.String
	}
	if contextTokens.Valid {
		value := int(contextTokens.Int64)
		conversation.ContextTokens = &value
	}
	var err error
	if conversation.Pending, err = pending.value(); err != nil {
		return nil, err
	}
	conversation.currentAdoptionID = adoptionID.String
	conversation.transcriptContextID = transcriptID.String
	conversation.activeContextID = activeID.String
	conversation.transcriptControl = transcriptControl
	conversation.activeControl = activeControl
	return &conversation, nil
}

var conversationFields = []string{
	"id", "generation", "owner", "pending_intent_id", "pending_intent_kind", "stopped",
	"executor_session", "transcript_context_id", "active_context_id", "transcript_control", "active_control",
	"instructions", "context_tokens", "executor_shell", "environment_context", "api", "current_adoption_id",
}

var conversationColumns = strings.Join(conversationFields, ", ")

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
	started := time.Now()
	conversation, err := scanConversation(tx.QueryRowContext(ctx, `SELECT `+conversationColumns+` FROM sampler_conversation
		WHERE id=(SELECT conversation_id FROM sampler_session WHERE id=$1) FOR UPDATE`, sessionID))
	recordTransactionPhase(ctx, conversationLock, started)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil, protocol.ErrMissing
	}
	if err != nil {
		return nil, nil, err
	}
	session, err := queryLockedSession(ctx, tx, `SELECT `+sessionColumns+`
		FROM sampler_session WHERE id=$1 FOR UPDATE`, sessionID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil, protocol.ErrMissing
	}
	return conversation, session, err
}

func lockSessionForConversation(ctx context.Context, tx *sql.Tx, sessionID, conversationID string) (*Session, error) {
	if err := flushPendingJournalBeforeSessionRead(ctx, tx, sessionID); err != nil {
		return nil, err
	}
	session, err := queryLockedSession(ctx, tx, `SELECT `+sessionColumns+`
		FROM sampler_session WHERE id=$1 AND conversation_id=$2 FOR UPDATE`, sessionID, conversationID)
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

func scanSession(row rowScanner) (*Session, error) {
	var session Session
	var activeTurn, activeCommand, blockedReason sql.NullString
	var cursor int64
	var setupState int32
	err := row.Scan(&session.ID, &session.ConversationID, &session.OwnerKey, &session.Configuration,
		&session.Model, &session.Effort, &session.SourceID, &cursor, &activeTurn, &activeCommand,
		&session.WorkspacePrepared, &setupState, &session.SetupStarted, &session.Blocked, &blockedReason, &session.awaitingNativeRecoveryTurn)
	if err != nil {
		return nil, err
	}
	session.Cursor = uint64(cursor)
	session.SetupState = sessionpb.SetupState(setupState)
	if activeTurn.Valid {
		session.ActiveTurn = &activeTurn.String
	}
	if activeCommand.Valid {
		session.ActiveCommand = &activeCommand.String
	}
	if blockedReason.Valid {
		session.BlockedReason = &blockedReason.String
	}
	return &session, nil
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
		written := through
		if s.eventBlockV2Writes {
			var err error
			written, err = s.writeLiveJournalBlocks(ctx, tx, session, through, rows)
			if err != nil {
				return err
			}
		}
		if written == session.Cursor {
			if err := publishJournalCursor(ctx, tx, `UPDATE sampler_session SET cursor=$2 WHERE id=$1`, session.ID, session.Cursor); err != nil {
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
	// Avoid pq.ByteaArray's hexadecimal expansion for a single large row.
	insert := `INSERT INTO sampler_event(session_id,sequence,entry) VALUES($1,$2::bigint+1,$3)`
	var entries any = rows[0]
	if len(rows) > 1 {
		insert = `INSERT INTO sampler_event(session_id,sequence,entry)
			SELECT $1,$2::bigint+ordinal,entry FROM unnest($3::bytea[]) WITH ORDINALITY AS batch(entry,ordinal)`
		entries = pq.ByteaArray(rows)
	}
	if through+uint64(len(rows)) != session.Cursor {
		_, err := tx.ExecContext(ctx, insert, session.ID, through, entries)
		return err
	}
	query := `WITH appended AS (` + insert + `) UPDATE sampler_session SET cursor=$4 WHERE id=$1`
	return publishJournalCursor(ctx, tx, query, session.ID, through, entries, session.Cursor)
}

// The final standalone insert can share the cursor update statement.
// PostgreSQL delivers the wakeup only when the entire transaction commits.
func publishJournalCursor(ctx context.Context, tx *sql.Tx, query string, args ...any) error {
	batch := journalBatchFromContext(ctx)
	if batch == nil || !batch.notified {
		query += ` RETURNING pg_notify('` + OutboxChannel + `', '')`
	}
	if _, err := tx.ExecContext(ctx, query, args...); err != nil {
		return err
	}
	if batch != nil {
		batch.notified = true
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
