package fanout

import (
	"context"
	"fmt"
	"log/slog"
	"slices"
	"time"

	githubmodel "github.com/agentydragon/ducktape/agentplane/notification_service/internal/sources/github/model"
	"github.com/agentydragon/ducktape/agentplane/notification_service/internal/sources/github/publication"
	githubstate "github.com/agentydragon/ducktape/agentplane/notification_service/internal/sources/github/state" // Distinguishes GitHub persistence from local state values.
	"github.com/agentydragon/ducktape/agentplane/notification_service/internal/transaction"
	"github.com/agentydragon/ducktape/agentplane/notification_service/internal/wakeup"
	"github.com/agentydragon/ducktape/agentplane/postgres"
)

// CatchUp revisits existing followers when rolling back to broad scheduling. Page by ID so
// a worker finishing early cannot cause us to revisit the same subscription indefinitely.
func (c *Coordinator) CatchUp(ctx context.Context, appID int64) error {
	var after string
	for {
		var last string
		err := c.runner.Run(ctx, func(tx transaction.Tx) error {
			if err := githubstate.Lock(ctx, tx); err != nil {
				return err
			}
			if err := tx.QueryRowContext(ctx, `
				WITH batch AS (
					SELECT id FROM subscription WHERE github_app_id = $1 AND NOT cancelled
						AND expires_at > now() AND error IS NULL
						AND (id > nullif($2, '')::uuid OR $2 = '')
						AND (claim IS NOT NULL OR next_attempt IS NULL OR next_attempt > now())
					ORDER BY id LIMIT 100 FOR UPDATE
				), updated AS (
					UPDATE subscription s SET next_attempt = least(next_attempt, now()), generation = generation + 1,
						github_shadow_candidate = NULL FROM batch WHERE s.id = batch.id RETURNING s.id
				)
				SELECT coalesce((SELECT id::text FROM updated ORDER BY id DESC LIMIT 1), '')`, appID, after).Scan(&last); err != nil || last == "" {
				return err
			}
			return postgres.Notify(ctx, tx, wakeup.WorkChannel, "")
		})
		if err != nil || last == "" {
			return err
		}
		after = last
	}
}

// Receive commits a deduplicated receipt. Inline writers also publish here
// until the deployment has rolled out support for durable receipt processing.
func (c *Coordinator) Receive(ctx context.Context, ingest githubstate.Ingest, async bool) (bool, error) {
	var created, enqueued bool
	err := c.runner.RunNamed(ctx, transaction.OperationIngest, func(tx transaction.Tx) error {
		// Source facts commit under the GitHub lock before generic subscriptions are woken.
		started := time.Now()
		newDelivery, queued, err := githubstate.ReceiveTx(ctx, tx, ingest, async)
		tx.Phase(ctx, transaction.PhaseReceipt, time.Since(started))
		if err != nil || !newDelivery {
			return err
		}
		created, enqueued = true, queued
		if queued {
			return postgres.Notify(ctx, tx, wakeup.GitHubReceiptChannel, "")
		}
		return c.publication.Publish(ctx, tx, ingest.AppID, deliveryChanges(ingest))
	})
	outcome := transaction.ReceiptStorageNew
	if err != nil {
		outcome = transaction.ReceiptStorageError
	} else if !created {
		outcome = transaction.ReceiptStorageDuplicate
	} else if enqueued && c.receiptMetrics != nil {
		c.receiptMetrics.enqueued.Add(context.WithoutCancel(ctx), 1)
	}
	transaction.RecordReceiptStorage(ctx, githubEventFamily(ingest.Event), outcome)
	return created && err == nil, err
}

func (c *Coordinator) applyNext(ctx context.Context) (bool, error) {
	var applied bool
	err := c.runner.RunNamed(ctx, transaction.OperationApplyReceipt, func(tx transaction.Tx) error {
		d, err := githubstate.ApplyNextTx(ctx, tx)
		if err != nil || d == nil {
			return err
		}
		applied = true
		return c.publication.Publish(ctx, tx, d.AppID, deliveryChanges(*d))
	})
	if c.receiptMetrics != nil {
		switch {
		case err == nil && applied:
			c.receiptMetrics.applied.Add(context.WithoutCancel(ctx), 1)
		case err != nil && ctx.Err() == nil:
			c.receiptMetrics.failures.Add(context.WithoutCancel(ctx), 1)
		}
	}
	return applied && err == nil, err
}

// RunReceipts starts after LISTEN subscription. Startup, reconnect and coalesced
// notifications all drain the durable queue to empty. Back off even under new traffic.
func (c *Coordinator) RunReceipts(ctx context.Context, signals <-chan struct{}) error {
	for ctx.Err() == nil {
		applied, err := c.applyNext(ctx)
		if err != nil {
			if ctx.Err() != nil {
				return nil
			}
			slog.WarnContext(ctx, "GitHub receipt processing failed, retrying", "error_type", fmt.Sprintf("%T", err))
			select {
			case <-ctx.Done():
				return nil
			case <-time.After(5 * time.Second):
			}
		} else if !applied {
			select {
			case <-ctx.Done():
				return nil
			case <-signals:
			}
		}
	}
	return nil
}

func githubEventFamily(event string) transaction.EventFamily {
	switch githubmodel.EventName(event) {
	case githubmodel.EventPullRequest, githubmodel.EventPullRequestReview,
		githubmodel.EventPullRequestReviewComment, githubmodel.EventMergeabilityChanged:
		return transaction.EventFamilyPullRequest
	case githubmodel.EventPush, githubmodel.EventCreate, githubmodel.EventDelete:
		return transaction.EventFamilyPush
	case githubmodel.EventIssues:
		return transaction.EventFamilyIssue
	case githubmodel.EventIssueComment:
		return transaction.EventFamilyOther
	case githubmodel.EventCheckRun, githubmodel.EventCheckSuite, githubmodel.EventStatus,
		githubmodel.EventWorkflowRun, githubmodel.EventWorkflowJob:
		return transaction.EventFamilyCI
	case "installation", "installation_repositories", "repository":
		return transaction.EventFamilyOther
	default:
		return transaction.EventFamilyUnknown
	}
}

func deliveryChanges(ingest githubstate.Ingest) publication.Changes {
	changes := publication.Changes{All: ingest.Event == "installation" || ingest.Event == "installation_repositories"}
	for _, key := range ingest.Subjects {
		subject := publication.Subject(key)
		changes.Subjects = append(changes.Subjects, subject)
		if key.Kind == "branch" && (ingest.Event == "push" || ingest.Event == "create" || ingest.Event == "delete") {
			changes.Bases = append(changes.Bases, subject)
		}
	}
	if ingest.Repository != nil && ingest.HeadSHA != nil && slices.Contains(githubmodel.CIEvents(), githubmodel.EventName(ingest.Event)) {
		changes.Revisions = []publication.Revision{{RepositoryID: ingest.Repository.ID, SHA: *ingest.HeadSHA}}
	}
	return changes
}

// CleanupPayloads changes only the optional body. Matching reads the fact and redelivery reads the digest.
// Row locks serialize with receipt deletion and let other cleaners skip our batch without blocking ingress.
func (c *Coordinator) CleanupPayloads(ctx context.Context, cutoff time.Time) error {
	return c.runner.RunNamed(ctx, transaction.OperationCleanupPayloads, func(tx transaction.Tx) error {
		_, err := tx.ExecContext(ctx, `
			WITH expired AS (
				SELECT position FROM github_delivery
				WHERE received_at < $1 AND payload IS NOT NULL
				ORDER BY received_at, position LIMIT 1000
				FOR UPDATE SKIP LOCKED
			)
			UPDATE github_delivery d SET payload = NULL FROM expired e WHERE d.position = e.position`, cutoff)
		return err
	})
}

// Cleanup deletes bounded batches of raw receipts, generated events and obsolete commit facts
// older than cutoff.
// Expired transition rows are removed even if no mailbox consumed them. Mailbox entries and current pull-request
// snapshots have independent lifetimes. The GitHub lock serializes this with ingestion and recording.
func (c *Coordinator) Cleanup(ctx context.Context, cutoff time.Time) error {
	return c.runner.RunNamed(ctx, transaction.OperationCleanup, func(tx transaction.Tx) error {
		if err := githubstate.Lock(ctx, tx); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `
			DELETE FROM github_delivery WHERE position IN (
				SELECT position FROM github_delivery WHERE received_at < $1
                AND NOT EXISTS (SELECT 1 FROM github_delivery_work WHERE delivery_position = github_delivery.position)
				ORDER BY received_at, position LIMIT 1000
			)`, cutoff); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, `
			DELETE FROM github_mergeability_event WHERE sequence IN (
				SELECT sequence FROM github_mergeability_event WHERE created_at < $1
				ORDER BY created_at, sequence LIMIT 1000
			)`, cutoff)
		if err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, `DELETE FROM github_commit_event WHERE sequence IN (
			SELECT sequence FROM github_commit_event WHERE created_at < $1 ORDER BY created_at, sequence LIMIT 1000
		)`, cutoff)
		if err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, `DELETE FROM github_pr_state_event WHERE sequence IN (
			SELECT sequence FROM github_pr_state_event WHERE created_at < $1 ORDER BY created_at, sequence LIMIT 1000
		)`, cutoff)
		if err != nil {
			return err
		}
		// A checkpoint outlives the observation it names, so one is dropped only once that observation is gone.
		_, err = tx.ExecContext(ctx, `DELETE FROM github_subscription_observation g WHERE g.created_at < $1
			AND NOT EXISTS (SELECT 1 FROM github_commit_event e WHERE e.event = g.event AND e.sequence = g.sequence)
			AND NOT EXISTS (SELECT 1 FROM github_pr_state_event e WHERE e.event = g.event AND e.sequence = g.sequence)`, cutoff)
		if err != nil {
			return err
		}
		// Old heads cease to be current snapshots once no live PR subscription follows them.
		// Keep the active head's deduplication facts even when its checks have not changed recently.
		_, err = tx.ExecContext(ctx, `DELETE FROM github_commit_current WHERE
			(app_id, installation_id, repository_id, head_sha, event, entity_key) IN (
				SELECT c.app_id, c.installation_id, c.repository_id, c.head_sha, c.event, c.entity_key
				FROM github_commit_current c WHERE (c.payload->>'observedAt')::timestamptz < $1
				AND NOT EXISTS (
					SELECT 1 FROM subscription s JOIN github_pull_request p
						ON p.repository_id = s.github_repository_id AND p.number::text = s.github_subject_key
					JOIN github_subject_revision r ON r.repository_id = p.repository_id
						AND r.kind = 'pull_request' AND r.subject_key = p.number::text
					WHERE s.github_app_id = c.app_id AND s.github_subject_kind = 'pull_request'
						AND NOT s.cancelled AND s.expires_at > now() AND p.head_sha = c.head_sha
						AND r.head_repository_id = c.repository_id AND r.sha = c.head_sha)
				ORDER BY c.app_id, c.installation_id, c.repository_id, c.head_sha, c.event, c.entity_key LIMIT 1000
			)`, cutoff)
		return err
	})
}
