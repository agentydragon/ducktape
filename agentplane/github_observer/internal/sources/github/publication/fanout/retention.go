package fanout

import (
	"context"
	"time"

	githubstate "github.com/agentydragon/ducktape/agentplane/github_observer/internal/sources/github/state" // Distinguishes GitHub persistence from local state values.
	"github.com/agentydragon/ducktape/agentplane/github_observer/internal/transaction"
)

const retentionPageSize = 1000

// CleanupPayloads changes only the optional body. Matching reads the fact and redelivery reads the digest.
// Row locks serialize with receipt deletion and let other cleaners skip our batch without blocking ingress.
func (c *Coordinator) CleanupPayloads(ctx context.Context, cutoff time.Time) error {
	return c.runner.RunNamed(ctx, transaction.OperationCleanupPayloads, func(tx transaction.Tx) error {
		_, err := tx.ExecContext(ctx, `
			WITH expired AS (
				SELECT position FROM github_delivery
				WHERE received_at < $1 AND (payload IS NOT NULL OR raw_body IS NOT NULL)
				ORDER BY received_at, position LIMIT $2
				FOR UPDATE SKIP LOCKED
			)
			UPDATE github_delivery d SET payload = NULL, raw_body = NULL FROM expired e WHERE d.position = e.position`, cutoff, retentionPageSize)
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
				ORDER BY received_at, position LIMIT $2
			)`, cutoff, retentionPageSize); err != nil {
			return err
		}
		// Each event log has its own sequence and its own page.
		for _, table := range []string{"github_mergeability_event", "github_commit_event", "github_pr_state_event", "github_comment_event"} {
			if _, err := tx.ExecContext(ctx, `DELETE FROM `+table+` WHERE sequence IN (
				SELECT sequence FROM `+table+` WHERE created_at < $1 ORDER BY created_at, sequence LIMIT $2
			)`, cutoff, retentionPageSize); err != nil {
				return err
			}
		}
		// One event can have many followers. Page orphaned checkpoints separately
		// after deleting events. Any eligible page is safe, so avoid sorting the backlog.
		if _, err := tx.ExecContext(ctx, `DELETE FROM github_subscription_observation
			WHERE (subscription_id, event, sequence) IN (
				SELECT g.subscription_id, g.event, g.sequence FROM github_subscription_observation g
				WHERE g.created_at < $1
				AND NOT EXISTS (SELECT 1 FROM github_commit_event e WHERE e.event = g.event AND e.sequence = g.sequence)
				AND NOT EXISTS (SELECT 1 FROM github_pr_state_event e WHERE e.event = g.event AND e.sequence = g.sequence)
				AND NOT EXISTS (SELECT 1 FROM github_comment_event e WHERE e.event = g.event AND e.sequence = g.sequence)
				LIMIT $2
			)`, cutoff, retentionPageSize); err != nil {
			return err
		}
		// Old heads cease to be current snapshots once no live PR subscription follows them.
		// Keep the active head's deduplication facts even when its checks have not changed recently.
		_, err := tx.ExecContext(ctx, `DELETE FROM github_commit_current WHERE
			(app_id, installation_id, repository_id, head_sha, event, entity_key) IN (
				SELECT c.app_id, c.installation_id, c.repository_id, c.head_sha, c.event, c.entity_key
				FROM github_commit_current c WHERE c.observed_at < $1
				AND NOT EXISTS (
					SELECT 1 FROM subscription s JOIN github_pull_request p
						ON p.repository_id = s.github_repository_id AND p.number::text = s.github_subject_key
					WHERE s.github_app_id = c.app_id AND s.github_subject_kind = 'pull_request'
						AND s.expires_at > now() AND p.head_sha = c.head_sha
						AND s.github_repository_id = c.repository_id AND s.github_installation_id = c.installation_id)
				ORDER BY c.app_id, c.installation_id, c.repository_id, c.head_sha, c.event, c.entity_key LIMIT $2
			)`, cutoff, retentionPageSize)
		return err
	})
}
