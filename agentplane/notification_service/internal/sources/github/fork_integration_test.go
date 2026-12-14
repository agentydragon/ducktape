package github

import (
	"net/http"
	"testing"

	"github.com/agentydragon/ducktape/agentplane/notification_service/internal/sources/github/client"
	githubmodel "github.com/agentydragon/ducktape/agentplane/notification_service/internal/sources/github/model"
	fixture "github.com/agentydragon/ducktape/agentplane/notification_service/internal/sources/github/testing"
	"github.com/agentydragon/ducktape/agentplane/notification_service/internal/testlog"
	"github.com/agentydragon/ducktape/agentplane/testing/metrics"
	"github.com/agentydragon/ducktape/agentplane/testing/postgres"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
)

const forkInstallationPath = "/repos/fork/repo/installation"

func TestForkDiscoverySharesOnlyMissingInstallationsAcrossPRsAndRestarts(t *testing.T) {
	h := newHarness(t)
	h.world.update(func(w *world) { w.fork = true })
	h.fake.Respond(forkInstallationPath, http.StatusNotFound, nil, "")
	logs := testlog.Capture(t)
	h.follow(pullRequestSource(7), "first")
	h.reconcileAll(h.claim())
	requireEqual(t, h.fake.Count(forkInstallationPath), 2) // Authorization and first repair.

	h.restart()
	meter, reader := metrics.New(t)
	instruments, err := newReconciliationMetrics(meter.Meter(reconciliationMeterName))
	if err != nil {
		t.Fatal(err)
	}
	h.provider.metrics = instruments
	h.follow(pullRequestSource(8), "second")
	h.reconcileAll(h.claim())
	requireEqual(t, h.fake.Count(forkInstallationPath), 3) // Only authorization.
	requireEqual(t, postgres.Count(t, h.db, `SELECT count(*) FROM github_repository_access WHERE repository_id = 200`), 0)

	// An unchanged recheck updates freshness but does not log again. Exercise
	// the installation event even though there is no grant to invalidate.
	fork := githubmodel.Repository{ID: forkRepository, Name: "fork/repo"}
	refresh := func() {
		t.Helper()
		if err := h.provider.refreshFork(t.Context(), fork); err != nil {
			t.Fatal(err)
		}
	}
	postgres.Exec(t, h.db, `UPDATE github_fork_coverage SET missing_checked_at = now() - interval '6 minutes'`)
	refresh()
	requireEqual(t, h.fake.Count(forkInstallationPath), 4)
	h.fake.Restore(forkInstallationPath)
	h.ingest("installation_repositories", map[string]any{"installation": map[string]any{"id": forkInstallation}, "action": "added"})
	refresh()
	refresh() // Covered forks are checked live.
	requireEqual(t, h.fake.Count(forkInstallationPath), 6)
	requireEqual(t, postgres.Count(t, h.db, `SELECT count(*) FROM github_repository_access WHERE repository_id = 200`), 1)

	events := logs.Records(t, "msg", "GitHub PR fork coverage changed")
	requireEqual(t, len(events), 2)
	requireEqual(t, events[0]["fork"], fork.Name)
	requireEqual(t, events[0]["covered"], false)
	requireEqual(t, events[1]["covered"], true)

	collected := metrics.Collect(t, reader)
	hits := collected[forkCacheHitsMetric].Data.(metricdata.Sum[int64]).DataPoints
	requireEqual(t, len(hits), 1)
	requireEqual(t, hits[0].Attributes.Len(), 0)
	requireEqual(t, hits[0].Value, int64(1))
	counts := make(map[string]int64)
	for _, point := range collected[forkLookupsMetric].Data.(metricdata.Sum[int64]).DataPoints {
		requireEqual(t, point.Attributes.Len(), 2)
		op, _ := point.Attributes.Value("operation")
		outcome, _ := point.Attributes.Value("outcome")
		counts[op.AsString()+"/"+outcome.AsString()] = point.Value
	}
	requireEqual(t, counts, map[string]int64{"authorize/uncovered": 1, "repair/uncovered": 1, "repair/covered": 2})
}

func TestForkProbeErrorsDoNotBecomeCacheHitsOrBlockRetry(t *testing.T) {
	h := newHarness(t)
	fork := githubmodel.Repository{ID: forkRepository, Name: "fork/repo"}
	h.fake.Respond(forkInstallationPath, http.StatusForbidden, nil, "")
	fixture.AsError[*client.AccessError](t, h.provider.refreshFork(t.Context(), fork))
	h.fake.Restore(forkInstallationPath)
	h.fake.Respond("/repos/fork/repo", http.StatusNotFound, nil, "")
	fixture.AsError[*client.AccessError](t, h.provider.refreshFork(t.Context(), fork))
	h.fake.Restore("/repos/fork/repo")
	if err := h.provider.refreshFork(t.Context(), fork); err != nil {
		t.Fatal(err)
	}
	requireEqual(t, h.fake.Count(forkInstallationPath), 3)
}
