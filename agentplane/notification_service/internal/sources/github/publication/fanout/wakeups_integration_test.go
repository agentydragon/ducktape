package fanout

import (
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/testing/postgres"
	testwakeups "github.com/agentydragon/ducktape/agentplane/testing/wakeups"

	githubmodel "github.com/agentydragon/ducktape/agentplane/notification_service/internal/sources/github/model" // Distinguishes GitHub-owned types from common notification model types.
	"github.com/agentydragon/ducktape/agentplane/notification_service/internal/subscriptionstore"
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
	sub := first.follow(t, first.source(githubmodel.PullRequestSubject{Number: 7}))
	unrelated := other.follow(t, other.source(githubmodel.PullRequestSubject{Number: 7}))
	observe := testwakeups.ObserveKeys(t, first.db, first.databaseURL, wakeup.SubscriptionChannel, subscriptionstore.ProviderKey(sub.ID), subscriptionstore.ProviderKey(unrelated.ID))
	for name, update := range map[string]func(){
		"repository access": func() {
			postgres.Exec(t, first.db, `UPDATE github_repository_access SET checked_at=now() WHERE app_id=$1 AND installation_id=$2 AND repository_id=$3`, first.app, first.installation, first.repository)
		},
		"subject": func() {
			postgres.Exec(t, first.db, `UPDATE github_subject SET last_success_at=now() WHERE repository_id=$1 AND kind=$2 AND subject_key=$3`, sub.Subject.RepositoryID, sub.Subject.Kind, sub.Subject.Key)
		},
	} {
		woken := observe(update)
		if affected, unaffected := woken[subscriptionstore.ProviderKey(sub.ID)], woken[subscriptionstore.ProviderKey(unrelated.ID)]; !affected || unaffected {
			t.Errorf("%s: affected watch woke = %v, unrelated watch woke = %v", name, affected, unaffected)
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

func TestAccessWatchWakesOnlyTheBoundRepository(t *testing.T) {
	g := newGitHubFixture(t)
	pr := g.follow(t, g.source(githubmodel.PullRequestSubject{Number: 7}))
	fork := g.fork(42)
	grant := g.grant(t, g.installation+1, fork)

	// A separate subscription follows the contributor repository directly.
	other := g
	other.repository, other.installation = fork.ID, grant.InstallationID
	source := other.source(githubmodel.CommitSubject{SHA: commitA})
	source.Repository = fork.Name
	direct := other.follow(t, source)
	observe := testwakeups.ObserveKeys(t, g.db, g.databaseURL, wakeup.SubscriptionChannel, subscriptionstore.ProviderKey(pr.ID), subscriptionstore.ProviderKey(direct.ID))
	for _, query := range []string{
		`UPDATE github_repository_access SET checked_at = now() WHERE app_id = $1 AND installation_id = $2`,
		`UPDATE github_installation SET generation = generation + 1 WHERE app_id = $1 AND installation_id = $2`,
	} {
		woken := observe(func() { postgres.Exec(t, g.db, query, g.app, grant.InstallationID) })
		if woken[subscriptionstore.ProviderKey(pr.ID)] || !woken[subscriptionstore.ProviderKey(direct.ID)] {
			t.Errorf("%s woke %v, want only the direct subscription", query, woken)
		}
	}
}
