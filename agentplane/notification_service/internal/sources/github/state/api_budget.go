package state

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/agentydragon/ducktape/agentplane/protosettings"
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
	return decision, &RefreshDeferredError{Until: retryAt.UTC(), budgetInstallation: &installationID}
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

type apiWaits struct {
	installation sql.NullTime
	app          sql.NullTime
}

func apiWaitColumn(installationID int64) string {
	if installationID == 0 {
		return "app_api_wait_since"
	}
	return "api_wait_since"
}

// ReleaseDeferred starts the wait on the same write that releases the claim, and returns the deferral to report.
// For a budget denial that is the budget's next slot plus retry's delay for the wait so far: every denial in one
// instant gets the same next slot, so without that spread the turned-away refreshes wake together, one is admitted
// and the rest are turned away again. The wait lives on the shared row (api_wait_since), so the delay is a function
// of it rather than of a retry loop. Repeated denials keep
// the first timestamp, even across replicas. During a rolling upgrade an older writer can complete a refresh
// without clearing it.
func (g *State) ReleaseDeferred(ctx context.Context, held RefreshLease, deferred *RefreshDeferredError, retry protosettings.Backoff) (*RefreshDeferredError, error) {
	if deferred.budgetInstallation == nil {
		table, _ := held.Key.refresh()
		return deferred, table.Release(ctx, g.db, held.held)
	}
	table, where, args := refreshWhere(held.Key)
	column := apiWaitColumn(*deferred.budgetInstallation)
	query := fmt.Sprintf(`UPDATE %[1]s SET claim = NULL, claim_until = least(claim_until, clock_timestamp()),
		%[2]s = CASE WHEN %[2]s IS NULL OR %[2]s <= last_success_at THEN clock_timestamp() ELSE %[2]s END
		WHERE %[3]s AND claim = $%[4]d
		RETURNING extract(epoch FROM clock_timestamp() - %[2]s)`, table, column, where, len(args)+1)
	var waitedSeconds float64
	err := g.db.QueryRowContext(ctx, query, append(args, held.held.Holder)...).Scan(&waitedSeconds)
	if errors.Is(err, sql.ErrNoRows) {
		// The claim was taken over; its holder owns the wait.
		waitedSeconds = 0
	} else if err != nil {
		return nil, err
	}
	return &RefreshDeferredError{
		Until:              deferred.Until.Add(retry.AfterWait(time.Duration(waitedSeconds * float64(time.Second)))),
		budgetInstallation: deferred.budgetInstallation,
	}, nil
}

// FinishAPIWait consumes the first deferral once, only if this lease still owns
// it. The normal path without a previous denial needs no extra database call.
func (g *State) FinishAPIWait(ctx context.Context, held RefreshLease, installationID int64) (time.Duration, error) {
	since := held.waits.installation
	if installationID == 0 {
		since = held.waits.app
	}
	if !since.Valid {
		return 0, nil
	}
	table, where, args := refreshWhere(held.Key)
	column := apiWaitColumn(installationID)
	query := fmt.Sprintf(`UPDATE %[1]s SET %[2]s = NULL WHERE %[3]s AND claim = $%[4]d
		AND claim_until > clock_timestamp() AND %[2]s = $%[5]d
		AND (last_success_at IS NULL OR last_success_at < %[2]s)
		RETURNING statement_timestamp()`, table, column, where, len(args)+1, len(args)+2)
	var admitted time.Time
	err := g.db.QueryRowContext(ctx, query, append(args, held.held.Holder, since.Time)...).Scan(&admitted)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	return admitted.Sub(since.Time), nil
}

// PRAPIBudgetLag is how far the App's furthest installation budget clock runs ahead of now, zero when none does.
func (g *State) PRAPIBudgetLag(ctx context.Context, appID int64) (time.Duration, error) {
	var seconds float64
	err := g.db.QueryRowContext(ctx, `
		SELECT greatest(0, coalesce(extract(epoch FROM max(request_clock) - clock_timestamp()), 0))
		FROM github_pr_api_budget WHERE app_id = $1`, appID).Scan(&seconds)
	return time.Duration(seconds * float64(time.Second)), err
}
