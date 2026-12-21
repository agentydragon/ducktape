package subscriptionstore

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/agentydragon/ducktape/agentplane/github_observer/internal/sqlcdb"

	"github.com/agentydragon/ducktape/agentplane/github_observer/internal/subscriptionstore/internal/watchrow"

	"github.com/agentydragon/ducktape/agentplane/github_observer/internal/sourceadapter"
	"github.com/agentydragon/ducktape/agentplane/github_observer/internal/transaction"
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
		hasWatchRow, err := tx.Queries.HasWatch(ctx, id)
		existing = hasWatchRow
		if err != nil {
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
		watchExpiredRow, err := tx.Queries.WatchExpired(ctx, sqlcdb.WatchExpiredParams{
			ID:                id,
			OwnerIdentityName: owner.Identity.Name,
			OwnerIdentityUID:  owner.Identity.UID,
		})
		expired = watchExpiredRow
		if errors.Is(err, sql.ErrNoRows) {
			found = false
			return nil
		}
		if err != nil {
			return err
		}
		found = true
		if expired {
			if err := tx.Queries.ExtendWatch(ctx, sqlcdb.ExtendWatchParams{
				ID:        id,
				ExpiresAt: expires,
				DueReason: new(string(DueFollow)),
			}); err != nil {
				return err
			}
			return watchrow.Notify(ctx, tx)
		}
		err = tx.Queries.RefreshWatch(ctx, sqlcdb.RefreshWatchParams{
			ID:        id,
			ExpiresAt: expires,
		})
		return err
	})
	return found, err
}
