package migrations

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"github.com/google/uuid"
	"github.com/lib/pq"
	"google.golang.org/protobuf/proto"

	"github.com/agentydragon/ducktape/agentplane/action_service/api/action_servicepb"
	"github.com/agentydragon/ducktape/agentplane/postgres/background"
)

// retiredCallerIdentity is the reserved PolicyKind number that POLICY_KIND_CALLER_IDENTITY had.
const retiredCallerIdentity action_servicepb.PolicyKind = 6

// callerIdentityVotes deletes each Action request that a retired caller-identity policy approved: its Decision's
// policy evidence names retiredCallerIdentity, which no evaluator casts any more. The request's Decision,
// Execution, events, provider progress and push deliveries go with it. A batch reads at most page Decisions.
func callerIdentityVotes(page int) background.Batch[uuid.UUID] {
	return func(ctx context.Context, tx *sql.Tx, after *uuid.UUID) (background.Step[uuid.UUID], error) {
		var step background.Step[uuid.UUID]
		query, args := "SELECT id, request_id, policy_evidence_proto FROM action_decision", []any{}
		if after != nil {
			query, args = query+" WHERE id > $1", append(args, *after)
		}
		rows, err := tx.QueryContext(ctx, fmt.Sprintf("%s ORDER BY id LIMIT %d", query, page), args...)
		if err != nil {
			return step, err
		}
		var retired pq.StringArray
		for rows.Next() {
			var decision, request uuid.UUID
			var evidence []byte
			if err := rows.Scan(&decision, &request, &evidence); err != nil {
				rows.Close()
				return step, err
			}
			step.Next = &decision
			if evidence == nil {
				continue
			}
			var message action_servicepb.PolicyEvidence
			if err := proto.Unmarshal(evidence, &message); err != nil {
				rows.Close()
				return step, fmt.Errorf("decode the policy evidence of Decision %s: %w", decision, err)
			}
			if message.GetMatched().GetType() == retiredCallerIdentity {
				retired = append(retired, request.String())
			}
		}
		if err := errors.Join(rows.Err(), rows.Close()); err != nil {
			return step, err
		}
		if len(retired) == 0 {
			return step, nil
		}
		result, err := tx.ExecContext(ctx, `DELETE FROM action_request WHERE id IN (
			SELECT id FROM action_request WHERE id = ANY($1::uuid[]) FOR UPDATE SKIP LOCKED)`, retired)
		if err != nil {
			return step, err
		}
		if step.Rows, err = result.RowsAffected(); err != nil {
			return step, err
		}
		step.Skipped = int64(len(retired)) - step.Rows
		return step, nil
	}
}
