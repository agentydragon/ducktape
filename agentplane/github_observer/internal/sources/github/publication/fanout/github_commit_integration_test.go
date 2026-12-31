package fanout

import (
	"bytes"
	"encoding/json"
	"errors"
	"reflect"
	"slices"
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/github_observer/internal/sources/github/storagecodec"
	"github.com/agentydragon/ducktape/agentplane/github_observer/storagepb"

	"github.com/agentydragon/ducktape/agentplane/github_observer/internal/sources/github/observation"
	"github.com/agentydragon/ducktape/agentplane/testing/postgres"

	githubtesting "github.com/agentydragon/ducktape/agentplane/github_observer/internal/sources/github/testing"
	githubmodel "github.com/agentydragon/ducktape/agentplane/subscriptions/github/model" // Distinguishes GitHub-owned types from common subscription model types.

	githubstate "github.com/agentydragon/ducktape/agentplane/github_observer/internal/sources/github/state" // Distinguishes GitHub persistence from local state values.
	"github.com/agentydragon/ducktape/agentplane/github_observer/internal/sources/github/state/statetest"

	"github.com/google/uuid"
)

func checkRunObservation(g githubFixture, sha string, status observation.CheckRunStatus, conclusion string) observation.CheckRun {
	run := observation.CheckRun{RepositoryID: g.repository, HeadSHA: sha, AppID: 202, ID: 303, Name: "unit", Status: status, DetailsURL: "https://checks.example/unit"}
	if conclusion != "" {
		run.Conclusion = &conclusion
	}
	return run
}

func commitStatusObservation(g githubFixture, sha string, id int64, context string, state observation.CommitStatusState) observation.CommitStatus {
	return observation.CommitStatus{RepositoryID: g.repository, SHA: sha, ID: id, Context: context, State: state, TargetURL: "https://statuses.example/" + context}
}

func (g githubFixture) pollCheckRuns(t *testing.T, subject githubstate.SubjectKey, runs []observation.CheckRun) {
	t.Helper()
	g.pollCommitObservations(t, subject, githubmodel.EventCheckRun, runs, nil)
}

func (g githubFixture) pollCommitStatuses(t *testing.T, subject githubstate.SubjectKey, statuses []observation.CommitStatus) {
	t.Helper()
	g.pollCommitObservations(t, subject, githubmodel.EventStatus, nil, statuses)
}

func (g githubFixture) pollCommitObservations(t *testing.T, subject githubstate.SubjectKey, event githubmodel.EventName, runs []observation.CheckRun, statuses []observation.CommitStatus) {
	t.Helper()
	key := githubstate.CommitRefreshKey{AppID: g.app, InstallationID: g.installation, Subject: subject, Event: event}
	lease, err := g.state.Acquire(t.Context(), key)
	if err != nil {
		t.Fatal(err)
	}
	if lease == nil {
		postgres.Exec(t, g.db, `UPDATE github_commit_refresh SET last_success_at = now() - interval '11 minutes', next_attempt = NULL, claim = NULL, claim_until = NULL
			WHERE app_id = $1 AND installation_id = $2 AND repository_id = $3 AND subject_key = $4 AND event = $5`,
			g.app, g.installation, subject.RepositoryID, subject.Key, string(event))
		lease, err = g.state.Acquire(t.Context(), key)
	}
	if err != nil || lease == nil {
		t.Fatalf("%s refresh lease = %v, %v", event, lease, err)
	}
	fence := statetest.Validate(t, g.state, g.access())
	if event == githubmodel.EventCheckRun {
		err = g.state.CompleteCheckRuns(t.Context(), *lease, fence, runs)
	} else {
		err = g.state.CompleteCommitStatuses(t.Context(), *lease, fence, statuses)
	}
	if err != nil {
		t.Fatal(err)
	}
}

func normalizedCheckRunDelivery(g githubFixture, run observation.CheckRun) githubstate.Ingest {
	action := "created"
	if run.Status == observation.CheckRunInProgress {
		action = "in_progress"
	} else if run.Status == observation.CheckRunCompleted {
		action = "completed"
	}
	ingest := g.delivery(string(githubmodel.EventCheckRun), withAction(action), onPullRequest(7), atCommit(run.HeadSHA))
	ingest.CheckRun = &run
	return ingest
}

func normalizedCommitStatusDelivery(g githubFixture, status observation.CommitStatus) githubstate.Ingest {
	ingest := g.delivery(string(githubmodel.EventStatus), onPullRequest(7), atCommit(status.SHA))
	ingest.CommitStatus = &status
	return ingest
}

func commitObservationEntries(t *testing.T, entries []githubtesting.Entry) []githubtesting.Entry {
	t.Helper()
	var observations []githubtesting.Entry
	for _, entry := range entries {
		if identity, ok := entry.Event.(githubmodel.ObservationEvent); ok && (identity.Event == githubmodel.EventCheckRun || identity.Event == githubmodel.EventStatus) {
			observations = append(observations, entry)
		}
	}
	return observations
}

func sameUUIDs(got, want []uuid.UUID) bool {
	return slices.Equal(sortedIDs(slices.Clone(got)...), sortedIDs(slices.Clone(want)...))
}

func TestOpaqueCheckNameSurvivesPollAndSnapshot(t *testing.T) {
	g := newGitHubFixture(t)
	sub := g.follow(t, g.source(githubmodel.PullRequestSubject{Number: 7}))
	g.observePullRequest(t, sub, observation.PullRequest{BaseRef: "main", HeadSHA: commitA, BaseSHA: commitB, State: observation.PullRequestOpen, Mergeability: observation.MergeabilityUnknown})
	run := checkRunObservation(g, commitA, observation.CheckRunCompleted, "success")
	run.Name = "unit\x00test"
	d := normalizedCheckRunDelivery(g, run)
	d.Fact = []byte(`{"check_run":{"name":"unit\u0000test","extra":"\ud800"}}`)
	g.ingest(t, d)
	literal := run
	literal.ID++
	literal.Name = `unit\u0000test`
	g.pollCheckRuns(t, sub.Subject, []observation.CheckRun{run, literal})
	late := g.followIn(t, "opaque-check-late", sub.Source)
	for _, watch := range []githubSubscription{sub, late} {
		g.reconcileSubscription(t, watch)
		entries := commitObservationEntries(t, g.entries(t, watch.SessionID))
		var names []string
		for _, entry := range entries {
			var got observation.CheckRun
			if err := json.Unmarshal(entry.Payload, &got); err != nil {
				t.Fatal(err)
			}
			names = append(names, got.Name)
		}
		if len(names) != 2 || !slices.Contains(names, run.Name) || !slices.Contains(names, literal.Name) {
			t.Fatalf("check names = %q", names)
		}
	}
}

func TestGitHubCheckRunPollWebhookDedupAndLateSnapshot(t *testing.T) {
	for _, webhookFirst := range []bool{true, false} {
		t.Run(map[bool]string{true: "webhook first", false: "poll first"}[webhookFirst], func(t *testing.T) {
			g := newGitHubFixture(t)
			source := g.source(githubmodel.PullRequestSubject{Number: 7})
			first := g.follow(t, source)
			second := g.follow(t, source)
			g.observePullRequest(t, first, observation.PullRequest{BaseRef: "main", HeadSHA: commitA, BaseSHA: commitB, State: observation.PullRequestOpen, Mergeability: observation.MergeabilityUnknown})
			run := checkRunObservation(g, commitA, observation.CheckRunCompleted, "success")
			pollRun := run
			pollRun.DetailsURL = "https://checks.example/polled-details"
			completedAt := time.Date(2026, 10, 27, 10, 0, 0, 0, time.UTC)
			pollRun.CompletedAt = &completedAt
			if webhookFirst {
				g.ingest(t, normalizedCheckRunDelivery(g, run))
				g.pollCheckRuns(t, first.Subject, []observation.CheckRun{pollRun})
			} else {
				g.pollCheckRuns(t, first.Subject, []observation.CheckRun{pollRun})
				g.ingest(t, normalizedCheckRunDelivery(g, run))
			}
			if got := postgres.Count(t, g.db, `SELECT count(*) FROM github_commit_event WHERE app_id = $1 AND event = 'check_run'`, g.app); got != 1 {
				t.Fatalf("deduplicated transitions = %d, want one", got)
			}
			for _, sub := range []githubSubscription{first, second} {
				if err := g.reconcile(t, g.claimSubscription(t, sub.ID), sub); err != nil {
					t.Fatal(err)
				}
			}
			entries := commitObservationEntries(t, g.entries(t, g.sessionID))
			if len(entries) != 1 || !sameUUIDs(entries[0].SubscriptionIDs, []uuid.UUID{first.ID, second.ID}) {
				t.Fatalf("shared fact fanout = %+v, want one fact for both subscribers", entries)
			}
			var got observation.CheckRun
			if err := json.Unmarshal(entries[0].Payload, &got); err != nil {
				t.Fatal(err)
			}
			if got.Status != observation.CheckRunCompleted || got.ID != run.ID || got.HeadSHA != commitA {
				t.Errorf("fact payload = %+v", got)
			}
			var eventPayload, currentPayload []byte
			if err := g.db.QueryRowContext(t.Context(), `SELECT payload_proto FROM github_commit_event WHERE app_id = $1 ORDER BY sequence LIMIT 1`, g.app).Scan(&eventPayload); err != nil {
				t.Fatal(err)
			}
			if err := g.db.QueryRowContext(t.Context(), `SELECT payload_proto FROM github_commit_current WHERE app_id = $1 AND head_sha = $2 AND event = 'check_run' AND entity_key = '303'`, g.app, commitA).Scan(&currentPayload); err != nil {
				t.Fatal(err)
			}
			if !bytes.Equal(eventPayload, currentPayload) {
				t.Errorf("immutable event payload %s differs from current payload %s", eventPayload, currentPayload)
			}
			late := g.followIn(t, "late", source)
			g.reconcileSubscription(t, late)
			lateEntries := commitObservationEntries(t, g.entries(t, late.SessionID))
			if len(lateEntries) != 1 || lateEntries[0].Event.(githubmodel.ObservationEvent).Sequence != entries[0].Event.(githubmodel.ObservationEvent).Sequence {
				t.Errorf("late fact snapshot = %+v, want same current sequence", lateEntries)
			}
		})
	}
}

func TestGitHubCheckRunSnapshotUsesLatestAttemptPerAppOnCurrentHead(t *testing.T) {
	g := newGitHubFixture(t)
	sub := g.follow(t, g.source(githubmodel.PullRequestSubject{Number: 7}))
	g.observePullRequest(t, sub, observation.PullRequest{BaseRef: "main", HeadSHA: commitA, BaseSHA: commitB, State: observation.PullRequestOpen, Mergeability: observation.MergeabilityUnknown})

	for _, run := range []observation.CheckRun{
		{RepositoryID: g.repository, HeadSHA: commitA, ID: 301, AppID: 202, Name: "unit", Status: observation.CheckRunCompleted, Conclusion: new("success")},
		{RepositoryID: g.repository, HeadSHA: commitA, ID: 302, AppID: 203, Name: "unit", Status: observation.CheckRunCompleted, Conclusion: new("success")},
		{RepositoryID: g.repository, HeadSHA: commitA, ID: 303, AppID: 202, Name: "unit", Status: observation.CheckRunCompleted, Conclusion: new("failure")},
		{RepositoryID: g.repository, HeadSHA: commitB, ID: 404, AppID: 202, Name: "unit", Status: observation.CheckRunCompleted, Conclusion: new("success")},
	} {
		g.ingest(t, normalizedCheckRunDelivery(g, run))
	}

	late := g.followIn(t, "latest-check-runs", sub.Source)
	g.reconcileSubscription(t, late)
	entries := commitObservationEntries(t, g.entries(t, late.SessionID))
	if len(entries) != 2 {
		t.Fatalf("current check-run snapshot entries = %d, want two App-owned current attempts: %+v", len(entries), entries)
	}
	got := map[int64]int64{}
	for _, entry := range entries {
		var run observation.CheckRun
		if err := json.Unmarshal(entry.Payload, &run); err != nil {
			t.Fatal(err)
		}
		got[run.AppID] = run.ID
	}
	if !reflect.DeepEqual(got, map[int64]int64{202: 303, 203: 302}) {
		t.Errorf("current check-run attempts = %v, want App 202 run 303 and App 203 run 302", got)
	}
}

func TestGitHubCheckRunSnapshotKeepsRunsWithoutAppIDsSeparate(t *testing.T) {
	g := newGitHubFixture(t)
	sub := g.follow(t, g.source(githubmodel.PullRequestSubject{Number: 7}))
	g.observePullRequest(t, sub, observation.PullRequest{BaseRef: "main", HeadSHA: commitA, BaseSHA: commitB, State: observation.PullRequestOpen, Mergeability: observation.MergeabilityUnknown})
	for _, run := range []observation.CheckRun{
		{RepositoryID: g.repository, HeadSHA: commitA, ID: 311, Name: "external", Status: observation.CheckRunCompleted, Conclusion: new("success")},
		{RepositoryID: g.repository, HeadSHA: commitA, ID: 312, Name: "external", Status: observation.CheckRunCompleted, Conclusion: new("failure")},
	} {
		g.ingest(t, normalizedCheckRunDelivery(g, run))
	}

	late := g.followIn(t, "missing-check-app-late", sub.Source)
	g.reconcileSubscription(t, late)
	entries := commitObservationEntries(t, g.entries(t, late.SessionID))
	if len(entries) != 2 {
		t.Fatalf("checks without app IDs collapsed to %d entries, want two: %+v", len(entries), entries)
	}
	for _, entry := range entries {
		var run observation.CheckRun
		if err := json.Unmarshal(entry.Payload, &run); err != nil {
			t.Fatal(err)
		}
		if run.AppID != 0 {
			t.Errorf("missing App ID became %d", run.AppID)
		}
	}
}

func TestGitHubCommitObservationSelectionAndActionFilters(t *testing.T) {
	t.Run("default check runs only completed", func(t *testing.T) {
		g := newGitHubFixture(t)
		sub := g.follow(t, g.source(githubmodel.PullRequestSubject{Number: 7}))
		g.observePullRequest(t, sub, observation.PullRequest{BaseRef: "main", HeadSHA: commitA, BaseSHA: commitB, State: observation.PullRequestOpen, Mergeability: observation.MergeabilityUnknown})
		g.pollCheckRuns(t, sub.Subject, []observation.CheckRun{checkRunObservation(g, commitA, observation.CheckRunQueued, "")})
		if err := g.reconcile(t, g.claimSubscription(t, sub.ID), sub); err != nil {
			t.Fatal(err)
		}
		if got := len(commitObservationEntries(t, g.entries(t, sub.SessionID))); got != 0 {
			t.Fatalf("default queued facts = %d", got)
		}
		g.pollCheckRuns(t, sub.Subject, []observation.CheckRun{checkRunObservation(g, commitA, observation.CheckRunCompleted, "success")})
		if err := g.reconcile(t, g.claimSubscription(t, sub.ID), sub); err != nil {
			t.Fatal(err)
		}
		entries := commitObservationEntries(t, g.entries(t, sub.SessionID))
		if len(entries) != 1 {
			t.Fatalf("default completed facts = %d, want one", len(entries))
		}
		var run observation.CheckRun
		if err := json.Unmarshal(entries[0].Payload, &run); err != nil {
			t.Fatal(err)
		}
		if run.Status != observation.CheckRunCompleted {
			t.Errorf("default emitted %s", run.Status)
		}
	})

	t.Run("unfiltered check runs every native status", func(t *testing.T) {
		g := newGitHubFixture(t)
		source := g.source(githubmodel.PullRequestSubject{Number: 7}, githubmodel.EventFilter{Event: githubmodel.EventCheckRun})
		sub := g.follow(t, source)
		g.observePullRequest(t, sub, observation.PullRequest{BaseRef: "main", HeadSHA: commitA, BaseSHA: commitB, State: observation.PullRequestOpen, Mergeability: observation.MergeabilityUnknown})
		want := []observation.CheckRunStatus{observation.CheckRunQueued, observation.CheckRunWaiting, observation.CheckRunPending, observation.CheckRunRequested, observation.CheckRunInProgress, observation.CheckRunCompleted}
		for _, status := range want {
			conclusion := ""
			if status == observation.CheckRunCompleted {
				conclusion = "success"
			}
			g.pollCheckRuns(t, sub.Subject, []observation.CheckRun{checkRunObservation(g, commitA, status, conclusion)})
		}
		if err := g.reconcile(t, g.claimSubscription(t, sub.ID), sub); err != nil {
			t.Fatal(err)
		}
		entries := commitObservationEntries(t, g.entries(t, sub.SessionID))
		var got []observation.CheckRunStatus
		for _, entry := range entries {
			var run observation.CheckRun
			if err := json.Unmarshal(entry.Payload, &run); err != nil {
				t.Fatal(err)
			}
			got = append(got, run.Status)
		}
		if !reflect.DeepEqual(got, want) {
			t.Errorf("native check-run statuses = %v, want %v", got, want)
		}
	})

	t.Run("explicit action filter keeps raw webhook", func(t *testing.T) {
		g := newGitHubFixture(t)
		source := g.source(githubmodel.PullRequestSubject{Number: 7}, githubmodel.EventFilter{Event: githubmodel.EventCheckRun, Actions: []string{"created"}})
		sub := g.follow(t, source)
		g.observePullRequest(t, sub, observation.PullRequest{BaseRef: "main", HeadSHA: commitA, BaseSHA: commitB, State: observation.PullRequestOpen, Mergeability: observation.MergeabilityUnknown})
		g.ingest(t, normalizedCheckRunDelivery(g, checkRunObservation(g, commitA, observation.CheckRunQueued, "")))
		if err := g.reconcile(t, g.claimSubscription(t, sub.ID), sub); err != nil {
			t.Fatal(err)
		}
		entries := g.entries(t, sub.SessionID)
		var raw, normalized int
		for _, entry := range g.mailboxEntries(t) {
			if webhookEvent(t, entry) == string(githubmodel.EventCheckRun) {
				raw++
			}
		}
		for _, entry := range entries {
			if event, ok := entry.Event.(githubmodel.ObservationEvent); ok && event.Event == githubmodel.EventCheckRun {
				normalized++
			}
		}
		if raw != 1 || normalized != 0 {
			t.Errorf("action filter got raw=%d normalized=%d, want raw=1 normalized=0", raw, normalized)
		}
	})

	t.Run("commit status selects generated native facts", func(t *testing.T) {
		g := newGitHubFixture(t)
		source := g.source(githubmodel.PullRequestSubject{Number: 7}, githubmodel.EventFilter{Event: githubmodel.EventStatus})
		sub := g.follow(t, source)
		g.observePullRequest(t, sub, observation.PullRequest{BaseRef: "main", HeadSHA: commitA, BaseSHA: commitB, State: observation.PullRequestOpen, Mergeability: observation.MergeabilityUnknown})
		status := commitStatusObservation(g, commitA, 51, "ci/unit", observation.CommitStatusSuccess)
		g.ingest(t, normalizedCommitStatusDelivery(g, status))
		if err := g.reconcile(t, g.claimSubscription(t, sub.ID), sub); err != nil {
			t.Fatal(err)
		}
		observations := commitObservationEntries(t, g.entries(t, sub.SessionID))
		if len(observations) != 1 || observations[0].Event.(githubmodel.ObservationEvent).Event != githubmodel.EventStatus {
			t.Fatalf("generated commit observations = %v, want one status", observations)
		}
		for _, entry := range g.mailboxEntries(t) {
			if webhookEvent(t, entry) == string(githubmodel.EventStatus) {
				t.Errorf("also delivered raw status %s", entry.SourceEventKey)
			}
		}
	})
}

func TestGitHubCommitStatusIDsContextsAndCheckRunReruns(t *testing.T) {
	g := newGitHubFixture(t)
	subject := githubstate.SubjectKey{RepositoryID: g.repository, Kind: "pull_request", Key: "7"}
	statusSub := g.follow(t, g.source(githubmodel.PullRequestSubject{Number: 7}, githubmodel.EventFilter{Event: githubmodel.EventStatus}))
	g.observePullRequest(t, statusSub, observation.PullRequest{BaseRef: "main", HeadSHA: commitA, BaseSHA: commitB, State: observation.PullRequestOpen, Mergeability: observation.MergeabilityUnknown})
	g.pollCommitStatuses(t, subject, []observation.CommitStatus{commitStatusObservation(g, commitA, 50, "ci/unit", observation.CommitStatusPending), commitStatusObservation(g, commitA, 3, "security", observation.CommitStatusFailure)})
	g.pollCommitStatuses(t, subject, []observation.CommitStatus{commitStatusObservation(g, commitA, 51, "ci/unit", observation.CommitStatusSuccess)})
	g.pollCommitStatuses(t, subject, []observation.CommitStatus{commitStatusObservation(g, commitA, 50, "ci/unit", observation.CommitStatusError)})
	var currentID int64
	var currentState string
	if err := g.db.QueryRowContext(t.Context(), `SELECT provider_id, commit_state FROM github_commit_current
		WHERE app_id = $1 AND repository_id = $2 AND head_sha = $3 AND event = 'status' AND entity_key = 'ci/unit'`, g.app, g.repository, commitA).Scan(&currentID, &currentState); err != nil {
		t.Fatal(err)
	}
	if currentID != 51 || currentState != string(observation.CommitStatusSuccess) {
		t.Errorf("current status = %d/%s, want 51/success", currentID, currentState)
	}
	if got := postgres.Count(t, g.db, `SELECT count(*) FROM github_commit_current WHERE app_id = $1 AND event = 'status'`, g.app); got != 2 {
		t.Errorf("current contexts = %d, want two", got)
	}

	runSub := g.follow(t, g.source(githubmodel.PullRequestSubject{Number: 8}, githubmodel.EventFilter{Event: githubmodel.EventCheckRun}))
	g.observePullRequest(t, runSub, observation.PullRequest{BaseRef: "main", HeadSHA: commitC, BaseSHA: commitB, State: observation.PullRequestOpen, Mergeability: observation.MergeabilityUnknown})
	for _, state := range []struct {
		status     observation.CheckRunStatus
		conclusion string
	}{{observation.CheckRunCompleted, "success"}, {observation.CheckRunInProgress, ""}, {observation.CheckRunCompleted, "failure"}} {
		g.ingest(t, normalizedCheckRunDelivery(g, checkRunObservation(g, commitC, state.status, state.conclusion)))
	}
	if got := postgres.Count(t, g.db, `SELECT count(*) FROM github_commit_event WHERE app_id = $1 AND repository_id = $2 AND event = 'check_run'`, g.app, g.repository); got != 3 {
		t.Errorf("same run A-B-A events = %d, want three", got)
	}
}

func TestGitHubCommitRefreshFencesAndCategoryIndependence(t *testing.T) {
	for _, test := range []struct {
		name          string
		keyEvent      githubmodel.EventName
		observedEvent githubmodel.EventName
		wantDeferred  bool
		revoke        bool
	}{
		{"head change fences both", githubmodel.EventCheckRun, githubmodel.EventCheckRun, true, false},
		{"same-category check-run webhook fences poll", githubmodel.EventCheckRun, githubmodel.EventCheckRun, true, false},
		{"status webhook does not fence check runs", githubmodel.EventCheckRun, githubmodel.EventStatus, false, false},
		{"check-run webhook does not fence statuses", githubmodel.EventStatus, githubmodel.EventCheckRun, false, false},
		{"installation revocation fences poll", githubmodel.EventStatus, "", true, true},
	} {
		t.Run(test.name, func(t *testing.T) {
			g := newGitHubFixture(t)
			sub := g.follow(t, g.source(githubmodel.PullRequestSubject{Number: 7}))
			g.observePullRequest(t, sub, observation.PullRequest{BaseRef: "main", HeadSHA: commitA, BaseSHA: commitB, State: observation.PullRequestOpen, Mergeability: observation.MergeabilityUnknown})
			key := githubstate.CommitRefreshKey{AppID: g.app, InstallationID: g.installation, Subject: sub.Subject, Event: test.keyEvent}
			lease := statetest.Acquire(t, g.state, key)
			fence := statetest.Validate(t, g.state, g.access())
			if test.name == "head change fences both" {
				g.observePullRequest(t, sub, observation.PullRequest{BaseRef: "main", HeadSHA: commitC, BaseSHA: commitB, State: observation.PullRequestOpen, Mergeability: observation.MergeabilityUnknown})
			} else if test.revoke {
				g.deliver(t, "installation", withAction("removed"))
			} else if test.observedEvent == githubmodel.EventCheckRun {
				g.ingest(t, normalizedCheckRunDelivery(g, checkRunObservation(g, commitA, observation.CheckRunInProgress, "")))
			} else {
				g.ingest(t, normalizedCommitStatusDelivery(g, commitStatusObservation(g, commitA, 88, "ci/unit", observation.CommitStatusSuccess)))
			}
			var err error
			if test.keyEvent == githubmodel.EventCheckRun {
				err = g.state.CompleteCheckRuns(t.Context(), *lease, fence, []observation.CheckRun{checkRunObservation(g, commitA, observation.CheckRunCompleted, "success")})
			} else {
				err = g.state.CompleteCommitStatuses(t.Context(), *lease, fence, []observation.CommitStatus{commitStatusObservation(g, commitA, 89, "ci/unit", observation.CommitStatusSuccess)})
			}
			var deferred *githubstate.RefreshDeferredError
			if test.wantDeferred && !errors.As(err, &deferred) {
				t.Fatalf("stale result error = %v, want deferred", err)
			}
			if !test.wantDeferred && err != nil {
				t.Fatalf("other event category fenced the lease: %v", err)
			}
			if test.name == "same-category check-run webhook fences poll" {
				if got := postgres.Count(t, g.db, `SELECT count(*) FROM github_commit_event WHERE app_id = $1 AND event = 'check_run'`, g.app); got != 1 {
					t.Errorf("same-category events after stale poll = %d, want only the webhook fact", got)
				}
			}
			if test.revoke {
				if got := postgres.Count(t, g.db, `SELECT count(*) FROM github_commit_event WHERE app_id = $1`, g.app); got != 0 {
					t.Errorf("events after access revocation = %d, want none", got)
				}
			}
		})
	}
}

func TestGitHubCommitObservationRetentionKeepsCurrentAndMailboxCopies(t *testing.T) {
	g := newGitHubFixture(t)
	sub := g.follow(t, g.source(githubmodel.PullRequestSubject{Number: 7}))
	g.observePullRequest(t, sub, observation.PullRequest{BaseRef: "main", HeadSHA: commitA, BaseSHA: commitB, State: observation.PullRequestOpen, Mergeability: observation.MergeabilityUnknown})
	g.pollCheckRuns(t, sub.Subject, []observation.CheckRun{checkRunObservation(g, commitA, observation.CheckRunCompleted, "success")})
	if err := g.reconcile(t, g.claimSubscription(t, sub.ID), sub); err != nil {
		t.Fatal(err)
	}
	if got := len(commitObservationEntries(t, g.entries(t, sub.SessionID))); got != 1 {
		t.Fatalf("mailbox facts before retention = %d", got)
	}
	g.ingest(t, normalizedCheckRunDelivery(g, checkRunObservation(g, commitB, observation.CheckRunCompleted, "success")))
	cutoff := time.Now().Add(-24 * time.Hour)
	postgres.Exec(t, g.db, `UPDATE github_commit_event SET created_at = $2 WHERE app_id = $1`, g.app, cutoff.Add(-time.Hour))
	postgres.Exec(t, g.db, `UPDATE github_commit_current SET observed_at = $2 WHERE app_id = $1`, g.app, cutoff.Add(-time.Hour))
	if got := postgres.Count(t, g.db, `SELECT count(*) FROM github_commit_current WHERE app_id = $1 AND observed_at = $2`, g.app, cutoff.Add(-time.Hour)); got != 2 {
		t.Fatalf("typed current retention timestamps = %d, want two", got)
	}
	if err := g.coordinator.Cleanup(t.Context(), cutoff); err != nil {
		t.Fatal(err)
	}
	if got := postgres.Count(t, g.db, `SELECT count(*) FROM github_commit_event WHERE app_id = $1`, g.app); got != 0 {
		t.Errorf("retained event log rows = %d", got)
	}
	if got := postgres.Count(t, g.db, `SELECT count(*) FROM github_commit_current WHERE app_id = $1 AND head_sha = $2`, g.app, commitA); got != 1 {
		t.Errorf("current head rows = %d, want one", got)
	}
	if got := postgres.Count(t, g.db, `SELECT count(*) FROM github_commit_current WHERE app_id = $1 AND head_sha = $2`, g.app, commitB); got != 0 {
		t.Errorf("obsolete head rows = %d, want none", got)
	}
	if got := len(commitObservationEntries(t, g.entries(t, sub.SessionID))); got != 1 {
		t.Errorf("mailbox copies after cleanup = %d, want one", got)
	}
	late := g.followIn(t, "late", g.source(githubmodel.PullRequestSubject{Number: 7}))
	g.reconcileSubscription(t, late)
	if got := len(commitObservationEntries(t, g.entries(t, late.SessionID))); got != 1 {
		t.Errorf("late current state = %d, want one", got)
	}
}

func TestTypedCompletionRejectsAnotherResourceWithoutConsumingTheLease(t *testing.T) {
	g := newGitHubFixture(t)
	sub := g.follow(t, g.source(githubmodel.PullRequestSubject{Number: 7}))
	g.observePullRequest(t, sub, observation.PullRequest{
		BaseRef: "main", HeadSHA: commitA, BaseSHA: commitB,
		State: observation.PullRequestOpen, Mergeability: observation.MergeabilityUnknown,
	})
	key := githubstate.CommitRefreshKey{AppID: g.app, InstallationID: g.installation, Subject: sub.Subject, Event: githubmodel.EventCheckRun}
	lease := statetest.Acquire(t, g.state, key)
	fence := statetest.Validate(t, g.state, g.access())
	for name, complete := range map[string]func() error{
		"commit statuses": func() error { return g.state.CompleteCommitStatuses(t.Context(), *lease, fence, nil) },
		"reviews":         func() error { return g.state.CompleteReviews(t.Context(), *lease, fence, nil) },
		"subject": func() error {
			return g.state.CompleteSubject(t.Context(), *lease, fence, githubstate.SubjectObservation{})
		},
		"access": func() error { return g.state.CompleteAccess(t.Context(), *lease, nil) },
	} {
		if err := complete(); err == nil {
			t.Errorf("%s completion accepted a check-run lease", name)
		}
	}
	// A valid grant on another repository cannot expand this PR's CI scope.
	unrelated := statetest.Grant(t, g.state, g.app, g.installation+1, g.fork(1))

	run := checkRunObservation(g, commitA, observation.CheckRunCompleted, "success")
	other := run
	other.RepositoryID = unrelated.RepositoryID
	if err := g.state.CompleteCheckRuns(t.Context(), *lease, statetest.Validate(t, g.state, unrelated), []observation.CheckRun{run}); err == nil {
		t.Fatal("accepted a grant for another repository")
	}
	err := g.state.CompleteCheckRuns(t.Context(), *lease, fence, []observation.CheckRun{run, other})
	var deferred *githubstate.RefreshDeferredError
	if !errors.As(err, &deferred) {
		t.Fatalf("mixed batch error = %v, want deferred", err)
	}
	if got := postgres.Count(t, g.db, `SELECT count(*) FROM github_commit_event WHERE app_id = $1`, g.app); got != 0 {
		t.Fatalf("mixed batch committed %d events", got)
	}

	// Each rejected transaction must leave the original lease usable. A typed completion represents a read,
	// so an empty result is valid without a separate nil-versus-empty marker.
	if err := g.state.CompleteCheckRuns(t.Context(), *lease, fence, nil); err != nil {
		t.Fatal(err)
	}
	state, err := g.state.ResourceStatus(t.Context(), key)
	if err != nil {
		t.Fatal(err)
	}
	if state == nil || state.LastSuccessAt == nil {
		t.Error("empty check-run read did not settle the original lease")
	}
}

func TestCommitObservationsContinueFromLegacyCurrentPayloads(t *testing.T) {
	g := newGitHubFixture(t)
	run := checkRunObservation(g, commitA, observation.CheckRunCompleted, "success")
	status := commitStatusObservation(g, commitA, 51, "ci/unit", observation.CommitStatusSuccess)
	g.ingest(t, normalizedCheckRunDelivery(g, run))
	g.ingest(t, normalizedCommitStatusDelivery(g, status))
	// Older current rows carry the aggregate field names. A retry must leave
	// those rows and the original transition identities alone.
	legacyCheck, err := storagecodec.EncodeObservation(&storagepb.Observation{
		Value:  &storagepb.Observation_CheckRun{CheckRun: &storagepb.CheckRun{Status: new("completed")}},
		Replay: []byte(`{"checkAppId":1,"status":"completed"}`),
	})
	if err != nil {
		t.Fatal(err)
	}
	legacyStatus, err := storagecodec.EncodeObservation(&storagepb.Observation{
		Value:  &storagepb.Observation_CommitStatus{CommitStatus: &storagepb.CommitStatus{}},
		Replay: []byte(`{"headSha":"test","status":"success"}`),
	})
	if err != nil {
		t.Fatal(err)
	}
	postgres.Exec(t, g.db, `UPDATE github_commit_current SET payload_proto =
		CASE event WHEN 'check_run' THEN $2::bytea ELSE $3::bytea END WHERE app_id=$1`, g.app, legacyCheck, legacyStatus)
	run.DetailsURL = "https://checks.example/changed"
	g.ingest(t, normalizedCheckRunDelivery(g, run))
	retry := status
	retry.State = observation.CommitStatusFailure
	g.ingest(t, normalizedCommitStatusDelivery(g, retry))
	if got := postgres.Count(t, g.db, `SELECT count(*) FROM github_commit_current
		WHERE app_id = $1 AND (event = 'check_run' AND payload_proto=$2 OR event='status' AND payload_proto=$3)`, g.app, legacyCheck, legacyStatus); got != 2 {
		t.Fatalf("unchanged legacy payloads = %d, want two", got)
	}

	// A changed conclusion on the same run and a new status ID with the same
	// outcome are both transitions. A repeated status ID never is.
	run.Conclusion = new("failure")
	status.ID++
	g.ingest(t, normalizedCheckRunDelivery(g, run))
	g.ingest(t, normalizedCommitStatusDelivery(g, status))
	if got := postgres.Count(t, g.db, "SELECT count(*) FROM github_commit_event WHERE app_id = $1", g.app); got != 4 {
		t.Errorf("commit events = %d, want two initial facts and two transitions", got)
	}
	if got := postgres.Count(t, g.db, `SELECT count(*) FROM github_commit_current c
		JOIN github_commit_event e ON e.sequence = c.last_sequence AND e.payload_proto = c.payload_proto
		WHERE c.app_id = $1 AND ((c.event = 'check_run' AND c.check_conclusion = 'failure')
			OR (c.event = 'status' AND c.provider_id = 52 AND c.commit_state = 'success'))`, g.app); got != 2 {
		t.Errorf("current rows matching their new transitions = %d, want two", got)
	}
}

func TestPollOvertakesQueuedCheckRun(t *testing.T) {
	g := newGitHubFixture(t)
	ctx := t.Context()
	sub := g.follow(t, g.source(githubmodel.PullRequestSubject{Number: 7}))
	g.observePullRequest(t, sub, observation.PullRequest{BaseRef: "main", HeadSHA: commitA, BaseSHA: commitB, State: observation.PullRequestOpen, Mergeability: observation.MergeabilityUnknown})
	started := now().Add(-time.Minute)
	running := checkRunObservation(g, commitA, observation.CheckRunInProgress, "")
	running.StartedAt = &started
	if ok, err := g.coordinator.Receive(ctx, normalizedCheckRunDelivery(g, running)); !ok || err != nil {
		t.Fatalf("receive: %v %v", ok, err)
	}
	completed := checkRunObservation(g, commitA, observation.CheckRunCompleted, "success")
	completed.StartedAt, completed.CompletedAt = &started, utc(now())
	g.pollCheckRuns(t, sub.Subject, []observation.CheckRun{completed})
	if ok, err := g.coordinator.ApplyNextReceipt(ctx); !ok || err != nil {
		t.Fatalf("apply: %v %v", ok, err)
	}
	var current string
	if err := g.db.QueryRowContext(ctx, "SELECT check_status FROM github_commit_current WHERE app_id = $1 AND event='check_run'", g.app).Scan(&current); err != nil {
		t.Fatal(err)
	}
	if current != "completed" {
		t.Errorf("older queued webhook changed current state of the same attempt from completed to %s", current)
	}
	if ok, err := g.coordinator.Receive(ctx, normalizedCheckRunDelivery(g, completed)); !ok || err != nil {
		t.Fatalf("receive completion: %v %v", ok, err)
	}
	if ok, err := g.coordinator.ApplyNextReceipt(ctx); !ok || err != nil {
		t.Fatalf("apply completion: %v %v", ok, err)
	}
	g.reconcileAll(t, sub)
	if n := len(commitObservationEntries(t, g.entries(t, sub.SessionID))); n != 1 {
		t.Errorf("got %d completion notifications for a single attempt", n)
	}
}

func TestCheckPollOnlyCoversReturnedRunsQueuedBeforeTheRead(t *testing.T) {
	g := newGitHubFixture(t)
	ctx := t.Context()
	sub := g.follow(t, g.source(githubmodel.PullRequestSubject{Number: 7}))
	g.observePullRequest(t, sub, observation.PullRequest{
		BaseRef: "main", HeadSHA: commitA, BaseSHA: commitB,
		State: observation.PullRequestOpen, Mergeability: observation.MergeabilityUnknown,
	})
	queue := func(run observation.CheckRun) {
		t.Helper()
		if ok, err := g.coordinator.Receive(ctx, normalizedCheckRunDelivery(g, run)); err != nil || !ok {
			t.Fatalf("queue = %v, %v", ok, err)
		}
	}
	running := checkRunObservation(g, commitA, observation.CheckRunInProgress, "")
	other := running
	other.ID++
	queue(other)
	key := githubstate.CommitRefreshKey{AppID: g.app, InstallationID: g.installation, Subject: sub.Subject, Event: githubmodel.EventCheckRun}
	lease := statetest.Acquire(t, g.state, key)
	// A real rerun of the same ID can arrive during the API call.
	queue(running)
	completed := checkRunObservation(g, commitA, observation.CheckRunCompleted, "success")
	if err := g.state.CompleteCheckRuns(ctx, *lease, statetest.Validate(t, g.state, g.access()), []observation.CheckRun{completed}); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if ok, err := g.coordinator.ApplyNextReceipt(ctx); err != nil || !ok {
			t.Fatalf("apply = %v, %v", ok, err)
		}
	}
	if n := postgres.Count(t, g.db, "SELECT count(*) FROM github_commit_current WHERE app_id=$1 AND check_status='in_progress'", g.app); n != 2 {
		t.Errorf("in-progress checks = %d, want unpolled attempt and rerun", n)
	}
}

func TestOnlyRoutineCIOptsIntoBatching(t *testing.T) {
	for _, tc := range []struct {
		event     githubmodel.EventName
		payload   string
		batchable bool
	}{
		{githubmodel.EventCheckRun, `{"status":"in_progress"}`, true},
		{githubmodel.EventCheckRun, `{"status":"completed","conclusion":"success"}`, true},
		{githubmodel.EventCheckRun, `{"status":"completed","conclusion":"failure"}`, false},
		{githubmodel.EventCheckRun, `{"status":"completed","conclusion":"action_required"}`, false},
		{githubmodel.EventCheckRun, `{"status":"completed"}`, false},
		{githubmodel.EventStatus, `{"state":"pending"}`, true},
		{githubmodel.EventStatus, `{"state":"failure"}`, false},
		{githubmodel.EventStatus, `{"state":"error"}`, false},
		{githubmodel.EventPullRequest, `{"state":"success"}`, false},
	} {
		if got := newObservation(1, 2, string(tc.event), 3, json.RawMessage(tc.payload)).entry().batchable; got != tc.batchable {
			t.Errorf("observation %s %s: batchable=%t", tc.event, tc.payload, got)
		}
		raw := tc.payload
		if tc.event == githubmodel.EventCheckRun {
			raw = `{"check_run":` + raw + "}"
		}
		if got := routineWebhook(tc.event, json.RawMessage(raw)); got != tc.batchable {
			t.Errorf("webhook %s %s: batchable=%t", tc.event, raw, got)
		}
	}
}
