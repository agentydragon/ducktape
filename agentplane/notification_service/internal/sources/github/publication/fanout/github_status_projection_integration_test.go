package fanout

import (
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/testing/postgres"

	"github.com/agentydragon/ducktape/agentplane/notification_service/internal/sourceadapter"
	githubmodel "github.com/agentydragon/ducktape/agentplane/notification_service/internal/sources/github/model" // Distinguishes GitHub-owned types from common notification model types.

	"github.com/agentydragon/ducktape/agentplane/notification_service/model"
)

func TestSharedFailuresAreProjectedWithoutBeingCopiedIntoSubscriptions(t *testing.T) {
	g := newGitHubFixture(t)
	source := g.source(githubmodel.PullRequestSubject{Number: 7})
	first, second := g.follow(t, source, "first"), g.follow(t, source, "second")
	lease, err := g.state.Acquire(t.Context(), g.access())
	if err != nil || lease == nil {
		t.Fatalf("lease = %v, %v", lease, err)
	}
	if _, err := g.state.Fail(t.Context(), *lease, model.FailureRateLimited, "limited", time.Minute); err != nil {
		t.Fatal(err)
	}

	listed, err := g.ListSubscriptions(t.Context(), g.owner, nil)
	if err != nil {
		t.Fatal(err)
	}
	if len(listed) != 2 || listed[0].SourceStatus == nil || listed[1].SourceStatus == nil {
		t.Fatalf("listed %+v, want both subscriptions with a GitHub status", listed)
	}
	requireEqual(t, listed[0].SourceStatus, listed[1].SourceStatus)
	if kind := listed[0].SourceStatus.(sourceadapter.GitHubStatus).Status.Access[0].Failure.Kind; kind != model.FailureRateLimited {
		t.Errorf("failure kind = %q, want %q", kind, model.FailureRateLimited)
	}
	for _, subscription := range listed {
		if subscription.Failure != nil || subscription.LastSuccessAt != nil || subscription.RetryAt != nil {
			t.Errorf("subscription %s took on the shared failure: %+v", subscription.ID, subscription)
		}
	}
	for _, sub := range []githubSubscription{first, second} {
		if state := g.subscriptionState(t, sub.ID); state.errorKind.Valid {
			t.Errorf("subscription row %s records error kind %q", sub.ID, state.errorKind.String)
		}
	}
	if got := postgres.Count(t, g.db, `SELECT count(*) FROM github_repository_access WHERE app_id = $1`, g.app); got != 1 {
		t.Errorf("%d access rows, want the one both share", got)
	}
	if entries := g.entries(t, g.sessionID); len(entries) != 0 {
		t.Errorf("entries %+v, want an untouched mailbox", entries)
	}
}

func TestSubscriptionWritesReturnCurrentGitHubStatus(t *testing.T) {
	g := newGitHubFixture(t)
	source := g.source(githubmodel.PullRequestSubject{Number: 7})
	sub := g.follow(t, source, "follow")
	g.validate(t, g.access())
	want := g.get(t, sub.ID).SourceStatus
	renewed := g.renew(t, sub.ID, 1, 30)
	requireEqual(t, renewed.SourceStatus, want)
	replay, err := g.Subscribe(t.Context(), g.owner, g.creation(source, "follow"), sourceadapter.GitHubAuthorization{Access: g.access()})
	if err != nil {
		t.Fatal(err)
	}
	requireEqual(t, replay, renewed)
	cancelled := g.cancel(t, sub.ID)
	requireEqual(t, cancelled.SourceStatus, want)
	requireEqual(t, g.cancel(t, sub.ID), cancelled)
}

func TestRepositoryRenamePreservesSubscriptionSource(t *testing.T) {
	g := newGitHubFixture(t)
	sub := g.follow(t, g.source(githubmodel.PullRequestSubject{Number: 7}), "follow")
	lease, err := g.state.Acquire(t.Context(), g.access())
	if err != nil || lease == nil {
		t.Fatalf("lease = %v, %v", lease, err)
	}
	renamed := "test-owner/renamed"
	if err := g.state.CompleteAccess(t.Context(), *lease, &renamed); err != nil {
		t.Fatal(err)
	}
	// The binding is numeric; the subscription retains the name requested by its caller.
	if source := g.get(t, sub.ID).Source.(sourceadapter.GitHubSource); source.Repository != testRepositoryName {
		t.Errorf("subscription follows %q, want the name it was created with", source.Repository)
	}
}

func TestSharedRefreshDoesNotChangeSubscriptionOrMailbox(t *testing.T) {
	for _, success := range []bool{false, true} {
		t.Run(map[bool]string{false: "failure", true: "success"}[success], func(t *testing.T) {
			g := newGitHubFixture(t)
			sub := g.follow(t, g.source(githubmodel.PullRequestSubject{Number: 7}), "follow")
			lease, err := g.state.Acquire(t.Context(), g.access())
			if err != nil || lease == nil {
				t.Fatalf("lease = %v, %v", lease, err)
			}
			if success {
				err = g.state.CompleteAccess(t.Context(), *lease, nil)
			} else {
				_, err = g.state.Fail(t.Context(), *lease, model.FailureRateLimited, "limited", time.Minute)
			}
			if err != nil {
				t.Fatal(err)
			}
			if subscription := g.get(t, sub.ID); subscription.Failure != nil || subscription.LastSuccessAt != nil || subscription.RetryAt != nil {
				t.Errorf("subscription %+v took on the shared grant's state", subscription)
			}
			if entries := g.entries(t, g.sessionID); len(entries) != 0 {
				t.Errorf("entries %+v, want an untouched mailbox", entries)
			}
		})
	}
}
