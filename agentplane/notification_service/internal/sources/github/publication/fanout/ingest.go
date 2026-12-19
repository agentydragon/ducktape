package fanout

import (
	"context"
	"fmt"
	"log/slog"
	"time"

	"github.com/agentydragon/ducktape/agentplane/notification_service/internal/sources/github/facts"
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
					SELECT id FROM subscription WHERE github_app_id = $1
						AND expires_at > now() AND error IS NULL
						AND (id > nullif($2, '')::uuid OR $2 = '')
						AND (claim IS NOT NULL OR next_attempt IS NULL OR next_attempt > now())
					ORDER BY id LIMIT 100 FOR UPDATE
				), updated AS (
					UPDATE subscription s SET next_attempt = least(next_attempt, now()), generation = generation + 1,
						due_reason = CASE WHEN next_attempt IS NULL OR next_attempt > now() THEN 'catch_up' ELSE due_reason END,
						due_reason_at = CASE WHEN next_attempt IS NULL OR next_attempt > now() THEN now() ELSE due_reason_at END,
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
	var receipt *githubstate.QueuedReceipt
	err := c.runner.RunNamed(ctx, transaction.OperationApplyReceipt, func(tx transaction.Tx) error {
		var err error
		receipt, err = githubstate.ApplyNextTx(ctx, tx)
		if err != nil || receipt == nil {
			return err
		}
		return c.publication.Publish(ctx, tx, receipt.Delivery.AppID, deliveryChanges(receipt.Delivery))
	})
	applied := err == nil && receipt != nil
	if c.receiptMetrics != nil {
		switch {
		case applied:
			// Observe once after commit. PostgreSQL and the worker can have slightly different clocks.
			elapsed := max(0, time.Since(receipt.ReceivedAt).Seconds())
			c.receiptMetrics.publication.Record(context.WithoutCancel(ctx), elapsed)
			c.receiptMetrics.applied.Add(context.WithoutCancel(ctx), 1)
		case err != nil && ctx.Err() == nil:
			c.receiptMetrics.failures.Add(context.WithoutCancel(ctx), 1)
		}
	}
	return applied, err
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
	name := githubmodel.EventName(event)
	if name.IsRef() {
		return transaction.EventFamilyPush
	}
	if name.IsCI() {
		return transaction.EventFamilyCI
	}
	if facts.IsInstallationEvent(event) {
		return transaction.EventFamilyOther
	}
	switch name {
	case githubmodel.EventPullRequest, githubmodel.EventPullRequestReview,
		githubmodel.EventPullRequestReviewComment, githubmodel.EventMergeabilityChanged:
		return transaction.EventFamilyPullRequest
	case githubmodel.EventIssues:
		return transaction.EventFamilyIssue
	case githubmodel.EventIssueComment, "repository":
		return transaction.EventFamilyOther
	default:
		return transaction.EventFamilyUnknown
	}
}

func deliveryChanges(ingest githubstate.Ingest) publication.Changes {
	event := githubmodel.EventName(ingest.Event)
	changes := publication.Changes{All: facts.IsInstallationEvent(ingest.Event)}
	if event.IsCI() {
		changes.CIEvent = event
	}
	for _, key := range ingest.Subjects {
		subject := publication.Subject(key)
		changes.Subjects = append(changes.Subjects, subject)
		if key.Kind == "branch" && event.IsRef() {
			changes.Bases = append(changes.Bases, subject)
		}
	}
	if ingest.Repository != nil && ingest.HeadSHA != nil && event.IsCI() {
		changes.Revisions = []publication.Revision{{RepositoryID: ingest.Repository.ID, SHA: *ingest.HeadSHA}}
	}
	return changes
}
