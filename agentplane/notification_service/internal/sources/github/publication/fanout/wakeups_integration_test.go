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

func TestSharedGitHubChangesWakeOnlyAffectedSessionWatches(t *testing.T) {
	first := newGitHubFixture(t)
	other := newGitHubFixtureAt(t, first.databaseURL)
	sub := first.follow(t, first.source(githubmodel.PullRequestSubject{Number: 7}), "first")
	other.follow(t, other.source(githubmodel.PullRequestSubject{Number: 7}), "other")
	observe := testwakeups.ObserveKeys(t, first.db, first.databaseURL, wakeup.SubscriptionChannel, first.sessionID, other.sessionID)
	for name, update := range map[string]func(){
		"repository access": func() {
			postgres.Exec(t, first.db, `UPDATE github_repository_access SET checked_at=now() WHERE app_id=$1 AND installation_id=$2 AND repository_id=$3`, first.app, first.installation, first.repository)
		},
		"subject": func() {
			postgres.Exec(t, first.db, `UPDATE github_subject SET last_success_at=now() WHERE repository_id=$1 AND kind=$2 AND subject_key=$3`, sub.Subject.RepositoryID, sub.Subject.Kind, sub.Subject.Key)
		},
	} {
		woken := observe(update)
		if !woken[first.sessionID] || woken[other.sessionID] {
			t.Errorf("%s: affected Session woke = %v, unrelated Session woke = %v", name, woken[first.sessionID], woken[other.sessionID])
		}
	}
}

func TestIdleRepairWakesWorkersOnlyForNewDeadlines(t *testing.T) {
	g := newGitHubFixture(t)
	branch := g.follow(t, g.source(githubmodel.BranchSubject{Name: "devel"}), "branch")
	pr := g.follow(t, g.source(githubmodel.PullRequestSubject{Number: 7}), "pr")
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

func TestAccessWatchIgnoresLegacyForkAssociations(t *testing.T) {
	g := newGitHubFixture(t)
	pr := g.follow(t, g.source(githubmodel.PullRequestSubject{Number: 7}), "pr")
	fork := g.fork(42)
	grant := g.grant(t, g.installation+1, fork)
	g.legacyForkRevision(t, pr.Subject, fork, commitA)
	// A separate subscription follows the contributor repository directly.
	other := g
	other.repository, other.installation = fork.ID, grant.InstallationID
	source := other.source(githubmodel.CommitSubject{SHA: commitA})
	source.Repository = fork.Name
	direct := other.followIn(t, "direct", source, "commit")
	observe := testwakeups.ObserveKeys(t, g.db, g.databaseURL, wakeup.SubscriptionChannel, pr.SessionID, direct.SessionID)
	for _, query := range []string{
		`UPDATE github_repository_access SET checked_at = now() WHERE app_id = $1 AND installation_id = $2`,
		`UPDATE github_installation SET generation = generation + 1 WHERE app_id = $1 AND installation_id = $2`,
	} {
		woken := observe(func() { postgres.Exec(t, g.db, query, g.app, grant.InstallationID) })
		if woken[pr.SessionID] || !woken[direct.SessionID] {
			t.Errorf("%s woke %v, want only the direct subscription", query, woken)
		}
	}
}
