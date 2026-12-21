package state

import (
	"context"
	"database/sql"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"github.com/agentydragon/ducktape/agentplane/github_observer/internal/transaction"
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
)

var (
	branchObservationCounterOnce sync.Once
	branchObservationCounter     metric.Int64Counter
)

func countBranchObservation(ctx context.Context, seen *bool) {
	branchObservationCounterOnce.Do(func() {
		var err error
		branchObservationCounter, err = otel.Meter("agentplane/github_observer/github").Int64Counter(
			"agentplane_notifications_github_branch_observations_total",
			metric.WithDescription("Committed branch-head observations by webhook visibility at observation time"),
		)
		if err != nil {
			slog.Warn("cannot create branch observation metric", "error", err)
		}
	})
	if branchObservationCounter == nil {
		return
	}
	outcome := "unknown"
	if seen != nil {
		outcome = "not_seen_at_poll"
		if *seen {
			outcome = "seen"
		}
	}
	branchObservationCounter.Add(ctx, 1, metric.WithAttributes(attribute.String("webhook", outcome)))
}

// BranchObservation is a successful GitHub branch read, including a confirmed absent branch.
type BranchObservation struct {
	Found bool
	SHA   string
}

type branchChange struct {
	repository  string
	branch      string
	previous    *string
	head        *string
	webhookSeen *bool
}

func branchLogValue[T any](value *T) any {
	if value == nil {
		return nil
	}
	return *value
}

// observeBranch stores the latest state rather than a history of polls. Version changes on every observed
// transition, including A -> B -> A. The subject refresh lease and GitHub lock serialize these writes.
func observeBranch(ctx context.Context, tx transaction.Tx, subject SubjectKey, access AccessKey, observation BranchObservation, at time.Time) (*branchChange, error) {
	if observation.Found && observation.SHA == "" {
		return nil, fmt.Errorf("a present branch must have a head SHA")
	}
	var previous sql.NullString
	var previousAt sql.NullTime
	var previousCheck sql.NullTime
	var previousRepository sql.NullString
	var previousApp sql.NullInt64
	var repository string
	err := tx.QueryRowContext(ctx, `SELECT r.full_name, b.repository_name, b.app_id, b.head_sha, b.observed_at, b.checked_at
		FROM github_repository r LEFT JOIN github_branch_observation b
		ON b.repository_id = r.repository_id AND b.branch_name = $2 WHERE r.repository_id = $1`,
		subject.RepositoryID, subject.Key).Scan(&repository, &previousRepository, &previousApp, &previous, &previousAt, &previousCheck)
	if err != nil {
		return nil, err
	}
	var head *string
	if observation.Found {
		head = &observation.SHA
	}
	headChanged := previous.Valid != observation.Found || (previous.Valid && previous.String != observation.SHA)
	if previousAt.Valid && previousRepository.String == repository && previousApp.Int64 == access.AppID && !headChanged {
		_, err := tx.ExecContext(ctx, `UPDATE github_branch_observation SET checked_at = $3
			WHERE repository_id = $1 AND branch_name = $2`, subject.RepositoryID, subject.Key, at)
		return nil, err
	}
	var previousHead *string
	if previous.Valid {
		previousHead = &previous.String
	}
	var webhookSeen *bool
	if previousAt.Valid && previousApp.Int64 == access.AppID && headChanged {
		after := observation.SHA
		if !observation.Found {
			after = "0000000000000000000000000000000000000000"
		}
		var seen bool
		if err := tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM github_delivery
			WHERE app_id = $1 AND repository_id = $2 AND installation_id = $3 AND event = 'push'
			AND received_at >= $4 AND github_legacy_projection(fact_json)->>'ref' = $5 AND github_legacy_projection(fact_json)->>'after' = $6)`,
			access.AppID, subject.RepositoryID, access.InstallationID, previousCheck.Time, "refs/heads/"+subject.Key, after).Scan(&seen); err != nil {
			return nil, err
		}
		webhookSeen = &seen
	}
	_, err = tx.ExecContext(ctx, `INSERT INTO github_branch_observation
		(repository_id, app_id, repository_name, branch_name, head_sha, previous_head_sha, observed_at, checked_at, webhook_seen)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $7, $8)
		ON CONFLICT (repository_id, branch_name) DO UPDATE SET
		version = nextval('github_branch_observation_version'), app_id = EXCLUDED.app_id, repository_name = EXCLUDED.repository_name,
		head_sha = EXCLUDED.head_sha,
		previous_head_sha = EXCLUDED.previous_head_sha, observed_at = EXCLUDED.observed_at, checked_at = EXCLUDED.checked_at,
		webhook_seen = EXCLUDED.webhook_seen`, subject.RepositoryID, access.AppID, repository, subject.Key, head, previousHead, at, webhookSeen)
	if err != nil {
		return nil, err
	}
	return &branchChange{repository: repository, branch: subject.Key, previous: previousHead, head: head, webhookSeen: webhookSeen}, nil
}
