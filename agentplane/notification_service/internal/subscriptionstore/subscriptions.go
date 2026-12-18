package subscriptionstore

import (
	"context"
	"time"

	"github.com/agentydragon/ducktape/agentplane/notification_service/internal/subscriptionstore/internal/watchrow"

	"github.com/agentydragon/ducktape/agentplane/notification_service/internal/sourceadapter"
	"github.com/agentydragon/ducktape/agentplane/notification_service/internal/transaction"
	"github.com/google/uuid"
)

type Subscription = watchrow.Subscription

type Owner = watchrow.Owner

// Follow binds a Dispatcher watch to the existing source worker's checkpoint.
// Its local scheduling key is deliberately not a routable Session ID. Only
// Dispatcher knows the destination. Repeated scans never reset progress.
func (s *Store) Follow(ctx context.Context, id uuid.UUID, owner Owner, source sourceadapter.Source, authorization sourceadapter.Authorization, expires time.Time) error {
	body := sourceadapter.Subscribe{SessionID: ProviderKey(id), IdempotencyKey: id.String(), Source: source, LifetimeDays: 1}
	prepared, err := sourceadapter.PrepareSubscription(body, authorization)
	if err != nil {
		return err
	}
	return s.runner.RunNamed(ctx, transaction.OperationSubscribe, func(tx transaction.Tx) error {
		if err := prepared.LockTx(ctx, tx); err != nil {
			return err
		}
		if err := watchrow.LockSession(ctx, tx, body.SessionID); err != nil {
			return err
		}
		var existing bool
		if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT FROM subscription WHERE id=$1)`, id).Scan(&existing); err != nil {
			return err
		}
		if existing {
			return nil
		}
		return watchrow.Insert(ctx, tx, id, owner, body, prepared, watchrow.Now(), expires)
	})
}

// ProviderKey is a Dispatcher watch's local scheduling key: its row's session_id and its wakeup payload.
func ProviderKey(id uuid.UUID) string { return "dispatcher:" + id.String() }

// RefreshFollow extends a short scheduling lease for a known watch. A cancelled
// or missing watch stops being scheduled when its lease runs out. Dispatcher
// checks cancellation and expiry synchronously at delivery, even during a scan.
func (s *Store) RefreshFollow(ctx context.Context, id uuid.UUID, owner Owner, expires time.Time) (bool, error) {
	r, err := s.db.ExecContext(ctx, `UPDATE subscription SET expires_at=$2,
        next_attempt=CASE WHEN expires_at<=now() THEN now() ELSE next_attempt END
        WHERE id=$1 AND session_id=$3 AND owner_identity_name=$4 AND owner_identity_uid=$5 AND NOT cancelled`,
		id, expires, ProviderKey(id), owner.Identity.Name, owner.Identity.UID)
	if err != nil {
		return false, err
	}
	n, err := r.RowsAffected()
	return n == 1, err
}
