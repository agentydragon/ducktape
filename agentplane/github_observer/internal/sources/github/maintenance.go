package github

import (
	"context"
	"database/sql"
	"log/slog"
	"time"

	"github.com/agentydragon/ducktape/agentplane/github_observer/migrations"

	"github.com/agentydragon/ducktape/agentplane/github_observer/internal/durations"
	"github.com/agentydragon/ducktape/agentplane/github_observer/internal/sources/github/publication/fanout"

	"github.com/agentydragon/ducktape/agentplane/github_observer/observerconfig"
)

// Maintenance expires GitHub's optional webhook bodies, cached receipts and observations. It makes no GitHub API
// calls, and runs even when the GitHub source is disabled. Published mailbox content has its own lifetime.
type Maintenance struct {
	Fanout *fanout.Coordinator
	// Retention reads the GitHub block's retention settings only; an absent block takes their defaults.
	Retention *observerconfig.GitHub
	// Provider is nil when only retention runs.
	Provider *Provider
}

// Cleanup restores missing source schedules and expires one page of GitHub state.
func (m Maintenance) Cleanup(ctx context.Context) error {
	now := time.Now()
	if p := m.Provider; p != nil {
		if err := m.Fanout.ScheduleIdleBranches(ctx, now.Add(-p.state.Freshness())); err != nil {
			return err
		}
		if err := m.Fanout.ScheduleIdlePullRequests(ctx, p.appID, p.prRepairInterval); err != nil {
			return err
		}
	}
	if !durations.RawBodiesKeptIndefinitely(m.Retention) {
		cutoff := now.Add(-durations.RawBodyRetention(m.Retention))
		if err := m.Fanout.CleanupPayloads(ctx, cutoff); err != nil {
			return err
		}
	}
	if !durations.FactsKeptIndefinitely(m.Retention) {
		return m.Fanout.Cleanup(ctx, now.Add(-durations.FactRetention(m.Retention)))
	}
	return nil
}

func (m Maintenance) Run(ctx context.Context, migrationDB *sql.DB) error {
	timer := time.NewTimer(0)
	defer timer.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-timer.C:
		}
		delay := time.Minute
		if err := migrations.DrainOverlap(ctx, migrationDB); err != nil && ctx.Err() == nil {
			slog.WarnContext(ctx, "GitHub delivery overlap conversion failed", "error", err)
		}
		if err := m.Cleanup(ctx); err != nil {
			if ctx.Err() != nil {
				return nil
			}
			slog.WarnContext(ctx, "GitHub maintenance unavailable; retrying", "error", err)
			delay = 5 * time.Second
		}
		timer.Reset(delay)
	}
}
