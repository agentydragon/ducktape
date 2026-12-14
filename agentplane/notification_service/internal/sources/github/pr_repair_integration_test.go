package github

import (
	"fmt"
	"net/http"
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/notification_service/internal/sources"
	githubmodel "github.com/agentydragon/ducktape/agentplane/notification_service/internal/sources/github/model" // Distinguishes GitHub-owned types from common notification model types.
	fixture "github.com/agentydragon/ducktape/agentplane/notification_service/internal/sources/github/testing"
	"github.com/agentydragon/ducktape/agentplane/testing/metrics"
	"github.com/agentydragon/ducktape/agentplane/testing/postgres"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
)

func TestPeriodicPRRepairConvergesWithoutWebhooksAfterRestart(t *testing.T) {
	h := newHarness(t)
	first := h.follow(pullRequestSource(7), "first")
	second := h.follow(pullRequestSource(7), "second")
	claim := h.claim()
	h.reconcileAll(claim)
	if err := h.store.ReleaseSource(t.Context(), claim); err != nil {
		t.Fatal(err)
	}
	firstNext := h.subscription(first.ID).NextSourceCheckAt
	secondNext := h.subscription(second.ID).NextSourceCheckAt
	if firstNext == nil || secondNext == nil || !firstNext.Equal(*secondNext) || !firstNext.After(time.Now()) {
		t.Fatalf("next PR checks = %v, %v; want one shared future time", firstNext, secondNext)
	}
	if len(h.entries(first.SessionID)) != 0 {
		t.Fatal("initial open PR should produce no events")
	}

	h.world.update(func(w *world) { w.head = nextSHA })
	h.fake.Respond("/repos/owner/repo/pulls/7", http.StatusOK, nil, fmt.Sprintf(
		`{"number":7,"state":"closed","merged":true,"base":{"ref":"main","sha":%q},"mergeable":null,"head":{"sha":%q,"repo":{"id":100,"full_name":"owner/repo"}}}`,
		fixture.BaseSHA, nextSHA))
	newChecksPath := "/repos/owner/repo/commits/" + nextSHA + "/check-runs"
	newStatusesPath := "/repos/owner/repo/commits/" + nextSHA + "/status"
	h.fake.Respond(newChecksPath, http.StatusOK, nil, fmt.Sprintf(
		`{"total_count":1,"check_runs":[{"id":31,"name":"build","head_sha":%q,"status":"completed","conclusion":"success"}]}`, nextSHA))
	h.fake.Respond(newStatusesPath, http.StatusOK, nil, fmt.Sprintf(
		`{"sha":%q,"state":"success","total_count":1,"statuses":[{"id":32,"context":"compile","state":"success"}]}`, nextSHA))
	h.fake.Respond(reviewsPath, http.StatusOK, nil, reviewList("APPROVED"))
	// Move the previously recorded clocks back to simulate an hour passing with no deliveries.
	postgres.Exec(t, h.db, `
        UPDATE subscription SET next_attempt = next_attempt - interval '1 hour';
        UPDATE github_subject SET last_success_at = last_success_at - interval '1 hour';
        UPDATE github_commit_refresh SET last_success_at = last_success_at - interval '1 hour';
        UPDATE github_review_refresh SET last_success_at = last_success_at - interval '1 hour';
        UPDATE github_repository_access SET valid_until = valid_until - interval '1 hour'`)
	h.fake.Forget()
	h.restart()
	w := sources.Worker{Store: h.store, Providers: map[string]sources.Provider{"github": h.provider}}
	var processed int
	for ; processed < 8; processed++ {
		worked, err := w.ProcessOne(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		if !worked {
			break
		}
	}
	if processed < 2 || processed == 8 {
		t.Fatalf("repair processed %d jobs; want both subscriptions to settle", processed)
	}
	if got := h.text(`SELECT state || ' ' || head_sha FROM github_pull_request WHERE repository_id = $1 AND number = 7`, baseRepository); got != "MERGED "+nextSHA {
		t.Fatalf("snapshot = %q; want the new head and merged lifecycle", got)
	}

	wantEvents := map[githubmodel.EventName]bool{
		githubmodel.EventPullRequest: true, githubmodel.EventPullRequestReview: true,
		githubmodel.EventCheckRun: true, githubmodel.EventStatus: true,
	}
	for _, entry := range h.entries(first.SessionID) {
		event, ok := entry.Event.(githubmodel.ObservationEvent)
		if !ok || !wantEvents[event.Event] {
			t.Fatalf("unexpected entry identity: %#v", entry.Event)
		}
		delete(wantEvents, event.Event)
		requireEqual(t, entry.SubscriptionIDs, sortedIDs(first.ID, second.ID))
	}
	if len(wantEvents) != 0 {
		t.Fatalf("missing periodic observations: %v", wantEvents)
	}
	for _, path := range []string{"/repos/owner/repo/pulls/7", newChecksPath, newStatusesPath, reviewsPath} {
		if calls := h.fake.Count(path); calls != 1 {
			t.Errorf("GitHub calls to %s = %d; want one shared read", path, calls)
		}
	}
}

func TestPRMaintenanceSeedsOnlyIdleLiveFollowers(t *testing.T) {
	h := newHarness(t)
	idle := h.follow(pullRequestSource(7), "idle")
	cancelled := h.follow(pullRequestSource(8), "cancelled")
	expired := h.follow(pullRequestSource(9), "expired")
	retrying := h.follow(pullRequestSource(10), "retrying")
	postgres.Exec(t, h.db, `UPDATE subscription SET next_attempt = NULL`)
	postgres.Exec(t, h.db, `UPDATE subscription SET cancelled = true WHERE id = $1`, cancelled.ID)
	postgres.Exec(t, h.db, `UPDATE subscription SET expires_at = now() - interval '1 day' WHERE id = $1`, expired.ID)
	postgres.Exec(t, h.db, `UPDATE subscription SET next_attempt = now() + interval '5 minutes' WHERE id = $1`, retrying.ID)
	var retryAt time.Time
	if err := h.db.QueryRowContext(t.Context(), `SELECT next_attempt FROM subscription WHERE id = $1`, retrying.ID).Scan(&retryAt); err != nil {
		t.Fatal(err)
	}
	interval := h.settings.PRRepairInterval()
	maintenance := Maintenance{Fanout: h.provider.fanout, Provider: h.provider}
	start := time.Now()
	if err := maintenance.Cleanup(t.Context()); err != nil {
		t.Fatal(err)
	}
	var seeded time.Time
	if err := h.db.QueryRowContext(t.Context(), `SELECT next_attempt FROM subscription WHERE id = $1`, idle.ID).Scan(&seeded); err != nil {
		t.Fatal(err)
	}
	if seeded.Before(start) || seeded.After(time.Now().Add(interval)) {
		t.Fatalf("seeded deadline = %v; want a time during the next %v", seeded, interval)
	}
	if err := maintenance.Cleanup(t.Context()); err != nil {
		t.Fatal(err)
	}
	if unchanged := postgres.Count(t, h.db, `
        SELECT count(*) FROM subscription WHERE (id = $1 AND next_attempt = $2) OR
        (id = $3 AND next_attempt = $4) OR (id IN ($5, $6) AND next_attempt IS NULL)`,
		idle.ID, seeded, retrying.ID, retryAt, cancelled.ID, expired.ID); unchanged != 4 {
		t.Fatalf("unchanged schedules = %d; want all four", unchanged)
	}
}

func requireBudgetCount(t *testing.T, data map[string]metricdata.Metrics, name, resource, scope, outcome string, want int64) {
	t.Helper()
	labels := []attribute.KeyValue{attribute.String("resource", resource), attribute.String("scope", scope)}
	if outcome != "" {
		labels = append(labels, attribute.String("outcome", outcome))
	}
	expected := attribute.NewSet(labels...)
	for _, point := range data[name].Data.(metricdata.Sum[int64]).DataPoints {
		if point.Attributes.Equals(&expected) {
			if point.Value != want {
				t.Errorf("%s %v = %d, want %d", name, labels, point.Value, want)
			}
			return
		}
	}
	t.Errorf("missing %s %v", name, labels)
}

func TestPRRequestBudgetPersistsDebtAndLetsAnAdmittedCollectionFinish(t *testing.T) {
	reader := metrics.Global(t)
	h := newHarness(t)
	reviewsOnly := githubmodel.EventFilter{Event: githubmodel.EventPullRequestReview}
	h.follow(pullRequestSource(7, reviewsOnly), "first")
	h.follow(pullRequestSource(8, reviewsOnly), "second")
	claim := h.claim()
	h.reconcileAll(claim)
	if err := h.store.ReleaseSource(t.Context(), claim); err != nil {
		t.Fatal(err)
	}

	beforePages := metrics.Collect(t, reader)
	requireBudgetCount(t, beforePages, apiRequestsMetric, "pull_request_review", "installation", "admitted", 2)
	requireBudgetCount(t, beforePages, apiRequestsMetric, "pull_request_review", "installation", "local_pacing", 0)
	h.provider.prRequestSpacing = time.Hour
	h.provider.prRequestBurst = 1
	h.fake.Forget()
	h.fake.Handler = func(w http.ResponseWriter, r *http.Request, path string) bool {
		if path == reviewsPath && r.URL.Query().Get("page") == "1" {
			w.Header().Set("Link", `<https://github.example.test/repos/owner/repo/pulls/7/reviews?page=2>; rel="next"`)
			fmt.Fprint(w, "[]")
			return true
		}
		return h.world.serve(w, r, path)
	}
	postgres.Exec(t, h.db, `
        UPDATE github_pr_api_budget SET request_clock = now() - interval '1 second';
        UPDATE github_review_refresh SET last_success_at = last_success_at - interval '1 hour'
            WHERE subject_key = '7';
        UPDATE subscription SET next_attempt = next_attempt - interval '1 hour'
            WHERE github_subject_key = '7'`)
	first := sources.Worker{Store: h.store, Providers: map[string]sources.Provider{"github": h.provider}}
	if worked, err := first.ProcessOne(t.Context()); err != nil || !worked {
		t.Fatalf("first repair = %v, %v; want one processed job", worked, err)
	}
	if calls := h.fake.Count(reviewsPath); calls != 2 {
		t.Fatalf("review requests = %d; want both pages with one request of initial credit", calls)
	}

	h.restart()
	h.provider.prRequestSpacing = time.Hour
	h.provider.prRequestBurst = 1
	postgres.Exec(t, h.db, `
        UPDATE github_review_refresh SET last_success_at = last_success_at - interval '1 hour'
            WHERE subject_key = '8';
        UPDATE subscription SET next_attempt = next_attempt - interval '1 hour'
            WHERE github_subject_key = '8'`)
	second := sources.Worker{Store: h.store, Providers: map[string]sources.Provider{"github": h.provider}}
	before := h.fake.Total()
	if worked, err := second.ProcessOne(t.Context()); err != nil || !worked {
		t.Fatalf("second repair = %v, %v; want one deferred job", worked, err)
	}
	if after := h.fake.Total(); after != before {
		t.Fatalf("requests = %d; want no call before the shared budget recovers", after-before)
	}
	if working := postgres.Count(t, h.db, `
        SELECT count(*) FROM github_review_refresh WHERE subject_key = '8' AND claim IS NULL AND error IS NULL`); working != 1 {
		t.Fatal("budget admission should release the review lease without recording a GitHub error")
	}
	data := metrics.Collect(t, reader)
	requireBudgetCount(t, data, apiRequestsMetric, "pull_request_review", "installation", "admitted", 4)
	requireBudgetCount(t, data, apiRequestsMetric, "pull_request_review", "installation", "local_pacing", 1)
	requireBudgetCount(t, data, apiRateLimitsMetric, "pull_request_review", "installation", "", 0)

	// Another denial must not restart the wait. Simulate elapsed time rather
	// than sleeping, then admit a new process with a cold token cache.
	postgres.Exec(t, h.db, `
		UPDATE github_review_refresh SET api_wait_since = api_wait_since - interval '90 seconds'
			WHERE subject_key = '8';
		UPDATE subscription SET next_attempt = now() WHERE github_subject_key = '8'`)
	if worked, err := second.ProcessOne(t.Context()); err != nil || !worked || h.fake.Total() != before {
		t.Fatalf("repeated deferral = %v, %v, requests = %d", worked, err, h.fake.Total()-before)
	}
	if _, ok := metrics.Collect(t, reader)[apiWaitMetric]; ok {
		t.Fatal("unexpected wait sample before readmission")
	}
	h.restart()
	postgres.Exec(t, h.db, `
		UPDATE github_pr_api_budget SET request_clock = now();
		UPDATE subscription SET next_attempt = now() WHERE github_subject_key = '8'`)
	h.reconcileAll(h.claim())
	histogram := metrics.Collect(t, reader)[apiWaitMetric].Data.(metricdata.Histogram[float64])
	labels := attribute.NewSet(attribute.String("resource", "pull_request_review"))
	if len(histogram.DataPoints) != 1 {
		t.Fatalf("wait samples = %+v, want only reviews", histogram.DataPoints)
	}
	point := histogram.DataPoints[0]
	if !point.Attributes.Equals(&labels) || point.Count != 1 || point.Sum < 90 || point.Sum > 120 {
		t.Fatalf("wait = %+v, want one review wait from the first denial", point)
	}
	if waiting := postgres.Count(t, h.db, "SELECT count(*) FROM github_review_refresh WHERE api_wait_since IS NOT NULL"); waiting != 0 {
		t.Fatal("readmitted review kept its wait marker")
	}
}

func TestPRBudgetSharesProviderBackoffAcrossResourcesInOneInstallation(t *testing.T) {
	reader := metrics.Global(t)
	h := newHarness(t)
	sub := h.follow(pullRequestSource(7), "follow")
	claim := h.claim()
	h.reconcileAll(claim)
	if err := h.store.ReleaseSource(t.Context(), claim); err != nil {
		t.Fatal(err)
	}
	h.fake.Forget()
	h.fake.Respond(checkRunsPath, http.StatusTooManyRequests, map[string]string{"Retry-After": "120"}, "")
	postgres.Exec(t, h.db, `
		UPDATE github_commit_refresh SET last_success_at = last_success_at - interval '1 hour';
		UPDATE subscription SET next_attempt = next_attempt - interval '1 hour'`)
	h.reconcileAll(h.claim())

	if checks, statuses := h.fake.Count(checkRunsPath), h.fake.Count(commitStatusesPath); checks != 1 || statuses != 0 {
		t.Fatalf("requests = %d checks, %d statuses; want the check's rate limit to defer the status request", checks, statuses)
	}
	data := metrics.Collect(t, reader)
	requireBudgetCount(t, data, apiRateLimitsMetric, "check_run", "installation", "", 1)
	requireBudgetCount(t, data, apiRequestsMetric, "status", "installation", "github_backoff", 1)
	requireBudgetCount(t, data, apiRequestsMetric, "status", "installation", "local_pacing", 0)
	requireBudgetCount(t, data, apiRateLimitsMetric, "status", "installation", "", 0)
	next := h.subscription(sub.ID).NextSourceCheckAt
	if next == nil || time.Until(*next) < 110*time.Second || time.Until(*next) > 120*time.Second {
		t.Fatalf("next check = %v; want GitHub's retry delay", next)
	}
	h.restart()
	ctx := t.Context()
	app, spacing, burst := h.provider.appID, h.provider.prRequestSpacing, h.provider.prRequestBurst
	if _, err := h.provider.state.TakeAPIRequest(ctx, app, baseInstallation, spacing, burst, true); err == nil {
		t.Fatal("another replica admitted a continuation before the provider backoff")
	}
	if _, err := h.provider.state.TakeAPIRequest(ctx, app, forkInstallation, spacing, burst, false); err != nil {
		t.Fatalf("GitHub rate limit escaped to another installation: %v", err)
	}
}

func TestPRBudgetSeparatesAppDiscoveryFromInstallationAndTokenMint(t *testing.T) {
	reader := metrics.Global(t)
	h := newHarness(t)
	h.follow(pullRequestSource(7), "follow")
	// Authorization at subscription creation is outside the PR repair budget.
	before := metrics.Collect(t, reader)
	requireBudgetCount(t, before, apiRequestsMetric, "access", "app", "admitted", 0)
	requireBudgetCount(t, before, apiRequestsMetric, "access", "installation", "admitted", 0)

	h.restart() // Discard the installation token cached during authorization.
	postgres.Exec(t, h.db, "UPDATE github_repository_access SET valid_until = NULL")
	h.fake.Respond("/repos/owner/repo/installation", http.StatusOK,
		map[string]string{"X-RateLimit-Remaining": "0"}, `{"id":11}`)
	h.reconcileAll(h.claim())
	data := metrics.Collect(t, reader)
	requireBudgetCount(t, data, apiRequestsMetric, "access", "installation", "admitted", 2)
	requireBudgetCount(t, data, apiRequestsMetric, "access", "app", "admitted", 1)
	requireBudgetCount(t, data, apiRateLimitsMetric, "access", "app", "", 1)
	requireBudgetCount(t, data, apiRateLimitsMetric, "access", "installation", "", 0)
}
