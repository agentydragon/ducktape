package subscriptionstore

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/notification_service/internal/subscriptionstore/internal/watchrow"
	"github.com/agentydragon/ducktape/agentplane/notification_service/internal/subscriptionstore/legacytest"

	"github.com/agentydragon/ducktape/agentplane/notification_service/internal/sourceadapter"

	"github.com/agentydragon/ducktape/agentplane/notification_service/internal/transaction"
	"github.com/agentydragon/ducktape/agentplane/notification_service/migrations"
	"github.com/agentydragon/ducktape/agentplane/notification_service/model"
	"github.com/agentydragon/ducktape/agentplane/testing/postgres"
	"github.com/google/uuid"
)

var integrationDatabase *postgres.Database

func TestMain(m *testing.M) {
	os.Exit(postgres.RunIntegrationTestsWithCloneTemplate(m, migrations.Up, &integrationDatabase))
}

func defaultQuotas() legacytest.Quotas {
	return legacytest.Quotas{SessionsPerAccount: 64, ActiveSubscriptionsPerSession: 64}
}

// fixture is a Store over the shared database, for an Identity no other test uses, so tests do not see each
// other's subscriptions.
type fixture struct {
	*Store
	*legacytest.Fixture
	db        *sql.DB
	identity  model.Identity
	sessionID string
}

func newFixture(t *testing.T, quotas legacytest.Quotas) fixture {
	t.Helper()
	db := postgres.Open(t, integrationDatabase.URL)
	return fixtureForDatabase(t, db, quotas)
}

func newIsolatedFixture(t *testing.T, quotas legacytest.Quotas) fixture {
	t.Helper()
	db := postgres.Open(t, integrationDatabase.Clone(t))
	return fixtureForDatabase(t, db, quotas)
}

func fixtureForDatabase(t *testing.T, db *sql.DB, quotas legacytest.Quotas) fixture {
	t.Helper()
	return fixture{
		Store: New(db, transaction.New(db)), Fixture: legacytest.New(db, transaction.New(db), quotas), db: db,
		identity:  model.Identity{Name: "identity-" + uuid.NewString(), UID: uuid.NewString()},
		sessionID: uuid.NewString(),
	}
}

func (f fixture) incarnation() Owner {
	return Owner{Identity: f.identity}
}

// body is a creation following one Action request, for the fixture's one Session. Copies keep the request and
// change what they set.
func (f fixture) body(key string) sourceadapter.Subscribe {
	return sessionBody(key, f.sessionID)
}

// sessionBody is a creation for the given Session.
func sessionBody(key, sessionID string) sourceadapter.Subscribe {
	return sourceadapter.Subscribe{
		SessionID:      sessionID,
		IdempotencyKey: key,
		Source:         sourceadapter.WrapActionsSource(model.ActionsSource{RequestID: uuid.New()}),
		LifetimeDays:   7,
	}
}

func (f fixture) subscribe(t *testing.T, creation sourceadapter.Subscribe) Subscription {
	t.Helper()
	subscription, err := f.Subscribe(t.Context(), f.incarnation(), creation, sourceadapter.ActionsAuthorization{})
	if err != nil {
		t.Fatal(err)
	}
	return subscription
}

func (f fixture) renew(t *testing.T, id uuid.UUID, version, lifetimeDays int64) Subscription {
	t.Helper()
	subscription, err := f.Renew(t.Context(), f.incarnation(), id, version, lifetimeDays)
	if err != nil {
		t.Fatal(err)
	}
	return subscription
}

func (f fixture) cancel(t *testing.T, id uuid.UUID) Subscription {
	t.Helper()
	subscription, err := f.Cancel(t.Context(), f.incarnation(), id)
	if err != nil {
		t.Fatal(err)
	}
	return subscription
}

func (f fixture) get(t *testing.T, id uuid.UUID) Subscription {
	t.Helper()
	subscription, err := f.GetSubscription(t.Context(), f.incarnation(), id)
	if err != nil {
		t.Fatal(err)
	}
	return subscription
}

// Legacy row transitions used only by the scheduling and replay fixtures.
var ErrVersionChanged = errors.New("subscription version changed or subscription cancelled")

// lockSubscriptionSession checks ownership before taking the session lock.
// Read mutable version, cancellation and expiry only after the lock is held.
func lockSubscriptionSession(ctx context.Context, tx transaction.Tx, owner Owner, id uuid.UUID) (string, error) {
	var sessionID string
	predicate, args := legacytest.OwnerPredicate(owner, "s.", 2)
	err := tx.QueryRowContext(ctx, `SELECT s.session_id FROM subscription s WHERE s.id = $1 AND `+predicate,
		append([]any{id}, args...)...).Scan(&sessionID)
	if errors.Is(err, sql.ErrNoRows) {
		return "", legacytest.ErrNotFound
	}
	if err != nil {
		return "", err
	}
	return sessionID, watchrow.LockSession(ctx, tx, sessionID)
}

// Renew extends a subscription to lifetimeDays from now. version must be the one last read: a changed version
// or a cancelled subscription fails with ErrVersionChanged. Renewing an expired subscription takes an active
// slot, subject to the same quota as creating one.
func (s fixture) Renew(ctx context.Context, owner Owner, id uuid.UUID, version, lifetimeDays int64) (Subscription, error) {
	if version < 1 {
		return Subscription{}, model.Invalid("version must be at least 1")
	}
	if lifetimeDays < 1 || lifetimeDays > 30 {
		return Subscription{}, model.Invalid("lifetime_days must be 1 to 30")
	}
	var renewed Subscription
	err := s.runner.RunNamed(ctx, transaction.OperationSubscriptionWrite, func(tx transaction.Tx) error {
		written := watchrow.Now()
		sessionID, err := lockSubscriptionSession(ctx, tx, owner, id)
		if err != nil {
			return err
		}
		var expiresAt time.Time
		err = tx.QueryRowContext(ctx, `SELECT expires_at FROM subscription
			WHERE id = $1 AND version = $2 AND NOT cancelled`, id, version).Scan(&expiresAt)
		if errors.Is(err, sql.ErrNoRows) {
			return ErrVersionChanged
		}
		if err != nil {
			return err
		}
		if !expiresAt.After(written) {
			if err := s.CheckActiveSubscriptionQuota(ctx, tx, sessionID, written); err != nil {
				return err
			}
		}
		if _, err := tx.ExecContext(ctx,
			`UPDATE subscription SET expires_at = $2, next_attempt = $3, version = version + 1 WHERE id = $1`,
			id, legacytest.Expiry(written, lifetimeDays), written); err != nil {
			return err
		}
		if err := watchrow.Notify(ctx, tx); err != nil {
			return err
		}
		renewed, err = legacytest.GetSubscriptionTx(ctx, tx, id, written)
		return err
	})
	return renewed, err
}

// Cancel cancels a subscription. Cancelling a cancelled one returns it unchanged. Entries it already delivered
// stay in the Session's mailbox.
func (s fixture) Cancel(ctx context.Context, owner Owner, id uuid.UUID) (Subscription, error) {
	var cancelled Subscription
	err := s.runner.RunNamed(ctx, transaction.OperationSubscriptionWrite, func(tx transaction.Tx) error {
		written := watchrow.Now()
		if _, err := lockSubscriptionSession(ctx, tx, owner, id); err != nil {
			return err
		}
		result, err := tx.ExecContext(ctx, `UPDATE subscription SET cancelled = true, version = version + 1
			WHERE id = $1 AND NOT cancelled`, id)
		if err != nil {
			return err
		}
		if _, err := notifyIfChanged(ctx, tx, result); err != nil {
			return err
		}
		cancelled, err = legacytest.GetSubscriptionTx(ctx, tx, id, written)
		return err
	})
	return cancelled, err
}
