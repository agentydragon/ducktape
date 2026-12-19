package fanout

import (
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/testing/postgres"
	testwakeups "github.com/agentydragon/ducktape/agentplane/testing/wakeups"

	githubmodel "github.com/agentydragon/ducktape/agentplane/notification_service/internal/sources/github/model" // Distinguishes GitHub-owned types from common notification model types.
	"github.com/agentydragon/ducktape/agentplane/notification_service/internal/wakeup"
)

const awaitBound = 30 * time.Second

func observeFanoutWakeups(t *testing.T, g githubFixture) func(name string, want bool, step func()) {
	t.Helper()
	observe := testwakeups.Observe(t, g.db, g.databaseURL, wakeup.WorkChannel)
	return func(name string, want bool, step func()) {
		t.Helper()
		if got := observe(step)[wakeup.WorkChannel]; got != want {
			t.Errorf("%s woke workers = %v, want %v", name, got, want)
		}
	}
}

func TestIdleRepairWakesWorkersOnlyForNewDeadlines(t *testing.T) {
	g := newGitHubFixture(t)
	branch := g.follow(t, g.source(githubmodel.BranchSubject{Name: "devel"}))
	pr := g.follow(t, g.source(githubmodel.PullRequestSubject{Number: 7}))
	postgres.Exec(t, g.db, "UPDATE subscription SET next_attempt = NULL WHERE id IN ($1, $2)", branch.ID, pr.ID)
	check := observeFanoutWakeups(t, g)
	branches := func() {
		if err := g.coordinator.ScheduleIdleBranches(t.Context(), time.Now()); err != nil {
			t.Fatal(err)
		}
	}
	pulls := func() {
		if err := g.coordinator.ScheduleIdlePullRequests(t.Context(), g.app, time.Minute); err != nil {
			t.Fatal(err)
		}
	}
	check("idle branch", true, branches)
	check("already scheduled branch", false, branches)
	check("idle PR", true, pulls)
	check("already scheduled PR", false, pulls)
}
