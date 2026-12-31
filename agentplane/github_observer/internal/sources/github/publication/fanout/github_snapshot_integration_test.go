package fanout

import (
	"encoding/json"
	"fmt"
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/github_observer/internal/sources/github/storagecodec"

	"github.com/agentydragon/ducktape/agentplane/github_observer/internal/sources/github/observation"
	"github.com/agentydragon/ducktape/agentplane/github_observer/internal/sources/github/state/statetest"

	"github.com/agentydragon/ducktape/agentplane/testing/postgres"

	"github.com/agentydragon/ducktape/agentplane/github_observer/internal/sourceadapter"
	githubmodel "github.com/agentydragon/ducktape/agentplane/subscriptions/github/model" // Distinguishes GitHub-owned types from common subscription model types.
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

func publishSnapshotObservations(t *testing.T, g githubFixture, sub githubSubscription, event githubmodel.EventName, start, count int) {
	t.Helper()
	if event == githubmodel.EventCheckRun {
		runs := make([]observation.CheckRun, count)
		for i := range runs {
			runs[i] = checkRunObservation(g, commitA, observation.CheckRunCompleted, "success")
			runs[i].ID = int64(start + i + 1)
			runs[i].Name = fmt.Sprintf("check-%d", start+i)
		}
		g.pollCheckRuns(t, sub.Subject, runs)
	} else {
		reviews := make([]observation.Review, count)
		for i := range reviews {
			reviews[i] = testPRReview(int64(start+i+1), observation.ReviewApproved, commitA)
		}
		g.pollReviews(t, sub.Subject, reviews)
	}
}

func snapshotSubscription(t *testing.T, event githubmodel.EventName, count int) (githubFixture, githubSubscription, string) {
	t.Helper()
	g := newGitHubFixture(t)
	source := g.source(githubmodel.PullRequestSubject{Number: 7}, githubmodel.EventFilter{Event: event})
	seed := g.follow(t, source)
	g.observePullRequest(t, seed, observation.PullRequest{
		BaseRef: "main", HeadSHA: commitA, BaseSHA: commitB,
		State: observation.PullRequestOpen, Mergeability: observation.Mergeable,
		MergeCommit: testMergeCommit(commitB, commitA),
	})
	publishSnapshotObservations(t, g, seed, event, 0, count)
	sub := g.followIn(t, "snapshot-subscriber", source)
	table := "github_commit_subscription_snapshot"
	if event == githubmodel.EventPullRequestReview {
		table = "github_pr_state_subscription_snapshot"
	}
	if got := postgres.Count(t, g.db, `SELECT count(*) FROM `+table+` WHERE subscription_id = $1`, sub.ID); got != count {
		t.Fatalf("creation snapshots = %d, want %d", got, count)
	}
	return g, sub, table
}

func TestGitHubSnapshotPagesResumeInSequenceBeforeTransitions(t *testing.T) {
	for _, event := range []githubmodel.EventName{githubmodel.EventCheckRun, githubmodel.EventPullRequestReview} {
		for _, snapshots := range []int{DeliveryPageSize - 1, DeliveryPageSize, DeliveryPageSize + 1} {
			t.Run(fmt.Sprintf("%s/%d", event, snapshots), func(t *testing.T) {
				g, sub, table := snapshotSubscription(t, event, snapshots)
				// New observations fall after the subscription's immutable creation boundary.
				publishSnapshotObservations(t, g, sub, event, snapshots, 2)
				claim := g.claimSubscription(t, sub.ID)
				var after int
				var sequence int64
				total := snapshots + 2
				for delivered := 0; delivered < total; {
					// No in-memory continuation is retained between worker attempts.
					if err := g.reconcile(t, claim, sub); err != nil {
						t.Fatal(err)
					}
					page := g.entries(t, sub.SessionID)[after:]
					want := min(DeliveryPageSize, total-delivered)
					if len(page) != want {
						t.Fatalf("page after %d entries = %d, want %d", delivered, len(page), want)
					}
					for _, entry := range page {
						identity, ok := entry.Event.(githubmodel.ObservationEvent)
						if !ok || identity.AppID != g.app || identity.RepositoryID != g.repository || identity.Event != event || identity.Sequence <= sequence {
							t.Fatalf("observation identity = %+v after sequence %d", entry.Event, sequence)
						}
						sequence = identity.Sequence
					}
					delivered += len(page)
					after += len(page)
					remaining := max(0, snapshots-delivered)
					if got := postgres.Count(t, g.db, `SELECT count(*) FROM `+table+` WHERE subscription_id = $1`, sub.ID); got != remaining {
						t.Fatalf("remaining snapshots = %d, want %d", got, remaining)
					}
					if delivered < total && !g.subscriptionState(t, sub.ID).nextAttempt.Valid {
						t.Fatal("unfinished page left subscription idle")
					}
				}
				g.reconcileSubscription(t, sub)
				if got := len(g.entries(t, sub.SessionID)[after:]); got != 0 {
					t.Fatalf("replayed entries = %d, want none", got)
				}
				if g.subscriptionState(t, sub.ID).nextAttempt.Valid {
					t.Fatal("drained snapshots and transitions left subscription due")
				}
			})
		}
	}
}

// The CI log is ahead of the PR log. Filling the CI page with creation
// snapshots must neither hide the new review nor advance past the next check.
func TestFullCheckRunPageStillDeliversReview(t *testing.T) {
	g, seed, _ := snapshotSubscription(t, githubmodel.EventCheckRun, DeliveryPageSize)
	source := g.source(githubmodel.PullRequestSubject{Number: 7},
		githubmodel.EventFilter{Event: githubmodel.EventCheckRun},
		githubmodel.EventFilter{Event: githubmodel.EventPullRequestReview})
	sub := g.followIn(t, "mixed", source)
	publishSnapshotObservations(t, g, seed, githubmodel.EventCheckRun, DeliveryPageSize, 1)
	publishSnapshotObservations(t, g, seed, githubmodel.EventPullRequestReview, 0, 1)

	claim := g.claimSubscription(t, sub.ID)
	for pass, wantChecks := range []int{DeliveryPageSize, DeliveryPageSize + 1} {
		if err := g.reconcile(t, claim, sub); err != nil {
			t.Fatal(err)
		}
		entries := g.entries(t, sub.SessionID)
		if got := len(commitObservationEntries(t, entries)); got != wantChecks {
			t.Errorf("pass %d delivered %d checks in total, want %d", pass+1, got, wantChecks)
		}
		if got := len(prStateObservationEntries(t, entries)); got != 1 {
			t.Errorf("pass %d delivered %d reviews in total, want one", pass+1, got)
		}
		if due := g.subscriptionState(t, sub.ID).nextAttempt.Valid; due != (pass == 0) {
			t.Errorf("pass %d left subscription scheduled = %v", pass+1, due)
		}
	}
}

func TestGitHubSnapshotAppendFailureRetainsEntirePageForRestart(t *testing.T) {
	for _, event := range []githubmodel.EventName{githubmodel.EventCheckRun, githubmodel.EventPullRequestReview} {
		t.Run(string(event), func(t *testing.T) {
			g, sub, table := snapshotSubscription(t, event, 2)
			g.mailbox.Fail(status.Error(codes.InvalidArgument, "mailbox refuses the event"))
			claim := g.claimSubscription(t, sub.ID)
			if err := g.reconcile(t, claim, sub); err == nil {
				t.Fatal("recording succeeded though the mailbox refused the page")
			}
			if got := postgres.Count(t, g.db, `SELECT count(*) FROM `+table+` WHERE subscription_id = $1`, sub.ID); got != 2 {
				t.Fatalf("snapshots after refusal = %d, want both", got)
			}
			if got := postgres.Count(t, g.db, `SELECT count(*) FROM github_subscription_observation WHERE subscription_id = $1`, sub.ID); got != 0 {
				t.Fatalf("observations recorded as given after refusal = %d, want none", got)
			}
			g.mailbox.Fail(nil)
			g.reconcileSubscription(t, sub)
			if got := len(g.entries(t, sub.SessionID)); got != 2 {
				t.Fatalf("entries after restart = %d, want both snapshots", got)
			}
			if got := postgres.Count(t, g.db, `SELECT count(*) FROM `+table+` WHERE subscription_id = $1`, sub.ID); got != 0 {
				t.Fatalf("snapshots after successful retry = %d, want none", got)
			}
		})
	}
}

func TestGitHubSnapshotsRequireEveryAccessFenceDimension(t *testing.T) {
	for _, event := range []githubmodel.EventName{githubmodel.EventCheckRun, githubmodel.EventPullRequestReview} {
		t.Run(string(event), func(t *testing.T) {
			g, sub, table := snapshotSubscription(t, event, 1)
			extra := ""
			if event == githubmodel.EventPullRequestReview {
				extra = ", pull_request_number"
			}
			for i, column := range []string{"app_id", "installation_id", "repository_id"} {
				// Retain a snapshot with one component outside the current fence. A valid neighboring
				// snapshot ensures access filtering cannot pass by excluding the entire subscription.
				postgres.Exec(t, g.db, `INSERT INTO `+table+` (subscription_id, app_id, installation_id, repository_id, event, sequence, payload_proto`+extra+`)
					SELECT subscription_id, app_id, installation_id, repository_id, event, sequence + $2, payload_proto`+extra+`
					FROM `+table+` WHERE subscription_id = $1 ORDER BY sequence LIMIT 1`, sub.ID, (i+1)*1000000)
				postgres.Exec(t, g.db, `UPDATE `+table+` SET `+column+` = `+column+` + 1000000 WHERE subscription_id = $1 AND
					sequence = (SELECT max(sequence) FROM `+table+` WHERE subscription_id = $1)`, sub.ID)
			}
			g.reconcileSubscription(t, sub)
			entries := g.entries(t, sub.SessionID)
			if len(entries) != 1 {
				t.Fatalf("fenced snapshot entries = %d, want only the accessible snapshot", len(entries))
			}
			identity, ok := entries[0].Event.(githubmodel.ObservationEvent)
			if !ok || identity.AppID != g.app || identity.RepositoryID != g.repository || identity.Event != event {
				t.Fatalf("accessible snapshot identity = %+v", entries[0].Event)
			}
			if got := postgres.Count(t, g.db, `SELECT count(*) FROM `+table+` WHERE subscription_id = $1`, sub.ID); got != 3 {
				t.Fatalf("inaccessible snapshots remaining = %d, want three", got)
			}
		})
	}
}

// Old checkpoints can outnumber their events because multiple subscriptions
// record each observation. A retained event must still suppress replay.
func TestObservationCheckpointRetention(t *testing.T) {
	for _, event := range []githubmodel.EventName{githubmodel.EventCheckRun, githubmodel.EventPullRequestReview} {
		t.Run(string(event), func(t *testing.T) {
			g, sub, _ := snapshotSubscription(t, event, 1)
			g.reconcileSubscription(t, sub)
			cutoff := now().Add(-time.Hour)
			expired := cutoff.Add(-time.Hour)
			postgres.Exec(t, g.db, "UPDATE github_subscription_observation SET created_at = $2 WHERE subscription_id = $1", sub.ID, expired)
			// Status checkpoints reference a different event even when sequence numbers coincide.
			postgres.Exec(t, g.db, `INSERT INTO github_subscription_observation (subscription_id, event, sequence, created_at)
				SELECT $1, 'status', i, $2 FROM generate_series(1, $3::int) i`, sub.ID, expired, retentionPageSize+1)
			postgres.Exec(t, g.db, `INSERT INTO github_subscription_observation (subscription_id, event, sequence)
				VALUES ($1, 'status', $2)`, sub.ID, retentionPageSize+2)

			for pass, want := range []int{2, 1} {
				if err := g.coordinator.Cleanup(t.Context(), cutoff); err != nil {
					t.Fatal(err)
				}
				if got := postgres.Count(t, g.db, `SELECT count(*) FROM github_subscription_observation
					WHERE subscription_id = $1 AND event = 'status'`, sub.ID); got != want {
					t.Errorf("status checkpoints after pass %d = %d, want %d", pass+1, got, want)
				}
				if got := postgres.Count(t, g.db, `SELECT count(*) FROM github_subscription_observation
					WHERE subscription_id = $1 AND event = $2`, sub.ID, string(event)); got != 1 {
					t.Errorf("checkpoints for a retained %s after pass %d = %d, want one", event, pass+1, got)
				}
			}
			if err := g.coordinator.Cleanup(t.Context(), now().Add(time.Hour)); err != nil {
				t.Fatal(err)
			}
			if got := postgres.Count(t, g.db, "SELECT count(*) FROM github_subscription_observation WHERE subscription_id = $1", sub.ID); got != 0 {
				t.Errorf("checkpoints after both event and checkpoint expiry = %d, want none", got)
			}
		})
	}
}

func TestSubscriptionSnapshotsUseOnlyTheBoundBaseInstallation(t *testing.T) {
	g, seed, table := snapshotSubscription(t, githubmodel.EventCheckRun, 1)
	base := observation.Repository{ID: g.repository, Name: testRepositoryName}
	fork := g.fork(10)

	// Both extra installations have valid grants and current checks on the same SHA.
	for i, repository := range []observation.Repository{base, fork} {
		key := statetest.Grant(t, g.state, g.app, g.installation+int64(i)+1, repository)
		statetest.Validate(t, g.state, key)
		sender := g
		sender.repository, sender.installation = repository.ID, key.InstallationID
		run := checkRunObservation(sender, commitA, observation.CheckRunCompleted, "success")
		delivery := normalizedCheckRunDelivery(sender, run)
		delivery.Repository = &repository
		g.ingest(t, delivery)
	}

	sub := g.followIn(t, "late", seed.Source)
	access := g.get(t, sub.ID).SourceStatus.(sourceadapter.GitHubStatus).Status.Access
	if len(access) != 1 || access[0].Key != g.access() {
		t.Errorf("status grants = %+v, want bound base only", access)
	}
	if got := postgres.Count(t, g.db, "SELECT count(*) FROM "+table+" WHERE subscription_id = $1", sub.ID); got != 1 {
		t.Errorf("creation snapshots = %d, want bound base only", got)
	}
	g.reconcileSubscription(t, sub)
	if got := len(commitObservationEntries(t, g.entries(t, sub.SessionID))); got != 1 {
		t.Errorf("delivered observations = %d, want bound base only", got)
	}
	if got := postgres.Count(t, g.db, "SELECT count(*) FROM "+table+" WHERE subscription_id = $1", sub.ID); got != 0 {
		t.Errorf("undeliverable snapshots = %d, want none", got)
	}
}

func TestCreationSnapshotFiltersAfterChoosingTheLatestAttempt(t *testing.T) {
	g, _, table := snapshotSubscription(t, githubmodel.EventCheckRun, 1)
	rerun := checkRunObservation(g, commitA, observation.CheckRunInProgress, "")
	rerun.Name = "check-0"
	g.ingest(t, normalizedCheckRunDelivery(g, rerun))

	// The default completed-only view must not fall back to the previous success.
	pr := githubmodel.PullRequestSubject{Number: 7}
	completed := g.followIn(t, "completed", g.source(pr))
	all := g.followIn(t, "all", g.source(pr, githubmodel.EventFilter{Event: githubmodel.EventCheckRun}))
	if got := postgres.Count(t, g.db, "SELECT count(*) FROM "+table+" WHERE subscription_id = $1", completed.ID); got != 0 {
		t.Errorf("completed snapshots = %d, want none during a rerun", got)
	}
	var wire []byte
	if err := g.db.QueryRowContext(t.Context(), "SELECT payload_proto FROM "+table+" WHERE subscription_id = $1", all.ID).Scan(&wire); err != nil {
		t.Fatal(err)
	}
	body, err := storagecodec.ReadObservation(wire)
	if err != nil {
		t.Fatal(err)
	}
	var run observation.CheckRun
	if err := json.Unmarshal(body, &run); err != nil {
		t.Fatal(err)
	}
	count := postgres.Count(t, g.db, "SELECT count(*) FROM "+table+" WHERE subscription_id = $1", all.ID)
	if count != 1 || run.ID != rerun.ID {
		t.Errorf("latest attempts = %d, ID = %d, want one with ID %d", count, run.ID, rerun.ID)
	}
}
