// Package legacytest seeds pre-Dispatcher subscriptions for migration and integration tests.
package legacytest

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/agentydragon/ducktape/agentplane/notification_service/internal/subscriptionstore/internal/watchrow"

	"github.com/agentydragon/ducktape/agentplane/notification_service/internal/sourceadapter"
	"github.com/agentydragon/ducktape/agentplane/notification_service/internal/transaction"
	"github.com/google/uuid"
)

type (
	Owner        = watchrow.Owner
	Subscription = watchrow.Subscription
)

type Fixture struct {
	db     *sql.DB
	runner *transaction.Runner
	quotas Quotas
}

func New(db *sql.DB, runner *transaction.Runner, quotas Quotas) *Fixture {
	return &Fixture{db: db, runner: runner, quotas: quotas}
}

func Default(db *sql.DB) *Fixture {
	return New(db, transaction.New(db), Quotas{SessionsPerAccount: 64, ActiveSubscriptionsPerSession: 64})
}

// Quotas bound what one owner or Session may hold.
type Quotas struct {
	// SessionsPerAccount is the most Sessions with subscriptions one execution Identity may have.
	SessionsPerAccount int
	// ActiveSubscriptionsPerSession is the most subscriptions of a Session that are neither cancelled nor expired.
	ActiveSubscriptionsPerSession int
}

// OwnerPredicate selects subscriptions created for the exact execution Identity. A Sandbox is not part
// of ownership: workloads running as the same Identity may manage the Session's subscriptions.
func OwnerPredicate(owner Owner, alias string, first int) (string, []any) {
	// Provider scheduling rows have no legacy owner-facing management surface.
	return fmt.Sprintf("%[1]ssession_id <> ('dispatcher:' || %[1]sid::text) AND %[1]sowner_identity_name = $%[2]d AND %[1]sowner_identity_uid = $%[3]d AND $%[2]d <> '' AND $%[3]d <> ''",
			alias, first, first+1),
		[]any{owner.Identity.Name, owner.Identity.UID}
}

// Errors the store distinguishes, one per gRPC status code a caller maps it to. Quota failures are *QuotaError.
var (
	// ErrNotFound is a missing resource, or one that belongs to another account.
	ErrNotFound = errors.New("resource not found or not owned by this account")
	// ErrIdempotencyKeyReused is a creation key that already names a subscription made with other arguments.
	ErrIdempotencyKeyReused = errors.New("idempotency key already names another subscription")
)

// Quota names a limit in Quotas.
type Quota int

const (
	SessionsPerAccount Quota = iota + 1
	ActiveSubscriptionsPerSession
)

// QuotaError is a write that would pass a quota.
type QuotaError struct {
	Quota Quota
	Limit int
}

func (e *QuotaError) Error() string {
	switch e.Quota {
	case SessionsPerAccount:
		return fmt.Sprintf("%d Sessions with subscriptions per Identity", e.Limit)
	case ActiveSubscriptionsPerSession:
		return fmt.Sprintf("%d active subscriptions per Session", e.Limit)
	}
	return fmt.Sprintf("quota %d limit %d", e.Quota, e.Limit)
}

func GetSubscriptionTx(ctx context.Context, tx transaction.Tx, id uuid.UUID, viewedAt time.Time) (Subscription, error) {
	subscription, _, err := watchrow.Scan(tx.QueryRowContext(ctx,
		`SELECT `+watchrow.Columns+` FROM subscription s WHERE s.id = $1`, id), viewedAt)
	if err != nil {
		return Subscription{}, err
	}
	err = subscription.LoadSourceStatus(ctx, tx)
	return subscription, err
}

func Expiry(from time.Time, lifetimeDays int64) time.Time {
	return from.Add(time.Duration(lifetimeDays) * 24 * time.Hour)
}

// sessionKnown reports whether the Session has any subscription, and fails with ErrNotFound if they were created
// for another Identity: a Session ID is globally unique and its owner is not disclosed.
func sessionKnown(ctx context.Context, tx transaction.Tx, owner Owner, sessionID string) (bool, error) {
	var name, uid string
	err := tx.QueryRowContext(ctx, `SELECT owner_identity_name, owner_identity_uid FROM subscription WHERE session_id = $1 LIMIT 1`,
		sessionID).Scan(&name, &uid)
	if errors.Is(err, sql.ErrNoRows) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if name != owner.Identity.Name || uid != owner.Identity.UID {
		return false, ErrNotFound
	}
	return true, nil
}

// CheckActiveSubscriptionQuota checks capacity for one more active subscription of the Session, whose subscriptions
// the caller holds locked, on creation and on the renewal of an expired one.
func (s *Fixture) CheckActiveSubscriptionQuota(ctx context.Context, tx transaction.Tx, sessionID string, at time.Time) error {
	var count int
	if err := tx.QueryRowContext(ctx,
		`SELECT count(*) FROM subscription WHERE session_id = $1 AND NOT cancelled AND expires_at > $2`,
		sessionID, at).Scan(&count); err != nil {
		return err
	}
	if count >= s.quotas.ActiveSubscriptionsPerSession {
		return &QuotaError{Quota: ActiveSubscriptionsPerSession, Limit: s.quotas.ActiveSubscriptionsPerSession}
	}
	return nil
}

// Subscribe creates the owner's subscription. A creation whose idempotency key the Session already holds returns
// that subscription, cancelled or not, if it was created with the same arguments, and fails with
// ErrIdempotencyKeyReused if not.
//
// Authorization records the successful source authorization. A replay returns the subscription it made and writes no rows.
func (s *Fixture) Subscribe(ctx context.Context, owner Owner, body sourceadapter.Subscribe, authorization sourceadapter.Authorization) (Subscription, error) {
	prepared, err := sourceadapter.PrepareSubscription(body, authorization)
	if err != nil {
		return Subscription{}, err
	}
	var subscription Subscription
	err = s.runner.RunNamed(ctx, transaction.OperationSubscribe, func(tx transaction.Tx) error {
		if err := prepared.LockTx(ctx, tx); err != nil {
			return err
		}
		if owner.Identity.Name == "" || owner.Identity.UID == "" {
			return ErrNotFound
		}
		// Serialize creation per Identity to enforce its Session quota.
		if _, err := tx.ExecContext(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1, 0))`, owner.Identity.Name+"/"+owner.Identity.UID); err != nil {
			return err
		}
		if err := watchrow.LockSession(ctx, tx, body.SessionID); err != nil {
			return err
		}
		known, err := sessionKnown(ctx, tx, owner, body.SessionID)
		if err != nil {
			return err
		}
		written := watchrow.Now()
		if known {
			current, previous, err := watchrow.Scan(tx.QueryRowContext(ctx, `SELECT `+watchrow.Columns+`
				FROM subscription s WHERE s.session_id = $1 AND s.idempotency_key = $2`,
				body.SessionID, body.IdempotencyKey), written)
			if err == nil {
				if !previous.Equal(body) {
					return ErrIdempotencyKeyReused
				}
				subscription = current
				return subscription.LoadSourceStatus(ctx, tx)
			}
			if !errors.Is(err, sql.ErrNoRows) {
				return err
			}
		} else {
			var sessions int
			if err := tx.QueryRowContext(ctx, `
				SELECT count(DISTINCT session_id) FROM subscription WHERE session_id <> ('dispatcher:' || id::text) AND owner_identity_name = $1 AND owner_identity_uid = $2`,
				owner.Identity.Name, owner.Identity.UID).Scan(&sessions); err != nil {
				return err
			}
			if sessions >= s.quotas.SessionsPerAccount {
				return &QuotaError{Quota: SessionsPerAccount, Limit: s.quotas.SessionsPerAccount}
			}
		}
		if err := s.CheckActiveSubscriptionQuota(ctx, tx, body.SessionID, written); err != nil {
			return err
		}
		id := uuid.New()
		if err := watchrow.Insert(ctx, tx, id, owner, body, prepared, written, Expiry(written, body.LifetimeDays)); err != nil {
			return err
		}
		subscription, err = GetSubscriptionTx(ctx, tx, id, written)
		return err
	})
	return subscription, err
}

// GetSubscription returns one of the owner's subscriptions.
func (s *Fixture) GetSubscription(ctx context.Context, owner Owner, id uuid.UUID) (Subscription, error) {
	predicate, args := OwnerPredicate(owner, "s.", 2)
	subscription, _, err := watchrow.Scan(s.db.QueryRowContext(ctx, `
		SELECT `+watchrow.Columns+` FROM subscription s
		WHERE s.id = $1 AND `+predicate, append([]any{id}, args...)...), watchrow.Now())
	if errors.Is(err, sql.ErrNoRows) {
		return Subscription{}, ErrNotFound
	}
	if err != nil {
		return Subscription{}, err
	}
	err = subscription.LoadSourceStatus(ctx, s.db)
	return subscription, err
}
