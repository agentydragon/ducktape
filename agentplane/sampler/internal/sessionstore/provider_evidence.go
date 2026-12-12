package sessionstore

import (
	"context"
	"database/sql"
	"errors"
	"time"

	eventpb "github.com/agentydragon/ducktape/agentplane/proto/event"

	"github.com/agentydragon/ducktape/agentplane/sampler/internal/samplermetrics"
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
	err := e.Store.transaction(ctx, "sampler.record_provider_evidence", func(ctx context.Context, tx *sql.Tx) error {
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
		// The conversation lock serializes attempt settlement. The renewal itself checks the
		// attempt's DB-clock deadline so progress cannot resurrect an expired attempt.
		const currentAttempt = ` WHERE id=$1 AND conversation_id=$2 AND generation=$3
			AND result_json IS NULL AND effect_kind=$4 AND provider_attempt_lease_until > clock_timestamp()`
		query := `SELECT 1 FROM sampler_intent` + currentAttempt
		args := []any{e.IntentID, conversation.ID, e.Owner.Generation, string(conversation.Pending.Kind)}
		if semanticProgress {
			// The owner header lock serializes changes to this conversation's pending attempt.
			// Round up so the last meaningful chunk retains its entire progress lease.
			query = `WITH live AS (
				SELECT id,provider_attempt_lease_until,
					to_timestamp(ceil(extract(epoch FROM (statement_timestamp()+make_interval(secs=>$5))) / $6) * $6) AS deadline
				FROM sampler_intent` + currentAttempt + `
			), renewed AS (
				UPDATE sampler_intent i SET provider_attempt_lease_until=live.deadline
				FROM live WHERE i.id=live.id AND live.provider_attempt_lease_until<>live.deadline
			)
			SELECT 1 FROM live`
			args = append(args, e.ProgressLease.Seconds(), e.Store.providerProgressCoalescing.Seconds())
		}
		var current int
		err = tx.QueryRowContext(ctx, query, args...).Scan(&current)
		if errors.Is(err, sql.ErrNoRows) {
			return protocol.ErrPrecondition
		}
		if err != nil {
			return err
		}
		samplermetrics.Phase(ctx, "attempt", step)
		step = time.Now()
		session, err := sessionForConversation(ctx, tx, conversation.ID)
		if err != nil {
			return err
		}
		samplermetrics.Phase(ctx, "session", step)
		step = time.Now()
		session.pendingJournal = make([][]byte, 0, 3*len(records))
		for _, record := range records {
			payload, observations := record.Payload, record.Observations
			sources, err := e.Store.recordEvidenceWithSources(ctx, tx, conversation, session, e.IntentID, payload.Kind(), eventpb.ExecutionProgress_PHASE_RECEIVED, payload)
			if err != nil {
				return err
			}
			if conversation.Pending.Kind == PendingIntentSampling {
				if err := recordSamplingStartedItems(ctx, tx, e.IntentID, sources, observations); err != nil {
					return err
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
		if err := e.Store.flushJournal(ctx, tx, session); err != nil {
			return err
		}
		samplermetrics.Phase(ctx, "append", step)
		finished = time.Now()
		return nil
	})
	if !finished.IsZero() {
		samplermetrics.Phase(ctx, "commit", finished)
	}
	samplermetrics.Transaction(ctx, start, len(records), err)
	return err
}
