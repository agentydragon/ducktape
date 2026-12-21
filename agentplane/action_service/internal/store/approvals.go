package store

import (
	"context"
	"database/sql"

	"github.com/agentydragon/ducktape/agentplane/action_service/api/contracts/action_servicepb"
	"github.com/agentydragon/ducktape/agentplane/action_service/internal/sqlcdb"
	"github.com/google/uuid"
)

// Approvals returns every request awaiting a Decision and each request of ids, whatever its state, oldest first: what
// an operator's notification shows, and where the requests it showed went since.
func (s *Store) Approvals(ctx context.Context, ids []uuid.UUID) ([]ActionRequest, error) {
	var requests []ActionRequest
	err := s.read(ctx, func(tx *sql.Tx) error {
		rows, err := decodeRequests(sqlcdb.New(tx).Approvals(ctx, sqlcdb.ApprovalsParams{
			State: storedState(action_servicepb.ActionState_ACTION_STATE_DECISION_PENDING),
			Ids:   ids,
		}))
		if err != nil {
			return err
		}
		requests, err = attach(ctx, tx, rows)
		return err
	})
	return requests, err
}
