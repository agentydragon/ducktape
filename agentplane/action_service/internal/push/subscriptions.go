package push

import (
	"context"
	"database/sql"
	"errors"
	"time"

	"github.com/agentydragon/ducktape/agentplane/action_service/internal/sqlcdb"
	"github.com/agentydragon/ducktape/agentplane/action_service/internal/store"
	"github.com/agentydragon/ducktape/agentplane/postgres"
)

// UpdatesChannel is notified, with no payload, in every commit that adds, changes or removes a subscription.
const UpdatesChannel = "agentplane_push_updates"

var (
	// ErrNotFound is a subscription the operator does not hold.
	ErrNotFound = errors.New("push subscription not found")
	// ErrRegisteredElsewhere is an endpoint another operator registered.
	ErrRegisteredElsewhere = errors.New("push endpoint is registered by another operator")
)

// Registration is what a browser registers.
type Registration struct {
	// Endpoint is the push service URL, the subscription's identity.
	Endpoint string
	// P256dh and Auth are the browser's public key and authentication secret, base64url.
	P256dh, Auth string
	UserAgent    *string
}

// Subscription is a registration as its operator sees it, without its keys.
type Subscription struct {
	Endpoint  string
	UserAgent *string
	CreatedAt time.Time
}

// Subscriptions are the browsers operators registered; each belongs to the operator who registered it.
type Subscriptions struct {
	db *sql.DB
}

func NewSubscriptions(db *sql.DB) *Subscriptions { return &Subscriptions{db: db} }

// transaction runs f in one transaction, which it commits when f succeeds.
func transaction(ctx context.Context, db *sql.DB, f func(*sql.Tx) error) error {
	return postgres.Transaction(ctx, db, sql.TxOptions{}, f)
}

func notify(ctx context.Context, tx *sql.Tx) error {
	return postgres.Notify(ctx, tx, UpdatesChannel, "")
}

// Save registers the browser for the operator. Registering an endpoint the operator holds again replaces its keys and
// user agent; one another operator holds is ErrRegisteredElsewhere.
func (s *Subscriptions) Save(ctx context.Context, operator store.OperatorPrincipal, registration Registration) error {
	return transaction(ctx, s.db, func(tx *sql.Tx) error {
		count, err := sqlcdb.New(tx).SaveSubscription(ctx, sqlcdb.SaveSubscriptionParams{
			Endpoint:        registration.Endpoint,
			P256dh:          registration.P256dh,
			Auth:            registration.Auth,
			UserAgent:       registration.UserAgent,
			CreatedAt:       time.Now().UTC().Truncate(time.Microsecond),
			OperatorIssuer:  operator.Issuer,
			OperatorSubject: operator.Subject,
		})
		if err != nil {
			return err
		}
		if count == 0 {
			return ErrRegisteredElsewhere
		}
		return notify(ctx, tx)
	})
}

// List returns the operator's subscriptions, oldest first.
func (s *Subscriptions) List(ctx context.Context, operator store.OperatorPrincipal) ([]Subscription, error) {
	rows, err := sqlcdb.New(s.db).Subscriptions(ctx, sqlcdb.SubscriptionsParams{OperatorIssuer: operator.Issuer, OperatorSubject: operator.Subject})
	if err != nil {
		return nil, err
	}
	var subscriptions []Subscription
	for _, row := range rows {
		subscription := Subscription{Endpoint: row.Endpoint, UserAgent: row.UserAgent, CreatedAt: row.CreatedAt}
		subscription.CreatedAt = subscription.CreatedAt.UTC()
		subscriptions = append(subscriptions, subscription)
	}
	return subscriptions, nil
}

// Delete removes the operator's subscription of the endpoint, with its ledger; one the operator does not hold is
// ErrNotFound.
func (s *Subscriptions) Delete(ctx context.Context, operator store.OperatorPrincipal, endpoint string) error {
	return transaction(ctx, s.db, func(tx *sql.Tx) error {
		count, err := sqlcdb.New(tx).DeleteSubscription(ctx, sqlcdb.DeleteSubscriptionParams{
			Endpoint:        endpoint,
			OperatorIssuer:  operator.Issuer,
			OperatorSubject: operator.Subject,
		})
		if err != nil {
			return err
		}
		if count == 0 {
			return ErrNotFound
		}
		return notify(ctx, tx)
	})
}
