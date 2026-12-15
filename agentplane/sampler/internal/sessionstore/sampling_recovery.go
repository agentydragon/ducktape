package sessionstore

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"

	"github.com/agentydragon/ducktape/agentplane/postgres"

	eventpb "github.com/agentydragon/ducktape/agentplane/proto/event"
	"github.com/agentydragon/ducktape/agentplane/sampler/protocol"
	"github.com/lib/pq"
)

func samplingReconciliation(ctx context.Context, tx *sql.Tx, session *Session, intentID string) (*eventpb.Event, error) {
	var turnID sql.NullString
	var dispatchSequence sql.NullInt64
	err := tx.QueryRowContext(ctx, `SELECT dispatch_turn_id,dispatch_sequence
		FROM sampler_intent WHERE id=$1 AND conversation_id=$2 AND effect_kind='sampling'`, intentID, session.ConversationID).Scan(&turnID, &dispatchSequence)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return nil, err
	}
	if !turnID.Valid || !dispatchSequence.Valid || dispatchSequence.Int64 <= 0 || uint64(dispatchSequence.Int64) > session.Cursor {
		return nil, fmt.Errorf("%w: sampling intent %s has no valid dispatch evidence", protocol.ErrPrecondition, intentID)
	}
	dispatch := uint64(dispatchSequence.Int64)
	sources, err := postgres.QueryColumn[uint64](ctx, tx, `SELECT source_sequence FROM sampler_intent_source WHERE intent_id=$1`, intentID)
	if err != nil {
		return nil, err
	}
	for _, source := range sources {
		if source <= dispatch || source > session.Cursor {
			return nil, fmt.Errorf("%w: sampling intent %s has invalid source %d", protocol.ErrPrecondition, intentID, source)
		}
	}
	itemIDs, err := postgres.QueryColumn[string](ctx, tx, `SELECT item_id FROM sampler_intent_started_item WHERE intent_id=$1`, intentID)
	if err != nil {
		return nil, err
	}
	if (len(sources) == 0) != (len(itemIDs) == 0) {
		return nil, fmt.Errorf("%w: sampling intent %s has incomplete item evidence", protocol.ErrPrecondition, intentID)
	}
	sources = append(sources, dispatch)
	slices.Sort(sources)
	slices.Sort(itemIDs)

	report := &eventpb.ConversationReconciled{TurnId: turnID.String}
	for _, id := range itemIDs {
		report.Items = append(report.Items, &eventpb.ItemRecovery{
			ItemId: id, Disposition: eventpb.RecoveryDisposition_RECOVERY_DISPOSITION_ABSENT,
		})
	}
	return &eventpb.Event{
		SourceSequences: sources,
		Observation:     &eventpb.Event_ConversationReconciled{ConversationReconciled: report},
	}, nil
}

// recordSamplingStartedItems stores source links and item starts for a whole provider evidence
// batch. The source projection is the union of sources from records with at least one ItemStarted
// observation; each distinct source and item needs only one insert attempt per batch.
func recordSamplingStartedItems(ctx context.Context, tx *sql.Tx, intentID string, sources []int64, itemIDs []string) error {
	if len(sources) == 0 || len(itemIDs) == 0 {
		return nil
	}
	_, err := tx.ExecContext(ctx, `WITH sources AS (
		INSERT INTO sampler_intent_source(intent_id,source_sequence)
		SELECT $1,source_sequence FROM (SELECT DISTINCT unnest($2::bigint[]) AS source_sequence) distinct_sources
		ON CONFLICT DO NOTHING
	), items AS (
		INSERT INTO sampler_intent_started_item(intent_id,item_id)
		SELECT $1,item_id FROM (SELECT DISTINCT unnest($3::text[]) AS item_id) distinct_items
		ON CONFLICT DO NOTHING
	)
	SELECT 1`, intentID, pq.Int64Array(sources), pq.StringArray(itemIDs))
	return err
}

func persistSamplingDispatch(ctx context.Context, tx *sql.Tx, intentID string, turnID *string, sources []uint64) error {
	if len(sources) == 0 {
		return fmt.Errorf("sampling intent %s has no dispatch source", intentID)
	}
	// Match the boundary parent outside a turn. NULL means evidence is missing.
	parent := ""
	if turnID != nil {
		parent = *turnID
	}
	dispatchSequence := sources[len(sources)-1]
	result, err := tx.ExecContext(ctx, `UPDATE sampler_intent
		SET dispatch_turn_id=$2,dispatch_sequence=$3
		WHERE id=$1 AND effect_kind='sampling' AND result_json IS NULL`, intentID, parent, int64(dispatchSequence))
	if err != nil {
		return err
	}
	updated, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if updated != 1 {
		return fmt.Errorf("sampling dispatch projection for intent %s was not stored", intentID)
	}
	return nil
}

func deleteSamplingRecoveryProjection(ctx context.Context, tx *sql.Tx, intentID string) error {
	if _, err := tx.ExecContext(ctx, `DELETE FROM sampler_intent_source WHERE intent_id=$1`, intentID); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `DELETE FROM sampler_intent_started_item WHERE intent_id=$1`, intentID); err != nil {
		return err
	}
	_, err := tx.ExecContext(ctx, `UPDATE sampler_intent SET dispatch_turn_id=NULL,dispatch_sequence=NULL WHERE id=$1`, intentID)
	return err
}
