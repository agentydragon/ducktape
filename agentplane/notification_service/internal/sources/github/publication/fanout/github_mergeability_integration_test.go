package fanout

import (
	"database/sql"
	"encoding/json"
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/protosettings"
	"github.com/agentydragon/ducktape/agentplane/testing/postgres"

	githubmodel "github.com/agentydragon/ducktape/agentplane/notification_service/internal/sources/github/model" // Distinguishes GitHub-owned types from common notification model types.
	"github.com/agentydragon/ducktape/agentplane/notification_service/internal/sources/github/publication"
	githubstate "github.com/agentydragon/ducktape/agentplane/notification_service/internal/sources/github/state" // Distinguishes GitHub persistence from local state values.
	githubtesting "github.com/agentydragon/ducktape/agentplane/notification_service/internal/sources/github/testing"
	"github.com/agentydragon/ducktape/agentplane/notification_service/model"
	"github.com/google/uuid"
)

type storedPullRequestObservation struct {
	baseRef                 string
	headSHA                 string
	baseSHA                 string
	mergeCommitSHA          sql.NullString
	state                   githubmodel.PullRequestState
	mergeability            githubmodel.MergeableState
	lastSettledMergeability githubmodel.MergeableState
	recheckAttempt          int
	snapshotVersion         int64
	observedAt              time.Time
}

func (g githubFixture) pullRequestObservation(t *testing.T, number int64) storedPullRequestObservation {
	t.Helper()
	var observation storedPullRequestObservation
	if err := g.db.QueryRowContext(t.Context(), `SELECT base_ref, head_sha, base_sha, merge_commit_sha, state, mergeability,
		last_settled_mergeability, mergeability_recheck_attempt, snapshot_version, observed_at
		FROM github_pull_request WHERE repository_id = $1 AND number = $2`, g.repository, number).Scan(
		&observation.baseRef, &observation.headSHA, &observation.baseSHA, &observation.mergeCommitSHA,
		&observation.state, &observation.mergeability,
		&observation.lastSettledMergeability, &observation.recheckAttempt, &observation.snapshotVersion, &observation.observedAt,
	); err != nil {
		t.Fatal(err)
	}
	return observation
}

func (g githubFixture) pullRequestRetryAt(t *testing.T, sub githubSubscription) sql.NullTime {
	t.Helper()
	var nextAttempt sql.NullTime
	if err := g.db.QueryRowContext(t.Context(), `SELECT next_attempt FROM github_subject
		WHERE repository_id = $1 AND kind = $2 AND subject_key = $3`,
		sub.Subject.RepositoryID, sub.Subject.Kind, sub.Subject.Key).Scan(&nextAttempt); err != nil {
		t.Fatal(err)
	}
	return nextAttempt
}

func (g githubFixture) mergeabilitySequences(t *testing.T, number int64) []int64 {
	t.Helper()
	rows, err := g.db.QueryContext(t.Context(), `SELECT sequence FROM github_mergeability_event
		WHERE app_id = $1 AND installation_id = $2 AND repository_id = $3 AND pull_request_number = $4
		ORDER BY sequence`, g.app, g.installation, g.repository, number)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var sequences []int64
	for rows.Next() {
		var sequence int64
		if err := rows.Scan(&sequence); err != nil {
			t.Fatal(err)
		}
		sequences = append(sequences, sequence)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return sequences
}

func (g githubFixture) forcePullRequestRefreshDue(t *testing.T, sub githubSubscription) {
	t.Helper()
	postgres.Exec(t, g.db, `UPDATE github_subject SET last_success_at = now() - interval '11 minutes', next_attempt = now(),
		claim = NULL, claim_until = NULL WHERE repository_id = $1 AND kind = $2 AND subject_key = $3`,
		sub.Subject.RepositoryID, sub.Subject.Kind, sub.Subject.Key)
}

func (g githubFixture) observePullRequest(t *testing.T, sub githubSubscription, observation githubmodel.PullRequestObservation) {
	t.Helper()
	if err := g.tryObservePullRequest(t, sub, observation); err != nil {
		t.Fatal(err)
	}
}

func (g githubFixture) tryObservePullRequest(t *testing.T, sub githubSubscription, observation githubmodel.PullRequestObservation) error {
	t.Helper()
	g.forcePullRequestRefreshDue(t, sub)
	return g.tryCompletePullRequestRefresh(t, sub, observation)
}

func (g githubFixture) tryCompletePullRequestRefresh(t *testing.T, sub githubSubscription, observation githubmodel.PullRequestObservation) error {
	t.Helper()
	lease, err := g.state.Acquire(t.Context(), sub.Subject)
	if err != nil || lease == nil {
		t.Fatalf("pull request refresh lease = %v, %v", lease, err)
	}
	base := g.validate(t, g.access())
	return g.state.CompleteSubject(t.Context(), *lease, base, githubstate.SubjectObservation{PullRequest: &observation})
}

func testMergeCommit(baseSHA, headSHA string) *githubmodel.MergeCommit {
	return &githubmodel.MergeCommit{SHA: strings.Repeat("d", 40), BaseSHA: baseSHA, HeadSHA: headSHA}
}

func (g githubFixture) assertPullRequestRetry(t *testing.T, sub githubSubscription, wantDelay time.Duration, wantAttempt int) {
	t.Helper()
	stored := g.pullRequestObservation(t, 7)
	if stored.recheckAttempt != wantAttempt {
		t.Errorf("mergeability retry attempt = %d, want %d", stored.recheckAttempt, wantAttempt)
	}
	retry := g.pullRequestRetryAt(t, sub)
	if !retry.Valid {
		t.Fatalf("mergeability retry deadline is unset, want %v", wantDelay)
	}
	if got := retry.Time.Sub(stored.observedAt); got != wantDelay {
		t.Errorf("mergeability retry delay = %v, want %v", got, wantDelay)
	}
}

func (g githubFixture) assertNoPullRequestRetry(t *testing.T, sub githubSubscription, wantAttempt int) {
	t.Helper()
	stored := g.pullRequestObservation(t, 7)
	if stored.recheckAttempt != wantAttempt {
		t.Errorf("mergeability retry attempt = %d, want %d", stored.recheckAttempt, wantAttempt)
	}
	if retry := g.pullRequestRetryAt(t, sub); retry.Valid {
		t.Errorf("mergeability retry deadline = %v, want no scheduled retry", retry)
	}
	state, err := g.state.Subject(t.Context(), sub.Subject)
	if err != nil {
		t.Fatal(err)
	}
	if state.LastSuccessAt == nil || state.RetryAt != nil {
		t.Errorf("subject refresh state = %+v, want a successful observation and no pending retry", state)
	}
}

func mergeabilityEntries(t *testing.T, g githubFixture) []githubtesting.Entry {
	t.Helper()
	var entries []githubtesting.Entry
	for _, entry := range g.entries(t, g.sessionID) {
		if _, ok := entry.Event.(githubmodel.MergeabilityEvent); ok {
			entries = append(entries, entry)
		}
	}
	return entries
}

func mergeabilitySnapshotEntries(t *testing.T, g githubFixture, sessionID string) []githubtesting.Entry {
	t.Helper()
	var entries []githubtesting.Entry
	for _, entry := range g.entries(t, sessionID) {
		if _, ok := entry.Event.(githubmodel.MergeabilitySnapshotEvent); ok {
			entries = append(entries, entry)
		}
	}
	return entries
}

func sequencesForSubscription(t *testing.T, entries []githubtesting.Entry, subscription uuid.UUID) []int64 {
	t.Helper()
	var sequences []int64
	for _, entry := range entries {
		if !slices.Contains(entry.SubscriptionIDs, subscription) {
			continue
		}
		event, ok := entry.Event.(githubmodel.MergeabilityEvent)
		if !ok {
			t.Fatalf("entry event = %#v, want githubmodel.MergeabilityEvent", entry.Event)
		}
		sequences = append(sequences, event.Sequence)
	}
	return sequences
}

func (g githubFixture) reconcileSubscription(t *testing.T, sub githubSubscription) {
	t.Helper()
	if err := g.reconcile(t, g.claimSubscription(t, sub.ID), sub); err != nil {
		t.Fatal(err)
	}
}

func TestPendingMergeabilityRetrySurvivesStateReconstructionAndKeepsLastResult(t *testing.T) {
	g := newGitHubFixture(t)
	sub := g.follow(t, g.source(githubmodel.PullRequestSubject{Number: 7}))
	g.observePullRequest(t, sub, githubmodel.PullRequestObservation{
		BaseRef: "main", HeadSHA: commitA, BaseSHA: commitB,
		State: githubmodel.PullRequestOpen, Mergeability: githubmodel.Conflicting,
	})
	firstSequence := g.mergeabilitySequences(t, 7)
	if len(firstSequence) != 1 {
		t.Fatalf("initial conflict events = %v, want one", firstSequence)
	}

	g.observePullRequest(t, sub, githubmodel.PullRequestObservation{
		BaseRef: "main", HeadSHA: commitC, BaseSHA: commitB,
		State: githubmodel.PullRequestOpen, Mergeability: githubmodel.MergeabilityUnknown,
	})
	stored := g.pullRequestObservation(t, 7)
	if stored.baseRef != "main" || stored.headSHA != commitC || stored.baseSHA != commitB ||
		stored.state != githubmodel.PullRequestOpen || stored.mergeability != githubmodel.MergeabilityUnknown ||
		stored.lastSettledMergeability != githubmodel.Conflicting || stored.snapshotVersion != 2 || stored.recheckAttempt != 1 {
		t.Errorf("pending observation = %+v, want updated revisions, UNKNOWN state, preserved conflict and sequence", stored)
	}
	g.assertPullRequestRetry(t, sub, 5*time.Second, 1)

	state, err := g.state.Subject(t.Context(), sub.Subject)
	if err != nil {
		t.Fatal(err)
	}
	g.state = githubstate.New(g.db, g.runner, testFreshness, testMergeability, publication.Adapter{})
	reconstructed, err := g.state.Subject(t.Context(), sub.Subject)
	if err != nil {
		t.Fatal(err)
	}
	if state.RetryAt == nil || !state.RetryAt.After(time.Now()) || reconstructed.RetryAt == nil ||
		!reconstructed.RetryAt.Equal(*state.RetryAt) {
		t.Fatalf("retry deadline before/after reconstruction = %v / %v, want the persisted pending deadline", state, reconstructed)
	}
	lease, err := g.state.Acquire(t.Context(), sub.Subject)
	if lease != nil || err != nil {
		t.Fatalf("refresh during pending window = %v, %v; want no lease and no error until %v", lease, err, reconstructed.RetryAt)
	}

	postgres.Exec(t, g.db, `UPDATE github_subject SET next_attempt = now() - interval '1 second'
		WHERE repository_id = $1 AND kind = $2 AND subject_key = $3`, sub.Subject.RepositoryID, sub.Subject.Kind, sub.Subject.Key)
	lease, err = g.state.Acquire(t.Context(), sub.Subject)
	if err != nil || lease == nil {
		t.Fatalf("refresh after pending deadline = %v, %v", lease, err)
	}
	if err := g.state.CompleteSubject(t.Context(), *lease, g.validate(t, g.access()), githubstate.SubjectObservation{PullRequest: &githubmodel.PullRequestObservation{
		BaseRef: "main", HeadSHA: commitC, BaseSHA: commitB,
		State: githubmodel.PullRequestOpen, Mergeability: githubmodel.Conflicting,
	}}); err != nil {
		t.Fatal(err)
	}
	g.assertPullRequestRetry(t, sub, 5*time.Second, 1)
	if got := g.mergeabilitySequences(t, 7); !slices.Equal(got, firstSequence) {
		t.Errorf("CONFLICTING → UNKNOWN → CONFLICTING event sequences = %v, want no duplicate after %v", got, firstSequence)
	}
}

func TestUnknownRetryAttemptSurvivesReacquireWebhookAndResetsOnRefChange(t *testing.T) {
	g := newGitHubFixture(t)
	sub := g.follow(t, g.source(githubmodel.PullRequestSubject{Number: 7}))
	observation := githubmodel.PullRequestObservation{
		BaseRef: "main", HeadSHA: commitA, BaseSHA: commitB,
		State: githubmodel.PullRequestOpen, Mergeability: githubmodel.MergeabilityUnknown,
	}
	g.observePullRequest(t, sub, observation)
	g.assertPullRequestRetry(t, sub, 5*time.Second, 1)

	// Process restart preserves both the pending deadline and the tuple's next retry step.
	g.state = githubstate.New(g.db, g.runner, testFreshness, testMergeability, publication.Adapter{})
	lease, err := g.state.Acquire(t.Context(), sub.Subject)
	if lease != nil || err != nil {
		t.Fatalf("refresh before pending deadline = %v, %v; want no lease", lease, err)
	}
	postgres.Exec(t, g.db, `UPDATE github_subject SET next_attempt = now() - interval '1 second'
		WHERE repository_id = $1 AND kind = $2 AND subject_key = $3`, sub.Subject.RepositoryID, sub.Subject.Kind, sub.Subject.Key)
	if err := g.tryCompletePullRequestRefresh(t, sub, observation); err != nil {
		t.Fatal(err)
	}
	g.assertPullRequestRetry(t, sub, 15*time.Second, 2)

	// An unchanged pull_request webhook forces a read, but the unchanged observation keeps its retry budget.
	g.deliver(t, "pull_request", onPullRequest(7), withAction("edited"))
	if err := g.tryCompletePullRequestRefresh(t, sub, observation); err != nil {
		t.Fatal(err)
	}
	g.assertPullRequestRetry(t, sub, 45*time.Second, 3)

	// A changed head starts this observed tuple at the first delay again.
	g.deliver(t, "pull_request", onPullRequest(7), withAction("synchronize"))
	changed := observation
	changed.HeadSHA = commitC
	if err := g.tryCompletePullRequestRefresh(t, sub, changed); err != nil {
		t.Fatal(err)
	}
	g.assertPullRequestRetry(t, sub, 5*time.Second, 1)
}

func TestUnknownRetryScheduleCapsAtSixtySecondsAndSettledResultsResetIt(t *testing.T) {
	g := newGitHubFixture(t)
	sub := g.follow(t, g.source(githubmodel.PullRequestSubject{Number: 7}))
	unknown := githubmodel.PullRequestObservation{
		BaseRef: "main", HeadSHA: commitA, BaseSHA: commitB,
		State: githubmodel.PullRequestOpen, Mergeability: githubmodel.MergeabilityUnknown,
	}
	want := []struct {
		delay   time.Duration
		attempt int
	}{
		{5 * time.Second, 1},
		{15 * time.Second, 2},
		{45 * time.Second, 3},
		{time.Minute, 4},
	}
	for i, step := range want {
		g.observePullRequest(t, sub, unknown)
		if stored := g.pullRequestObservation(t, 7); stored.mergeability != githubmodel.MergeabilityUnknown {
			t.Fatalf("unknown retry step %d stored mergeability = %s", i, stored.mergeability)
		}
		g.assertPullRequestRetry(t, sub, step.delay, step.attempt)
	}
	g.observePullRequest(t, sub, unknown)
	g.assertNoPullRequestRetry(t, sub, 4)

	conflicting := unknown
	conflicting.Mergeability = githubmodel.Conflicting
	g.observePullRequest(t, sub, conflicting)
	g.assertPullRequestRetry(t, sub, 5*time.Second, 1)
	if got := g.mergeabilitySequences(t, 7); len(got) != 1 {
		t.Errorf("UNKNOWN → CONFLICTING event sequences = %v, want the negative transition despite retry scheduling", got)
	}

	mergeable := conflicting
	mergeable.Mergeability = githubmodel.Mergeable
	mergeable.MergeCommit = testMergeCommit(mergeable.BaseSHA, mergeable.HeadSHA)
	g.observePullRequest(t, sub, mergeable)
	g.assertNoPullRequestRetry(t, sub, 0)
}

func TestBaseMovesDoNotRestartTheMergeabilityRechecks(t *testing.T) {
	g := newGitHubFixture(t)
	sub := g.follow(t, g.source(githubmodel.PullRequestSubject{Number: 7}))
	unknown := githubmodel.PullRequestObservation{
		BaseRef: "main", HeadSHA: commitA,
		State: githubmodel.PullRequestOpen, Mergeability: githubmodel.MergeabilityUnknown,
	}
	// Each read sees a new base commit, as on a busy base branch; GitHub recomputes and answers UNKNOWN again.
	for i, delay := range testMergeabilityDelays {
		unknown.BaseSHA = strings.Repeat(string(rune('d'+i)), 40)
		g.observePullRequest(t, sub, unknown)
		g.assertPullRequestRetry(t, sub, delay, i+1)
	}
	unknown.BaseSHA = commitB
	g.observePullRequest(t, sub, unknown)
	g.assertNoPullRequestRetry(t, sub, len(testMergeabilityDelays))
}

func TestMergeabilityRechecksStopAtTheHeadCapUntilTheHeadChanges(t *testing.T) {
	g := newGitHubFixture(t)
	sub := g.follow(t, g.source(githubmodel.PullRequestSubject{Number: 7}))
	observation := githubmodel.PullRequestObservation{BaseRef: "main", HeadSHA: commitA, State: githubmodel.PullRequestOpen}
	// Alternating results restart the delays each time, but every recheck counts against the head.
	for i := range testMergeability.MaxAttempts {
		observation.BaseSHA = strings.Repeat(string(rune('d'+i)), 40)
		observation.Mergeability = []githubmodel.MergeableState{githubmodel.MergeabilityUnknown, githubmodel.Conflicting}[i%2]
		g.observePullRequest(t, sub, observation)
		g.assertPullRequestRetry(t, sub, testMergeability.Initial, 1)
	}
	observation.BaseSHA = commitB
	observation.Mergeability = githubmodel.MergeabilityUnknown
	g.observePullRequest(t, sub, observation)
	if retry := g.pullRequestRetryAt(t, sub); retry.Valid {
		t.Errorf("recheck after %d rechecks of one head = %v, want none", testMergeability.MaxAttempts, retry.Time)
	}

	observation.HeadSHA = commitC
	g.deliver(t, "pull_request", onPullRequest(7), withAction("synchronize"))
	if err := g.tryCompletePullRequestRefresh(t, sub, observation); err != nil {
		t.Fatal(err)
	}
	g.assertPullRequestRetry(t, sub, testMergeability.Initial, 1)

	observation.Mergeability = githubmodel.Mergeable
	observation.MergeCommit = testMergeCommit(observation.BaseSHA, observation.HeadSHA)
	g.observePullRequest(t, sub, observation)
	g.assertNoPullRequestRetry(t, sub, 0)
}

func TestConflictingRetryScheduleStopsAfterThreeEarlyRechecks(t *testing.T) {
	g := newGitHubFixture(t)
	sub := g.follow(t, g.source(githubmodel.PullRequestSubject{Number: 7}))
	conflicting := githubmodel.PullRequestObservation{
		BaseRef: "main", HeadSHA: commitA, BaseSHA: commitB,
		State: githubmodel.PullRequestOpen, Mergeability: githubmodel.Conflicting,
	}
	for _, step := range []struct {
		delay   time.Duration
		attempt int
	}{
		{5 * time.Second, 1},
		{15 * time.Second, 2},
		{45 * time.Second, 3},
	} {
		g.observePullRequest(t, sub, conflicting)
		g.assertPullRequestRetry(t, sub, step.delay, step.attempt)
	}
	// Once the unchanged conflict exhausts its short retry budget, it waits for another source trigger.
	g.observePullRequest(t, sub, conflicting)
	g.assertNoPullRequestRetry(t, sub, 3)

	// An unchanged webhook reacquires the subject without resetting the exhausted tuple's counter.
	g.deliver(t, "pull_request", onPullRequest(7), withAction("edited"))
	if err := g.tryCompletePullRequestRefresh(t, sub, conflicting); err != nil {
		t.Fatal(err)
	}
	g.assertNoPullRequestRetry(t, sub, 3)

	// A changed base ref starts a new negative retry budget.
	g.deliver(t, "pull_request", onPullRequest(7), withAction("edited"))
	changed := conflicting
	changed.BaseRef = "release"
	if err := g.tryCompletePullRequestRefresh(t, sub, changed); err != nil {
		t.Fatal(err)
	}
	g.assertPullRequestRetry(t, sub, 5*time.Second, 1)
}

func TestInitiallyMergeablePullRequestDoesNotEmitUntilItConflicts(t *testing.T) {
	g := newGitHubFixture(t)
	sub := g.follow(t, g.source(githubmodel.PullRequestSubject{Number: 7}))
	g.observePullRequest(t, sub, githubmodel.PullRequestObservation{
		BaseRef: "main", HeadSHA: commitA, BaseSHA: commitB,
		State: githubmodel.PullRequestOpen, Mergeability: githubmodel.Mergeable, MergeCommit: testMergeCommit(commitB, commitA),
	})
	stored := g.pullRequestObservation(t, 7)
	if !stored.mergeCommitSHA.Valid || stored.mergeCommitSHA.String != testMergeCommit(commitB, commitA).SHA ||
		stored.baseSHA != commitB || stored.headSHA != commitA {
		t.Errorf("initial verified MERGEABLE observation = %+v, want proof against current refs", stored)
	}
	g.assertNoPullRequestRetry(t, sub, 0)
	if got := g.mergeabilitySequences(t, 7); len(got) != 0 {
		t.Fatalf("initial MERGEABLE observation sequences = %v, want none", got)
	}
	g.reconcileAll(t, sub)
	if entries := mergeabilityEntries(t, g); len(entries) != 0 {
		t.Fatalf("entries after initial MERGEABLE observation = %v, want none", entries)
	}

	g.observePullRequest(t, sub, githubmodel.PullRequestObservation{
		BaseRef: "main", HeadSHA: commitA, BaseSHA: commitB,
		State: githubmodel.PullRequestOpen, Mergeability: githubmodel.Conflicting,
	})
	sequences := g.mergeabilitySequences(t, 7)
	if len(sequences) != 1 {
		t.Fatalf("initial conflict after MERGEABLE sequences = %v, want one", sequences)
	}
	g.reconcileAll(t, sub)
	if got := sequencesForSubscription(t, mergeabilityEntries(t, g), sub.ID); !slices.Equal(got, sequences) {
		t.Errorf("delivered sequences = %v, want %v", got, sequences)
	}
}

func TestMergeablePullRequestRequiresMatchingTestMergeProof(t *testing.T) {
	tests := []struct {
		name  string
		proof *githubmodel.MergeCommit
	}{
		{name: "missing"},
		{name: "wrong-base", proof: &githubmodel.MergeCommit{SHA: strings.Repeat("e", 40), BaseSHA: commitC, HeadSHA: commitA}},
		{name: "wrong-head", proof: &githubmodel.MergeCommit{SHA: strings.Repeat("e", 40), BaseSHA: commitB, HeadSHA: commitC}},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			g := newGitHubFixture(t)
			sub := g.follow(t, g.source(githubmodel.PullRequestSubject{Number: 7}))
			err := g.tryObservePullRequest(t, sub, githubmodel.PullRequestObservation{
				BaseRef: "main", HeadSHA: commitA, BaseSHA: commitB,
				State: githubmodel.PullRequestOpen, Mergeability: githubmodel.Mergeable, MergeCommit: test.proof,
			})
			if err == nil {
				t.Fatal("accepted MERGEABLE observation without a matching test merge")
			}
			var count int
			if err := g.db.QueryRowContext(t.Context(), `SELECT count(*) FROM github_pull_request
				WHERE repository_id = $1 AND number = 7`, g.repository).Scan(&count); err != nil {
				t.Fatal(err)
			}
			if count != 0 {
				t.Errorf("rejected observation persisted %d pull request rows", count)
			}
			if got := g.mergeabilitySequences(t, 7); len(got) != 0 {
				t.Errorf("rejected observation generated transition sequences %v", got)
			}
		})
	}
}

func TestMergeabilityTransitionsUseDefaultFiltersAndDeduplicateSubscribers(t *testing.T) {
	g := newGitHubFixture(t)
	defaultOne := g.follow(t, g.source(githubmodel.PullRequestSubject{Number: 7}))
	defaultTwo := g.follow(t, g.source(githubmodel.PullRequestSubject{Number: 7}))
	explicitComments := g.follow(t, g.source(githubmodel.PullRequestSubject{Number: 7}, githubmodel.EventFilter{Event: githubmodel.EventIssueComment}))
	observations := []githubmodel.PullRequestObservation{
		{BaseRef: "main", HeadSHA: commitA, BaseSHA: commitB, State: githubmodel.PullRequestOpen, Mergeability: githubmodel.Conflicting},
		{
			BaseRef: "main", HeadSHA: commitB, BaseSHA: commitB, State: githubmodel.PullRequestOpen, Mergeability: githubmodel.Mergeable,
			MergeCommit: testMergeCommit(commitB, commitB),
		},
		{BaseRef: "main", HeadSHA: commitC, BaseSHA: commitB, State: githubmodel.PullRequestOpen, Mergeability: githubmodel.Conflicting},
	}
	for _, observation := range observations {
		g.observePullRequest(t, defaultOne, observation)
		if observation.Mergeability == githubmodel.Mergeable {
			wantProof := testMergeCommit(observation.BaseSHA, observation.HeadSHA)
			stored := g.pullRequestObservation(t, 7)
			if !stored.mergeCommitSHA.Valid || stored.mergeCommitSHA.String != wantProof.SHA ||
				stored.baseSHA != wantProof.BaseSHA || stored.headSHA != wantProof.HeadSHA {
				t.Errorf("stored MERGEABLE proof = %+v, want matching pair and sha %s", stored, wantProof.SHA)
			}
		}
		g.reconcileAll(t, defaultOne, defaultTwo, explicitComments)
	}

	sequences := g.mergeabilitySequences(t, 7)
	if len(sequences) != 3 || !(sequences[0] < sequences[1] && sequences[1] < sequences[2]) {
		t.Fatalf("CONFLICTING → MERGEABLE → CONFLICTING event sequences = %v, want three increasing transitions", sequences)
	}
	entries := mergeabilityEntries(t, g)
	if len(entries) != 3 {
		t.Fatalf("mergeability entries = %d, want one per transition: %+v", len(entries), entries)
	}
	wantStates := []struct {
		previous githubmodel.MergeableState
		current  githubmodel.MergeableState
	}{
		{githubmodel.MergeabilityUnknown, githubmodel.Conflicting},
		{githubmodel.Conflicting, githubmodel.Mergeable},
		{githubmodel.Mergeable, githubmodel.Conflicting},
	}
	wantRefs := []struct {
		base string
		head string
	}{
		{base: commitB, head: commitA},
		{base: commitB, head: commitB},
		{base: commitB, head: commitC},
	}
	for i, entry := range entries {
		event, ok := entry.Event.(githubmodel.MergeabilityEvent)
		if !ok || event.Sequence != sequences[i] || event.AppID != g.app || event.RepositoryID != g.repository || event.PullRequestNumber != 7 {
			t.Errorf("entry %d event = %#v, want transition sequence %d for this pull request", i, entry.Event, sequences[i])
		}
		if want := sortedIDs(defaultOne.ID, defaultTwo.ID); !slices.Equal(entry.SubscriptionIDs, want) {
			t.Errorf("entry %d subscriptions = %v, want both default subscribers %v", i, entry.SubscriptionIDs, want)
		}
		var payload struct {
			PreviousMergeability githubmodel.MergeableState `json:"previousMergeability"`
			Mergeability         githubmodel.MergeableState `json:"mergeability"`
			BaseSHA              string                     `json:"baseSha"`
			HeadSHA              string                     `json:"headSha"`
			MergeCommit          *githubmodel.MergeCommit   `json:"mergeCommit"`
		}
		if err := json.Unmarshal(entry.Payload, &payload); err != nil {
			t.Errorf("entry %d mergeability payload: %v", i, err)
		} else if payload.PreviousMergeability != wantStates[i].previous || payload.Mergeability != wantStates[i].current {
			t.Errorf("entry %d payload states = %s → %s, want %s → %s", i,
				payload.PreviousMergeability, payload.Mergeability, wantStates[i].previous, wantStates[i].current)
		} else if payload.BaseSHA != wantRefs[i].base || payload.HeadSHA != wantRefs[i].head {
			t.Errorf("entry %d payload refs = %s/%s, want observed pair %s/%s", i,
				payload.BaseSHA, payload.HeadSHA, wantRefs[i].base, wantRefs[i].head)
		} else if i == 1 {
			wantProof := testMergeCommit(commitB, commitB)
			if payload.BaseSHA != commitB || payload.HeadSHA != commitB || payload.MergeCommit == nil || *payload.MergeCommit != *wantProof {
				t.Errorf("verified MERGEABLE payload = refs %s/%s, proof %#v; want refs %s/%s and proof %#v",
					payload.BaseSHA, payload.HeadSHA, payload.MergeCommit, commitB, commitB, wantProof)
			}
		} else if payload.MergeCommit != nil {
			t.Errorf("unverified %s transition unexpectedly carries merge proof %#v", payload.Mergeability, payload.MergeCommit)
		}
	}
	if got := sequencesForSubscription(t, entries, explicitComments.ID); len(got) != 0 {
		t.Errorf("explicit comments filter received mergeability sequences %v", got)
	}
	stored := g.pullRequestObservation(t, 7)
	if stored.mergeCommitSHA.Valid {
		t.Errorf("final CONFLICTING snapshot retained stale merge proof %q", stored.mergeCommitSHA.String)
	}
}

func TestLateSubscriberGetsCurrentConflictSnapshotAfterHeadChanges(t *testing.T) {
	g := newGitHubFixture(t)
	seed := g.follow(t, g.source(githubmodel.PullRequestSubject{Number: 7}))
	g.observePullRequest(t, seed, githubmodel.PullRequestObservation{
		BaseRef: "main", HeadSHA: commitA, BaseSHA: commitB,
		State: githubmodel.PullRequestOpen, Mergeability: githubmodel.Conflicting,
	})
	g.reconcileAll(t, seed)
	oldVersion := g.pullRequestObservation(t, 7).snapshotVersion
	g.observePullRequest(t, seed, githubmodel.PullRequestObservation{
		BaseRef: "main", HeadSHA: commitC, BaseSHA: commitB,
		State: githubmodel.PullRequestOpen, Mergeability: githubmodel.Conflicting,
	})
	current := g.pullRequestObservation(t, 7)
	if current.snapshotVersion != oldVersion+1 || current.headSHA != commitC {
		t.Fatalf("current snapshot = %+v, want a new version for head %s", current, commitC)
	}
	if got := g.mergeabilitySequences(t, 7); len(got) != 1 {
		t.Fatalf("same conflict at a new head generated transition sequences %v, want only the original conflict", got)
	}

	newSubscriber := g.followIn(t, "late-subscriber", g.source(githubmodel.PullRequestSubject{Number: 7}))
	g.reconcileSubscription(t, newSubscriber)
	allEntries := g.entries(t, newSubscriber.SessionID)
	if len(allEntries) != 2 {
		t.Fatalf("new subscriber received %d total entries, want current conflict and lifecycle snapshots", len(allEntries))
	}
	lifecycle := prStateObservationEntries(t, allEntries)
	if len(lifecycle) != 1 {
		t.Fatalf("lifecycle snapshots = %d, want one", len(lifecycle))
	}
	var currentLifecycle githubmodel.PRLifecycleObservation
	if err := json.Unmarshal(lifecycle[0].Payload, &currentLifecycle); err != nil {
		t.Fatal(err)
	}
	if currentLifecycle.HeadSHA != commitC {
		t.Fatalf("lifecycle snapshot head = %s, want %s", currentLifecycle.HeadSHA, commitC)
	}
	entries := mergeabilitySnapshotEntries(t, g, newSubscriber.SessionID)
	if len(entries) != 1 {
		t.Fatalf("new subscriber snapshot entries = %v, want one current conflict snapshot", entries)
	}
	event, ok := entries[0].Event.(githubmodel.MergeabilitySnapshotEvent)
	if !ok || event.Version != current.snapshotVersion || event.AppID != g.app || event.RepositoryID != g.repository || event.PullRequestNumber != 7 {
		t.Errorf("snapshot event = %#v, want current snapshot version %d", entries[0].Event, current.snapshotVersion)
	}
	var payload struct {
		HeadSHA      string                     `json:"headSha"`
		Mergeability githubmodel.MergeableState `json:"mergeability"`
	}
	if err := json.Unmarshal(entries[0].Payload, &payload); err != nil {
		t.Fatal(err)
	}
	if payload.HeadSHA != commitC || payload.Mergeability != githubmodel.Conflicting {
		t.Errorf("current conflict payload = head %s / %s, want head %s / CONFLICTING", payload.HeadSHA, payload.Mergeability, commitC)
	}
	if got := sequencesForSubscription(t, mergeabilityEntries(t, g), newSubscriber.ID); len(got) != 0 {
		t.Errorf("late subscriber replayed transition history %v", got)
	}
}

func TestNewInstallationGetsInitialConflictSnapshot(t *testing.T) {
	g := newGitHubFixture(t)
	seed := g.follow(t, g.source(githubmodel.PullRequestSubject{Number: 7}))
	observation := githubmodel.PullRequestObservation{
		BaseRef: "main", HeadSHA: commitA, BaseSHA: commitB,
		State: githubmodel.PullRequestOpen, Mergeability: githubmodel.Conflicting,
	}
	g.observePullRequest(t, seed, observation)
	g.reconcileAll(t, seed)
	version := g.pullRequestObservation(t, 7).snapshotVersion

	// A new installation identity gets its own access fence and must observe the current conflict.
	g.installation += 100
	recreated := g.followIn(t, "new-installation-subscriber", g.source(githubmodel.PullRequestSubject{Number: 7}))
	g.observePullRequest(t, recreated, observation)
	g.reconcileSubscription(t, recreated)
	if got := len(g.entries(t, recreated.SessionID)); got != 1 {
		t.Fatalf("new installation received %d total entries, want only the current snapshot", got)
	}
	entries := mergeabilitySnapshotEntries(t, g, recreated.SessionID)
	if len(entries) != 1 {
		t.Fatalf("new installation snapshot entries = %v, want one", entries)
	}
	event, ok := entries[0].Event.(githubmodel.MergeabilitySnapshotEvent)
	if !ok || event.Version != version {
		t.Errorf("new installation snapshot event = %#v, want shared current version %d", entries[0].Event, version)
	}
}

func TestIdenticalObservationKeepsSnapshotVersionAndOverlappingSubscribersDeduplicate(t *testing.T) {
	g := newGitHubFixture(t)
	seed := g.follow(t, g.source(githubmodel.PullRequestSubject{Number: 7}))
	observation := githubmodel.PullRequestObservation{
		BaseRef: "main", HeadSHA: commitA, BaseSHA: commitB,
		State: githubmodel.PullRequestOpen, Mergeability: githubmodel.Conflicting,
	}
	g.observePullRequest(t, seed, observation)
	g.reconcileAll(t, seed)
	before := g.pullRequestObservation(t, 7)

	first := g.follow(t, g.source(githubmodel.PullRequestSubject{Number: 7}))
	second := g.follow(t, g.source(githubmodel.PullRequestSubject{Number: 7}))
	// Age the stored timestamp so the next identical API read proves observed_at is refreshed.
	postgres.Exec(t, g.db, `UPDATE github_pull_request SET observed_at = now() - interval '1 hour'
		WHERE repository_id = $1 AND number = 7`, g.repository)
	g.observePullRequest(t, first, observation)
	after := g.pullRequestObservation(t, 7)
	if after.snapshotVersion != before.snapshotVersion {
		t.Errorf("identical settled observation version = %d, want unchanged version %d", after.snapshotVersion, before.snapshotVersion)
	}
	if !after.observedAt.After(before.observedAt) {
		t.Errorf("identical settled observation observed_at = %v, want later than %v", after.observedAt, before.observedAt)
	}
	if got := g.mergeabilitySequences(t, 7); len(got) != 1 {
		t.Errorf("identical settled observation transition history = %v, want only the initial conflict", got)
	}

	g.reconcileAll(t, first, second)
	entries := mergeabilitySnapshotEntries(t, g, g.sessionID)
	if len(entries) != 1 {
		t.Fatalf("overlapping initial snapshot entries = %v, want one deduplicated entry", entries)
	}
	if want := sortedIDs(first.ID, second.ID); !slices.Equal(entries[0].SubscriptionIDs, want) {
		t.Errorf("snapshot subscription IDs = %v, want %v", entries[0].SubscriptionIDs, want)
	}
	event, ok := entries[0].Event.(githubmodel.MergeabilitySnapshotEvent)
	if !ok || event.Version != before.snapshotVersion {
		t.Errorf("deduplicated snapshot identity = %#v, want version %d", entries[0].Event, before.snapshotVersion)
	}
}

func TestBranchChangeSkipsEmptyPRCachesButFencesFirstRead(t *testing.T) {
	g := newGitHubFixture(t)
	sub := g.follow(t, g.source(githubmodel.PullRequestSubject{Number: 7}))
	// A CI delivery can establish a PR subject without ever fetching its base.
	postgres.Exec(t, g.db, `INSERT INTO github_subject (repository_id, kind, subject_key, generation)
		SELECT $1, 'pull_request', n::text, 0 FROM generate_series(100, 2099) n`, g.repository)
	lease, err := g.state.Acquire(t.Context(), sub.Subject)
	if err != nil || lease == nil {
		t.Fatalf("initial PR read = %v, %v", lease, err)
	}
	g.deliver(t, "push", onBranch("main"), atCommit(commitC))
	err = g.state.CompleteSubject(t.Context(), *lease, g.validate(t, g.access()), githubstate.SubjectObservation{
		PullRequest: &githubmodel.PullRequestObservation{
			BaseRef: "main", HeadSHA: commitA, BaseSHA: commitB,
			State: githubmodel.PullRequestOpen, Mergeability: githubmodel.Conflicting,
		},
	})
	requireDeferred(t, err)
	g.deliver(t, "delete", onBranch("main"))
	if got := postgres.Count(t, g.db, `SELECT count(*) FROM github_subject
		WHERE repository_id = $1 AND kind = 'pull_request' AND generation <> 0`, g.repository); got != 1 {
		t.Errorf("branch changes invalidated %d PRs, want only the in-flight PR", got)
	}
	state, err := g.state.Subject(t.Context(), sub.Subject)
	if err != nil || state.Generation != lease.Generation+1 || state.LastSuccessAt != nil {
		t.Errorf("after second change, PR = %+v, %v, want invalidated just once", state, err)
	}
}

func TestBaseBranchPushInvalidatesAndFencesAnInFlightPullRequestRefresh(t *testing.T) {
	g := newGitHubFixture(t)
	sub := g.follow(t, g.source(githubmodel.PullRequestSubject{Number: 7}))
	g.observePullRequest(t, sub, githubmodel.PullRequestObservation{
		BaseRef: "main", HeadSHA: commitA, BaseSHA: commitB,
		State: githubmodel.PullRequestOpen, Mergeability: githubmodel.Conflicting,
	})
	before, err := g.state.Subject(t.Context(), sub.Subject)
	if err != nil {
		t.Fatal(err)
	}
	g.forcePullRequestRefreshDue(t, sub)
	lease, err := g.state.Acquire(t.Context(), sub.Subject)
	if err != nil || lease == nil {
		t.Fatalf("in-flight refresh lease = %v, %v", lease, err)
	}
	postgres.Exec(t, g.db, `UPDATE subscription SET next_attempt = now() + interval '1 hour' WHERE id = $1`, sub.ID)

	g.deliver(t, "push", onBranch("main"), atCommit(commitC), labelled("base branch moved"))
	after, err := g.state.Subject(t.Context(), sub.Subject)
	if err != nil {
		t.Fatal(err)
	}
	if after.Generation != before.Generation+1 || after.LastSuccessAt != nil {
		t.Errorf("subject after base push = %+v, want invalidated from %+v", after, before)
	}
	if next := g.subscriptionState(t, sub.ID).nextAttempt; !next.Valid || next.Time.After(time.Now()) {
		t.Errorf("subscription next attempt = %v, want it due after the base push", next)
	}
	err = g.state.CompleteSubject(t.Context(), *lease, g.validate(t, g.access()), githubstate.SubjectObservation{PullRequest: &githubmodel.PullRequestObservation{
		BaseRef: "main", HeadSHA: commitC, BaseSHA: commitC,
		State: githubmodel.PullRequestOpen, Mergeability: githubmodel.Conflicting,
	}})
	var deferred *githubstate.RefreshDeferredError
	if !errors.As(err, &deferred) {
		t.Errorf("stale in-flight pull request result = %v, want it deferred", err)
	}
	stored := g.pullRequestObservation(t, 7)
	got := g.mergeabilitySequences(t, 7)
	if stored.headSHA != commitA || stored.baseSHA != commitB || len(got) != 1 {
		t.Errorf("in-flight result changed observation or events: stored=%+v sequences=%v", stored, got)
	}
}

func TestBaseBranchPushPreservesPullRequestRefreshFailureBackoff(t *testing.T) {
	g := newGitHubFixture(t)
	sub := g.follow(t, g.source(githubmodel.PullRequestSubject{Number: 7}))
	g.observePullRequest(t, sub, githubmodel.PullRequestObservation{
		BaseRef: "main", HeadSHA: commitA, BaseSHA: commitB,
		State: githubmodel.PullRequestOpen, Mergeability: githubmodel.Conflicting,
	})
	g.forcePullRequestRefreshDue(t, sub)
	lease, err := g.state.Acquire(t.Context(), sub.Subject)
	if err != nil || lease == nil {
		t.Fatalf("failed refresh lease = %v, %v", lease, err)
	}
	retryAt, err := g.state.Fail(t.Context(), *lease, model.FailureRateLimited, "rate limited", protosettings.Fixed(time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	before, err := g.state.Subject(t.Context(), sub.Subject)
	if err != nil {
		t.Fatal(err)
	}

	g.deliver(t, "push", onBranch("main"), atCommit(commitC), labelled("base branch moved"))
	after, err := g.state.Subject(t.Context(), sub.Subject)
	if err != nil {
		t.Fatal(err)
	}
	if after.Generation != before.Generation+1 || after.LastSuccessAt != nil {
		t.Errorf("subject after base push = %+v, want invalidated from %+v", after, before)
	}
	blocked, err := g.state.Acquire(t.Context(), sub.Subject)
	deferred := requireDeferred(t, err)
	if blocked != nil || !deferred.Until.Equal(retryAt) {
		t.Errorf("refresh during rate-limit backoff = %v, %v; want it held until %v", blocked, deferred.Until, retryAt)
	}
}

func TestRetargetedPullRequestBasePushFencesInFlightRefresh(t *testing.T) {
	g := newGitHubFixture(t)
	sub := g.follow(t, g.source(githubmodel.PullRequestSubject{Number: 7}))
	g.observePullRequest(t, sub, githubmodel.PullRequestObservation{
		BaseRef: "main", HeadSHA: commitA, BaseSHA: commitB,
		State: githubmodel.PullRequestOpen, Mergeability: githubmodel.Mergeable, MergeCommit: testMergeCommit(commitB, commitA),
	})
	// The PR webhook schedules a refresh, but the saved snapshot still names main.
	g.deliver(t, "pull_request", onPullRequest(7), withAction("edited"))
	lease, err := g.state.Acquire(t.Context(), sub.Subject)
	if err != nil || lease == nil {
		t.Fatalf("retarget refresh lease = %v, %v", lease, err)
	}
	// A release push arrives while the API read is in flight and the read discovers the retarget.
	g.deliver(t, "push", onBranch("release"), atCommit(commitC))
	err = g.state.CompleteSubject(t.Context(), *lease, g.validate(t, g.access()), githubstate.SubjectObservation{PullRequest: &githubmodel.PullRequestObservation{
		BaseRef: "release", HeadSHA: commitA, BaseSHA: commitB,
		State: githubmodel.PullRequestOpen, Mergeability: githubmodel.Mergeable, MergeCommit: testMergeCommit(commitB, commitA),
	}})
	var deferred *githubstate.RefreshDeferredError
	if !errors.As(err, &deferred) {
		t.Fatalf("stale result for retargeted base was accepted: error=%v; want a fenced refresh", err)
	}
	stored := g.pullRequestObservation(t, 7)
	if stored.baseRef != "main" || stored.snapshotVersion != 1 {
		t.Errorf("stale retargeted result changed snapshot: %+v", stored)
	}
}

func TestUnrelatedBranchPushDoesNotInvalidatePullRequestRefresh(t *testing.T) {
	g := newGitHubFixture(t)
	sub := g.follow(t, g.source(githubmodel.PullRequestSubject{Number: 7}))
	g.observePullRequest(t, sub, githubmodel.PullRequestObservation{
		BaseRef: "main", HeadSHA: commitA, BaseSHA: commitB,
		State: githubmodel.PullRequestOpen, Mergeability: githubmodel.Conflicting,
	})
	before, err := g.state.Subject(t.Context(), sub.Subject)
	if err != nil {
		t.Fatal(err)
	}

	g.deliver(t, "push", onBranch("release"), atCommit(commitC), labelled("unrelated branch moved"))
	after, err := g.state.Subject(t.Context(), sub.Subject)
	if err != nil {
		t.Fatal(err)
	}
	if after.Generation != before.Generation || after.LastSuccessAt == nil || before.LastSuccessAt == nil ||
		!after.LastSuccessAt.Equal(*before.LastSuccessAt) {
		t.Errorf("subject after unrelated push = %+v, want it unchanged from %+v", after, before)
	}
}

func TestTerminalPullRequestsDoNotEmitMergeabilityEventsOrRetry(t *testing.T) {
	for _, terminal := range []struct {
		name  string
		state githubmodel.PullRequestState
	}{
		{name: "closed", state: githubmodel.PullRequestClosed},
		{name: "merged", state: githubmodel.PullRequestMerged},
	} {
		t.Run(terminal.name+"/initial", func(t *testing.T) {
			g := newGitHubFixture(t)
			sub := g.follow(t, g.source(githubmodel.PullRequestSubject{Number: 7}))
			g.observePullRequest(t, sub, githubmodel.PullRequestObservation{
				BaseRef: "main", HeadSHA: commitA, BaseSHA: commitB,
				State: terminal.state, Mergeability: githubmodel.MergeabilityUnknown,
			})
			stored := g.pullRequestObservation(t, 7)
			if stored.state != terminal.state || stored.mergeability != githubmodel.MergeabilityUnknown ||
				stored.lastSettledMergeability != githubmodel.MergeabilityUnknown || stored.snapshotVersion != 1 || stored.recheckAttempt != 0 {
				t.Errorf("initial terminal observation = %+v, want persisted %s state with no settled result or event", stored, terminal.state)
			}
			if retry := g.pullRequestRetryAt(t, sub); retry.Valid {
				t.Errorf("terminal observation retry = %v, want no pending retry", retry)
			}
			g.reconcileAll(t, sub)
			if got := g.mergeabilitySequences(t, 7); len(got) != 0 || len(mergeabilityEntries(t, g)) != 0 {
				t.Fatalf("initial %s observation events/entries = %v/%v, want none", terminal.state, got, mergeabilityEntries(t, g))
			}
		})

		t.Run(terminal.name+"/ends-pending", func(t *testing.T) {
			g := newGitHubFixture(t)
			sub := g.follow(t, g.source(githubmodel.PullRequestSubject{Number: 7}))

			g.observePullRequest(t, sub, githubmodel.PullRequestObservation{
				BaseRef: "main", HeadSHA: commitA, BaseSHA: commitB,
				State: githubmodel.PullRequestOpen, Mergeability: githubmodel.Conflicting,
			})
			openSequences := g.mergeabilitySequences(t, 7)
			if len(openSequences) != 1 {
				t.Fatalf("open conflict events = %v, want one", openSequences)
			}
			g.reconcileAll(t, sub)
			g.observePullRequest(t, sub, githubmodel.PullRequestObservation{
				BaseRef: "main", HeadSHA: commitB, BaseSHA: commitB,
				State: githubmodel.PullRequestOpen, Mergeability: githubmodel.MergeabilityUnknown,
			})
			if retry := g.pullRequestRetryAt(t, sub); !retry.Valid || !retry.Time.After(time.Now()) {
				t.Fatalf("pending observation retry = %v, want a future deadline", retry)
			}

			g.observePullRequest(t, sub, githubmodel.PullRequestObservation{
				BaseRef: "main", HeadSHA: commitA, BaseSHA: commitB,
				State: terminal.state, Mergeability: githubmodel.MergeabilityUnknown,
			})
			stored := g.pullRequestObservation(t, 7)
			if stored.state != terminal.state || stored.mergeability != githubmodel.MergeabilityUnknown ||
				stored.lastSettledMergeability != githubmodel.Conflicting || stored.snapshotVersion != 3 || stored.recheckAttempt != 0 {
				t.Errorf("terminal transition observation = %+v, want %s, UNKNOWN and retained conflict", stored, terminal.state)
			}
			if retry := g.pullRequestRetryAt(t, sub); retry.Valid {
				t.Errorf("terminal transition retry = %v, want no pending retry", retry)
			}
			g.reconcileAll(t, sub)
			if got := g.mergeabilitySequences(t, 7); !slices.Equal(got, openSequences) {
				t.Errorf("event sequences after %s = %v, want only the open conflict %v", terminal.state, got, openSequences)
			}
			if entries := mergeabilityEntries(t, g); len(entries) != 1 {
				t.Errorf("entries after %s = %v, want only the open conflict", terminal.state, entries)
			}
		})
	}
}
