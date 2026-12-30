package github

import (
	"net/http"
	"testing"

	fixture "github.com/agentydragon/ducktape/agentplane/github_observer/internal/sources/github/testing" // Shared fake API package defines the test App ID.
	"github.com/agentydragon/ducktape/agentplane/subscriptions/github/model"
	"github.com/agentydragon/ducktape/agentplane/testing/metrics"
	"github.com/agentydragon/ducktape/agentplane/testing/postgres"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
)

func TestPRRefreshMetricsCountDistinctSelectedActiveResources(t *testing.T) {
	h := newHarness(t)
	h.follow(pullRequestSource(7))
	h.follow(pullRequestSource(7))
	h.follow(pullRequestSource(8, model.EventFilter{Event: model.EventPullRequest}))
	expired := h.follow(pullRequestSource(10))

	postgres.Exec(t, h.db, `UPDATE subscription SET expires_at = now() - interval '1 second' WHERE id = $1`, expired.ID)
	postgres.Exec(t, h.db, `
		UPDATE github_repository_access SET
			last_success_at = now() - interval '1 minute',
			error_kind = NULL, error = NULL, error_since = NULL, error_observed_at = NULL, next_attempt = NULL,
			checked_at = now() - interval '1 minute', valid_until = now() + interval '5 minutes',
			validated_installation_generation = (SELECT generation FROM github_installation
				WHERE app_id = github_repository_access.app_id AND installation_id = github_repository_access.installation_id)`)
	postgres.Exec(t, h.db, `
		UPDATE github_subject SET last_success_at = now() - interval '1 minute', next_attempt = NULL
			WHERE kind = 'pull_request' AND subject_key = '7'`)
	postgres.Exec(t, h.db, `
		INSERT INTO github_commit_refresh
			(app_id, installation_id, repository_id, subject_kind, subject_key, event, generation, last_success_at)
		VALUES ($1, $2, $3, 'pull_request', '7', 'check_run', 0, now() - interval '15 minutes')`,
		fixture.AppID, baseInstallation, baseRepository)
	postgres.Exec(t, h.db, `
		INSERT INTO github_review_refresh
			(app_id, installation_id, repository_id, subject_kind, subject_key, generation, last_success_at,
			 error_kind, error, error_since, error_observed_at, next_attempt)
		VALUES ($1, $2, $3, 'pull_request', '7', 0, now() - interval '2 minutes',
			'unavailable', 'temporary failure', now() - interval '2 minutes', now() - interval '2 minutes', now() + interval '1 minute')`,
		fixture.AppID, baseInstallation, baseRepository)
	postgres.Exec(t, h.db, `
		INSERT INTO github_comment_refresh
			(app_id, installation_id, repository_id, subject_kind, subject_key, event, generation, last_success_at)
		VALUES ($1, $2, $3, 'pull_request', '7', 'issue_comment', 0, now() - interval '20 seconds')`,
		fixture.AppID, baseInstallation, baseRepository)
	postgres.Exec(t, h.db, `
		INSERT INTO github_commit_refresh
			(app_id, installation_id, repository_id, subject_kind, subject_key, event, generation, last_success_at)
		VALUES ($1, $2, $3, 'pull_request', '8', 'check_run', 0, now() - interval '1 hour'),
			($1, $2, $3, 'pull_request', '8', 'status', 0, now() - interval '1 hour')`,
		fixture.AppID, baseInstallation, baseRepository)
	postgres.Exec(t, h.db, `
		INSERT INTO github_review_refresh
			(app_id, installation_id, repository_id, subject_kind, subject_key, generation, last_success_at)
		VALUES ($1, $2, $3, 'pull_request', '8', 0, now() - interval '1 hour')`,
		fixture.AppID, baseInstallation, baseRepository)
	postgres.Exec(t, h.db, `
		INSERT INTO github_comment_refresh
			(app_id, installation_id, repository_id, subject_kind, subject_key, event, generation, last_success_at)
		VALUES ($1, $2, $3, 'pull_request', '8', 'issue_comment', 0, now() - interval '1 hour'),
			($1, $2, $3, 'pull_request', '8', 'pull_request_review_comment', 0, now() - interval '1 hour')`,
		fixture.AppID, baseInstallation, baseRepository)
	postgres.Exec(t, h.db, `
		INSERT INTO github_subject (repository_id, kind, subject_key, generation)
		VALUES ($1, 'pull_request', '11', 0)`, baseRepository)

	collected := collectPRRefreshMetrics(t, h.provider)
	assertResourceCounts(t, collected[prRefreshOutstandingMetric], map[string]int64{
		"access": 0, "pull_request": 1, "check_run": 1, "status": 1,
		"pull_request_review": 1, "issue_comment": 0, "pull_request_review_comment": 1,
	})
	assertResourceCounts(t, collected[prRefreshWithoutSuccessMetric], map[string]int64{
		"access": 0, "pull_request": 1, "check_run": 0, "status": 1,
		"pull_request_review": 0, "issue_comment": 0, "pull_request_review_comment": 1,
	})
	ages := resourceFloatValues(t, collected[prRefreshOldestSuccessMetric])
	if len(ages) != 5 {
		t.Fatalf("oldest success resource samples = %v, want only the five resource types with a retained success", ages)
	}
	for resource, lowerBound := range map[string]float64{
		"access": 45, "pull_request": 45, "check_run": 14 * 60, "pull_request_review": 100, "issue_comment": 10,
	} {
		if age := ages[resource]; age < lowerBound || age > lowerBound+90 {
			t.Errorf("oldest success age for %s = %.1fs, want %.1f–%.1fs", resource, age, lowerBound, lowerBound+90)
		}
	}
	for _, resource := range []string{"status", "pull_request_review_comment"} {
		if _, ok := ages[resource]; ok {
			t.Errorf("oldest success reported for %s without a successful refresh", resource)
		}
	}
}

func TestPRRefreshMetricsReportZeroCountsAndOmitAgesWhenThereAreNoSubscriptions(t *testing.T) {
	h := newHarness(t)
	collected := collectPRRefreshMetrics(t, h.provider)
	assertResourceCounts(t, collected[prRefreshOutstandingMetric], nil)
	assertResourceCounts(t, collected[prRefreshWithoutSuccessMetric], nil)
	if got := len(resourceFloatValues(t, collected[prRefreshOldestSuccessMetric])); got != 0 {
		t.Fatalf("oldest success samples = %d, want none without any successful refresh", got)
	}
}

func TestPRRefreshMetricsOmitSamplesWhenDatabaseReadFails(t *testing.T) {
	h := newHarness(t)
	h.follow(pullRequestSource(7))
	provider, reader := metrics.New(t)
	registration, err := h.provider.RegisterPRRefreshMetrics(provider.Meter("github.test"))
	if err != nil {
		t.Fatal(err)
	}
	defer registration.Unregister()
	if err := h.db.Close(); err != nil {
		t.Fatal(err)
	}

	collected := metrics.Collect(t, reader)
	for _, name := range []string{prRefreshOutstandingMetric, prRefreshOldestSuccessMetric, prRefreshWithoutSuccessMetric} {
		if metric, exists := collected[name]; exists && metric.Data != nil && lenGaugeDataPoints(metric.Data) != 0 {
			t.Errorf("%s emitted data after a database error: %#v", name, metric.Data)
		}
	}
}

func TestPRRefreshMetricsDistinguishClaimsFromMissingSuccess(t *testing.T) {
	h := newHarness(t)
	h.follow(pullRequestSource(7,
		model.EventFilter{Event: model.EventCheckRun, Actions: []string{"created"}},
		model.EventFilter{Event: model.EventIssueComment, Actions: []string{"created"}},
	))
	h.reconcileAll(h.claim())
	// A lease is outstanding even if its cached success is recent. An
	// installation generation change invalidates an unexpired grant.
	postgres.Exec(t, h.db, `
		UPDATE github_subject SET claim = gen_random_uuid(), claim_until = now() + interval '1 minute';
		UPDATE github_installation SET generation = generation + 1`)
	collected := collectPRRefreshMetrics(t, h.provider)
	assertResourceCounts(t, collected[prRefreshOutstandingMetric], map[string]int64{"access": 1, "pull_request": 1})
	assertResourceCounts(t, collected[prRefreshWithoutSuccessMetric], nil)
}

func collectPRRefreshMetrics(t *testing.T, p *Provider) map[string]metricdata.Metrics {
	t.Helper()
	provider, reader := metrics.New(t)
	registration, err := p.RegisterPRRefreshMetrics(provider.Meter("github.test"))
	if err != nil {
		t.Fatal(err)
	}
	defer registration.Unregister()
	return metrics.Collect(t, reader)
}

func assertResourceCounts(t *testing.T, metric metricdata.Metrics, want map[string]int64) {
	t.Helper()
	data, ok := metric.Data.(metricdata.Gauge[int64])
	if !ok {
		t.Fatalf("%s data = %T, want int64 gauge", metric.Name, metric.Data)
	}
	got := make(map[string]int64, len(data.DataPoints))
	for _, point := range data.DataPoints {
		resource := resourceAttribute(t, point.Attributes)
		if _, duplicate := got[resource]; duplicate {
			t.Errorf("%s has duplicate resource sample %q", metric.Name, resource)
		}
		got[resource] = point.Value
	}
	if len(got) != len(prRefreshResources) {
		t.Errorf("%s has %d resource samples, want %d: %v", metric.Name, len(got), len(prRefreshResources), got)
	}
	for _, resource := range prRefreshResources {
		if value, ok := got[resource]; !ok || value != want[resource] {
			t.Errorf("%s[%s] = %d (present=%t), want %d", metric.Name, resource, value, ok, want[resource])
		}
	}
}

func resourceFloatValues(t *testing.T, metric metricdata.Metrics) map[string]float64 {
	t.Helper()
	if metric.Data == nil {
		return map[string]float64{}
	}
	data, ok := metric.Data.(metricdata.Gauge[float64])
	if !ok {
		t.Fatalf("%s data = %T, want float64 gauge", metric.Name, metric.Data)
	}
	got := make(map[string]float64, len(data.DataPoints))
	for _, point := range data.DataPoints {
		resource := resourceAttribute(t, point.Attributes)
		got[resource] = point.Value
	}
	return got
}

func resourceAttribute(t *testing.T, attributes attribute.Set) string {
	t.Helper()
	if attributes.Len() != 1 {
		t.Fatalf("metric attributes = %v, want only resource", attributes)
	}
	value, ok := attributes.Value(attribute.Key("resource"))
	if !ok || value.Type() != attribute.STRING {
		t.Fatalf("resource attribute = %v (present=%t), want a string", value, ok)
	}
	return value.AsString()
}

func lenGaugeDataPoints(data any) int {
	switch data := data.(type) {
	case metricdata.Gauge[int64]:
		return len(data.DataPoints)
	case metricdata.Gauge[float64]:
		return len(data.DataPoints)
	default:
		return -1
	}
}

func TestMergeabilityLagFollowsThePairAcrossRetries(t *testing.T) {
	reader := metrics.Global(t)
	h := newHarness(t)
	h.follow(pullRequestSource(7))
	h.follow(pullRequestSource(7))
	claim := h.claim()
	commitPath := "/repos/owner/repo/git/commits/" + fixture.MergeCommitSHA
	h.fake.Respond(commitPath, http.StatusOK, nil, fixture.MergeCommitBody(fixture.MergeCommitSHA, fixture.OtherBaseSHA, fixture.SHA))
	h.reconcileAll(claim)

	checkPending := func(count int64, minAge float64) {
		t.Helper()
		data := collectPRRefreshMetrics(t, h.provider)
		points := data[pendingPairsMetric].Data.(metricdata.Gauge[int64]).DataPoints
		if len(points) != 1 || points[0].Attributes.Len() != 0 || points[0].Value != count {
			t.Fatalf("pending = %+v, want %d", points, count)
		}
		if count == 0 {
			if lenGaugeDataPoints(data[oldestPendingMetric].Data) > 0 {
				t.Fatal("reported age without a pending pair")
			}
			return
		}
		ages := data[oldestPendingMetric].Data.(metricdata.Gauge[float64]).DataPoints
		if len(ages) != 1 || ages[0].Value < minAge {
			t.Fatalf("oldest = %+v, want at least %g seconds", ages, minAge)
		}
	}
	const lag = "agentplane_github_observer_mergeability_lag_seconds"
	poll := func(head string) {
		t.Helper()
		h.ingest("pull_request", pullRequestPayload(head))
		h.reconcileAll(claim)
	}
	age := func(seconds int) {
		postgres.Exec(t, h.db, `UPDATE github_pull_request SET mergeability_pending_since = now() - $1 * interval '1 second'
			WHERE repository_id = $2 AND number = 7`, seconds, baseRepository)
	}
	checkPending(1, 0)
	age(600)
	poll(fixture.SHA)
	checkPending(1, 600)
	// A head change supersedes the first wait. Neither stale proof completes a sample.
	h.world.update(func(w *world) { w.head = fixture.OtherBaseSHA })
	poll(fixture.OtherBaseSHA)
	checkPending(1, 0)
	if _, ok := metrics.Collect(t, reader)[lag]; ok {
		t.Fatal("recorded a lag for a superseded pair or stale parents")
	}
	age(30)
	h.restart()
	h.fake.Restore(commitPath)
	poll(fixture.OtherBaseSHA)
	checkPending(0, 0)
	poll(fixture.OtherBaseSHA)
	points := metrics.Collect(t, reader)[lag].Data.(metricdata.Histogram[float64]).DataPoints
	if len(points) != 1 || points[0].Attributes.Len() != 0 || points[0].Count != 1 || points[0].Sum < 30 || points[0].Sum >= 600 {
		t.Fatalf("lag = %+v, want one completion of the second pair", points)
	}
	// A base-only move with immediate proof contributes a zero, even though the result did not change.
	h.world.update(func(w *world) { w.base = fixture.SHA })
	poll(fixture.OtherBaseSHA)
	point := metrics.Collect(t, reader)[lag].Data.(metricdata.Histogram[float64]).DataPoints[0]
	if point.Count != 2 || point.Sum != points[0].Sum {
		t.Fatalf("after base change: %+v, want one additional zero", point)
	}
}
