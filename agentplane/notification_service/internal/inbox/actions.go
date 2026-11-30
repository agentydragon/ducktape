package inbox

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/agentydragon/ducktape/agentplane/notification_service/internal/sourceadapter"
	"github.com/agentydragon/ducktape/agentplane/notification_service/internal/transaction"
)

// actionsReadInterval is the wait before an Actions subscription is read again after a read that succeeded.
const actionsReadInterval = 5 * time.Second

// RecordActionProgress moves an Actions subscription on after the events of its Action request through the given
// sequence were appended to the Session's mailbox, in one fenced transaction. Appending comes first and is
// idempotent, so a crash between the two repeats the append and never loses an event.
//
// A subscription that was cancelled, expired or renewed since it was read as due (its version moved) is left
// as it is. Otherwise the read counts as a success: the failure shown on the subscription clears, and the
// request is read again in five seconds.
func (s *Store) RecordActionProgress(ctx context.Context, claim Claim, due DueSubscription, through int64) error {
	if _, ok := due.Source.(sourceadapter.ActionsSource); !ok {
		return fmt.Errorf("subscription %s does not follow an Action request", due.ID)
	}
	return s.fencedTransaction(ctx, claim, func(tx transaction.Tx, held LockedInbox) error {
		recorded := now()
		var after sql.NullInt64
		err := tx.QueryRowContext(ctx, `
			UPDATE subscription SET next_attempt = $3, last_success_at = $4,
				error = NULL, error_kind = NULL, error_since = NULL, error_observed_at = NULL
			WHERE id = $1 AND session_id = $2 AND NOT cancelled AND version = $5 AND expires_at > $4
			RETURNING actions_after_sequence`,
			due.ID, held.SessionID, recorded.Add(actionsReadInterval), recorded, due.Version).Scan(&after)
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		if !after.Valid {
			return fmt.Errorf("subscription %s follows an Action request but has no recorded sequence", due.ID)
		}
		if through > after.Int64 {
			if _, err := tx.ExecContext(ctx, `UPDATE subscription SET actions_after_sequence = $2 WHERE id = $1`,
				due.ID, through); err != nil {
				return err
			}
		}
		return notify(ctx, tx)
	})
}
