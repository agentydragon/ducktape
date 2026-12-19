// Package watchrow holds the durable encoding of Dispatcher watches.
package watchrow

import (
	"context"
	"database/sql"
	"fmt"
	"time"

	"github.com/agentydragon/ducktape/agentplane/notification_service/internal/wakeup"
	"github.com/agentydragon/ducktape/agentplane/postgres"

	"github.com/agentydragon/ducktape/agentplane/notification_service/internal/sourceadapter"
	"github.com/agentydragon/ducktape/agentplane/notification_service/internal/transaction"
	"github.com/agentydragon/ducktape/agentplane/notification_service/model"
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

const Columns = `s.id, s.creation_proto, s.source_provider, s.expires_at,
	s.last_success_at, s.error, s.error_kind, s.error_since, s.error_observed_at, s.next_attempt`

type rowScanner interface{ Scan(...any) error }

// Scan returns both the current state and the immutable creation
// used to compare retries. A renewal changes expiry but not the original lifetime.
func Scan(row rowScanner, viewedAt time.Time, extra ...any) (Subscription, sourceadapter.Subscribe, error) {
	var subscription Subscription
	var creationProto []byte
	var sourceProvider string
	var message, kind sql.NullString
	var lastSuccess, since, observed, nextAttempt sql.NullTime
	if err := row.Scan(append([]any{
		&subscription.ID, &creationProto, &sourceProvider, &subscription.ExpiresAt, &lastSuccess, &message, &kind,
		&since, &observed, &nextAttempt,
	}, extra...)...); err != nil {
		return Subscription{}, sourceadapter.Subscribe{}, err
	}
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
	QueryContext(ctx context.Context, query string, args ...any) (*sql.Rows, error)
	QueryRowContext(ctx context.Context, query string, args ...any) *sql.Row
}

// Owner identifies the Session execution Identity.
type Owner struct {
	Identity model.Identity
}

// LockWatch serializes Follows of one watch. The key is the one the previous release takes, so the lock
// also holds between the two releases during a roll.
func LockWatch(ctx context.Context, tx transaction.Tx, id uuid.UUID) error {
	_, err := tx.ExecContext(ctx, `SELECT pg_advisory_xact_lock(hashtextextended($1, 0))`, "subscription-session/dispatcher:"+id.String())
	return err
}

func Insert(ctx context.Context, tx transaction.Tx, id uuid.UUID, owner Owner, prepared sourceadapter.PreparedSubscription, written, expires time.Time) error {
	binding, err := prepared.BindTx(ctx, tx)
	if err != nil {
		return err
	}
	// CLEANUP(added 2026-12-19): session_id, idempotency_key, version, cancelled and creation_proto's
	//   session_id are written only for the previous release, which still reads them during a roll.
	//   (2) Once this release runs on every replica: stop writing them, and drop NOT NULL and the
	//   (session_id, idempotency_key) unique constraint in a migration. (3) One release after (2) is
	//   fully rolled out: drop the columns and subscription_session_owner_idx, and reserve the proto field.
	if _, err := tx.ExecContext(ctx, `
			INSERT INTO subscription (id, session_id, idempotency_key, creation_proto, source_provider,
				version, actions_after_sequence,
				github_start_position, github_app_id, github_installation_id, github_repository_id, github_subject_kind,
				github_subject_key, github_commit_after_sequence, github_pr_state_after_sequence,
				github_mergeability_after_sequence, generation, cancelled, expires_at, next_attempt,
				owner_identity_name, owner_identity_uid)
			VALUES ($1, $2, $3, $4, $5, 1, $6, $7, $8, $9, $10, $11, $12, $13, $14, $15, 0, false, $16, $17, $18, $19)`,
		id, "dispatcher:"+id.String(), id.String(), prepared.CreationProto, prepared.SourceProvider, binding.ActionsAfterSequence,
		binding.GitHubStartPosition, binding.GitHubApp, binding.GitHubInstallation, binding.GitHubRepository,
		binding.GitHubSubjectKind, binding.GitHubSubjectKey, binding.GitHubCommitAfterSequence,
		binding.GitHubPRStateAfterSequence, binding.GitHubMergeabilityAfterSequence, expires, written,
		owner.Identity.Name, owner.Identity.UID); err != nil {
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
