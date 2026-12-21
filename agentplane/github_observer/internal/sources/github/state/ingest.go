package state

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
	"time"

	"github.com/agentydragon/ducktape/agentplane/github_observer/internal/sources/github/facts"
	"github.com/agentydragon/ducktape/agentplane/github_observer/internal/transaction"
	githubmodel "github.com/agentydragon/ducktape/agentplane/notifications/github/model" // Distinguishes GitHub-owned types from common notification model types.
	"github.com/agentydragon/ducktape/agentplane/notifications/model"
	"github.com/google/uuid"
)

// ErrDeliveryReused is a delivery ID the App already received with different content.
var ErrDeliveryReused = errors.New("GitHub delivery ID reused with different content")

// PRReviewObservation ties a normalized review to its pull request.
type PRReviewObservation struct {
	PullRequestNumber int64
	Review            githubmodel.ReviewObservation
}

// Ingest is a validated webhook delivery as it is stored.
type Ingest struct {
	AppID          int64
	DeliveryID     uuid.UUID
	InstallationID int64
	Event          string
	// Digest identifies the delivery's content: SHA-256 over the event name, a NUL byte and the raw body.
	Digest []byte
	// Payload is the raw body, a JSON object.
	Payload json.RawMessage
	// Fact is the event-specific notification projection; it never duplicates the entire body.
	Fact   json.RawMessage
	Action *string
	Projection
}

// Projection is the durable work absent from the receipt columns. It must remain
// readable across rolls and independent of optional raw body retention.
type Projection struct {
	// Repository is nil for an installation event that names none.
	Repository *githubmodel.Repository
	// HeadSHA is the commit the event is about, if it is about one.
	HeadSHA *string
	// Subjects are the subjects the event refers to, all in Repository.
	Subjects []SubjectKey
	// CheckRun and CommitStatus are native facts extracted from complete webhook payloads. Incomplete payloads
	// remain raw deliveries and do not claim normalized coverage.
	CheckRun     *githubmodel.CheckRun
	CommitStatus *githubmodel.CommitStatus
	// Review and Lifecycle are complete PR state facts from the shared webhook normalizer.
	Review    *PRReviewObservation
	Lifecycle *githubmodel.PRLifecycleObservation
}

// receiptLock serializes position allocation through commit across receivers. A
// transaction needing both locks must take the shared GitHub state lock first.
const receiptLock = 0x4748524350

// ReceiveTx returns whether a new receipt was stored and whether it needs a worker.
// During rollout an inline writer joins an existing queue rather than overtaking it.
func ReceiveTx(ctx context.Context, tx transaction.Tx, ingest Ingest, async bool) (bool, bool, error) {
	if len(ingest.Fact) == 0 {
		fact, err := facts.Project(ingest.Event, ingest.Payload)
		if err != nil {
			return false, false, err
		}
		ingest.Fact = fact
	}
	if !json.Valid(ingest.Fact) {
		return false, false, errors.New("GitHub delivery fact is not valid JSON")
	}
	fence := facts.IsInstallationEvent(ingest.Event)
	if !async || fence {
		if err := Lock(ctx, tx); err != nil {
			return false, false, err
		}
	}
	if _, err := tx.ExecContext(ctx, "SELECT pg_advisory_xact_lock($1)", receiptLock); err != nil {
		return false, false, err
	}
	if !async {
		if err := tx.QueryRowContext(ctx, "SELECT EXISTS (SELECT 1 FROM github_delivery_work)").Scan(&async); err != nil {
			return false, false, err
		}
	}
	var projection *string
	if async {
		// The queue must still reject invalid SQL keys before reserving
		// the delivery ID. Check names, however, are stored as bytes.
		if ingest.HeadSHA != nil && strings.IndexByte(*ingest.HeadSHA, 0) >= 0 {
			return false, false, errors.New("GitHub delivery head SHA contains NUL")
		}
		data, err := json.Marshal(ingest.Projection)
		if err != nil {
			return false, false, err
		}
		projection = new(string(data))
	}
	var repositoryID *int64
	if ingest.Repository != nil {
		repositoryID = &ingest.Repository.ID
	}
	var rawPayload []byte
	if len(ingest.Payload) != 0 {
		rawPayload = ingest.Payload
	}

	// Take the statement snapshot after acquiring receiptLock so a waiting
	// redelivery sees the previous commit. Only a new receipt can produce work.
	// Keep the signed body opaque, including fields outside the projection.
	var position int64
	var receivedAt time.Time
	var priorDigest []byte
	err := tx.QueryRowContext(ctx, `
		WITH prior AS (
			SELECT position, received_at, digest FROM github_delivery WHERE app_id = $1 AND delivery_id = $2
		), inserted AS (
			INSERT INTO github_delivery (app_id, delivery_id, installation_id, repository_id, event, action, digest, raw_body, fact, fact_json)
			SELECT $1, $2, $3, $4, $5, $6, $7, $8::bytea, github_legacy_projection($9::json), $9::json
			WHERE NOT EXISTS (SELECT FROM prior)
			RETURNING position, received_at
		), queued AS (
			INSERT INTO github_delivery_work (delivery_position, projection)
			SELECT position, CASE WHEN $5 = 'check_run' THEN $10::text::json ELSE $10::text::jsonb::json END
			FROM inserted WHERE $10::text IS NOT NULL
		)
		SELECT position, received_at, digest FROM prior
		UNION ALL
		SELECT position, received_at, NULL FROM inserted`,
		ingest.AppID, ingest.DeliveryID, ingest.InstallationID, repositoryID, ingest.Event, ingest.Action,
		ingest.Digest, rawPayload, string(ingest.Fact), projection).Scan(&position, &receivedAt, &priorDigest)
	if err != nil {
		return false, false, err
	}
	if priorDigest != nil {
		if !bytes.Equal(priorDigest, ingest.Digest) {
			return false, false, ErrDeliveryReused
		}
		return false, false, nil
	}
	// Revocation must fence cached grants and in-flight refreshes before HTTP 202.
	if fence {
		if err := invalidateInstallation(ctx, tx, ingest.AppID, ingest.InstallationID); err != nil {
			return false, false, err
		}
	}
	if async {
		return true, true, nil
	}
	return true, false, applyDelivery(ctx, tx, position, ingest, receivedAt)
}

// QueuedReceipt carries the original receipt timestamp through the publication transaction.
type QueuedReceipt struct {
	Delivery   Ingest
	ReceivedAt time.Time
}

// ApplyNextTx serializes workers before selecting the oldest receipt. The caller
// publishes subscription wakes in this same transaction, so rollback restores work.
func ApplyNextTx(ctx context.Context, tx transaction.Tx) (*QueuedReceipt, error) {
	// A stale or coalesced wake need not queue behind refreshes.
	var pending bool
	if err := tx.QueryRowContext(ctx, "SELECT EXISTS (SELECT 1 FROM github_delivery_work)").Scan(&pending); err != nil || !pending {
		return nil, err
	}
	if err := Lock(ctx, tx); err != nil {
		return nil, err
	}
	var position int64
	var at time.Time
	var raw, fact []byte
	var d Ingest
	err := tx.QueryRowContext(ctx, `
        SELECT w.delivery_position, w.projection, d.app_id, d.installation_id, d.event, d.action, d.received_at,
            CASE WHEN d.event IN ('issue_comment', 'pull_request_review_comment') THEN COALESCE(d.fact_json, d.fact::json) END
        FROM (SELECT * FROM github_delivery_work ORDER BY delivery_position LIMIT 1) w
        JOIN github_delivery d ON d.position = w.delivery_position`).Scan(&position, &raw, &d.AppID, &d.InstallationID, &d.Event, &d.Action, &at, &fact)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	d.Fact = fact
	if err := json.Unmarshal(raw, &d.Projection); err != nil {
		return nil, err
	}
	if err := applyDelivery(ctx, tx, position, d, at); err != nil {
		return nil, err
	}
	_, err = tx.ExecContext(ctx, "DELETE FROM github_delivery_work WHERE delivery_position = $1", position)
	return &QueuedReceipt{Delivery: d, ReceivedAt: at}, err
}

// A matching action also covers duplicate webhooks, except edits that can
// change descriptive fields without changing the tracked PR state.
func (r prObservation) coverage(action *string) (bool, *string) {
	if action != nil && r.action != "" && r.action == *action && (r.changed || *action != "edited") {
		return true, action
	}
	return r.changed, nil
}

func applyDelivery(ctx context.Context, tx transaction.Tx, position int64, ingest Ingest, at time.Time) error {
	// Installation changes already created or advanced the installation at receipt.
	if !facts.IsInstallationEvent(ingest.Event) {
		if err := ensureInstallation(ctx, tx, ingest.AppID, ingest.InstallationID); err != nil {
			return err
		}
	}
	if ingest.Repository != nil {
		if err := ensureRepository(ctx, tx, ingest.Repository.ID, ingest.Repository.Name); err != nil {
			return err
		}
	}
	for _, key := range ingest.Subjects {
		if _, err := tx.ExecContext(ctx, `
			INSERT INTO github_subject (repository_id, kind, subject_key, generation) VALUES ($1, $2, $3, 0)
			ON CONFLICT DO NOTHING`, key.RepositoryID, key.Kind, key.Key); err != nil {
			return err
		}
		if ingest.HeadSHA != nil {
			if _, err := AddRevisionTx(ctx, tx, key, *ingest.HeadSHA); err != nil {
				return err
			}
		}
	}
	if err := invalidateChangedSubjects(ctx, tx, ingest); err != nil {
		return err
	}
	commitNormalized := false
	prNormalized := false
	var prNormalizedAction *string
	if ingest.Review != nil {
		if ingest.Repository == nil || ingest.Event != string(githubmodel.EventPullRequestReview) {
			return errors.New("a normalized review delivery needs its repository and pull_request_review event")
		}
		if ingest.Review.PullRequestNumber <= 0 {
			return model.Invalid("a normalized review delivery needs a positive pull request number")
		}
		reviewObservation := ingest.Review.Review
		if reviewObservation.Action == nil {
			reviewObservation.Action = ingest.Action
		}
		result, err := observeGitHubPRReview(ctx, tx, ingest.AppID, ingest.InstallationID, ingest.Repository.ID,
			ingest.Review.PullRequestNumber, reviewObservation, at, position)
		if err != nil {
			return err
		}
		if result.changed {
			if err := invalidateGitHubReviewForPullRequest(ctx, tx, ingest.Repository.ID,
				ingest.Review.PullRequestNumber); err != nil {
				return err
			}
		}
		if ingest.Action == nil || *ingest.Action == "submitted" || *ingest.Action == "dismissed" {
			prNormalized, prNormalizedAction = result.coverage(ingest.Action)
		}
	}
	if ingest.Lifecycle != nil {
		if ingest.Repository == nil || ingest.Event != string(githubmodel.EventPullRequest) {
			return errors.New("a normalized lifecycle delivery needs its repository and pull_request event")
		}
		if ingest.Lifecycle.PullRequestNumber <= 0 {
			return model.Invalid("a normalized lifecycle delivery needs a positive pull request number")
		}
		lifecycle := *ingest.Lifecycle
		if lifecycle.Action == nil {
			lifecycle.Action = ingest.Action
		}
		result, err := observeGitHubPRLifecycle(ctx, tx, ingest.AppID, ingest.InstallationID,
			ingest.Repository.ID, lifecycle, at, position)
		if err != nil {
			return err
		}
		prNormalized, prNormalizedAction = result.coverage(ingest.Action)
	}
	if run := ingest.CheckRun; run != nil {
		if ingest.Repository == nil {
			return errors.New("a normalized check-run delivery needs its repository")
		}
		if run.RepositoryID == 0 {
			run.RepositoryID = ingest.Repository.ID
		}
		changed, err := observeGitHubCheckRun(ctx, tx, ingest.AppID, ingest.InstallationID, *run, at, position)
		if err != nil {
			return err
		}
		commitNormalized = true
		if changed {
			if err := invalidateGitHubCommitForRevision(ctx, tx, ingest.AppID, run.RepositoryID, run.HeadSHA, githubmodel.EventCheckRun); err != nil {
				return err
			}
		}
	}
	if status := ingest.CommitStatus; status != nil {
		if ingest.Repository == nil {
			return errors.New("a normalized commit-status delivery needs its repository")
		}
		if status.RepositoryID == 0 {
			status.RepositoryID = ingest.Repository.ID
		}
		changed, err := observeGitHubCommitStatus(ctx, tx, ingest.AppID, ingest.InstallationID, *status, at, position)
		if err != nil {
			return err
		}
		commitNormalized = true
		if changed {
			if err := invalidateGitHubCommitForRevision(ctx, tx, ingest.AppID, status.RepositoryID, status.SHA, githubmodel.EventStatus); err != nil {
				return err
			}
		}
	}
	var covered *time.Time
	switch githubmodel.EventName(ingest.Event) {
	case githubmodel.EventIssueComment, githubmodel.EventPullRequestReviewComment:
		var err error
		covered, err = recordCommentWebhook(ctx, tx, ingest)
		if err != nil {
			return err
		}
	}
	if _, err := tx.ExecContext(ctx, `
        UPDATE github_delivery SET head_sha = $2, commit_normalized = $3, pr_normalized = $4, pr_normalized_action = $5,
            comment_covered_through = $6
        WHERE position = $1`, position, ingest.HeadSHA, commitNormalized, prNormalized, prNormalizedAction, covered); err != nil {
		return err
	}
	for _, key := range ingest.Subjects {
		if _, err := tx.ExecContext(ctx, `
			INSERT INTO github_delivery_subject (delivery_position, repository_id, kind, subject_key) VALUES ($1, $2, $3, $4)
			ON CONFLICT DO NOTHING`, position, key.RepositoryID, key.Kind, key.Key); err != nil {
			return err
		}
	}
	return nil
}

// invalidateInstallation moves on the generation of an installation and of everything validated or refreshed
// under it, and drops the leases on them, so that a refresh in flight records nothing.
func invalidateInstallation(ctx context.Context, tx transaction.Tx, appID, installationID int64) error {
	if _, err := tx.ExecContext(ctx,
		`INSERT INTO github_installation (app_id, installation_id, generation) VALUES ($1, $2, 1)
		ON CONFLICT (app_id, installation_id) DO UPDATE SET generation = github_installation.generation + 1`,
		appID, installationID); err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `
		UPDATE github_subject SET generation = generation + 1, last_success_at = NULL, claim = NULL, claim_until = NULL
		WHERE repository_id IN (
			SELECT repository_id FROM github_repository_access WHERE app_id = $1 AND installation_id = $2)`,
		appID, installationID); err != nil {
		return err
	}
	_, err := tx.ExecContext(ctx, `
		UPDATE github_repository_access
		SET generation = generation + 1, valid_until = NULL, claim = NULL, claim_until = NULL
		WHERE app_id = $1 AND installation_id = $2`, appID, installationID)
	if err != nil {
		return err
	}
	for _, table := range []string{commitRefresh.Name, reviewRefresh.Name} {
		if _, err := tx.ExecContext(ctx, `UPDATE `+table+` SET generation = generation + 1, last_success_at = NULL,
			next_attempt = CASE WHEN error IS NOT NULL THEN next_attempt END, claim = NULL, claim_until = NULL
			WHERE app_id = $1 AND installation_id = $2`, appID, installationID); err != nil {
			return err
		}
	}
	// Force a fresh read under the next valid grant, but keep the incremental
	// cursor. Resetting it would replay older versions after retention expires.
	_, err = tx.ExecContext(ctx, `UPDATE github_comment_refresh SET generation = generation + 1,
		next_attempt = CASE WHEN error IS NOT NULL THEN next_attempt ELSE now() END,
		claim = NULL, claim_until = NULL WHERE app_id = $1 AND installation_id = $2`, appID, installationID)
	return err
}
