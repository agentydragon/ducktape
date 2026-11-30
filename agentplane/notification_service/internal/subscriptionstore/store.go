// Package subscriptionstore holds the Notification Service's subscriptions and their source scheduling in its PostgreSQL
// database. The mailboxes they feed belong to the Session Dispatcher.
//
// Every write is one short transaction, and a write that changes what a worker follows commits a NOTIFY on
// wakeup.WorkChannel. A notification carries nothing: the rows stay the authority.
package subscriptionstore

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/agentydragon/ducktape/agentplane/notification_service/internal/transaction"
	"github.com/agentydragon/ducktape/agentplane/notification_service/internal/wakeup"
	"github.com/agentydragon/ducktape/agentplane/notification_service/model"
	"github.com/agentydragon/ducktape/agentplane/postgres"
	"github.com/google/uuid"
)

// Quotas bound what one owner or Session may hold. The service's config holds them under its
// `quotas` key, named by the mapstructure tags.
type Quotas struct {
	// SessionsPerAccount is the most Sessions with subscriptions one execution Identity may have.
	SessionsPerAccount int `mapstructure:"sessions_per_account"`
	// ActiveSubscriptionsPerSession is the most subscriptions of a Session that are neither cancelled nor expired.
	ActiveSubscriptionsPerSession int `mapstructure:"active_subscriptions_per_session"`
	// CLEANUP(added 2026-11-30): Remove both once the deployed notifications-settings ConfigMap sets only the new
	// key names and no replica runs an image older than that ConfigMap. The previous release read these names
	// (limit counts were once per inbox), so a ConfigMap that still sets one is applied to its new key.
	InboxesPerAccount           *int `mapstructure:"inboxes_per_account"`
	ActiveSubscriptionsPerInbox *int `mapstructure:"active_subscriptions_per_inbox"`
}

// Owner identifies the Session execution Identity.
type Owner struct {
	Identity model.Identity
}

// ownerPredicate selects subscriptions created for the exact execution Identity. A Sandbox is not part
// of ownership: workloads running as the same Identity may manage the Session's subscriptions.
func ownerPredicate(owner Owner, alias string, first int) (string, []any) {
	return fmt.Sprintf("%[1]sowner_identity_name = $%[2]d AND %[1]sowner_identity_uid = $%[3]d AND $%[2]d <> '' AND $%[3]d <> ''",
			alias, first, first+1),
		[]any{owner.Identity.Name, owner.Identity.UID}
}

// Errors the store distinguishes, one per gRPC status code a caller maps it to. Quota failures are *QuotaError.
var (
	// ErrNotFound is a missing resource, or one that belongs to another account.
	ErrNotFound = errors.New("resource not found or not owned by this account")
	// ErrIdempotencyKeyReused is a creation key that already names a subscription made with other arguments.
	ErrIdempotencyKeyReused = errors.New("idempotency key already names another subscription")
	// ErrVersionChanged is a renewal of a subscription whose version moved on, or that is cancelled.
	ErrVersionChanged = errors.New("subscription version changed or subscription cancelled")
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

// Store reads and writes the Notification Service's database.
type Store struct {
	db     *sql.DB
	runner *transaction.Runner
	quotas Quotas
}

func New(db *sql.DB, runner *transaction.Runner, quotas Quotas) *Store {
	return &Store{db: db, runner: runner, quotas: quotas}
}

// now is the time a write records: PostgreSQL keeps microseconds, so a value read back equals the one written.
func now() time.Time { return time.Now().UTC().Truncate(time.Microsecond) }

func (s *Store) transaction(ctx context.Context, f func(transaction.Tx) error) error {
	return s.runner.Run(ctx, f)
}

// startAfter is the ID a page of an ID-ordered list starts after: the nil UUID, which no row has, for the first.
func startAfter(id *uuid.UUID) uuid.UUID {
	if id == nil {
		return uuid.Nil
	}
	return *id
}

func notify(ctx context.Context, tx transaction.Tx) error {
	return postgres.Notify(ctx, tx, wakeup.WorkChannel, "")
}
