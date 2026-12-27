package github

import (
	"net/http"
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/github_observer/api/readspb"
	"github.com/agentydragon/ducktape/agentplane/github_observer/internal/snapshot"
	fixture "github.com/agentydragon/ducktape/agentplane/github_observer/internal/sources/github/testing"
	githubmodel "github.com/agentydragon/ducktape/agentplane/subscriptions/github/model"
	"github.com/agentydragon/ducktape/agentplane/testing/metrics"
	"github.com/agentydragon/ducktape/agentplane/testing/postgres"
)

func TestSnapshotsRequireLiveWatchAndAccess(t *testing.T) {
	h := newHarness(t)
	branch := h.follow(githubmodel.Source{Repository: baseRepositoryName, Subject: githubmodel.BranchSubject{Name: "devel"}, Events: []githubmodel.EventFilter{{Event: githubmodel.EventPush}}})
	pr := h.follow(pullRequestSource(7))
	h.reconcileAll(h.claim())
	s := snapshot.Server{DB: h.db, AppID: fixture.AppID, MaxAge: time.Minute}
	b := &readspb.GetBranchRequest{SubscriptionId: branch.ID.String()}
	p := &readspb.GetPullRequestRequest{SubscriptionId: pr.ID.String()}
	branchRead, err := s.GetBranch(t.Context(), b)
	if head := branchRead.GetBranch(); err != nil || !head.GetFreshness().GetFresh() || head.GetHeadSha() == "" {
		t.Fatalf("branch: %v %v", head, err)
	}
	read, err := s.GetPullRequest(t.Context(), p)
	if pull := read.GetPullRequest(); err != nil || !pull.GetFreshness().GetFresh() || pull.GetNumber() != 7 || pull.GetHeadSha() == "" {
		t.Fatalf("PR: %v %v", pull, err)
	}
	postgres.Exec(t, h.db, "UPDATE github_subject SET last_success_at=now()-interval '2 minutes'")
	read, err = s.GetPullRequest(t.Context(), p)
	if pull := read.GetPullRequest(); err != nil || pull.GetFreshness().GetFresh() || pull.GetFreshness().CheckedAtUnixMillis == nil {
		t.Fatalf("stale: %v %v", pull, err)
	}
	postgres.Exec(t, h.db, "UPDATE subscription SET expires_at=now() WHERE id=$1", branch.ID)
	if _, err := s.GetBranch(t.Context(), b); err == nil {
		t.Fatal("read expired watch")
	}
	postgres.Exec(t, h.db, "UPDATE github_installation SET generation=generation+1")
	if _, err := s.GetPullRequest(t.Context(), p); err == nil {
		t.Fatal("read invalidated grant")
	}
}

func TestAnonymousBackoffAcrossReplicas(t *testing.T) {
	h := newHarness(t)
	meters, _ := metrics.New(t)
	replica := func() *AnonymousBudget {
		b, err := NewAnonymousBudget(h.provider.state, meters.Meter("test"))
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	first, second := replica(), replica()
	ctx := t.Context()
	if err := first.Take(ctx); err != nil {
		t.Fatal(err)
	}
	response := &http.Response{StatusCode: 200, Header: http.Header{}}
	response.Header.Set("X-RateLimit-Remaining", "0")
	if err := first.Observe(ctx, response); err != nil {
		t.Fatal(err)
	}
	if err := second.Take(ctx); err == nil {
		t.Fatal("ignored shared backoff")
	}
	if _, err := h.provider.state.TakeAPIRequest(ctx, fixture.AppID, 0, time.Minute, 1, false); err != nil {
		t.Fatalf("blocked app: %v", err)
	}
}
