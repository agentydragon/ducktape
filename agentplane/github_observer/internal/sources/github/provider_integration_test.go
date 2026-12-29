package github

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/github_observer/internal/sources/github/observation"
	"github.com/agentydragon/ducktape/agentplane/testing/postgres"

	"github.com/agentydragon/ducktape/agentplane/github_observer/internal/sources/github/publication/fanout"

	"github.com/agentydragon/ducktape/agentplane/github_observer/internal/sourceadapter"
	githubmodel "github.com/agentydragon/ducktape/agentplane/subscriptions/github/model" // Distinguishes GitHub-owned types from common subscription model types.

	"github.com/agentydragon/ducktape/agentplane/github_observer/internal/sources"
	"github.com/agentydragon/ducktape/agentplane/github_observer/internal/sources/github/client"
	githubstate "github.com/agentydragon/ducktape/agentplane/github_observer/internal/sources/github/state" // Distinguishes GitHub persistence from local state values.
	fixture "github.com/agentydragon/ducktape/agentplane/github_observer/internal/sources/github/testing"   // Shared fake API server; avoids colliding with Go testing.
	"github.com/agentydragon/ducktape/agentplane/github_observer/internal/subscriptionstore"
	"github.com/agentydragon/ducktape/agentplane/github_observer/observerconfig"
	"github.com/agentydragon/ducktape/agentplane/subscriptions/model"
	"google.golang.org/protobuf/proto"
)

func merged(base, extra map[string]any) map[string]any {
	out := map[string]any{}
	for _, fields := range []map[string]any{base, extra} {
		for key, value := range fields {
			out[key] = value
		}
	}
	return out
}

func TestOverlappingSubscriptionsShareOneEntryAndStopWhenAccessIsRevoked(t *testing.T) {
	h := newHarness(t)
	// Before the subscriptions: not a historical replay.
	h.ingest("issue_comment", comment(7))
	first := h.follow(pullRequestSource(7))
	second := h.follow(pullRequestSource(7))
	h.ingest("issue_comment", comment(8))
	h.ingest("issue_comment", comment(7))
	claim := h.claim()
	h.reconcileAll(claim)

	entries := h.entries()
	if len(entries) != 1 {
		t.Fatalf("%d entries, want the one comment on pull request 7 after the subscriptions", len(entries))
	}
	requireEqual(t, entries[0].SubscriptionIDs, sortedIDs(first.ID, second.ID))
	requireEqual(t, payloads(t, entries), []any{asJSON(t, commentNotification(7))})

	h.ingest("issue_comment", comment(7))
	h.world.update(func(w *world) { w.revoked = true })
	h.ingest("installation", installationEvent("suspend"))
	fixture.AsError[*sources.ProviderDeferred](t, h.provider.Process(t.Context(), claim, h.next(claim)))
	after := h.entries()
	requireEqual(t, after, entries)
}

func TestARateLimitIsASharedBackoffThatSurvivesIngressAndARestart(t *testing.T) {
	h := newHarness(t)
	subscription := h.follow(pullRequestSource(7))
	h.ingest("issue_comment", comment(7))
	h.world.update(func(w *world) { w.limited = true })
	claim := h.claim()
	due := h.next(claim)

	before := time.Now()
	retryAt := fixture.AsError[*sources.ProviderDeferred](t, h.provider.Process(t.Context(), claim, due)).Until
	if retryAt.Before(before.Add(120*time.Second)) || retryAt.After(time.Now().Add(120*time.Second)) {
		t.Fatalf("retry at %v, want 120s after the limit", retryAt)
	}
	if err := h.store.SourceDeferred(t.Context(), claim, due, retryAt, subscriptionstore.DueBudgetDeferral); err != nil {
		t.Fatal(err)
	}

	// The failure is the shared access row's; the subscription shows none of its own.
	view := h.subscription(subscription.ID)
	if view.Failure != nil || view.RetryAt != nil || view.SourceStatus == nil {
		t.Fatalf("subscription = %+v, want no failure of its own", view)
	}
	access := view.SourceStatus.(sourceadapter.GitHubStatus).Status.Access[0]
	if access.Failure == nil || access.Failure.Kind != model.FailureRateLimited || access.RetryAt == nil || !access.RetryAt.Equal(retryAt) {
		t.Fatalf("access = %+v, want a rate limit retried at %v", access, retryAt)
	}
	if entries := h.entries(); len(entries) != 0 {
		t.Fatalf("entries = %+v, want nothing", entries)
	}

	// Ingress wakes the source, and the backoff holds without asking GitHub.
	requests := h.fake.Total()
	h.ingest("issue_comment", comment(7))
	waiting := fixture.AsError[*sources.ProviderDeferred](t, h.provider.Process(t.Context(), claim, h.next(claim)))
	if !waiting.Until.Equal(retryAt) || h.fake.Total() != requests {
		t.Fatalf("deferred until %v after %d new requests, want %v after none", waiting.Until, h.fake.Total()-requests, retryAt)
	}

	// The deadlines pass, and a new process recovers from the rows alone.
	postgres.Exec(h.t, h.db, `UPDATE github_pr_api_budget SET blocked_until = now()`)
	postgres.Exec(h.t, h.db, `UPDATE github_repository_access SET next_attempt = now()`)
	postgres.Exec(h.t, h.db, `UPDATE subscription SET next_attempt = now()`)
	h.world.update(func(w *world) { w.limited = false })
	h.restart()
	h.reconcileAll(claim)
	view = h.subscription(subscription.ID)
	if view.Failure != nil || view.LastSuccessAt == nil || !view.SourceStatus.(sourceadapter.GitHubStatus).Status.Access[0].CurrentlyValid {
		t.Fatalf("subscription = %+v, want it recovered", view)
	}
	entries := h.entries()
	requireEqual(t, payloads(t, entries), []any{asJSON(t, commentNotification(7)), asJSON(t, commentNotification(7))})
}

func TestSharedRefreshesAreMadeOnceAndSurviveARestart(t *testing.T) {
	h := newHarness(t)
	first := h.follow(pullRequestSource(7))
	second := h.follow(pullRequestSource(7))
	h.follow(pullRequestSource(8))
	h.fake.Forget()
	claim := h.claim()
	h.reconcileAll(claim)
	for path, want := range map[string]int{
		"/repos/owner/repo/installation":                          1,
		"/repositories/100":                                       1,
		"/repos/owner/repo/pulls/7":                               1,
		"/repos/owner/repo/pulls/8":                               1,
		"/repos/owner/repo/git/commits/" + fixture.MergeCommitSHA: 2,
		"/repos/owner/repo/git/ref/heads/main":                    2,
	} {
		if got := h.fake.Count(path); got != want {
			t.Errorf("%d requests for %s, want %d", got, path, want)
		}
	}

	requests := h.fake.Total()
	h.restart()
	h.ingest("issue_comment", comment(7))
	h.reconcileAll(claim)
	if h.fake.Total() != requests {
		t.Errorf("%d requests after a restart, want none", h.fake.Total()-requests)
	}
	entries := h.entries()
	if len(entries) != 1 {
		t.Fatalf("%d entries, want 1", len(entries))
	}
	requireEqual(t, entries[0].SubscriptionIDs, sortedIDs(first.ID, second.ID))
}

func TestUnknownMergeabilityStillDeliversAndSchedulesAFiniteRetry(t *testing.T) {
	h := newHarness(t)
	h.follow(pullRequestSource(7))
	h.fake.Respond("/repos/owner/repo/pulls/7", http.StatusOK, nil,
		`{"number":7,"state":"open","merged":false,"base":{"ref":"main","sha":"`+fixture.BaseSHA+`"},"mergeable":null,"head":{"sha":"`+fixture.SHA+`","repo":{"id":200,"full_name":"fork/repo"}}}`)
	h.ingest("issue_comment", comment(7))
	claim := h.claim()
	h.reconcileAll(claim)

	if entries := h.entries(); len(entries) != 1 {
		t.Fatalf("%d entries with mergeability unknown, want the webhook delivered", len(entries))
	}
	subject, err := githubstate.NewSubjectKey(baseRepository, githubmodel.PullRequestSubject{Number: 7})
	if err != nil {
		t.Fatal(err)
	}
	state, err := h.provider.state.Subject(t.Context(), subject)
	if err != nil {
		t.Fatal(err)
	}
	if state.LastSuccessAt == nil || state.RetryAt == nil || !state.RetryAt.After(time.Now()) {
		t.Fatalf("subject state = %+v, want a successful observation and an explicit pending retry", state)
	}
}

func TestUnknownMergeabilitySettlingStopsUntilThePeriodicRepair(t *testing.T) {
	h := newHarness(t)
	subscription := h.follow(pullRequestSource(7))
	pullRequestPath := "/repos/owner/repo/pulls/7"
	authorizationReads := h.fake.Count(pullRequestPath)
	h.fake.Respond(pullRequestPath, http.StatusOK, nil,
		`{"number":7,"state":"open","merged":false,"base":{"ref":"main","sha":"`+fixture.BaseSHA+`"},"mergeable":null,"head":{"sha":"`+fixture.SHA+`","repo":{"id":100,"full_name":"owner/repo"}}}`)
	claim := h.claim()
	h.reconcileAll(claim)
	if got := h.fake.Count(pullRequestPath) - authorizationReads; got != 1 {
		t.Fatalf("initial pull-request reads = %d, want one", got)
	}

	for range 4 {
		postgres.Exec(h.t, h.db, `UPDATE github_subject SET next_attempt = now() WHERE repository_id = $1 AND kind = 'pull_request' AND subject_key = '7'`, baseRepository)
		postgres.Exec(h.t, h.db, `UPDATE subscription SET next_attempt = now() WHERE id = $1`, subscription.ID)
		h.reconcileAll(claim)
	}
	if got := h.fake.Count(pullRequestPath) - authorizationReads; got != 5 {
		t.Fatalf("pull-request reads after four bounded retries = %d, want five", got)
	}
	state, err := h.provider.state.Subject(t.Context(), githubstate.SubjectKey{RepositoryID: baseRepository, Kind: "pull_request", Key: "7"})
	if err != nil {
		t.Fatal(err)
	}
	next := h.subscription(subscription.ID).NextSourceCheckAt
	if state.RetryAt != nil || next == nil || next.Before(state.LastSuccessAt.Add(h.provider.prRepairInterval)) {
		t.Fatalf("subject state = %+v, next source check = %v; want only the periodic repair", state, next)
	}
	h.reconcileAll(claim)
	if got := h.fake.Count(pullRequestPath) - authorizationReads; got != 5 {
		t.Fatalf("pull-request reads while idle = %d, want five", got)
	}

	h.ingest("pull_request", pullRequestPayload(fixture.SHA))
	h.reconcileAll(claim)
	if got := h.fake.Count(pullRequestPath) - authorizationReads; got != 6 {
		t.Fatalf("pull-request reads after a new webhook = %d, want six", got)
	}
	if state, err := h.provider.state.Subject(t.Context(), githubstate.SubjectKey{RepositoryID: baseRepository, Kind: "pull_request", Key: "7"}); err != nil || state.LastSuccessAt == nil {
		t.Fatalf("subject after webhook = %+v, %v, want a successful new observation", state, err)
	}
}

func TestAnInitialConflictProducesASyntheticMergeabilityEntry(t *testing.T) {
	h := newHarness(t)
	source := pullRequestSource(7, githubmodel.EventFilter{Event: githubmodel.EventMergeabilityChanged})
	h.follow(source)
	h.fake.Respond("/repos/owner/repo/pulls/7", http.StatusOK, nil,
		`{"number":7,"state":"open","merged":false,"base":{"ref":"main","sha":"`+fixture.BaseSHA+`"},"mergeable":false,"head":{"sha":"`+fixture.SHA+`","repo":{"id":200,"full_name":"fork/repo"}}}`)
	h.reconcileAll(h.claim())

	entries := h.entries()
	if len(entries) != 1 {
		t.Fatalf("%d entries, want the initial conflict observation", len(entries))
	}
	event, ok := entries[0].Event.(githubmodel.MergeabilityEvent)
	if !ok || event.AppID != fixture.AppID || event.RepositoryID != baseRepository || event.PullRequestNumber != 7 || event.Sequence <= 0 {
		t.Fatalf("event = %#v, want the pull request's synthetic mergeability identity", entries[0].Event)
	}
	var payload struct {
		Repository           string                     `json:"repository"`
		PullRequestNumber    int64                      `json:"pullRequestNumber"`
		BaseRef              string                     `json:"baseRef"`
		HeadSHA              string                     `json:"headSha"`
		BaseSHA              string                     `json:"baseSha"`
		PreviousMergeability observation.MergeableState `json:"previousMergeability"`
		Mergeability         observation.MergeableState `json:"mergeability"`
		ObservedAt           time.Time                  `json:"observedAt"`
	}
	if err := json.Unmarshal(entries[0].Payload, &payload); err != nil {
		t.Fatal(err)
	}
	if payload.Repository != baseRepositoryName || payload.PullRequestNumber != 7 || payload.BaseRef != "main" ||
		payload.HeadSHA != fixture.SHA || payload.BaseSHA != fixture.BaseSHA || payload.PreviousMergeability != observation.MergeabilityUnknown ||
		payload.Mergeability != observation.Conflicting || payload.ObservedAt.IsZero() {
		t.Errorf("payload = %+v, want the initial conflict state observed from GitHub", payload)
	}
}

func TestUnverifiedMergeabilityStaysUnknownUntilTheTestMergeMatchesCurrentBase(t *testing.T) {
	h := newHarness(t)
	source := pullRequestSource(7, githubmodel.EventFilter{Event: githubmodel.EventMergeabilityChanged})
	subscription := h.follow(source)
	pullRequestPath := "/repos/owner/repo/pulls/7"
	commitPath := "/repos/owner/repo/git/commits/" + fixture.MergeCommitSHA
	h.fake.Respond(pullRequestPath, http.StatusOK, nil,
		`{"number":7,"state":"open","merged":false,"base":{"ref":"main","sha":"`+fixture.BaseSHA+`"},"mergeable":false,"head":{"sha":"`+fixture.SHA+`","repo":{"id":100,"full_name":"owner/repo"}}}`)
	claim := h.claim()
	h.reconcileAll(claim)
	initialEntries := h.entries()
	if len(initialEntries) != 1 {
		t.Fatalf("%d entries after the initial conflict, want its transition", len(initialEntries))
	}
	initialEvent, ok := initialEntries[0].Event.(githubmodel.MergeabilityEvent)
	if !ok || initialEvent.Sequence <= 0 {
		t.Fatalf("initial event identity = %#v, want sequenced transition", initialEntries[0].Event)
	}
	if got := h.text(`SELECT mergeability::text FROM github_pull_request WHERE repository_id = $1 AND number = 7`, baseRepository); got != "CONFLICTING" {
		t.Fatalf("persisted mergeability after the initial observation = %q, want CONFLICTING", got)
	}
	h.fake.Restore(pullRequestPath)
	h.world.update(func(w *world) { w.base = fixture.OtherBaseSHA })
	// GitHub says the PR is mergeable, but its test merge still has the previous base as a parent.
	h.fake.Respond(commitPath, http.StatusOK, nil, fixture.MergeCommitBody(fixture.MergeCommitSHA, fixture.BaseSHA, fixture.SHA))
	h.ingest("pull_request", pullRequestPayload(fixture.SHA))
	h.reconcileAll(claim)

	if got := h.text(`SELECT mergeability::text FROM github_pull_request WHERE repository_id = $1 AND number = 7`, baseRepository); got != "UNKNOWN" {
		t.Fatalf("persisted mergeability = %q, want UNKNOWN while the test merge has a stale base parent", got)
	}
	if got := h.text(`SELECT base_sha FROM github_pull_request WHERE repository_id = $1 AND number = 7`, baseRepository); got != fixture.OtherBaseSHA {
		t.Fatalf("persisted base SHA = %q, want current branch tip %s", got, fixture.OtherBaseSHA)
	}
	state, err := h.provider.state.Subject(t.Context(), githubstate.SubjectKey{RepositoryID: baseRepository, Kind: "pull_request", Key: "7"})
	if err != nil {
		t.Fatal(err)
	}
	if state.LastSuccessAt == nil || state.RetryAt == nil || !state.RetryAt.After(time.Now()) {
		t.Fatalf("subject state = %+v, want a successful observation and a durable early retry for UNKNOWN", state)
	}
	if entries := h.entries(); len(entries) != 1 {
		t.Fatalf("%d entries after the unverified positive, want no resolution notice", len(entries))
	}

	// A later poll gets a test merge whose parents match the current base and head. The PR's base.sha is stale,
	// so the proof must be checked against the ref read by the client.
	h.fake.Restore(commitPath)
	h.fake.Respond(pullRequestPath, http.StatusOK, nil,
		`{"number":7,"state":"open","merged":false,"base":{"ref":"main","sha":"`+fixture.BaseSHA+`"},"mergeable":true,"merge_commit_sha":"`+fixture.MergeCommitSHA+`","head":{"sha":"`+fixture.SHA+`","repo":{"id":100,"full_name":"owner/repo"}}}`)
	postgres.Exec(h.t, h.db, `UPDATE github_subject SET next_attempt = now() WHERE repository_id = $1 AND kind = 'pull_request' AND subject_key = '7'`, baseRepository)
	postgres.Exec(h.t, h.db, `UPDATE subscription SET next_attempt = now() WHERE id = $1`, subscription.ID)
	h.fake.Forget()
	h.restart()
	if got := h.text(`SELECT mergeability::text FROM github_pull_request WHERE repository_id = $1 AND number = 7`, baseRepository); got != "UNKNOWN" {
		t.Fatalf("persisted mergeability after restart = %q, want UNKNOWN before the fresh poll", got)
	}
	h.reconcileAll(claim)

	if got := h.text(`SELECT mergeability::text FROM github_pull_request WHERE repository_id = $1 AND number = 7`, baseRepository); got != "MERGEABLE" {
		t.Fatalf("persisted mergeability after restart = %q, want MERGEABLE", got)
	}
	if h.fake.Count("/repos/owner/repo/git/ref/heads/main") != 1 || h.fake.Count(commitPath) != 1 {
		t.Errorf("current-base ref reads = %d, test-merge reads = %d, want one each",
			h.fake.Count("/repos/owner/repo/git/ref/heads/main"), h.fake.Count(commitPath))
	}
	entries := h.entries()
	if len(entries) != 2 {
		t.Fatalf("%d entries after the matching proof, want conflict and resolution transitions", len(entries))
	}
	if event, ok := entries[1].Event.(githubmodel.MergeabilityEvent); !ok || event.Sequence <= initialEvent.Sequence {
		t.Fatalf("resolution event identity = %#v, want sequenced transition", entries[1].Event)
	}
	var notice struct {
		PreviousMergeability observation.MergeableState `json:"previousMergeability"`
		Mergeability         observation.MergeableState `json:"mergeability"`
		BaseSHA              string                     `json:"baseSha"`
		HeadSHA              string                     `json:"headSha"`
		MergeCommit          *observation.MergeCommit   `json:"mergeCommit"`
	}
	if err := json.Unmarshal(entries[1].Payload, &notice); err != nil {
		t.Fatal(err)
	}
	if notice.PreviousMergeability != observation.Conflicting || notice.Mergeability != observation.Mergeable ||
		notice.BaseSHA != fixture.OtherBaseSHA || notice.HeadSHA != fixture.SHA || notice.MergeCommit == nil ||
		*notice.MergeCommit != (observation.MergeCommit{SHA: fixture.MergeCommitSHA, BaseSHA: fixture.OtherBaseSHA, HeadSHA: fixture.SHA}) {
		t.Errorf("resolution payload = %+v, want a mergeable notice proved against current refs", notice)
	}
}

func TestSharedErrorsAreProjectedWithoutBeingCopiedIntoSubscriptions(t *testing.T) {
	h := newHarness(t)
	first := h.follow(pullRequestSource(7))
	second := h.follow(pullRequestSource(7))
	h.world.update(func(w *world) { w.limited = true })
	for range 2 {
		claim := h.claim()
		due := h.next(claim)
		deferred := fixture.AsError[*sources.ProviderDeferred](t, h.provider.Process(t.Context(), claim, due))
		if err := h.store.SourceDeferred(t.Context(), claim, due, deferred.Until, deferred.Reason); err != nil {
			t.Fatal(err)
		}
	}

	views := []subscriptionstore.Subscription{h.subscription(first.ID), h.subscription(second.ID)}
	requireEqual(t, views[0].SourceStatus, views[1].SourceStatus)
	if failure := views[0].SourceStatus.(sourceadapter.GitHubStatus).Status.Access[0].Failure; failure == nil || failure.Kind != model.FailureRateLimited {
		t.Errorf("access failure = %+v, want a rate limit", failure)
	}
	for _, view := range views {
		if view.Failure != nil || view.LastSuccessAt != nil {
			t.Errorf("subscription %s = %+v, want no failure and no success of its own", view.ID, view)
		}
	}
	if rows := postgres.Count(h.t, h.db, `SELECT count(*) FROM github_repository_access`); rows != 1 {
		t.Errorf("%d access rows, want 1", rows)
	}
	entries := h.entries()
	if len(entries) != 0 {
		t.Errorf("entries = %+v, want nothing", entries)
	}
}

func TestARefreshThatFailsIsRecordedOnItsSharedRowByKind(t *testing.T) {
	for name, scenario := range map[string]struct {
		fail func(*harness)
		kind model.SourceFailureKind
	}{
		"GitHub failing": {
			func(h *harness) { h.fake.Respond("/repositories/100", http.StatusBadGateway, nil, "") }, model.FailureUnavailable,
		},
		"a request GitHub refuses": {
			func(h *harness) { h.fake.Respond("/repositories/100", http.StatusUnprocessableEntity, nil, "") }, model.FailureProcessingError,
		},
		"a suspended installation": {
			func(h *harness) {
				h.fake.Respond("/repos/owner/repo/installation", http.StatusOK, nil, `{"id": 11, "suspended_at": "2026-01-01T00:00:00Z"}`)
			}, model.FailureAccessDenied,
		},
		"access revoked": {
			func(h *harness) { h.world.update(func(w *world) { w.revoked = true }) }, model.FailureAccessDenied,
		},
		"a repository without its name": {
			func(h *harness) { h.fake.Respond("/repositories/100", http.StatusOK, nil, `{"id": 100}`) }, model.FailureProcessingError,
		},
	} {
		t.Run(name, func(t *testing.T) {
			h := newHarness(t)
			subscription := h.follow(pullRequestSource(7))
			scenario.fail(h)
			claim := h.claim()
			due := h.next(claim)

			before := time.Now()
			deferred := fixture.AsError[*sources.ProviderDeferred](t, h.provider.Process(t.Context(), claim, due))
			if deferred.Until.Before(before.Add(time.Minute)) || deferred.Until.After(time.Now().Add(time.Minute)) {
				t.Errorf("deferred until %v, want %v after the failure", deferred.Until, time.Minute)
			}
			view := h.subscription(subscription.ID)
			if view.Failure != nil {
				t.Errorf("subscription failure = %+v, want the shared row's alone", view.Failure)
			}
			if recorded := view.SourceStatus.(sourceadapter.GitHubStatus).Status.Access[0].Failure; recorded == nil || recorded.Kind != scenario.kind {
				t.Errorf("access failure = %+v, want kind %s", recorded, scenario.kind)
			}

			requests := h.fake.Total()
			fixture.AsError[*sources.ProviderDeferred](t, h.provider.Process(t.Context(), claim, due))
			if h.fake.Total() != requests {
				t.Error("GitHub was asked again during the backoff")
			}
		})
	}
}

func TestACallerThatGoesAwayDoesNotFailTheSharedRow(t *testing.T) {
	h := newHarness(t)
	subscription := h.follow(pullRequestSource(7))
	entered := make(chan struct{})
	var once sync.Once
	h.world.update(func(w *world) {
		w.onRequest = func(ctx context.Context, path string) {
			if path == "/repositories/100" {
				once.Do(func() { close(entered) })
				<-ctx.Done()
			}
		}
	})
	claim := h.claim()
	due := h.next(claim)

	ctx, cancel := context.WithCancel(t.Context())
	result := make(chan error, 1)
	go func() { result <- h.provider.Process(ctx, claim, due) }()
	<-entered
	cancel()
	if err := <-result; !errors.Is(err, context.Canceled) {
		t.Fatalf("error = %v, want the caller's cancellation", err)
	}
	// The caller learned nothing about GitHub, so the row is neither failed nor valid; its lease runs out.
	access := h.subscription(subscription.ID).SourceStatus.(sourceadapter.GitHubStatus).Status.Access[0]
	if access.Failure != nil || access.CurrentlyValid || access.RefreshingUntil == nil {
		t.Errorf("access = %+v, want an unfinished refresh without a failure", access)
	}
}

func TestAnInvalidationDuringARefreshFencesIt(t *testing.T) {
	for _, event := range []string{"installation", "installation_repositories"} {
		t.Run(event, func(t *testing.T) {
			h := newHarness(t)
			subscription := h.follow(pullRequestSource(7))
			var once sync.Once
			h.world.update(func(w *world) {
				w.onRequest = func(_ context.Context, path string) {
					if path == "/repositories/100" {
						once.Do(func() {
							if err := h.deliver(event, installationEvent("removed")); err != nil {
								t.Error(err)
							}
						})
					}
				}
			})
			claim := h.claim()
			fixture.AsError[*sources.ProviderDeferred](t, h.provider.Process(t.Context(), claim, h.next(claim)))
			if h.subscription(subscription.ID).SourceStatus.(sourceadapter.GitHubStatus).Status.Access[0].CurrentlyValid {
				t.Fatal("a refresh read before the invalidation was recorded")
			}

			// Nothing was kept of the interrupted refresh: the next read refreshes the access afresh.
			h.reconcile(claim)
			if !h.subscription(subscription.ID).SourceStatus.(sourceadapter.GitHubStatus).Status.Access[0].CurrentlyValid {
				t.Error("the access was not validated after the invalidation")
			}
		})
	}
}

func TestTheRepositoryIsReadByItsNumericIdentityAfterARename(t *testing.T) {
	h := newHarness(t)
	subscription := h.follow(pullRequestSource(7))
	h.fake.Respond("/repositories/100", http.StatusOK, nil, `{"id": 100, "full_name": "owner/renamed"}`)
	h.reconcile(h.claim())

	for _, path := range []string{"/repos/owner/renamed/installation", "/repos/owner/renamed/pulls/7"} {
		if h.fake.Count(path) != 1 {
			t.Errorf("%d requests for %s, want 1", h.fake.Count(path), path)
		}
	}
	if name := h.text(`SELECT full_name FROM github_repository WHERE repository_id = 100`); name != "owner/renamed" {
		t.Errorf("repository name = %q, want the one GitHub reports", name)
	}
	view := h.subscription(subscription.ID)
	if source := view.Source.(sourceadapter.GitHubSource); source.Repository != baseRepositoryName {
		t.Errorf("subscription repository = %q, want the one it was created with", source.Repository)
	}
	if !view.SourceStatus.(sourceadapter.GitHubStatus).Status.Access[0].CurrentlyValid {
		t.Error("the renamed repository's access is not valid")
	}
}

func TestAnAccessIsRefreshedByOneWorkerAtATime(t *testing.T) {
	h := newHarness(t)
	h.follow(pullRequestSource(7))
	entered, resume := make(chan struct{}), make(chan struct{})
	var once sync.Once
	h.world.update(func(w *world) {
		w.onRequest = func(ctx context.Context, path string) {
			if path == "/repositories/100" {
				once.Do(func() { close(entered) })
				select {
				case <-resume:
				case <-ctx.Done():
				}
			}
		}
	})
	h.fake.Forget()
	slow := h.provider
	var fence githubstate.AccessFence
	result := make(chan error, 1)
	go func() {
		var err error
		fence, err = slow.refreshAccess(t.Context(), baseAccess)
		result <- err
	}()
	<-entered

	h.restart()
	_, err := h.provider.refreshAccess(t.Context(), baseAccess)
	fixture.AsError[*githubstate.RefreshDeferredError](t, err)
	close(resume)
	if err := <-result; err != nil {
		t.Fatal(err)
	}
	requireEqual(t, fence.Key, baseAccess)
	if h.fake.Count("/repositories/100") != 1 || h.fake.Count("/repos/owner/repo/installation") != 1 {
		t.Errorf("%d reads of the repository and %d of its installation, want one each",
			h.fake.Count("/repositories/100"), h.fake.Count("/repos/owner/repo/installation"))
	}
}

func TestCrossRepositoryPRUsesOnlyBaseAccessAndCI(t *testing.T) {
	h := newHarness(t)
	h.world.update(func(w *world) { w.fork = true })
	h.fake.Respond("/repos/fork/repo/installation", http.StatusForbidden, nil, "")
	h.follow(pullRequestSource(7))
	h.ingest("check_run", checkInFork(fixture.SHA, forkInstallation))
	h.ingest("check_run", check(fixture.SHA))
	h.ingest("issue_comment", comment(7))
	claim := h.claim()
	h.reconcileAll(claim)
	requireEqual(t, payloads(t, h.entries()), []any{
		asJSON(t, checkNotification(fixture.SHA, baseRepository, baseRepositoryName)),
		asJSON(t, commentNotification(7)),
	})
	if got := h.fake.Count(checkRunsPath); got != 1 || h.fake.Count(commitStatusesPath) != 1 {
		t.Fatalf("base check reads = %d, status reads = %d, want one each", got, h.fake.Count(commitStatusesPath))
	}
	if grants := postgres.Count(t, h.db, `SELECT count(*) FROM github_repository_access WHERE repository_id = $1`, forkRepository); grants != 0 {
		t.Fatalf("PR created %d fork grants", grants)
	}
	for _, path := range []string{"/repos/fork/repo/installation", "/repos/fork/repo", "/repositories/200", "/app/installations/22/access_tokens"} {
		if n := h.fake.Count(path); n != 0 {
			t.Errorf("%s called %d times for a PR in the base repository", path, n)
		}
	}
}

func TestExplicitForkCommitSubscriptionGetsOnlyForkChecks(t *testing.T) {
	h := newHarness(t)
	h.world.update(func(w *world) { w.fork = true })
	pr := h.follow(pullRequestSource(7))
	fork := h.follow(githubmodel.Source{Repository: "fork/repo", Subject: githubmodel.CommitSubject{SHA: fixture.SHA}})
	h.ingest("check_run", checkInFork(fixture.SHA, forkInstallation))
	h.ingest("check_run", check(fixture.SHA))
	h.reconcileAll(h.claim())
	entries := h.entries()
	if len(entries) != 2 {
		t.Fatalf("entries = %v, want a check for each repository", entries)
	}
	for _, entry := range entries {
		var payload struct {
			Repository struct {
				ID int64 `json:"id"`
			} `json:"repository"`
		}
		if err := json.Unmarshal(entry.Payload, &payload); err != nil {
			t.Fatal(err)
		}
		switch payload.Repository.ID {
		case baseRepository:
			requireEqual(t, entry.SubscriptionIDs, sortedIDs(pr.ID))
		case forkRepository:
			requireEqual(t, entry.SubscriptionIDs, sortedIDs(fork.ID))
		default:
			t.Fatalf("unexpected repository %d", payload.Repository.ID)
		}
	}
	if h.fake.Count("/repos/fork/repo/commits/"+fixture.SHA+"/check-runs") != 0 || h.fake.Count("/repos/fork/repo/commits/"+fixture.SHA+"/status") != 0 {
		t.Error("PR polled the contributor repository")
	}
}

func TestAWebhookRacingTheBootstrapFencesTheReadAndKeepsBothRevisionAssociations(t *testing.T) {
	h := newHarness(t)
	h.follow(pullRequestSource(7, githubmodel.EventFilter{Event: githubmodel.EventCheckRun}))
	h.ingest("check_run", check(nextSHA))
	h.ingest("check_run", check(fixture.SHA))
	var once sync.Once
	h.world.update(func(w *world) {
		w.onRequest = func(_ context.Context, path string) {
			if strings.HasSuffix(path, "/pulls/7") {
				once.Do(func() {
					if err := h.deliver("pull_request", pullRequestPayload(nextSHA)); err != nil {
						t.Error(err)
					}
				})
			}
		}
	})
	claim := h.claim()
	fixture.AsError[*sources.ProviderDeferred](t, h.provider.Process(t.Context(), claim, h.next(claim)))
	h.reconcileAll(claim)
	requireEqual(t, payloads(t, h.entries()), []any{
		asJSON(t, checkNotification(nextSHA, baseRepository, baseRepositoryName)),
		asJSON(t, checkNotification(fixture.SHA, baseRepository, baseRepositoryName)),
	})

	// A delayed older observation cannot erase the newer one.
	requests := h.fake.Count("/repos/owner/repo/pulls/7")
	h.ingest("pull_request", pullRequestPayload(fixture.SHA))
	h.ingest("check_run", check(nextSHA))
	h.reconcileAll(claim)
	if got := h.fake.Count("/repos/owner/repo/pulls/7") - requests; got != 1 {
		t.Errorf("%d PR reads, want one after the PR webhook invalidates the subject", got)
	}
	if count := len(h.entries()); count != 3 {
		t.Errorf("mailbox entries = %d, want 3", count)
	}
}

func TestBranchActivityAndAFixedCommit(t *testing.T) {
	for kind, want := range map[string]int{"branch": 4, "commit": 1} {
		t.Run(kind, func(t *testing.T) {
			h := newHarness(t)
			var subject githubmodel.Subject = githubmodel.BranchSubject{Name: "devel"}
			if kind == "commit" {
				subject = githubmodel.CommitSubject{SHA: fixture.SHA}
			}
			h.follow(githubmodel.Source{Repository: baseRepositoryName, Subject: subject})
			base := map[string]any{
				"installation": map[string]any{"id": baseInstallation},
				"repository":   repositoryPayload(baseRepository, baseRepositoryName),
			}
			h.ingest("push", merged(base, map[string]any{"ref": "refs/heads/devel", "after": fixture.SHA}))
			h.world.update(func(w *world) { w.head = nextSHA })
			h.ingest("check_run", check(fixture.SHA))
			h.ingest("delete", merged(base, map[string]any{"ref": "devel", "ref_type": "branch"}))
			if kind == "branch" {
				h.world.update(func(w *world) { w.head = "" })
			} else {
				// A fixed commit that does not match cannot become a match later.
				h.ingest("check_run", check(nextSHA))
			}
			h.reconcile(h.claim())
			if entries := h.entries(); len(entries) != want {
				t.Errorf("%d entries, want %d", len(entries), want)
			}
		})
	}
}

func TestAMatchingPageIsNotCappedByTheHistoryOfAssociations(t *testing.T) {
	h := newHarness(t)
	source := pullRequestSource(7, githubmodel.EventFilter{Event: githubmodel.EventCheckRun, Actions: []string{"completed"}})
	// Association history that is older than the subscription and longer than a page.
	for i := range 130 {
		h.ingest("pull_request", pullRequestPayload(fmt.Sprintf("%040x", i)))
	}
	h.follow(source)
	sha := fmt.Sprintf("%040x", 1)
	created := check(sha)
	created["action"] = "created"
	h.ingest("check_run", created)
	for range 130 {
		h.ingest("check_run", check(sha))
	}
	claim := h.claim()
	h.reconcile(claim)
	if count := len(h.entries()); count != fanout.DeliveryPageSize {
		t.Fatalf("mailbox entries = %d after the first page, want %d", count, fanout.DeliveryPageSize)
	}

	// A full page makes the subscription due again at once.
	h.reconcile(claim)
	if entries := h.entries(); len(entries) != 130 {
		t.Fatalf("%d entries after the second page, want 130", len(entries))
	}
	h.requireNoneDue(claim)
}

func TestASubscriptionOfAnotherAppIsASourceChange(t *testing.T) {
	h := newHarness(t)
	h.follow(pullRequestSource(7))
	claim := h.claim()
	due := h.next(claim)
	other, err := NewProvider(h.provider.client, h.provider.fanout, h.provider.state,
		&observerconfig.GitHubApp{AppId: proto.Int32(fixture.AppID + 1)}, testFailureRetry)
	if err != nil {
		t.Fatal(err)
	}

	requests := h.fake.Total()
	failure := fixture.AsError[*sources.ProviderError](t, other.Process(t.Context(), claim, due))
	if failure.Kind != model.FailureSourceChanged || h.fake.Total() != requests {
		t.Errorf("failure = %+v after %d new requests, want a source change without asking GitHub", failure, h.fake.Total()-requests)
	}
}

func TestAuthorizeReturnsTheAccessASourceIsReadUnder(t *testing.T) {
	h := newHarness(t)
	for name, subject := range map[string]githubmodel.Subject{
		"a pull request": githubmodel.PullRequestSubject{Number: 7},
		"an issue":       githubmodel.IssueSubject{Number: 8},
		"a branch":       githubmodel.BranchSubject{Name: "feature/x"},
		"a commit":       githubmodel.CommitSubject{SHA: fixture.SHA},
	} {
		access, err := h.provider.Authorize(t.Context(), githubmodel.Source{Repository: baseRepositoryName, Subject: subject})
		if err != nil || access != baseAccess {
			t.Errorf("%s: Authorize = %+v, %v; want %+v", name, access, err, baseAccess)
		}
	}
	// A branch that does not exist yet can be followed.
	h.world.update(func(w *world) { w.head = "" })
	source := githubmodel.Source{Repository: baseRepositoryName, Subject: githubmodel.BranchSubject{Name: "later"}}
	if access, err := h.provider.Authorize(t.Context(), source); err != nil || access != baseAccess {
		t.Errorf("a branch that does not exist: Authorize = %+v, %v", access, err)
	}
}

func TestAuthorizeFailsWithTheRateLimitAndItsDelay(t *testing.T) {
	h := newHarness(t)
	h.world.update(func(w *world) { w.limited = true })
	_, err := h.provider.Authorize(t.Context(), pullRequestSource(7))
	if limited := fixture.AsError[*client.RateLimitedError](t, err); limited.RetrySeconds != 120 {
		t.Errorf("retry seconds = %d, want the 120 GitHub asked for", limited.RetrySeconds)
	}
}

func TestExplicitForkSubscriptionRequiresItsOwnInstallation(t *testing.T) {
	h := newHarness(t)
	source := githubmodel.Source{Repository: "fork/repo", Subject: githubmodel.CommitSubject{SHA: fixture.SHA}}
	if access, err := h.provider.Authorize(t.Context(), source); err != nil || access != forkAccess {
		t.Fatalf("Authorize explicit repository = %+v, %v", access, err)
	}
	h.fake.Respond("/repos/fork/repo/installation", http.StatusNotFound, nil, "")
	_, err := h.provider.Authorize(t.Context(), source)
	fixture.AsError[*client.NotInstalledError](t, err)
	h.fake.Respond("/repos/fork/repo/installation", http.StatusOK, nil, `{"id": 22, "suspended_at": "2026-01-01T00:00:00Z"}`)
	_, err = h.provider.Authorize(t.Context(), source)
	fixture.AsError[*client.SuspendedError](t, err)
}

func TestAnIssueSubjectMustBeThatIssueAndNotAPullRequest(t *testing.T) {
	h := newHarness(t)
	source := githubmodel.Source{Repository: baseRepositoryName, Subject: githubmodel.IssueSubject{Number: 7}}
	h.fake.Respond("/repos/owner/repo/issues/7", http.StatusOK, nil, `{"number": 7, "pull_request": {}}`)
	_, err := h.provider.Authorize(t.Context(), source)
	fixture.AsError[*client.SourceChangedError](t, err)
	h.fake.Respond("/repos/owner/repo/issues/7", http.StatusNotFound, nil, "")
	_, err = h.provider.Authorize(t.Context(), source)
	fixture.AsError[*client.AccessError](t, err)
}

func TestMergedPullRequestRepairIsOptIn(t *testing.T) {
	for _, poll := range []bool{false, true} {
		t.Run("poll="+strconv.FormatBool(poll), func(t *testing.T) {
			h := newHarness(t)
			source := pullRequestSource(7)
			source.Subject = githubmodel.PullRequestSubject{Number: 7, PollAfterMerge: poll}
			subscription := h.follow(source)
			h.fake.Respond("/repos/owner/repo/pulls/7", http.StatusOK, nil,
				`{"number":7,"state":"closed","merged":true,"base":{"ref":"main","sha":"`+fixture.BaseSHA+`"},"mergeable":true,"head":{"sha":"`+fixture.SHA+`","repo":{"id":100,"full_name":"owner/repo"}}}`)
			h.reconcileAll(h.claim())
			if next := h.subscription(subscription.ID).NextSourceCheckAt; (next != nil) != poll {
				t.Fatalf("merged PR next check = %v, poll after merge = %t", next, poll)
			}
		})
	}
}

func TestClosedPullRequestsRepairOnTheLongerIntervalUntilReopened(t *testing.T) {
	h := newHarness(t)
	subscription := h.follow(pullRequestSource(7))
	subject := githubstate.SubjectKey{RepositoryID: baseRepository, Kind: "pull_request", Key: "7"}
	pullRequestPath := "/repos/owner/repo/pulls/7"
	respond := func(state string, merged bool) {
		h.fake.Respond(pullRequestPath, http.StatusOK, nil,
			`{"number":7,"state":"`+state+`","merged":`+strconv.FormatBool(merged)+`,"base":{"ref":"main","sha":"`+fixture.BaseSHA+`"},"mergeable":true,"head":{"sha":"`+fixture.SHA+`","repo":{"id":100,"full_name":"owner/repo"}}}`)
	}
	nextRepair := func() (time.Time, time.Time) {
		t.Helper()
		state, err := h.provider.state.Subject(t.Context(), subject)
		if err != nil {
			t.Fatal(err)
		}
		next := h.subscription(subscription.ID).NextSourceCheckAt
		if state.LastSuccessAt == nil || next == nil {
			t.Fatalf("subject state = %+v, next source check = %v; want a refreshed subject and a deadline", state, next)
		}
		return *state.LastSuccessAt, *next
	}
	if h.provider.closedPRRepairInterval <= h.provider.prRepairInterval*6/5 {
		t.Fatalf("closed interval %v must exceed the jittered open interval %v for this test", h.provider.closedPRRepairInterval, h.provider.prRepairInterval)
	}
	claim := h.claim()

	respond("closed", false)
	h.reconcileAll(claim)
	refreshed, next := nextRepair()
	if next.Before(refreshed.Add(h.provider.closedPRRepairInterval)) {
		t.Fatalf("closed PR next source check = %v; want at least %v after %v", next, h.provider.closedPRRepairInterval, refreshed)
	}

	respond("open", false)
	reads := h.fake.Count(pullRequestPath)
	h.ingest("pull_request", map[string]any{
		"action": "reopened", "installation": map[string]any{"id": baseInstallation},
		"repository": repositoryPayload(baseRepository, baseRepositoryName),
		"pull_request": map[string]any{
			"number": 7, "state": "open", "merged": false,
			"head": map[string]any{"sha": fixture.SHA}, "base": map[string]any{"ref": "main"},
		},
	})
	h.reconcileAll(claim)
	if h.fake.Count(pullRequestPath) == reads {
		t.Fatal("reopen webhook did not refresh the pull request")
	}
	// A reopen starts the bounded mergeability rechecks; the periodic repair follows them.
	for range 4 {
		state, err := h.provider.state.Subject(t.Context(), subject)
		if err != nil {
			t.Fatal(err)
		}
		if state.RetryAt == nil {
			break
		}
		postgres.Exec(h.t, h.db, `UPDATE github_subject SET next_attempt = now() WHERE repository_id = $1 AND kind = 'pull_request' AND subject_key = '7'`, baseRepository)
		postgres.Exec(h.t, h.db, `UPDATE subscription SET next_attempt = now() WHERE id = $1`, subscription.ID)
		h.reconcileAll(claim)
	}
	refreshed, next = nextRepair()
	if next.Before(refreshed.Add(h.provider.prRepairInterval)) || !next.Before(refreshed.Add(h.provider.closedPRRepairInterval)) {
		t.Fatalf("reopened PR next source check = %v after %v; want the open interval %v plus jitter",
			next, refreshed, h.provider.prRepairInterval)
	}
}
