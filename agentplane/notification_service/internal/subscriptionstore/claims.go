package subscriptionstore

import (
	"context"
	"database/sql"
	"errors"
	"log/slog"
	"time"

	"github.com/agentydragon/ducktape/agentplane/notification_service/internal/subscriptionstore/internal/watchrow"
	"github.com/agentydragon/ducktape/agentplane/protosettings"

	"github.com/agentydragon/ducktape/agentplane/notification_service/internal/sourceadapter"
	"github.com/agentydragon/ducktape/agentplane/notification_service/internal/transaction"
	"github.com/agentydragon/ducktape/agentplane/notification_service/model"
	"github.com/agentydragon/ducktape/agentplane/postgres/lease"
	"github.com/google/uuid"
)

// LeaseDuration is how long a claim holds a subscription, and so how long a worker's fenced writes can succeed
// after it claimed.
const LeaseDuration = 30 * time.Second

// ErrClaimLost is a write by a worker whose claim expired or was taken over.
var ErrClaimLost = errors.New("subscription claim lost")

var subscriptionLease = lease.Table{Name: "subscription", Key: []string{"id"}, Holder: "claim", Until: "claim_until"}

// Claim is a subscription a worker holds under a lease. Every write made for a claim is fenced: it fails with
// ErrClaimLost unless the lease is still this worker's.
type Claim struct {
	SubscriptionID uuid.UUID
	// Owner is the execution Identity the subscription was created for.
	Owner Owner
	held  lease.Lease
}

// ClaimSource leases the subscription whose source has been due longest, or returns nil when no source is due.
func (s *Store) ClaimSource(ctx context.Context) (*Claim, error) {
	var claim *Claim
	var oldestOverdue time.Duration
	err := s.runner.RunNamed(ctx, transaction.OperationSubscriptionClaim, func(tx transaction.Tx) error {
		var found Claim
		var overdueSeconds float64
		err := tx.QueryRowContext(ctx, `
			SELECT id, owner_identity_name, owner_identity_uid,
				GREATEST(0, EXTRACT(EPOCH FROM now() - next_attempt)) FROM subscription
			WHERE expires_at > now() AND next_attempt <= now()
				AND (claim_until IS NULL OR claim_until <= now())
			ORDER BY next_attempt LIMIT 1 FOR UPDATE SKIP LOCKED`).Scan(
			&found.SubscriptionID, &found.Owner.Identity.Name, &found.Owner.Identity.UID, &overdueSeconds,
		)
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		// The locked row was selected with an expired or no lease.
		found.held, err = subscriptionLease.Acquire(ctx, tx, []any{found.SubscriptionID}, LeaseDuration)
		if err != nil {
			return err
		}
		// Other replicas must account for this lease's expiry.
		if err := watchrow.Notify(ctx, tx); err != nil {
			return err
		}
		claim = &found
		oldestOverdue = time.Duration(overdueSeconds * float64(time.Second))
		return nil
	})
	if err == nil && claim != nil {
		transaction.RecordOldestOverdue(ctx, oldestOverdue)
	}
	return claim, err
}

// FenceClaimTx locks the claimed subscription for update, or fails with ErrClaimLost when the claim no longer
// holds it.
func FenceClaimTx(ctx context.Context, tx transaction.Tx, claim Claim) error {
	return FenceClaimRow(ctx, tx, claim).Scan()
}

// FencedClaimRow locks and fences the claimed subscription while reading additional columns in the same
// statement. Scan returns ErrClaimLost when the claim no longer holds the row.
type FencedClaimRow struct {
	row *lease.FencedRow
}

// FenceClaimRow combines the claim fence with a projection of subscription columns.
func FenceClaimRow(ctx context.Context, tx transaction.Tx, claim Claim, columns ...string) FencedClaimRow {
	return FencedClaimRow{row: subscriptionLease.FenceRow(ctx, tx, claim.held, columns...)}
}

// Scan verifies the claim and scans the projection supplied to FenceClaimRow.
func (r FencedClaimRow) Scan(dest ...any) error {
	if err := r.row.Scan(dest...); errors.Is(err, lease.ErrLost) {
		return ErrClaimLost
	} else {
		return err
	}
}

// fencedTransaction runs f in a transaction that holds the claimed subscription locked.
func (s *Store) fencedTransaction(ctx context.Context, claim Claim, f func(tx transaction.Tx) error) error {
	return s.runner.RunNamed(ctx, transaction.OperationSourceSchedule, func(tx transaction.Tx) error {
		if err := FenceClaimTx(ctx, tx, claim); err != nil {
			return err
		}
		return f(tx)
	})
}

// ReleaseSource gives a source claim back without changing any deadline.
func (s *Store) ReleaseSource(ctx context.Context, claim Claim) error {
	return s.fencedTransaction(ctx, claim, func(tx transaction.Tx) error {
		if err := subscriptionLease.Release(ctx, tx, claim.held); err != nil {
			return err
		}
		return watchrow.Notify(ctx, tx)
	})
}

// NextSourceWorkAt is the earliest durable source deadline after a subscription lease expires. Nil when no live
// subscription has source work scheduled.
func (s *Store) NextSourceWorkAt(ctx context.Context) (*time.Time, error) {
	return s.nextDeadline(ctx, `
		SELECT min(greatest(next_attempt, claim_until)) FROM subscription
		WHERE expires_at > now() AND next_attempt IS NOT NULL`)
}

// nextDeadline reads the one deadline query selects, nil when it selects none.
func (s *Store) nextDeadline(ctx context.Context, query string) (*time.Time, error) {
	var deadline sql.NullTime
	if err := s.db.QueryRowContext(ctx, query).Scan(&deadline); err != nil {
		return nil, err
	}
	if !deadline.Valid {
		return nil, nil
	}
	return watchrow.UTC(deadline.Time), nil
}

// DueSubscription is a subscription whose source is due to be read.
type DueSubscription struct {
	Subscription
	SourceState sourceadapter.DueState
	// Generation moves on each time GitHub ingress wakes the subscription, so that a read made before can tell
	// that it may have missed a delivery.
	Generation int64
	// DueReason is why the source became due.
	DueReason DueReason
}

// Source returns the claimed subscription if its source is still due, or nil: a subscription expired or
// rescheduled since it was claimed is not.
func (s *Store) Source(ctx context.Context, claim Claim) (*DueSubscription, error) {
	var afterSequence, app, installation, repository sql.NullInt64
	var generation int64
	var reason *string
	subscription, _, err := watchrow.Scan(s.db.QueryRowContext(ctx, `
		SELECT `+watchrow.Columns+`, s.actions_after_sequence, s.generation, s.github_app_id, s.github_installation_id,
			s.github_repository_id, `+dueReasonColumn+` FROM subscription s
		WHERE s.id = $1 AND s.expires_at > now() AND s.next_attempt <= now()`, claim.SubscriptionID),
		watchrow.Now(), &afterSequence, &generation, &app, &installation, &repository, &reason)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	due := DueSubscription{
		Subscription: subscription,
		SourceState:  sourceadapter.DecodeDueState(subscription.Source, afterSequence, app, installation, repository),
		Generation:   generation,
		DueReason:    decodeDueReason(reason),
	}
	return &due, nil
}

// SourceFailed records that the subscription's source could not be processed, and defers its next attempt by
// retry's delay for how long it has failed this way. The failure's start moves only when its kind changes. A
// subscription that expired since it was read as source keeps its state.
func (s *Store) SourceFailed(ctx context.Context, claim Claim, source Subscription, kind model.SourceFailureKind, message string, retry protosettings.Backoff) error {
	var updated bool
	var retryAfter time.Duration
	err := s.fencedTransaction(ctx, claim, func(tx transaction.Tx) error {
		failed := watchrow.Now()
		var failingFor time.Duration
		var since sql.NullTime
		if err := tx.QueryRowContext(ctx,
			`SELECT error_since FROM subscription WHERE id = $1 AND error_kind = $2`, source.ID, kind,
		).Scan(&since); err != nil && !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		if since.Valid {
			failingFor = failed.Sub(since.Time)
		}
		retryAfter = retry.AfterWait(failingFor)
		result, err := tx.ExecContext(ctx, `
			UPDATE subscription SET next_attempt = $3, due_reason = $6, due_reason_at = $3,
				error_since = CASE WHEN error_kind IS DISTINCT FROM $4 THEN $2 ELSE error_since END,
				error_kind = $4, error = $5, error_observed_at = $2
			WHERE id = $1 AND expires_at > $2`,
			source.ID, failed, failed.Add(retryAfter), kind, message, DueFailureRetry)
		if err != nil {
			return err
		}
		updated, err = notifyIfChanged(ctx, tx, result)
		return err
	})
	if err != nil || !updated {
		return err
	}
	slog.WarnContext(ctx, "notification source retry", "subscription", source.ID,
		"provider", source.SourceProvider, "kind", kind, "cause", message, "retry_seconds", retryAfter.Seconds())
	if kind == model.FailureProcessingError {
		s.recordMailboxRetry(ctx, source.SourceProvider, message)
	}
	return nil
}

// SourceDeferred postpones the subscription's next attempt to until, for reason, without recording a failure. A
// newer generation means an ingress wake arrived after the source was read, so the deferred result must not
// postpone it.
func (s *Store) SourceDeferred(ctx context.Context, claim Claim, source DueSubscription, until time.Time, reason DueReason) error {
	return s.fencedTransaction(ctx, claim, func(tx transaction.Tx) error {
		result, err := tx.ExecContext(ctx,
			`UPDATE subscription SET next_attempt = $2, due_reason = $4, due_reason_at = $2 WHERE id = $1 AND generation = $3`,
			source.ID, until, source.Generation, reason)
		if err != nil {
			return err
		}
		_, err = notifyIfChanged(ctx, tx, result)
		return err
	})
}

func notifyIfChanged(ctx context.Context, tx transaction.Tx, result sql.Result) (bool, error) {
	changed, err := result.RowsAffected()
	if err != nil || changed == 0 {
		return false, err
	}
	return true, watchrow.Notify(ctx, tx)
}
