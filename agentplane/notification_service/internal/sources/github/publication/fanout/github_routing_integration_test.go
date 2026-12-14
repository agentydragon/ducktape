package fanout

import (
	"context"
	"database/sql"
	"testing"
	"time"

	githubmodel "github.com/agentydragon/ducktape/agentplane/notification_service/internal/sources/github/model"
	"github.com/agentydragon/ducktape/agentplane/notification_service/internal/sources/github/publication"
	githubstate "github.com/agentydragon/ducktape/agentplane/notification_service/internal/sources/github/state"
	"github.com/agentydragon/ducktape/agentplane/notification_service/internal/transaction"
	"github.com/agentydragon/ducktape/agentplane/testing/postgres"
)

func routedFixture(t *testing.T, mode string) githubFixture {
	t.Helper()
	g := newGitHubFixture(t)
	publisher := publication.Adapter{Mode: mode}
	g.state = githubstate.New(g.db, g.runner, testFreshness, publisher)
	g.coordinator.publication = publisher
	return g
}

func (g githubFixture) parkFollowers(t *testing.T) {
	t.Helper()
	postgres.Exec(t, g.db, `UPDATE subscription SET next_attempt = now() + interval '1 hour' WHERE github_app_id = $1`, g.app)
}

func (g githubFixture) checkSchedule(t *testing.T, due bool, subs ...githubSubscription) {
	t.Helper()
	for _, sub := range subs {
		if got := g.wakeState(t, sub); (!got.nextAttempt.After(now())) != due {
			t.Errorf("subject %+v next attempt %s, want due=%t", sub.Subject, got.nextAttempt, due)
		}
	}
}

func TestTargetedWakeFollowsDirectLinksAndQualifiedRevisionsOnce(t *testing.T) {
	g := routedFixture(t, "targeted")
	pr := g.follow(t, g.source(githubmodel.PullRequestSubject{Number: 7}), "pr")
	other := g.follow(t, g.source(githubmodel.PullRequestSubject{Number: 8}), "other")
	commit := g.follow(t, g.source(githubmodel.CommitSubject{SHA: commitA}), "commit")
	branch := g.follow(t, g.source(githubmodel.BranchSubject{Name: "main"}), "branch")
	base := githubmodel.Repository{ID: g.repository, Name: testRepositoryName}
	fork := g.fork(42)
	g.addRevisions(t, pr.Subject, githubmodel.HeadRevision{Repository: fork, SHA: commitA})
	for _, sub := range []githubSubscription{other, commit, branch} {
		g.addRevisions(t, sub.Subject, githubmodel.HeadRevision{Repository: base, SHA: commitA})
	}
	g.parkFollowers(t)
	observe := observeFanoutWakeups(t, g)
	observe("unrelated receipt", false, func() { g.deliver(t, "issues", onIssue(3)) })
	g.deliver(t, "check_run", inRepository(fork.ID, fork.Name), atCommit(commitA))
	g.checkSchedule(t, true, pr)
	g.checkSchedule(t, false, other, commit, branch)
	g.parkFollowers(t)
	g.deliver(t, "check_run", onPullRequest(8), atCommit(commitA))
	g.checkSchedule(t, true, other, commit, branch)
	g.checkSchedule(t, false, pr)
	before := g.wakeState(t, other)
	if before.generation != 1 {
		t.Fatalf("overlapping links produced generation %d", before.generation)
	}
	g.deliver(t, "issue_comment", onPullRequest(8))
	if got := g.wakeState(t, other); got != before {
		t.Fatalf("already due row changed: %+v -> %+v", before, got)
	}
	g.claimSubscription(t, other.ID)
	before = g.wakeState(t, other)
	g.deliver(t, "issue_comment", onPullRequest(8))
	if got := g.wakeState(t, other); got.generation != before.generation+1 || !got.nextAttempt.Equal(before.nextAttempt) {
		t.Fatalf("claimed worker not fenced with original deadline: %+v", got)
	}
}

func TestEmptyPublicationSkipsOnlyForTargetedWake(t *testing.T) {
	g := routedFixture(t, "targeted")
	sub := g.follow(t, g.source(githubmodel.PullRequestSubject{Number: 7}), "pr")
	observe := observeFanoutWakeups(t, g)
	for _, test := range []struct {
		name string
		mode string
		wake bool
	}{
		{name: "targeted", mode: "targeted"},
		{name: "legacy", wake: true},
		{name: "app", mode: "app", wake: true},
		{name: "shadow", mode: "shadow", wake: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			g.coordinator.publication = publication.Adapter{Mode: test.mode}
			g.parkFollowers(t)
			before := g.wakeState(t, sub)
			observe("empty publication", test.wake, func() {
				if err := g.runner.Run(t.Context(), func(tx transaction.Tx) error {
					return g.coordinator.publication.Publish(t.Context(), tx, g.app, publication.Changes{})
				}); err != nil {
					t.Fatal(err)
				}
			})
			if test.wake {
				g.checkSchedule(t, true, sub)
				return
			}
			if got := g.wakeState(t, sub); got != before {
				t.Fatalf("empty targeted publication changed subscription: %+v -> %+v", before, got)
			}
		})
	}
	g.coordinator.publication = publication.Adapter{Mode: "targeted"}
	g.parkFollowers(t)
	observe("all targeted publication", true, func() {
		if err := g.runner.Run(t.Context(), func(tx transaction.Tx) error {
			return g.coordinator.publication.Publish(t.Context(), tx, g.app, publication.Changes{All: true})
		}); err != nil {
			t.Fatal(err)
		}
	})
	g.checkSchedule(t, true, sub)
}

func TestWakeFencesClaimCommittingDuringPublication(t *testing.T) {
	for _, mode := range []string{"targeted", "shadow"} {
		t.Run(mode, func(t *testing.T) {
			g := routedFixture(t, mode)
			sub := g.follow(t, g.source(githubmodel.PullRequestSubject{Number: 7}), "pr")
			g.deliver(t, "issue_comment", onPullRequest(7))
			before := g.wakeState(t, sub)
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			claim, err := g.db.BeginTx(ctx, nil)
			if err != nil {
				t.Fatal(err)
			}
			defer claim.Rollback()
			if _, err := claim.ExecContext(ctx, `UPDATE subscription SET claim = gen_random_uuid(),
				claim_until = now() + interval '1 minute' WHERE id = $1`, sub.ID); err != nil {
				t.Fatal(err)
			}
			// The publisher's statement snapshot still sees an unclaimed row that's already due.
			// It must take the row lock and see the claim before deciding whether to skip the write.
			publisher := postgres.Open(t, g.databaseURL)
			publisher.SetMaxOpenConns(1)
			blocked := postgres.BackendPID(t, ctx, publisher)
			blocker := postgres.BackendPID(t, ctx, claim)
			done := make(chan error, 1)
			go func() {
				done <- transaction.New(publisher).Run(ctx, func(tx transaction.Tx) error {
					return g.coordinator.publication.Publish(ctx, tx, g.app, publication.ForSubject(publication.Subject(sub.Subject)))
				})
			}()
			postgres.WaitForBlocker(t, ctx, g.db, blocked, blocker)
			if err := claim.Commit(); err != nil {
				t.Fatal(err)
			}
			if err := <-done; err != nil {
				t.Fatal(err)
			}
			if got := g.wakeState(t, sub); got.generation != before.generation+1 || !got.nextAttempt.Equal(before.nextAttempt) {
				t.Fatalf("racing claim was not fenced: %+v -> %+v", before, got)
			}
		})
	}
}

func TestTargetedNewPollAssociationRevealsEarlierForkCIOnlyOnce(t *testing.T) {
	g := routedFixture(t, "targeted")
	source := g.source(githubmodel.PullRequestSubject{Number: 7}, githubmodel.EventFilter{Event: githubmodel.EventWorkflowJob})
	sub := g.follow(t, source, "follow")
	fork := g.fork(42)
	g.grant(t, g.installation+10, fork)
	g.parkFollowers(t)
	g.deliver(t, "workflow_job", inRepository(fork.ID, fork.Name), inInstallation(g.installation+10), atCommit(commitA), withAction("completed"), labelled("early CI"))
	g.checkSchedule(t, false, sub)
	poll := func() {
		t.Helper()
		g.forcePullRequestRefreshDue(t, sub)
		lease, err := g.state.Acquire(t.Context(), sub.Subject)
		if err != nil || lease == nil {
			t.Fatalf("acquire poll: %v, %v", lease, err)
		}
		fence := g.validate(t, g.access())
		if err := g.state.CompleteSubject(t.Context(), *lease, []githubstate.AccessFence{fence}, githubstate.SubjectObservation{
			Revisions: []githubmodel.HeadRevision{{Repository: fork, SHA: commitA}},
		}); err != nil {
			t.Fatal(err)
		}
	}
	poll()
	g.checkSchedule(t, true, sub)
	g.parkFollowers(t)
	poll()
	g.checkSchedule(t, false, sub)
	g.reconcileAll(t, sub)
	g.requireDelivered(t, "early CI")
}

func TestTargetedBranchWakeIncludesUnknownAndRacingBases(t *testing.T) {
	g := routedFixture(t, "targeted")
	branch := g.follow(t, g.source(githubmodel.BranchSubject{Name: "main"}), "branch")
	var prs []githubSubscription
	for n, base := range []string{"main", "other", "racing", ""} {
		sub := g.follow(t, g.source(githubmodel.PullRequestSubject{Number: int64(n + 1)}), base+"-pr")
		prs = append(prs, sub)
		if base != "" {
			g.observePullRequest(t, sub, githubmodel.PullRequestObservation{BaseRef: base, HeadSHA: commitA, BaseSHA: commitB, State: githubmodel.PullRequestOpen, Mergeability: githubmodel.Mergeable, MergeCommit: testMergeCommit(commitB, commitA)})
		}
	}
	g.forcePullRequestRefreshDue(t, prs[2])
	if lease, err := g.state.Acquire(t.Context(), prs[2].Subject); err != nil || lease == nil {
		t.Fatalf("acquire racing read: %v %v", lease, err)
	}
	g.parkFollowers(t)
	g.deliver(t, "push", onBranch("main"), atCommit(commitC))
	g.checkSchedule(t, true, branch, prs[0], prs[2], prs[3])
	g.checkSchedule(t, false, prs[1])
	g.deliver(t, "installation")
	g.checkSchedule(t, true, prs[1])
}

func TestTargetedPollWakesSameHeadAcrossPullRequests(t *testing.T) {
	g := routedFixture(t, "targeted")
	pr := g.follow(t, g.source(githubmodel.PullRequestSubject{Number: 7}), "pr")
	other := g.follow(t, g.source(githubmodel.PullRequestSubject{Number: 8}, githubmodel.EventFilter{Event: githubmodel.EventStatus}), "same-head")
	unrelated := g.follow(t, g.source(githubmodel.IssueSubject{Number: 8}), "issue")
	g.parkFollowers(t)
	g.observePullRequest(t, pr, githubmodel.PullRequestObservation{BaseRef: "main", HeadSHA: commitA, BaseSHA: commitB, State: githubmodel.PullRequestOpen, Mergeability: githubmodel.Conflicting})
	g.checkSchedule(t, true, pr)
	g.checkSchedule(t, false, other, unrelated)
	g.addRevisions(t, other.Subject, githubmodel.HeadRevision{Repository: githubmodel.Repository{ID: g.repository, Name: testRepositoryName}, SHA: commitA})
	g.drainAndRelease(t, other)
	g.parkFollowers(t)
	g.pollCheckRuns(t, pr.Subject, []githubmodel.CheckRun{checkRunObservation(g, commitA, githubmodel.CheckRunCompleted, "success")})
	g.checkSchedule(t, true, pr, other)
	g.checkSchedule(t, false, unrelated)
	if got := g.shadowCandidate(t, other); !got.Valid || got.Bool {
		t.Fatalf("polled check predicted a wake for a status-only PR: %v", got)
	}
}

func (g githubFixture) shadowCandidate(t *testing.T, sub githubSubscription) sql.NullBool {
	t.Helper()
	var v sql.NullBool
	if err := g.db.QueryRowContext(t.Context(), `SELECT github_shadow_candidate FROM subscription WHERE id=$1`, sub.ID).Scan(&v); err != nil {
		t.Fatal(err)
	}
	return v
}

func (g githubFixture) drainAndRelease(t *testing.T, sub githubSubscription) {
	t.Helper()
	claim := g.claimSubscription(t, sub.ID)
	if err := g.reconcile(t, claim, sub); err != nil {
		t.Fatal(err)
	}
	if err := g.Store.ReleaseSource(t.Context(), claim); err != nil {
		t.Fatal(err)
	}
	if g.shadowCandidate(t, sub).Valid {
		t.Fatal("comparison window survived a complete drain")
	}
}

func TestEventShadowKeepsRealWakesAndCoalescesUntilDrain(t *testing.T) {
	g := routedFixture(t, "targeted")
	sub := g.follow(t, g.source(githubmodel.BranchSubject{Name: "devel"}, githubmodel.EventFilter{Event: githubmodel.EventPush}), "push-only")
	g.addRevisions(t, sub.Subject, githubmodel.HeadRevision{Repository: githubmodel.Repository{ID: g.repository, Name: testRepositoryName}, SHA: commitA})
	g.parkFollowers(t)
	g.deliver(t, "check_suite", atCommit(commitA))
	if got := g.shadowCandidate(t, sub); !got.Valid || !got.Bool {
		t.Fatalf("unknown filters must stay eligible: %v", got)
	}
	g.drainAndRelease(t, sub)
	for _, event := range githubmodel.CIEvents() {
		g.parkFollowers(t)
		options := []deliveryOption{atCommit(commitA)}
		if event != githubmodel.EventStatus {
			options = append(options, withAction("completed"))
		}
		if event == githubmodel.EventWorkflowJob || event == githubmodel.EventWorkflowRun {
			options = append(options, onBranch("devel"))
		}
		if ok, err := g.coordinator.Receive(t.Context(), g.delivery(string(event), options...), true); err != nil || !ok {
			t.Fatalf("receive %s: %v, %v", event, ok, err)
		}
		if ok, err := g.coordinator.applyNext(t.Context()); err != nil || !ok {
			t.Fatalf("apply %s: %v, %v", event, ok, err)
		}
		g.checkSchedule(t, true, sub)
		if got := g.shadowCandidate(t, sub); !got.Valid || got.Bool {
			t.Fatalf("%s predicted a wake for a push-only follower: %v", event, got)
		}
		g.drainAndRelease(t, sub)
	}
	g.requireDelivered(t)
	g.parkFollowers(t)
	g.deliver(t, "check_run", atCommit(commitA))
	before := g.wakeState(t, sub)
	g.deliver(t, "push", onBranch("devel"), atCommit(commitB), labelled("actual push"))
	g.deliver(t, "status", atCommit(commitA))
	if got := g.shadowCandidate(t, sub); !got.Valid || !got.Bool || g.wakeState(t, sub) != before {
		t.Fatalf("a coalesced push must promote the prediction without another wake: %v", got)
	}
	g.drainAndRelease(t, sub)
	g.requireDelivered(t, "actual push")
}

func TestEventShadowIncludesNewLinksAndSelectedRevisions(t *testing.T) {
	g := routedFixture(t, "targeted")
	sub := g.follow(t, g.source(githubmodel.BranchSubject{Name: "main"}), "default")
	g.drainAndRelease(t, sub)
	g.parkFollowers(t)
	g.deliver(t, "check_run", atCommit(commitA), withAction("completed"), labelled("early CI"))
	g.checkSchedule(t, false, sub)
	// A workflow is outside the default selection but makes the earlier check visible.
	g.deliver(t, "workflow_run", onBranch("main"), atCommit(commitA))
	if got := g.shadowCandidate(t, sub); !got.Valid || !got.Bool {
		t.Fatalf("lost new association: %v", got)
	}
	g.drainAndRelease(t, sub)
	g.requireDelivered(t, "early CI")
	g.parkFollowers(t)
	g.deliver(t, "workflow_job", atCommit(commitA))
	if got := g.shadowCandidate(t, sub); !got.Valid || got.Bool {
		t.Fatalf("unselected revision-only event: %v", got)
	}
	g.deliver(t, "status", atCommit(commitA), labelled("status"))
	if got := g.shadowCandidate(t, sub); !got.Valid || !got.Bool {
		t.Fatalf("default status selection: %v", got)
	}
	g.drainAndRelease(t, sub)
	g.requireDelivered(t, "early CI", "status")
}

func TestShadowTracksCandidateUntilDrainAndFallbackPreservesBackoff(t *testing.T) {
	g := routedFixture(t, "shadow")
	pr := g.follow(t, g.source(githubmodel.PullRequestSubject{Number: 7}), "pr")
	unrelated := g.follow(t, g.source(githubmodel.IssueSubject{Number: 8}), "issue")
	g.parkFollowers(t)
	g.deliver(t, "issues", onIssue(9))
	g.checkSchedule(t, true, pr, unrelated)
	unmatched := g.wakeState(t, unrelated)
	g.deliver(t, "issue_comment", onPullRequest(7), withAction("created"), labelled("match"))
	matched := g.wakeState(t, pr)
	g.deliver(t, "issues", onIssue(9))
	if g.wakeState(t, pr) != matched || g.wakeState(t, unrelated) != unmatched {
		t.Fatal("another unrelated receipt rewrote an already-due shadow window")
	}
	g.checkSchedule(t, true, pr, unrelated)
	if g.shadowCandidate(t, pr) != (sql.NullBool{Valid: true, Bool: true}) || g.shadowCandidate(t, unrelated) != (sql.NullBool{Valid: true}) {
		t.Fatal("shadow lost a candidate or selected an unrelated issue")
	}
	claim := g.claimSubscription(t, pr.ID)
	claimed := g.wakeState(t, pr)
	g.deliver(t, "issues", onIssue(9))
	if got := g.wakeState(t, pr); got.generation != claimed.generation+1 || !got.nextAttempt.Equal(claimed.nextAttempt) {
		t.Fatalf("shadow lost the broad wake for a claimed worker: %+v", got)
	}
	if err := g.reconcile(t, claim, pr); err != nil {
		t.Fatal(err)
	}
	g.requireDelivered(t, "match")
	if g.shadowCandidate(t, pr).Valid {
		t.Fatal("complete drain left the shadow window open")
	}
	g.parkFollowers(t)
	postgres.Exec(t, g.db, `UPDATE subscription SET error='limited',error_kind='rate_limited',error_since=now(),error_observed_at=now() WHERE id=$1`, unrelated.ID)
	before := g.wakeState(t, unrelated)
	if err := g.coordinator.CatchUp(t.Context(), g.app); err != nil {
		t.Fatal(err)
	}
	g.checkSchedule(t, true, pr)
	if g.wakeState(t, unrelated) != before || before.nextAttempt.Before(time.Now()) {
		t.Fatal("catch-up shortened failure backoff")
	}
}

func TestReviewNewPublishBeatsBusyDeferral(t *testing.T) {
	g := routedFixture(t, "targeted")
	ctx := t.Context()
	sub := g.follow(t, g.source(githubmodel.BranchSubject{Name: "devel"}), "branch")
	other, err := g.state.Acquire(ctx, sub.Subject)
	if err != nil || other == nil {
		t.Fatalf("competing refresh = %v, %v", other, err)
	}
	claim := g.claimSubscription(t, sub.ID)
	due, err := g.Store.Source(ctx, claim)
	if err != nil || due == nil {
		t.Fatalf("read = %v, %v", due, err)
	}
	_, err = g.state.Acquire(ctx, sub.Subject)
	busy, ok := err.(*githubstate.RefreshDeferredError)
	if !ok || !busy.Until.After(now()) {
		t.Fatalf("expected deferred, got %v", err)
	}
	receipt := g.delivery("push", onBranch("devel"), atCommit(commitA))
	if ok, err := g.coordinator.Receive(ctx, receipt, true); !ok || err != nil {
		t.Fatalf("receive: %v %v", ok, err)
	}
	if ok, err := g.coordinator.applyNext(ctx); !ok || err != nil {
		t.Fatalf("apply: %v %v", ok, err)
	}
	after := g.wakeState(t, sub)
	if after.generation == due.Generation || after.nextAttempt.After(now()) {
		t.Fatalf("not woken: %+v", after)
	}
	if err := g.Store.SourceDeferred(ctx, claim, *due, busy.Until); err != nil {
		t.Fatal(err)
	}
	if err := g.Store.ReleaseSource(ctx, claim); err != nil {
		t.Fatal(err)
	}
	if got := g.wakeState(t, sub); got.nextAttempt.After(now()) {
		t.Errorf("push advanced generation %d to %d but stale defer postponed next_attempt by %s", due.Generation, got.generation, time.Until(got.nextAttempt))
	}
}
