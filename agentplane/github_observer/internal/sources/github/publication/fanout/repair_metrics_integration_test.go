package fanout

import (
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/github_observer/internal/sources/github/observation"
	githubmodel "github.com/agentydragon/ducktape/agentplane/subscriptions/github/model" // Distinguishes GitHub-owned types from common subscription model types.
	"github.com/agentydragon/ducktape/agentplane/testing/metrics"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
)

func TestRepairReadsCountWhetherAWebhookHadRecordedWhatTheyFound(t *testing.T) {
	reader := metrics.Global(t)
	g := newGitHubFixture(t)
	sub := g.follow(t, g.source(githubmodel.PullRequestSubject{Number: 7}))
	g.observePullRequest(t, sub, observation.PullRequest{
		BaseRef: "main", HeadSHA: commitA, BaseSHA: commitB, State: observation.PullRequestClosed, Mergeability: observation.MergeabilityUnknown,
	})
	run := func(id int64, name string) observation.CheckRun {
		r := checkRunObservation(g, commitA, observation.CheckRunCompleted, "success")
		r.ID, r.Name = id, name
		return r
	}
	unit, lint, e2e, docs := run(303, "unit"), run(304, "lint"), run(305, "e2e"), run(306, "docs")
	finished := time.Now().Add(-90 * time.Second)
	e2e.CompletedAt = &finished

	// The first read records what already exists: a baseline, not a miss.
	g.pollCheckRuns(t, sub.Subject, []observation.CheckRun{unit})
	// A webhook delivered lint; GitHub sent none for e2e.
	g.ingest(t, normalizedCheckRunDelivery(g, lint))
	g.pollCheckRuns(t, sub.Subject, []observation.CheckRun{unit, lint, e2e})
	// docs's webhook is received but still queued when the read starts.
	if created, err := g.coordinator.Receive(t.Context(), normalizedCheckRunDelivery(g, docs)); err != nil || !created {
		t.Fatalf("queued receipt = %v, %v", created, err)
	}
	g.pollCheckRuns(t, sub.Subject, []observation.CheckRun{unit, lint, e2e, docs})
	if ok, err := g.coordinator.ApplyNextReceipt(t.Context()); err != nil || !ok {
		t.Fatalf("apply queued receipt = %v, %v", ok, err)
	}
	// The PR was reopened and its webhook never came.
	g.observePullRequest(t, sub, observation.PullRequest{
		BaseRef: "main", HeadSHA: commitA, BaseSHA: commitB, State: observation.PullRequestOpen, Mergeability: observation.MergeabilityUnknown,
	})

	export := metrics.Collect(t, reader)
	counts := map[[3]string]int64{}
	sum, ok := export["agentplane_github_observer_repair_observations_total"].Data.(metricdata.Sum[int64])
	if !ok {
		t.Fatalf("repair observations = %#v", export["agentplane_github_observer_repair_observations_total"].Data)
	}
	for _, point := range sum.DataPoints {
		label := func(key string) string {
			value, _ := point.Attributes.Value(attribute.Key(key))
			return value.AsString()
		}
		if point.Attributes.Len() != 3 {
			t.Fatalf("unbounded attributes: %v", point.Attributes)
		}
		counts[[3]string{label("resource"), label("outcome"), label("pr_state")}] += point.Value
	}
	want := map[[3]string]int64{
		{"pull_request", "first_refresh", "closed"}:          1,
		{"pull_request", "changed_not_seen_at_poll", "open"}: 1,
		{"check_run", "first_refresh", "closed"}:             1,
		{"check_run", "unchanged", "closed"}:                 5,
		{"check_run", "changed_not_seen_at_poll", "closed"}:  1,
		{"check_run", "changed_receipts_pending", "closed"}:  1,
	}
	for key, n := range want {
		if counts[key] != n {
			t.Errorf("%v = %d, want %d (all: %v)", key, counts[key], n, counts)
		}
	}
	if len(counts) != len(want) {
		t.Errorf("outcomes = %v, want exactly %v", counts, want)
	}

	ages, ok := export["agentplane_github_observer_repair_change_age_seconds"].Data.(metricdata.Histogram[float64])
	if !ok || len(ages.DataPoints) != 1 || ages.DataPoints[0].Count != 1 {
		t.Fatalf("change ages = %#v, want only e2e's", export["agentplane_github_observer_repair_change_age_seconds"].Data)
	}
	if age := ages.DataPoints[0].Sum; age < 89 || age > 600 {
		t.Errorf("e2e age = %vs, want about 90s", age)
	}
}
