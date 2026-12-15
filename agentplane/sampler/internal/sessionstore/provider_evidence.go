package sessionstore

import (
	"context"
	"database/sql"
	"fmt"
	"time"

	eventpb "github.com/agentydragon/ducktape/agentplane/proto/event"

	"github.com/agentydragon/ducktape/agentplane/postgres"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/samplermetrics"
	"github.com/agentydragon/ducktape/agentplane/sampler/protocol"
)

type ResponseEvidence struct {
	Store         *Store
	Owner         Owner
	IntentID      string
	ProgressLease time.Duration
}

func (e *ResponseEvidence) RecordBatch(ctx context.Context, records []protocol.EvidenceRecord, next protocol.ReadyWire) error {
	batchSize := len(records)
	semanticProgress := false
	for _, r := range records {
		semanticProgress = semanticProgress || r.SemanticProgress
	}
	if len(records) == 0 || (semanticProgress && e.ProgressLease <= 0) {
		return protocol.ErrInvalid
	}
	start := time.Now()
	var finished time.Time
	var databaseTiming postgres.NamedTransactionTiming
	transaction := func(ctx context.Context, tx *sql.Tx) error {
		samplermetrics.Phase(ctx, "begin_and_name", start)
		step := time.Now()
		conversation, err := lockOwnerHeader(ctx, tx, e.Owner)
		if err != nil {
			return err
		}
		samplermetrics.Phase(ctx, "owner_lock", step)
		step = time.Now()
		if !pendingMatches(conversation.Pending, e.IntentID, PendingIntentSampling) &&
			!pendingMatches(conversation.Pending, e.IntentID, PendingIntentCompaction) {
			return protocol.ErrPrecondition
		}
		// The conversation lock serializes attempt settlement. Validate the DB-clock lease,
		// optionally renew it, and lock the narrow session state needed by this append in one
		// statement. The materialized dependency keeps the lock order conversation -> attempt
		// -> session; renewal cannot resurrect an expired attempt.
		session, err := lockProviderEvidenceSession(ctx, tx, conversation, e.Owner.Generation,
			e.IntentID, semanticProgress, e.ProgressLease, e.Store.providerProgressCoalescing)
		if err != nil {
			return err
		}
		samplermetrics.Phase(ctx, "attempt_and_session", step)
		step = time.Now()
		records = next.AppendTo(records)
		session.pendingJournal = make([][]byte, 0, 3*len(records))
		var startedSources []int64
		var startedItems []string
		for _, record := range records {
			payload, observations := record.Payload, record.Observations
			sources, err := e.Store.recordEvidenceWithSources(ctx, tx, conversation, session, e.IntentID, payload.Kind(), eventpb.ExecutionProgress_PHASE_RECEIVED, payload)
			if err != nil {
				return err
			}
			if conversation.Pending.Kind == PendingIntentSampling {
				hasStartedItem := false
				for _, observation := range observations {
					if started := observation.GetItemStarted(); started != nil {
						hasStartedItem = true
						startedItems = append(startedItems, started.GetItemId())
					}
				}
				if hasStartedItem {
					for _, source := range sources {
						startedSources = append(startedSources, int64(source))
					}
				}
			}
			for _, observation := range observations {
				if observation == nil {
					continue
				}
				observation.SourceSequences = sources
				if _, err := e.Store.appendEvent(ctx, tx, session, observation); err != nil {
					return err
				}
			}
		}
		if conversation.Pending.Kind == PendingIntentSampling && len(startedItems) != 0 {
			if err := recordSamplingStartedItems(ctx, tx, e.IntentID, startedSources, startedItems); err != nil {
				return err
			}
		}
		if err := e.Store.flushJournal(ctx, tx, session); err != nil {
			return err
		}
		samplermetrics.Phase(ctx, "append", step)
		finished = time.Now()
		return nil
	}
	err := e.Store.transactionWithTiming(ctx, "sampler.record_provider_evidence", nil, &databaseTiming, transaction)
	if !finished.IsZero() {
		samplermetrics.Phase(ctx, "commit", finished)
	}
	samplermetrics.Transaction(ctx, start, len(records), len(records) > batchSize, err)
	samplermetrics.DatabaseTransactionPhase(ctx, "begin", databaseTiming.Begin)
	if databaseTiming.NameAttempted {
		samplermetrics.DatabaseTransactionPhase(ctx, "name", databaseTiming.Name)
	}
	return err
}

func lockProviderEvidenceSession(ctx context.Context, tx *sql.Tx, conversation *Conversation, generation int,
	intentID string, semanticProgress bool, progressLease, coalescing time.Duration,
) (*Session, error) {
	var (
		attemptLive bool
		renewals    int64
		sessionID   sql.NullString
		sourceID    sql.NullString
		cursor      sql.NullInt64
		activeTurn  sql.NullString
	)
	err := tx.QueryRowContext(ctx, `WITH live AS MATERIALIZED (
		SELECT id,provider_attempt_lease_until,
			CASE WHEN $5::boolean THEN to_timestamp(
				ceil(extract(epoch FROM (statement_timestamp()+make_interval(secs=>$6))) / $7) * $7
			) ELSE provider_attempt_lease_until END AS deadline
		FROM sampler_intent WHERE id=$1 AND conversation_id=$2 AND generation=$3
			AND result_json IS NULL AND effect_kind=$4
			AND provider_attempt_lease_until > clock_timestamp()
	), renewed AS (
		UPDATE sampler_intent i SET provider_attempt_lease_until=live.deadline
		FROM live WHERE i.id=live.id AND live.provider_attempt_lease_until<>live.deadline
		RETURNING i.id
	), checked AS MATERIALIZED (
		SELECT EXISTS(SELECT 1 FROM live) AS attempt_live,
			(SELECT count(*) FROM renewed) AS renewals
	), locked_session AS MATERIALIZED (
		SELECT s.id::text AS id,s.source_id::text AS source_id,s.cursor,s.active_turn::text AS active_turn
		FROM sampler_session s CROSS JOIN checked
		WHERE s.conversation_id=$2 AND checked.attempt_live
		FOR UPDATE OF s
)
	SELECT checked.attempt_live,checked.renewals,locked_session.id,locked_session.source_id,
		locked_session.cursor,locked_session.active_turn
	FROM checked LEFT JOIN locked_session ON TRUE`,
		intentID, conversation.ID, generation, string(conversation.Pending.Kind), semanticProgress,
		progressLease.Seconds(), coalescing.Seconds(),
	).Scan(&attemptLive, &renewals, &sessionID, &sourceID, &cursor, &activeTurn)
	if err != nil {
		return nil, err
	}
	if !attemptLive {
		return nil, protocol.ErrPrecondition
	}
	if !sessionID.Valid {
		return nil, protocol.ErrMissing
	}
	if !sourceID.Valid || !cursor.Valid {
		return nil, fmt.Errorf("sampler session %s has incomplete journal state", sessionID.String)
	}
	_ = renewals // checked counts completed UPDATE rows before locked_session takes its row lock.
	session := &Session{
		ID: sessionID.String, ConversationID: conversation.ID, SourceID: sourceID.String,
		Cursor: uint64(cursor.Int64),
	}
	if activeTurn.Valid {
		session.ActiveTurn = &activeTurn.String
	}
	return session, nil
}
