package sessionstore

import (
	"context"
	"database/sql"
	"fmt"
	"time"

	"github.com/agentydragon/ducktape/agentplane/postgres"
	eventpb "github.com/agentydragon/ducktape/agentplane/proto/event"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/samplermetrics"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/sqlcdb"
	"github.com/agentydragon/ducktape/agentplane/sampler/protocol"
)

type ResponseEvidence struct {
	Store         *Store
	Owner         Owner
	IntentID      string
	ProgressLease time.Duration
}

func (e *ResponseEvidence) RecordBatch(ctx context.Context, records []protocol.EvidenceRecord) error {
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
	samplermetrics.Transaction(ctx, start, len(records), err)
	samplermetrics.DatabaseTransactionPhase(ctx, "begin", databaseTiming.Begin)
	if databaseTiming.NameAttempted {
		samplermetrics.DatabaseTransactionPhase(ctx, "name", databaseTiming.Name)
	}
	return err
}

func lockProviderEvidenceSession(ctx context.Context, tx *sql.Tx, conversation *Conversation, generation int,
	intentID string, semanticProgress bool, progressLease, coalescing time.Duration,
) (*Session, error) {
	row, err := sqlcdb.New(tx).RenewProviderEvidenceLease(ctx, sqlcdb.RenewProviderEvidenceLeaseParams{
		SemanticProgress: semanticProgress, ProgressLeaseSeconds: progressLease.Seconds(), CoalescingSeconds: coalescing.Seconds(),
		IntentID: intentID, ConversationID: conversation.ID, Generation: int32(generation), EffectKind: string(conversation.Pending.Kind),
	})
	if err != nil {
		return nil, err
	}
	if !row.AttemptLive {
		return nil, protocol.ErrPrecondition
	}
	if !row.SessionID.Valid {
		return nil, protocol.ErrMissing
	}
	if !row.SourceID.Valid || !row.Cursor.Valid {
		return nil, fmt.Errorf("sampler session %s has incomplete journal state", row.SessionID.String)
	}
	return &Session{
		ID: row.SessionID.String, ConversationID: conversation.ID, SourceID: row.SourceID.String,
		Cursor: uint64(row.Cursor.Int32), ActiveTurn: optionalString(row.ActiveTurn),
	}, nil
}
