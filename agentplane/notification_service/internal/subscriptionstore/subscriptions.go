package subscriptionstore

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/agentydragon/ducktape/agentplane/notification_service/internal/subscriptionstore/internal/watchrow"

	"github.com/agentydragon/ducktape/agentplane/notification_service/internal/sourceadapter"
	"github.com/agentydragon/ducktape/agentplane/notification_service/internal/transaction"
	"github.com/google/uuid"
)

type Subscription = watchrow.Subscription

type Owner = watchrow.Owner

// Follow binds a Dispatcher watch to the existing source worker's checkpoint.
// Only Dispatcher knows the destination Session. Repeated scans never reset progress.
func (s *Store) Follow(ctx context.Context, id uuid.UUID, owner Owner, source sourceadapter.Source, authorization sourceadapter.Authorization, expires time.Time) error {
	prepared, err := sourceadapter.PrepareSubscription(sourceadapter.Subscribe{Source: source, LifetimeDays: 1}, authorization)
	if err != nil {
		return err
	}
	return s.runner.RunNamed(ctx, transaction.OperationSubscribe, func(tx transaction.Tx) error {
		if err := prepared.LockTx(ctx, tx); err != nil {
			return err
		}
		if err := watchrow.LockWatch(ctx, tx, id); err != nil {
			return err
		}
		var existing bool
		if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT FROM subscription WHERE id=$1)`, id).Scan(&existing); err != nil {
			return err
		}
		if existing {
			return nil
		}
		return watchrow.Insert(ctx, tx, id, owner, prepared, watchrow.Now(), expires)
	})
}

// RefreshFollow extends a short scheduling lease for a known watch. A watch that
// Dispatcher cancelled or removed is no longer refreshed and stops being scheduled
// when its lease runs out. Dispatcher checks cancellation and expiry synchronously
// at delivery, even during a scan. Reviving an expired watch makes it due and wakes
// a worker, as a new Follow does.
func (s *Store) RefreshFollow(ctx context.Context, id uuid.UUID, owner Owner, expires time.Time) (bool, error) {
	var found bool
	err := s.runner.RunNamed(ctx, transaction.OperationSourceSchedule, func(tx transaction.Tx) error {
		var expired bool
		err := tx.QueryRowContext(ctx, `SELECT expires_at<=now() FROM subscription
			WHERE id=$1 AND owner_identity_name=$2 AND owner_identity_uid=$3 FOR UPDATE`,
			id, owner.Identity.Name, owner.Identity.UID).Scan(&expired)
		if errors.Is(err, sql.ErrNoRows) {
			found = false
			return nil
		}
		if err != nil {
			return err
		}
		found = true
		if expired {
			if _, err := tx.ExecContext(ctx, `UPDATE subscription SET expires_at=$2, next_attempt=now(), due_reason=$3, due_reason_at=now() WHERE id=$1`,
				id, expires, DueFollow); err != nil {
				return err
			}
			return watchrow.Notify(ctx, tx)
		}
		_, err = tx.ExecContext(ctx, `UPDATE subscription SET expires_at=$2 WHERE id=$1`, id, expires)
		return err
	})
	return found, err
}
