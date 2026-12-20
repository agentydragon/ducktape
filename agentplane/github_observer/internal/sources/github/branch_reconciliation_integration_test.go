package github

import (
	"encoding/json"
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/github_observer/internal/sources"
	fixture "github.com/agentydragon/ducktape/agentplane/github_observer/internal/sources/github/testing"
	"github.com/agentydragon/ducktape/agentplane/github_observer/internal/subscriptionstore"
	githubmodel "github.com/agentydragon/ducktape/agentplane/notifications/github/model"
	"github.com/agentydragon/ducktape/agentplane/testing/postgres"
	"google.golang.org/protobuf/types/known/durationpb"
)

// A branch changes without any webhook. A scheduled refresh converges the existing subscription, and a
// process restart and a return to an earlier SHA neither lose a transition nor repeat an unchanged one.
func TestBranchReconcilesMissingPushAcrossRestartAndDeletion(t *testing.T) {
	h := newHarness(t)
	source := githubmodel.Source{
		Repository: baseRepositoryName, Subject: githubmodel.BranchSubject{Name: "devel"},
		Events: []githubmodel.EventFilter{{Event: githubmodel.EventPush}},
	}
	sub := h.follow(source)
	claim := h.claim()
	h.reconcile(claim)
	// Recording the first head wakes overlapping followers, including this claim. The
	// generation fence requires one more pass, which must reuse the cached head.
	requests := h.fake.Total()
	h.reconcile(claim)
	if h.fake.Total() != requests {
		t.Fatal("draining the branch wake repeated the GitHub read")
	}
	view := h.subscription(sub.ID)
	if view.NextSourceCheckAt == nil || !view.NextSourceCheckAt.After(time.Now()) {
		t.Fatalf("branch next source check = %v, want a future reconciliation", view.NextSourceCheckAt)
	}
	check := func(wantCount int, head, previous *string, seen *bool) {
		t.Helper()
		entries := h.entries()
		if len(entries) != wantCount {
			t.Fatalf("got %d entries, want %d", len(entries), wantCount)
		}
		identity, ok := entries[len(entries)-1].Event.(githubmodel.ObservationEvent)
		if !ok || identity.Event != "branch_head" {
			t.Fatalf("event identity = %#v, want branch-head observation", entries[len(entries)-1].Event)
		}
		var observed struct {
			Kind        string  `json:"kind"`
			Head        *string `json:"headSha"`
			Previous    *string `json:"previousHeadSha"`
			WebhookSeen *bool   `json:"webhookSeen"`
		}
		if err := json.Unmarshal(entries[len(entries)-1].Payload, &observed); err != nil {
			t.Fatal(err)
		}
		if observed.Kind != "branch_head_observation" {
			t.Fatalf("observation kind = %q", observed.Kind)
		}
		requireEqual(t, observed.Head, head)
		requireEqual(t, observed.Previous, previous)
		requireEqual(t, observed.WebhookSeen, seen)
	}
	initial, next, no := fixture.SHA, nextSHA, false
	check(1, &initial, nil, nil)
	makeDue := func() {
		t.Helper()
		postgres.Exec(t, h.db, `UPDATE github_subject SET last_success_at = now() - interval '11 minutes'
			WHERE repository_id = $1 AND kind = 'branch' AND subject_key = 'devel'`, baseRepository)
		postgres.Exec(t, h.db, `UPDATE subscription SET next_attempt = now() WHERE id = $1`, sub.ID)
	}
	h.world.update(func(w *world) { w.head = next })
	makeDue()
	h.reconcile(claim)
	check(2, &next, &initial, &no)
	makeDue()
	h.reconcile(claim)
	check(2, &next, &initial, &no)
	if err := h.store.ReleaseSource(t.Context(), claim); err != nil {
		t.Fatal(err)
	}
	h.restart()
	h.world.update(func(w *world) { w.head = "" })
	makeDue()
	claim = h.claim()
	h.reconcile(claim)
	check(3, nil, &next, &no)
	h.world.update(func(w *world) { w.head = initial })
	makeDue()
	h.reconcile(claim)
	check(4, &initial, nil, &no)
}

// The periodic repair also finds pre-upgrade or rolling-upgrade subscriptions that an older replica left idle.
// A shared observation is appended once to the same Session even with overlapping followers.
func TestBranchRepairSchedulesIdleFollowersAndDeduplicates(t *testing.T) {
	h := newHarness(t)
	h.settings.Freshness = durationpb.New(120 * time.Second)
	h.settings.PrRepairInterval = durationpb.New(900 * time.Second)
	h.restart()
	source := githubmodel.Source{
		Repository: baseRepositoryName, Subject: githubmodel.BranchSubject{Name: "devel"},
		Events: []githubmodel.EventFilter{{Event: githubmodel.EventPush}},
	}
	first := h.follow(source)
	second := h.follow(source)
	claim := h.claim()
	h.reconcileAll(claim)
	entries := h.entries()
	if len(entries) != 1 {
		t.Fatalf("baseline entries = %d, want one", len(entries))
	}
	requireEqual(t, entries[0].SubscriptionIDs, sortedIDs(first.ID, second.ID))
	h.world.update(func(w *world) { w.head = nextSHA })
	postgres.Exec(t, h.db, `UPDATE github_subject SET last_success_at = now() - interval '3 minutes'
		WHERE repository_id = $1 AND kind = 'branch' AND subject_key = 'devel'`, baseRepository)
	postgres.Exec(t, h.db, `UPDATE subscription SET next_attempt = NULL, last_success_at = now() - interval '3 minutes'
		WHERE id IN ($1, $2)`, first.ID, second.ID)
	maintenance := Maintenance{Fanout: h.provider.fanout}
	if err := maintenance.Cleanup(t.Context()); err != nil {
		t.Fatal(err)
	}
	if next := h.subscription(first.ID).NextSourceCheckAt; next != nil {
		t.Fatalf("retention alone scheduled a branch check at %v", next)
	}
	maintenance.Provider = h.provider
	if err := maintenance.Cleanup(t.Context()); err != nil {
		t.Fatal(err)
	}
	h.reconcileAll(claim)
	entries = h.entries()
	if len(entries) != 2 {
		t.Fatalf("entries after repair = %d, want baseline and changed head", len(entries))
	}
	requireEqual(t, entries[1].SubscriptionIDs, sortedIDs(first.ID, second.ID))
}

func TestBranchObservationDistinguishesAReceivedWebhook(t *testing.T) {
	h := newHarness(t)
	source := githubmodel.Source{
		Repository: baseRepositoryName, Subject: githubmodel.BranchSubject{Name: "devel"},
		Events: []githubmodel.EventFilter{{Event: githubmodel.EventPush}},
	}
	h.follow(source)
	claim := h.claim()
	h.reconcile(claim)
	h.world.update(func(w *world) { w.head = nextSHA })
	h.ingest("push", map[string]any{
		"installation": map[string]any{"id": baseInstallation},
		"repository":   repositoryPayload(baseRepository, baseRepositoryName),
		"ref":          "refs/heads/devel", "after": nextSHA,
	})
	h.reconcile(claim)
	entries := h.entries()
	if len(entries) != 3 {
		t.Fatalf("got %d entries, want baseline, real webhook, and distinct observation", len(entries))
	}
	if entries[1].Event != nil {
		t.Fatalf("push identity = %#v, want webhook", entries[1].Event)
	}
	var observation struct {
		Head        string `json:"headSha"`
		WebhookSeen *bool  `json:"webhookSeen"`
	}
	if err := json.Unmarshal(entries[2].Payload, &observation); err != nil {
		t.Fatal(err)
	}
	if observation.Head != nextSHA || observation.WebhookSeen == nil || !*observation.WebhookSeen {
		t.Fatalf("observation = %+v, want the changed head and received webhook", observation)
	}
}

func TestBranchReconciliationRetriesAfterGitHubRateLimit(t *testing.T) {
	h := newHarness(t)
	source := githubmodel.Source{
		Repository: baseRepositoryName, Subject: githubmodel.BranchSubject{Name: "devel"},
		Events: []githubmodel.EventFilter{{Event: githubmodel.EventPush}},
	}
	sub := h.follow(source)
	claim := h.claim()
	h.reconcile(claim)
	h.world.update(func(w *world) { w.head, w.limited = nextSHA, true })
	postgres.Exec(t, h.db, `UPDATE github_subject SET last_success_at = now() - interval '11 minutes'
		WHERE repository_id = $1 AND kind = 'branch' AND subject_key = 'devel'`, baseRepository)
	postgres.Exec(t, h.db, `UPDATE subscription SET next_attempt = now() WHERE id = $1`, sub.ID)
	due := h.next(claim)
	retryAt := fixture.AsError[*sources.ProviderDeferred](t, h.provider.Process(t.Context(), claim, due)).Until
	if err := h.store.SourceDeferred(t.Context(), claim, due, retryAt, subscriptionstore.DueLeaseDeferral); err != nil {
		t.Fatal(err)
	}
	if entries := h.entries(); len(entries) != 1 {
		t.Fatalf("got %d entries while GitHub was rate-limited, want the baseline only", len(entries))
	}
	h.world.update(func(w *world) { w.limited = false })
	postgres.Exec(t, h.db, `UPDATE github_subject SET next_attempt = now() WHERE repository_id = $1 AND kind = 'branch' AND subject_key = 'devel'`, baseRepository)
	postgres.Exec(t, h.db, `UPDATE subscription SET next_attempt = now() WHERE id = $1`, sub.ID)
	h.reconcile(claim)
	entries := h.entries()
	if len(entries) != 2 {
		t.Fatalf("got %d entries after GitHub recovered, want the new head", len(entries))
	}
	var observation struct {
		Head string `json:"headSha"`
	}
	if err := json.Unmarshal(entries[1].Payload, &observation); err != nil || observation.Head != nextSHA {
		t.Fatalf("recovered observation = %+v, error %v", observation, err)
	}
}

// A ref 404 can hide lost repository access. It must not become a false branch deletion.
func TestBranchReconciliationDoesNotTreatLostAccessAsDeletion(t *testing.T) {
	h := newHarness(t)
	source := githubmodel.Source{
		Repository: baseRepositoryName, Subject: githubmodel.BranchSubject{Name: "devel"},
		Events: []githubmodel.EventFilter{{Event: githubmodel.EventPush}},
	}
	sub := h.follow(source)
	claim := h.claim()
	h.reconcile(claim)
	h.world.update(func(w *world) { w.revoked = true })
	postgres.Exec(t, h.db, `UPDATE github_subject SET last_success_at = now() - interval '11 minutes'
		WHERE repository_id = $1 AND kind = 'branch' AND subject_key = 'devel'`, baseRepository)
	postgres.Exec(t, h.db, `UPDATE subscription SET next_attempt = now() WHERE id = $1`, sub.ID)
	fixture.AsError[*sources.ProviderDeferred](t, h.provider.Process(t.Context(), claim, h.next(claim)))
	if entries := h.entries(); len(entries) != 1 {
		t.Fatalf("got %d entries after losing access, want the baseline only", len(entries))
	}
}

func TestNudgeRefreshesOnlyWatchedBranchWithoutPublishingTheHint(t *testing.T) {
	h := newHarness(t)
	sub := h.follow(githubmodel.Source{Repository: baseRepositoryName, Subject: githubmodel.BranchSubject{Name: "devel"}, Events: []githubmodel.EventFilter{{Event: githubmodel.EventPush}}})
	claim := h.claim()
	h.reconcileAll(claim)
	h.requireNoneDue(claim)
	nudge := func(branch string) {
		t.Helper()
		if err := h.provider.state.Nudge(t.Context(), fixture.AppID, "OWNER/repo", "branch", branch, ""); err != nil {
			t.Fatal(err)
		}
	}
	nudge("other")
	h.requireNoneDue(claim)
	h.world.update(func(w *world) { w.head = nextSHA })
	nudge("devel")
	nudge("devel")
	requireEqual(t, len(h.entries()), 1)
	h.reconcileAll(claim)
	entries := h.entries()
	requireEqual(t, len(entries), 2)
	requireEqual(t, entries[1].SubscriptionIDs, sortedIDs(sub.ID))
	h.requireNoneDue(claim)
}

func TestConversationNudgeRefreshesOnlySelectedFeedback(t *testing.T) {
	h := newHarness(t)
	h.follow(pullRequestSource(7, githubmodel.EventFilter{Event: githubmodel.EventIssueComment}, githubmodel.EventFilter{Event: githubmodel.EventPullRequestReviewComment}))
	h.commentList(conversationPath)
	h.commentList(inlinePath)
	claim := h.claim()
	h.reconcileAll(claim)
	h.requireNoneDue(claim)
	h.commentList(conversationPath, commentVersion(123, "new", time.Now().UTC().Add(time.Second)))
	if err := h.provider.state.Nudge(t.Context(), fixture.AppID, baseRepositoryName, "pull_request", "7", "issue_comment"); err != nil {
		t.Fatal(err)
	}
	h.reconcileAll(claim)
	requireEqual(t, h.fake.Count(conversationPath), 2)
	requireEqual(t, h.fake.Count(inlinePath), 1)
	requireEqual(t, len(h.entries()), 1)
}
