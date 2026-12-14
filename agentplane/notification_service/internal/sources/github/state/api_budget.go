package state

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"
)

// APIRequestDecision separates local pacing from a block signalled by GitHub.
type APIRequestDecision string

const (
	APIAdmitted      APIRequestDecision = "admitted"
	APILocalPacing   APIRequestDecision = "local_pacing"
	APIGitHubBackoff APIRequestDecision = "github_backoff"
)

// TakeAPIRequest charges one HTTP request against a shared pacing budget. The request
// clock advances by one request's worth of time for each charge. A fresh operation needs
// at least one request's credit. A continuation may use future credit so a collection
// larger than the burst can finish. GitHub's own backoff applies to both.
func (g *State) TakeAPIRequest(ctx context.Context, appID, installationID int64, spacing time.Duration, burst int, continuation bool) (APIRequestDecision, error) {
	var charged time.Time
	credit := spacing * time.Duration(burst-1)
	err := g.db.QueryRowContext(ctx, `
        INSERT INTO github_pr_api_budget AS budget (app_id, installation_id, request_clock)
        VALUES ($1, $2, clock_timestamp() + make_interval(secs => $3))
        ON CONFLICT (app_id, installation_id) DO UPDATE
        SET request_clock = greatest(budget.request_clock, clock_timestamp()) + make_interval(secs => $3)
        WHERE (budget.blocked_until IS NULL OR budget.blocked_until <= clock_timestamp())
          AND ($5 OR budget.request_clock IS NULL OR budget.request_clock <= clock_timestamp() + make_interval(secs => $4))
        RETURNING request_clock`, appID, installationID, spacing.Seconds(), credit.Seconds(), continuation).Scan(&charged)
	if !errors.Is(err, sql.ErrNoRows) {
		if err != nil {
			return "", fmt.Errorf("charge GitHub PR API budget: %w", err)
		}
		return APIAdmitted, nil
	}

	// Classify the same snapshot that supplies the retry deadline. GitHub's
	// explicit block takes precedence when both limits apply.
	var retryAt time.Time
	var blocked bool
	err = g.db.QueryRowContext(ctx, `
        SELECT greatest(blocked_until, CASE WHEN NOT $4 THEN request_clock - make_interval(secs => $3) END, clock_timestamp()),
               coalesce(blocked_until > clock_timestamp(), false)
        FROM github_pr_api_budget WHERE app_id = $1 AND installation_id = $2`,
		appID, installationID, credit.Seconds(), continuation).Scan(&retryAt, &blocked)
	if err != nil {
		return "", fmt.Errorf("read GitHub PR API budget deadline: %w", err)
	}
	decision := APILocalPacing
	if blocked {
		decision = APIGitHubBackoff
	}
	return decision, &RefreshDeferredError{Until: retryAt.UTC()}
}

// BlockAPIRequests remembers a provider deadline across replicas, permission profiles and restarts.
// Installation zero is the separate App-authenticated bucket.
func (g *State) BlockAPIRequests(ctx context.Context, appID, installationID int64, until time.Time) error {
	_, err := g.db.ExecContext(ctx, `
        INSERT INTO github_pr_api_budget AS budget (app_id, installation_id, blocked_until)
        VALUES ($1, $2, $3)
        ON CONFLICT (app_id, installation_id) DO UPDATE
        SET blocked_until = greatest(budget.blocked_until, EXCLUDED.blocked_until)`, appID, installationID, until)
	if err != nil {
		return fmt.Errorf("record GitHub PR API backoff: %w", err)
	}
	return nil
}

// Release frees a refresh lease whose API request was postponed, without recording a provider failure.
func (g *State) Release(ctx context.Context, held RefreshLease) error {
	table, _ := held.Key.refresh()
	return table.Release(ctx, g.db, held.held)
}
