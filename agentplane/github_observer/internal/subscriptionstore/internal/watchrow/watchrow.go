// Package watchrow holds the durable encoding of Dispatcher watches.
package watchrow

import (
	"context"
	"database/sql"
	"fmt"
	"time"

	"github.com/agentydragon/ducktape/agentplane/github_observer/internal/sqlcdb"

	"github.com/agentydragon/ducktape/agentplane/github_observer/internal/wakeup"
	"github.com/agentydragon/ducktape/agentplane/postgres"

	"github.com/agentydragon/ducktape/agentplane/github_observer/internal/sourceadapter"
	"github.com/agentydragon/ducktape/agentplane/github_observer/internal/transaction"
	"github.com/agentydragon/ducktape/agentplane/notifications/model"
	"github.com/google/uuid"
)

// Subscription is a subscription as it is read back.
type Subscription struct {
	ID uuid.UUID
	// SourceProvider is the stored provider discriminator used to route source work.
	SourceProvider string
	Source         sourceadapter.Source
	ExpiresAt      time.Time
	LastSuccessAt  *time.Time
	Failure        *model.SourceFailure
	// RetryAt is when the service will retry the current failure of an active subscription.
	RetryAt *time.Time
	// NextSourceCheckAt is when the source is next reconciled, if scheduled.
	NextSourceCheckAt *time.Time
	// Expired is evaluated at the read's observation time.
	Expired bool
	// SourceStatus is the source-owned shared projection.
	SourceStatus sourceadapter.SubscriptionStatus
}

// Decode returns the current state and the immutable creation used to compare retries.
func Decode(row sqlcdb.ReadWatchRow, viewedAt time.Time) (Subscription, sourceadapter.Subscribe, error) {
	subscription := Subscription{ID: row.ID, ExpiresAt: row.ExpiresAt}
	creationProto, sourceProvider := row.CreationProto, row.SourceProvider
	message, kind := row.Error, row.ErrorKind
	lastSuccess, since, observed, nextAttempt := row.LastSuccessAt, row.ErrorSince, row.ErrorObservedAt, row.NextAttempt
	body, err := sourceadapter.DecodeStoredSubscriptionCreation(subscription.ID, creationProto, sourceProvider)
	if err != nil {
		return Subscription{}, sourceadapter.Subscribe{}, err
	}
	subscription.Source = body.Source
	subscription.SourceProvider = sourceProvider
	subscription.ExpiresAt = subscription.ExpiresAt.UTC()
	subscription.Expired = !subscription.ExpiresAt.After(viewedAt)
	if nextAttempt.Valid {
		subscription.NextSourceCheckAt = UTC(nextAttempt.Time)
	}
	if lastSuccess.Valid {
		subscription.LastSuccessAt = UTC(lastSuccess.Time)
	}
	if message.Valid {
		parsed, err := model.ParseSourceFailureKind(kind.String)
		if err != nil {
			return Subscription{}, sourceadapter.Subscribe{}, fmt.Errorf("subscription %s: %w", subscription.ID, err)
		}
		subscription.Failure = &model.SourceFailure{
			Kind: parsed, Message: message.String, Since: since.Time.UTC(), ObservedAt: observed.Time.UTC(),
		}
		if nextAttempt.Valid && subscription.ExpiresAt.After(viewedAt) {
			subscription.RetryAt = UTC(nextAttempt.Time)
		}
	}
	return subscription, body, nil
}

func UTC(t time.Time) *time.Time {
	t = t.UTC()
	return &t
}

func (s *Subscription) LoadSourceStatus(ctx context.Context, q querier) error {
	status, err := sourceadapter.LoadSubscriptionStatus(ctx, q, s.ID, s.Source)
	if err != nil {
		return err
	}
	s.SourceStatus = status
	return nil
}

// querier is the read surface a database and a transaction share.
type querier interface {
	sqlcdb.DBTX
}

// Owner identifies the Session execution Identity.
type Owner struct {
	Identity model.Identity
}

// LockWatch serializes Follows of one watch.
func LockWatch(ctx context.Context, tx transaction.Tx, id uuid.UUID) error {
	err := tx.Queries.LockWatch(ctx, "subscription/"+id.String())
	return err
}

func Insert(ctx context.Context, tx transaction.Tx, id uuid.UUID, owner Owner, prepared sourceadapter.PreparedSubscription, written, expires time.Time) error {
	binding, err := prepared.BindTx(ctx, tx)
	if err != nil {
		return err
	}
	if err := tx.Queries.InsertWatch(ctx, sqlcdb.InsertWatchParams{
		ID:                              id,
		CreationProto:                   prepared.CreationProto,
		SourceProvider:                  prepared.SourceProvider,
		ActionsAfterSequence:            binding.ActionsAfterSequence,
		GithubStartPosition:             binding.GitHubStartPosition,
		GithubAppID:                     binding.GitHubApp,
		GithubInstallationID:            binding.GitHubInstallation,
		GithubRepositoryID:              binding.GitHubRepository,
		GithubSubjectKind:               binding.GitHubSubjectKind,
		GithubSubjectKey:                binding.GitHubSubjectKey,
		GithubCommitAfterSequence:       int64(binding.GitHubCommitAfterSequence),
		GithubPrStateAfterSequence:      int64(binding.GitHubPRStateAfterSequence),
		GithubMergeabilityAfterSequence: int64(binding.GitHubMergeabilityAfterSequence),
		ExpiresAt:                       expires,
		NextAttempt:                     sql.NullTime{Time: written, Valid: true},
		OwnerIdentityName:               owner.Identity.Name,
		OwnerIdentityUID:                owner.Identity.UID,
	}); err != nil {
		return err
	}
	if err := prepared.InitializeTx(ctx, tx, id); err != nil {
		return err
	}
	if err := Notify(ctx, tx); err != nil {
		return err
	}

	return nil
}

// Now is the time a write records: PostgreSQL keeps microseconds, so a value read back equals the one written.
func Now() time.Time { return time.Now().UTC().Truncate(time.Microsecond) }

func Notify(ctx context.Context, tx transaction.Tx) error {
	return postgres.Notify(ctx, tx, wakeup.WorkChannel, "")
}
