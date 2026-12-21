package subscriptionstore

import (
	"context"
	"database/sql"
	"errors"
	"log/slog"
	"time"

	"github.com/agentydragon/ducktape/agentplane/github_observer/internal/sqlcdb"

	"github.com/agentydragon/ducktape/agentplane/github_observer/internal/subscriptionstore/internal/watchrow"
	"github.com/agentydragon/ducktape/agentplane/protosettings"

	"github.com/agentydragon/ducktape/agentplane/github_observer/internal/sourceadapter"
	"github.com/agentydragon/ducktape/agentplane/github_observer/internal/transaction"
	"github.com/agentydragon/ducktape/agentplane/notifications/model"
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
		claimSourceRow, err := tx.Queries.ClaimSource(ctx)
		found.SubscriptionID = claimSourceRow.ID
		found.Owner.Identity.Name = claimSourceRow.OwnerIdentityName
		found.Owner.Identity.UID = claimSourceRow.OwnerIdentityUID
		overdueSeconds = claimSourceRow.Column4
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
	deadline, err := sqlcdb.New(s.db).NextDeadline(ctx)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return watchrow.UTC(deadline), nil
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
	row, err := sqlcdb.New(s.db).DueWatch(ctx, claim.SubscriptionID)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return nil, err
	}
	afterSequence, app, installation, repository := row.ActionsAfterSequence, row.GithubAppID, row.GithubInstallationID, row.GithubRepositoryID
	generation, reason := row.Generation, row.DueReason
	if !row.CurrentReason {
		reason = nil
	}
	var subscription watchrow.Subscription
	if err == nil {
		subscription, _, err = watchrow.Decode(sqlcdb.ReadWatchRow{ID: row.ID, CreationProto: row.CreationProto, SourceProvider: row.SourceProvider, ExpiresAt: row.ExpiresAt, LastSuccessAt: row.LastSuccessAt, Error: row.Error, ErrorKind: row.ErrorKind, ErrorSince: row.ErrorSince, ErrorObservedAt: row.ErrorObservedAt, NextAttempt: row.NextAttempt}, watchrow.Now())
	}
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
		sourceErrorSinceRow, err := tx.Queries.SourceErrorSince(ctx, sqlcdb.SourceErrorSinceParams{
			ID:        source.ID,
			ErrorKind: sql.NullString{String: string(kind), Valid: true},
		})
		since = sourceErrorSinceRow
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		if since.Valid {
			failingFor = failed.Sub(since.Time)
		}
		retryAfter = retry.AfterWait(failingFor)
		result, err := tx.Queries.SourceFailed(ctx, sqlcdb.SourceFailedParams{
			ID:              source.ID,
			ErrorObservedAt: sql.NullTime{Time: failed, Valid: true},
			NextAttempt:     sql.NullTime{Time: failed.Add(retryAfter), Valid: true},
			ErrorKind:       sql.NullString{String: string(kind), Valid: true},
			Error:           sql.NullString{String: string(message), Valid: true},
			DueReason:       new(string(DueFailureRetry)),
		})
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
		result, err := tx.Queries.SourceDeferred(ctx, sqlcdb.SourceDeferredParams{
			ID:          source.ID,
			NextAttempt: sql.NullTime{Time: until, Valid: true},
			Generation:  int64(source.Generation),
			DueReason:   new(string(reason)),
		})
		if err != nil {
			return err
		}
		_, err = notifyIfChanged(ctx, tx, result)
		return err
	})
}

func notifyIfChanged(ctx context.Context, tx transaction.Tx, changed int64) (bool, error) {
	if changed == 0 {
		return false, nil
	}
	return true, watchrow.Notify(ctx, tx)
}
