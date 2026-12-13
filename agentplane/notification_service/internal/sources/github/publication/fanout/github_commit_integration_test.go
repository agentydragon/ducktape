package fanout

import (
	"bytes"
	"encoding/json"
	"errors"
	"reflect"
	"slices"
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/testing/postgres"

	githubmodel "github.com/agentydragon/ducktape/agentplane/notification_service/internal/sources/github/model" // Distinguishes GitHub-owned types from common notification model types.
	githubtesting "github.com/agentydragon/ducktape/agentplane/notification_service/internal/sources/github/testing"

	githubstate "github.com/agentydragon/ducktape/agentplane/notification_service/internal/sources/github/state" // Distinguishes GitHub persistence from local state values.

	"github.com/google/uuid"
)

func checkRunObservation(g githubFixture, sha string, status githubmodel.CheckRunStatus, conclusion string) githubmodel.CheckRun {
	run := githubmodel.CheckRun{RepositoryID: g.repository, HeadSHA: sha, AppID: 202, ID: 303, Name: "unit", Status: status, DetailsURL: "https://checks.example/unit"}
	if conclusion != "" {
		run.Conclusion = &conclusion
	}
	return run
}

func commitStatusObservation(g githubFixture, sha string, id int64, context string, state githubmodel.CommitStatusState) githubmodel.CommitStatus {
	return githubmodel.CommitStatus{RepositoryID: g.repository, SHA: sha, ID: id, Context: context, State: state, TargetURL: "https://statuses.example/" + context}
}

func (g githubFixture) pollCheckRuns(t *testing.T, subject githubstate.SubjectKey, runs []githubmodel.CheckRun) {
	t.Helper()
	g.pollCommitObservations(t, subject, githubmodel.EventCheckRun, runs, nil)
}

func (g githubFixture) pollCommitStatuses(t *testing.T, subject githubstate.SubjectKey, statuses []githubmodel.CommitStatus) {
	t.Helper()
	g.pollCommitObservations(t, subject, githubmodel.EventStatus, nil, statuses)
}

func (g githubFixture) pollCommitObservations(t *testing.T, subject githubstate.SubjectKey, event githubmodel.EventName, runs []githubmodel.CheckRun, statuses []githubmodel.CommitStatus) {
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
	fences := []githubstate.AccessFence{g.validate(t, g.access())}
	if event == githubmodel.EventCheckRun {
		err = g.state.CompleteCheckRuns(t.Context(), *lease, fences, runs)
	} else {
		err = g.state.CompleteCommitStatuses(t.Context(), *lease, fences, statuses)
	}
	if err != nil {
		t.Fatal(err)
	}
}

func normalizedCheckRunDelivery(g githubFixture, run githubmodel.CheckRun) githubstate.Ingest {
	action := "created"
	if run.Status == githubmodel.CheckRunInProgress {
		action = "in_progress"
	} else if run.Status == githubmodel.CheckRunCompleted {
		action = "completed"
	}
	ingest := g.delivery(string(githubmodel.EventCheckRun), withAction(action), onPullRequest(7), atCommit(run.HeadSHA))
	ingest.CheckRun = &run
	return ingest
}

func normalizedCommitStatusDelivery(g githubFixture, status githubmodel.CommitStatus) githubstate.Ingest {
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

func TestGitHubCheckRunPollWebhookDedupAndLateSnapshot(t *testing.T) {
	for _, webhookFirst := range []bool{true, false} {
		t.Run(map[bool]string{true: "webhook first", false: "poll first"}[webhookFirst], func(t *testing.T) {
			g := newGitHubFixture(t)
			source := g.source(githubmodel.PullRequestSubject{Number: 7})
			first := g.follow(t, source, "first")
			second := g.follow(t, source, "second")
			g.observePullRequest(t, first, githubmodel.PullRequestObservation{BaseRef: "main", HeadSHA: commitA, BaseSHA: commitB, State: githubmodel.PullRequestOpen, Mergeability: githubmodel.MergeabilityUnknown})
			run := checkRunObservation(g, commitA, githubmodel.CheckRunCompleted, "success")
			pollRun := run
			pollRun.DetailsURL = "https://checks.example/polled-details"
			completedAt := time.Date(2026, 10, 27, 10, 0, 0, 0, time.UTC)
			pollRun.CompletedAt = &completedAt
			if webhookFirst {
				g.ingest(t, normalizedCheckRunDelivery(g, run))
				g.pollCheckRuns(t, first.Subject, []githubmodel.CheckRun{pollRun})
			} else {
				g.pollCheckRuns(t, first.Subject, []githubmodel.CheckRun{pollRun})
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
			var got githubmodel.CheckRun
			if err := json.Unmarshal(entries[0].Payload, &got); err != nil {
				t.Fatal(err)
			}
			if got.Status != githubmodel.CheckRunCompleted || got.ID != run.ID || got.HeadSHA != commitA {
				t.Errorf("fact payload = %+v", got)
			}
			var eventPayload, currentPayload []byte
			if err := g.db.QueryRowContext(t.Context(), `SELECT payload FROM github_commit_event WHERE app_id = $1 ORDER BY sequence LIMIT 1`, g.app).Scan(&eventPayload); err != nil {
				t.Fatal(err)
			}
			if err := g.db.QueryRowContext(t.Context(), `SELECT payload FROM github_commit_current WHERE app_id = $1 AND head_sha = $2 AND event = 'check_run' AND entity_key = '303'`, g.app, commitA).Scan(&currentPayload); err != nil {
				t.Fatal(err)
			}
			if !bytes.Equal(eventPayload, currentPayload) {
				t.Errorf("immutable event payload %s differs from current payload %s", eventPayload, currentPayload)
			}
			late := g.followIn(t, "late", source, "late")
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
	sub := g.follow(t, g.source(githubmodel.PullRequestSubject{Number: 7}), "seed-check-runs")
	g.observePullRequest(t, sub, githubmodel.PullRequestObservation{BaseRef: "main", HeadSHA: commitA, BaseSHA: commitB, State: githubmodel.PullRequestOpen, Mergeability: githubmodel.MergeabilityUnknown})

	for _, run := range []githubmodel.CheckRun{
		{RepositoryID: g.repository, HeadSHA: commitA, ID: 301, AppID: 202, Name: "unit", Status: githubmodel.CheckRunCompleted, Conclusion: new("success")},
		{RepositoryID: g.repository, HeadSHA: commitA, ID: 302, AppID: 203, Name: "unit", Status: githubmodel.CheckRunCompleted, Conclusion: new("success")},
		{RepositoryID: g.repository, HeadSHA: commitA, ID: 303, AppID: 202, Name: "unit", Status: githubmodel.CheckRunCompleted, Conclusion: new("failure")},
		{RepositoryID: g.repository, HeadSHA: commitB, ID: 404, AppID: 202, Name: "unit", Status: githubmodel.CheckRunCompleted, Conclusion: new("success")},
	} {
		g.ingest(t, normalizedCheckRunDelivery(g, run))
	}

	late := g.followIn(t, "latest-check-runs", sub.Source, "latest-check-runs")
	g.reconcileSubscription(t, late)
	entries := commitObservationEntries(t, g.entries(t, late.SessionID))
	if len(entries) != 2 {
		t.Fatalf("current check-run snapshot entries = %d, want two App-owned current attempts: %+v", len(entries), entries)
	}
	got := map[int64]int64{}
	for _, entry := range entries {
		var run githubmodel.CheckRun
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
	sub := g.follow(t, g.source(githubmodel.PullRequestSubject{Number: 7}), "missing-check-app")
	g.observePullRequest(t, sub, githubmodel.PullRequestObservation{BaseRef: "main", HeadSHA: commitA, BaseSHA: commitB, State: githubmodel.PullRequestOpen, Mergeability: githubmodel.MergeabilityUnknown})
	for _, run := range []githubmodel.CheckRun{
		{RepositoryID: g.repository, HeadSHA: commitA, ID: 311, Name: "external", Status: githubmodel.CheckRunCompleted, Conclusion: new("success")},
		{RepositoryID: g.repository, HeadSHA: commitA, ID: 312, Name: "external", Status: githubmodel.CheckRunCompleted, Conclusion: new("failure")},
	} {
		g.ingest(t, normalizedCheckRunDelivery(g, run))
	}

	late := g.followIn(t, "missing-check-app-late", sub.Source, "missing-check-app-late")
	g.reconcileSubscription(t, late)
	entries := commitObservationEntries(t, g.entries(t, late.SessionID))
	if len(entries) != 2 {
		t.Fatalf("checks without app IDs collapsed to %d entries, want two: %+v", len(entries), entries)
	}
	for _, entry := range entries {
		var run githubmodel.CheckRun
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
		sub := g.follow(t, g.source(githubmodel.PullRequestSubject{Number: 7}), "default")
		g.observePullRequest(t, sub, githubmodel.PullRequestObservation{BaseRef: "main", HeadSHA: commitA, BaseSHA: commitB, State: githubmodel.PullRequestOpen, Mergeability: githubmodel.MergeabilityUnknown})
		g.pollCheckRuns(t, sub.Subject, []githubmodel.CheckRun{checkRunObservation(g, commitA, githubmodel.CheckRunQueued, "")})
		if err := g.reconcile(t, g.claimSubscription(t, sub.ID), sub); err != nil {
			t.Fatal(err)
		}
		if got := len(commitObservationEntries(t, g.entries(t, sub.SessionID))); got != 0 {
			t.Fatalf("default queued facts = %d", got)
		}
		g.pollCheckRuns(t, sub.Subject, []githubmodel.CheckRun{checkRunObservation(g, commitA, githubmodel.CheckRunCompleted, "success")})
		if err := g.reconcile(t, g.claimSubscription(t, sub.ID), sub); err != nil {
			t.Fatal(err)
		}
		entries := commitObservationEntries(t, g.entries(t, sub.SessionID))
		if len(entries) != 1 {
			t.Fatalf("default completed facts = %d, want one", len(entries))
		}
		var run githubmodel.CheckRun
		if err := json.Unmarshal(entries[0].Payload, &run); err != nil {
			t.Fatal(err)
		}
		if run.Status != githubmodel.CheckRunCompleted {
			t.Errorf("default emitted %s", run.Status)
		}
	})

	t.Run("unfiltered check runs every native status", func(t *testing.T) {
		g := newGitHubFixture(t)
		source := g.source(githubmodel.PullRequestSubject{Number: 7}, githubmodel.EventFilter{Event: githubmodel.EventCheckRun})
		sub := g.follow(t, source, "all-states")
		g.observePullRequest(t, sub, githubmodel.PullRequestObservation{BaseRef: "main", HeadSHA: commitA, BaseSHA: commitB, State: githubmodel.PullRequestOpen, Mergeability: githubmodel.MergeabilityUnknown})
		want := []githubmodel.CheckRunStatus{githubmodel.CheckRunQueued, githubmodel.CheckRunWaiting, githubmodel.CheckRunPending, githubmodel.CheckRunRequested, githubmodel.CheckRunInProgress, githubmodel.CheckRunCompleted}
		for _, status := range want {
			conclusion := ""
			if status == githubmodel.CheckRunCompleted {
				conclusion = "success"
			}
			g.pollCheckRuns(t, sub.Subject, []githubmodel.CheckRun{checkRunObservation(g, commitA, status, conclusion)})
		}
		if err := g.reconcile(t, g.claimSubscription(t, sub.ID), sub); err != nil {
			t.Fatal(err)
		}
		entries := commitObservationEntries(t, g.entries(t, sub.SessionID))
		var got []githubmodel.CheckRunStatus
		for _, entry := range entries {
			var run githubmodel.CheckRun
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
		sub := g.follow(t, source, "created-action")
		g.observePullRequest(t, sub, githubmodel.PullRequestObservation{BaseRef: "main", HeadSHA: commitA, BaseSHA: commitB, State: githubmodel.PullRequestOpen, Mergeability: githubmodel.MergeabilityUnknown})
		g.ingest(t, normalizedCheckRunDelivery(g, checkRunObservation(g, commitA, githubmodel.CheckRunQueued, "")))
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
		sub := g.follow(t, source, "statuses")
		g.observePullRequest(t, sub, githubmodel.PullRequestObservation{BaseRef: "main", HeadSHA: commitA, BaseSHA: commitB, State: githubmodel.PullRequestOpen, Mergeability: githubmodel.MergeabilityUnknown})
		status := commitStatusObservation(g, commitA, 51, "ci/unit", githubmodel.CommitStatusSuccess)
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
	statusSub := g.follow(t, g.source(githubmodel.PullRequestSubject{Number: 7}, githubmodel.EventFilter{Event: githubmodel.EventStatus}), "statuses")
	g.observePullRequest(t, statusSub, githubmodel.PullRequestObservation{BaseRef: "main", HeadSHA: commitA, BaseSHA: commitB, State: githubmodel.PullRequestOpen, Mergeability: githubmodel.MergeabilityUnknown})
	g.pollCommitStatuses(t, subject, []githubmodel.CommitStatus{commitStatusObservation(g, commitA, 50, "ci/unit", githubmodel.CommitStatusPending), commitStatusObservation(g, commitA, 3, "security", githubmodel.CommitStatusFailure)})
	g.pollCommitStatuses(t, subject, []githubmodel.CommitStatus{commitStatusObservation(g, commitA, 51, "ci/unit", githubmodel.CommitStatusSuccess)})
	g.pollCommitStatuses(t, subject, []githubmodel.CommitStatus{commitStatusObservation(g, commitA, 50, "ci/unit", githubmodel.CommitStatusError)})
	var currentID int64
	var currentState string
	if err := g.db.QueryRowContext(t.Context(), `SELECT provider_id, commit_state FROM github_commit_current
		WHERE app_id = $1 AND repository_id = $2 AND head_sha = $3 AND event = 'status' AND entity_key = 'ci/unit'`, g.app, g.repository, commitA).Scan(&currentID, &currentState); err != nil {
		t.Fatal(err)
	}
	if currentID != 51 || currentState != string(githubmodel.CommitStatusSuccess) {
		t.Errorf("current status = %d/%s, want 51/success", currentID, currentState)
	}
	if got := postgres.Count(t, g.db, `SELECT count(*) FROM github_commit_current WHERE app_id = $1 AND event = 'status'`, g.app); got != 2 {
		t.Errorf("current contexts = %d, want two", got)
	}

	runSub := g.follow(t, g.source(githubmodel.PullRequestSubject{Number: 8}, githubmodel.EventFilter{Event: githubmodel.EventCheckRun}), "rerun")
	g.observePullRequest(t, runSub, githubmodel.PullRequestObservation{BaseRef: "main", HeadSHA: commitC, BaseSHA: commitB, State: githubmodel.PullRequestOpen, Mergeability: githubmodel.MergeabilityUnknown})
	for _, state := range []struct {
		status     githubmodel.CheckRunStatus
		conclusion string
	}{{githubmodel.CheckRunCompleted, "success"}, {githubmodel.CheckRunInProgress, ""}, {githubmodel.CheckRunCompleted, "failure"}} {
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
			sub := g.follow(t, g.source(githubmodel.PullRequestSubject{Number: 7}), "fenced")
			g.observePullRequest(t, sub, githubmodel.PullRequestObservation{BaseRef: "main", HeadSHA: commitA, BaseSHA: commitB, State: githubmodel.PullRequestOpen, Mergeability: githubmodel.MergeabilityUnknown})
			key := githubstate.CommitRefreshKey{AppID: g.app, InstallationID: g.installation, Subject: sub.Subject, Event: test.keyEvent}
			lease, err := g.state.Acquire(t.Context(), key)
			if err != nil || lease == nil {
				t.Fatalf("lease = %v, %v", lease, err)
			}
			fence := g.validate(t, g.access())
			if test.name == "head change fences both" {
				g.observePullRequest(t, sub, githubmodel.PullRequestObservation{BaseRef: "main", HeadSHA: commitC, BaseSHA: commitB, State: githubmodel.PullRequestOpen, Mergeability: githubmodel.MergeabilityUnknown})
			} else if test.revoke {
				g.deliver(t, "installation", withAction("removed"))
			} else if test.observedEvent == githubmodel.EventCheckRun {
				g.ingest(t, normalizedCheckRunDelivery(g, checkRunObservation(g, commitA, githubmodel.CheckRunInProgress, "")))
			} else {
				g.ingest(t, normalizedCommitStatusDelivery(g, commitStatusObservation(g, commitA, 88, "ci/unit", githubmodel.CommitStatusSuccess)))
			}
			fences := []githubstate.AccessFence{fence}
			if test.keyEvent == githubmodel.EventCheckRun {
				err = g.state.CompleteCheckRuns(t.Context(), *lease, fences, []githubmodel.CheckRun{checkRunObservation(g, commitA, githubmodel.CheckRunCompleted, "success")})
			} else {
				err = g.state.CompleteCommitStatuses(t.Context(), *lease, fences, []githubmodel.CommitStatus{commitStatusObservation(g, commitA, 89, "ci/unit", githubmodel.CommitStatusSuccess)})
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
	sub := g.follow(t, g.source(githubmodel.PullRequestSubject{Number: 7}), "retained")
	g.observePullRequest(t, sub, githubmodel.PullRequestObservation{BaseRef: "main", HeadSHA: commitA, BaseSHA: commitB, State: githubmodel.PullRequestOpen, Mergeability: githubmodel.MergeabilityUnknown})
	g.pollCheckRuns(t, sub.Subject, []githubmodel.CheckRun{checkRunObservation(g, commitA, githubmodel.CheckRunCompleted, "success")})
	if err := g.reconcile(t, g.claimSubscription(t, sub.ID), sub); err != nil {
		t.Fatal(err)
	}
	if got := len(commitObservationEntries(t, g.entries(t, sub.SessionID))); got != 1 {
		t.Fatalf("mailbox facts before retention = %d", got)
	}
	g.ingest(t, normalizedCheckRunDelivery(g, checkRunObservation(g, commitB, githubmodel.CheckRunCompleted, "success")))
	cutoff := time.Now().Add(-24 * time.Hour)
	postgres.Exec(t, g.db, `UPDATE github_commit_event SET created_at = $2 WHERE app_id = $1`, g.app, cutoff.Add(-time.Hour))
	postgres.Exec(t, g.db, `UPDATE github_commit_current SET payload = jsonb_set(payload, '{observedAt}', to_jsonb($2::timestamptz)) WHERE app_id = $1`, g.app, cutoff.Add(-time.Hour))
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
	late := g.followIn(t, "late", g.source(githubmodel.PullRequestSubject{Number: 7}), "late")
	g.reconcileSubscription(t, late)
	if got := len(commitObservationEntries(t, g.entries(t, late.SessionID))); got != 1 {
		t.Errorf("late current state = %d, want one", got)
	}
}

func TestTypedCompletionRejectsAnotherResourceWithoutConsumingTheLease(t *testing.T) {
	g := newGitHubFixture(t)
	sub := g.follow(t, g.source(githubmodel.PullRequestSubject{Number: 7}), "typed-completion")
	g.observePullRequest(t, sub, githubmodel.PullRequestObservation{
		BaseRef: "main", HeadSHA: commitA, BaseSHA: commitB,
		State: githubmodel.PullRequestOpen, Mergeability: githubmodel.MergeabilityUnknown,
	})
	key := githubstate.CommitRefreshKey{AppID: g.app, InstallationID: g.installation, Subject: sub.Subject, Event: githubmodel.EventCheckRun}
	lease, err := g.state.Acquire(t.Context(), key)
	if err != nil || lease == nil {
		t.Fatalf("check-run lease = %v, %v", lease, err)
	}
	fences := []githubstate.AccessFence{g.validate(t, g.access())}
	for name, complete := range map[string]func() error{
		"commit statuses": func() error { return g.state.CompleteCommitStatuses(t.Context(), *lease, fences, nil) },
		"reviews":         func() error { return g.state.CompleteReviews(t.Context(), *lease, fences, nil) },
		"subject": func() error {
			return g.state.CompleteSubject(t.Context(), *lease, fences, githubstate.SubjectObservation{})
		},
		"access": func() error { return g.state.CompleteAccess(t.Context(), *lease, nil) },
	} {
		if err := complete(); err == nil {
			t.Errorf("%s completion accepted a check-run lease", name)
		}
	}
	// A valid grant alone does not make a repository a holder of this PR's current head.
	unrelated := g.grant(t, g.installation+1, g.fork(1))
	run := checkRunObservation(g, commitA, githubmodel.CheckRunCompleted, "success")
	other := run
	other.RepositoryID = unrelated.RepositoryID
	err = g.state.CompleteCheckRuns(t.Context(), *lease, append(fences, g.validate(t, unrelated)), []githubmodel.CheckRun{run, other})
	var deferred *githubstate.RefreshDeferredError
	if !errors.As(err, &deferred) {
		t.Fatalf("mixed batch error = %v, want deferred", err)
	}
	if got := postgres.Count(t, g.db, `SELECT count(*) FROM github_commit_event WHERE app_id = $1`, g.app); got != 0 {
		t.Fatalf("mixed batch committed %d events", got)
	}

	// Each rejected transaction must leave the original lease usable. A typed completion represents a read,
	// so an empty result is valid without a separate nil-versus-empty marker.
	if err := g.state.CompleteCheckRuns(t.Context(), *lease, fences, nil); err != nil {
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

func TestCommitRefreshUsesTheFirstCoveredForkGrant(t *testing.T) {
	g := newGitHubFixture(t)
	sub := g.follow(t, g.source(githubmodel.PullRequestSubject{Number: 7}), "fork-grants")
	g.observePullRequest(t, sub, githubmodel.PullRequestObservation{
		BaseRef: "main", HeadSHA: commitA, BaseSHA: commitB,
		State: githubmodel.PullRequestOpen, Mergeability: githubmodel.MergeabilityUnknown,
	})
	fork := g.fork(1)
	g.addRevisions(t, sub.Subject, githubmodel.HeadRevision{Repository: fork, SHA: commitA})
	first := g.grant(t, g.installation+1, fork)
	second := g.grant(t, g.installation+2, fork)
	fences := []githubstate.AccessFence{g.validate(t, g.access()), g.validate(t, first), g.validate(t, second)}
	key := githubstate.CommitRefreshKey{AppID: g.app, InstallationID: g.installation, Subject: sub.Subject, Event: githubmodel.EventCheckRun}
	lease, err := g.state.Acquire(t.Context(), key)
	if err != nil || lease == nil {
		t.Fatalf("check-run lease = %v, %v", lease, err)
	}
	run := checkRunObservation(g, commitA, githubmodel.CheckRunCompleted, "success")
	run.RepositoryID = fork.ID
	if err := g.state.CompleteCheckRuns(t.Context(), *lease, fences, []githubmodel.CheckRun{run}); err != nil {
		t.Fatal(err)
	}
	var installation int64
	if err := g.db.QueryRowContext(t.Context(), `SELECT installation_id FROM github_commit_event WHERE app_id = $1 AND repository_id = $2`, g.app, fork.ID).Scan(&installation); err != nil {
		t.Fatal(err)
	}
	if installation != first.InstallationID {
		t.Errorf("stored under installation %d, read through %d", installation, first.InstallationID)
	}
}

func TestCommitObservationsContinueFromLegacyCurrentPayloads(t *testing.T) {
	g := newGitHubFixture(t)
	run := checkRunObservation(g, commitA, githubmodel.CheckRunCompleted, "success")
	status := commitStatusObservation(g, commitA, 51, "ci/unit", githubmodel.CommitStatusSuccess)
	g.ingest(t, normalizedCheckRunDelivery(g, run))
	g.ingest(t, normalizedCommitStatusDelivery(g, status))
	// Older current rows carry the aggregate field names. A retry must leave
	// those rows and the original transition identities alone.
	postgres.Exec(t, g.db, `UPDATE github_commit_current SET payload = CASE event
		WHEN 'check_run' THEN (payload - 'appId') || jsonb_build_object('checkAppId', payload->'appId')
		WHEN 'status' THEN (payload - 'context' - 'sha' - 'state') || jsonb_build_object(
			'name', payload->'context', 'headSha', payload->'sha', 'status', payload->'state')
		END WHERE app_id = $1`, g.app)
	run.DetailsURL = "https://checks.example/changed"
	g.ingest(t, normalizedCheckRunDelivery(g, run))
	retry := status
	retry.State = githubmodel.CommitStatusFailure
	g.ingest(t, normalizedCommitStatusDelivery(g, retry))
	if got := postgres.Count(t, g.db, `SELECT count(*) FROM github_commit_current
		WHERE app_id = $1 AND (payload ? 'checkAppId' OR payload ? 'headSha' AND event = 'status')`, g.app); got != 2 {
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
		JOIN github_commit_event e ON e.sequence = c.last_sequence AND e.payload = c.payload
		WHERE c.app_id = $1 AND ((c.event = 'check_run' AND c.check_conclusion = 'failure')
			OR (c.event = 'status' AND c.provider_id = 52 AND c.commit_state = 'success'))`, g.app); got != 2 {
		t.Errorf("current rows matching their new transitions = %d, want two", got)
	}
}

func TestPollOvertakesQueuedCheckRun(t *testing.T) {
	g := routedFixture(t, "targeted")
	ctx := t.Context()
	sub := g.follow(t, g.source(githubmodel.PullRequestSubject{Number: 7}), "check")
	g.observePullRequest(t, sub, githubmodel.PullRequestObservation{BaseRef: "main", HeadSHA: commitA, BaseSHA: commitB, State: githubmodel.PullRequestOpen, Mergeability: githubmodel.MergeabilityUnknown})
	started := now().Add(-time.Minute)
	running := checkRunObservation(g, commitA, githubmodel.CheckRunInProgress, "")
	running.StartedAt = &started
	if ok, err := g.coordinator.Receive(ctx, normalizedCheckRunDelivery(g, running), true); !ok || err != nil {
		t.Fatalf("receive: %v %v", ok, err)
	}
	completed := checkRunObservation(g, commitA, githubmodel.CheckRunCompleted, "success")
	completed.StartedAt, completed.CompletedAt = &started, utc(now())
	g.pollCheckRuns(t, sub.Subject, []githubmodel.CheckRun{completed})
	if ok, err := g.coordinator.applyNext(ctx); !ok || err != nil {
		t.Fatalf("apply: %v %v", ok, err)
	}
	var current string
	if err := g.db.QueryRowContext(ctx, "SELECT check_status FROM github_commit_current WHERE app_id = $1 AND event='check_run'", g.app).Scan(&current); err != nil {
		t.Fatal(err)
	}
	if current != "completed" {
		t.Errorf("older queued webhook changed current state of the same attempt from completed to %s", current)
	}
	if ok, err := g.coordinator.Receive(ctx, normalizedCheckRunDelivery(g, completed), true); !ok || err != nil {
		t.Fatalf("receive completion: %v %v", ok, err)
	}
	if ok, err := g.coordinator.applyNext(ctx); !ok || err != nil {
		t.Fatalf("apply completion: %v %v", ok, err)
	}
	g.reconcileAll(t, sub)
	if n := len(commitObservationEntries(t, g.entries(t, sub.SessionID))); n != 1 {
		t.Errorf("got %d completion notifications for a single attempt", n)
	}
}

func TestCheckPollOnlyCoversReturnedRunsQueuedBeforeTheRead(t *testing.T) {
	g := routedFixture(t, "targeted")
	ctx := t.Context()
	sub := g.follow(t, g.source(githubmodel.PullRequestSubject{Number: 7}), "checks")
	g.observePullRequest(t, sub, githubmodel.PullRequestObservation{
		BaseRef: "main", HeadSHA: commitA, BaseSHA: commitB,
		State: githubmodel.PullRequestOpen, Mergeability: githubmodel.MergeabilityUnknown,
	})
	queue := func(run githubmodel.CheckRun) {
		t.Helper()
		if ok, err := g.coordinator.Receive(ctx, normalizedCheckRunDelivery(g, run), true); err != nil || !ok {
			t.Fatalf("queue = %v, %v", ok, err)
		}
	}
	running := checkRunObservation(g, commitA, githubmodel.CheckRunInProgress, "")
	other := running
	other.ID++
	queue(other)
	key := githubstate.CommitRefreshKey{AppID: g.app, InstallationID: g.installation, Subject: sub.Subject, Event: githubmodel.EventCheckRun}
	lease, err := g.state.Acquire(ctx, key)
	if err != nil || lease == nil {
		t.Fatalf("lease = %v, %v", lease, err)
	}
	// A real rerun of the same ID can arrive during the API call.
	queue(running)
	completed := checkRunObservation(g, commitA, githubmodel.CheckRunCompleted, "success")
	if err := g.state.CompleteCheckRuns(ctx, *lease, []githubstate.AccessFence{g.validate(t, g.access())}, []githubmodel.CheckRun{completed}); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if ok, err := g.coordinator.applyNext(ctx); err != nil || !ok {
			t.Fatalf("apply = %v, %v", ok, err)
		}
	}
	if n := postgres.Count(t, g.db, "SELECT count(*) FROM github_commit_current WHERE app_id=$1 AND check_status='in_progress'", g.app); n != 2 {
		t.Errorf("in-progress checks = %d, want unpolled attempt and rerun", n)
	}
}
