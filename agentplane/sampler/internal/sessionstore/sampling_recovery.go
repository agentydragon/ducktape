package sessionstore

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"

	eventpb "github.com/agentydragon/ducktape/agentplane/proto/event"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/sqlcdb"
	"github.com/agentydragon/ducktape/agentplane/sampler/protocol"
)

func samplingReconciliation(ctx context.Context, tx *sql.Tx, session *Session, intentID string) (*eventpb.Event, error) {
	q := sqlcdb.New(tx)
	row, err := q.SamplingDispatch(ctx, intentID, session.ConversationID)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return nil, err
	}
	turnID, dispatchSequence := row.DispatchTurnID, row.DispatchSequence
	if !turnID.Valid || !dispatchSequence.Valid || dispatchSequence.Int32 <= 0 || uint64(dispatchSequence.Int32) > session.Cursor {
		return nil, fmt.Errorf("%w: sampling intent %s has no valid dispatch evidence", protocol.ErrPrecondition, intentID)
	}
	dispatch := uint64(dispatchSequence.Int32)
	stored, err := q.SamplingSources(ctx, intentID)
	if err != nil {
		return nil, err
	}
	sources := make([]uint64, 0, len(stored)+1)
	for _, value := range stored {
		source := uint64(value)
		if value <= 0 || source <= dispatch || source > session.Cursor {
			return nil, fmt.Errorf("%w: sampling intent %s has invalid source %d", protocol.ErrPrecondition, intentID, value)
		}
		sources = append(sources, source)
	}
	itemIDs, err := q.SamplingStartedItems(ctx, intentID)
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
	return sqlcdb.New(tx).RecordSamplingStartedItems(ctx, intentID, sources, itemIDs)
}

func persistSamplingDispatch(ctx context.Context, tx *sql.Tx, intentID string, turnID *string, sources []uint64) error {
	if len(sources) == 0 {
		return fmt.Errorf("sampling intent %s has no dispatch source", intentID)
	}
	updated, err := sqlcdb.New(tx).RecordSamplingDispatch(ctx, deref(turnID), int32(sources[len(sources)-1]), intentID)
	if err != nil {
		return err
	}
	if updated != 1 {
		return fmt.Errorf("sampling dispatch projection for intent %s was not stored", intentID)
	}
	return nil
}

func deleteSamplingRecoveryProjection(ctx context.Context, tx *sql.Tx, intentID string) error {
	q := sqlcdb.New(tx)
	if err := q.DeleteSamplingSources(ctx, intentID); err != nil {
		return err
	}
	if err := q.DeleteSamplingStartedItems(ctx, intentID); err != nil {
		return err
	}
	return q.ClearSamplingDispatch(ctx, intentID)
}
