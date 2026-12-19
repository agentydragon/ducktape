package state

import (
	"context"
	"math"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/testing/postgres"

	githubmodel "github.com/agentydragon/ducktape/agentplane/notification_service/internal/sources/github/model" // Distinguishes GitHub-owned types from common notification model types.

	"github.com/agentydragon/ducktape/agentplane/notification_service/model"
	"github.com/agentydragon/ducktape/agentplane/protosettings"
)

func TestRefreshOfASharedRowIsSingleFlight(t *testing.T) {
	for name, key := range map[string]func(fixture, SubjectKey) RefreshKey{
		"access":  func(g fixture, _ SubjectKey) RefreshKey { return g.access() },
		"subject": func(_ fixture, subject SubjectKey) RefreshKey { return subject },
	} {
		t.Run(name, func(t *testing.T) {
			g := newFixture(t)
			subject := g.subject(t, 7)
			row := key(g, subject)

			var wg sync.WaitGroup
			leases := make([]*RefreshLease, 8)
			errs := make([]error, len(leases))
			for i := range leases {
				wg.Add(1)
				go func() {
					defer wg.Done()
					leases[i], errs[i] = g.state.Acquire(t.Context(), row)
				}()
			}
			wg.Wait()

			var held int
			for i, lease := range leases {
				if lease != nil {
					held++
					continue
				}
				requireDeferred(t, errs[i])
			}
			if held != 1 {
				t.Errorf("%d leases granted at once, want 1", held)
			}
		})
	}
}

func TestExpiredLeaseIsTakenOverAndTheOldHolderRecordsNothing(t *testing.T) {
	g := newFixture(t)
	subject := g.subject(t, 7)
	key := g.access()

	old, err := g.state.Acquire(t.Context(), key)
	if err != nil || old == nil {
		t.Fatalf("lease = %v, %v", old, err)
	}
	claimUntil := *g.status(t, subject).Access[0].RefreshingUntil
	if deferred := requireDeferredAcquire(t, g, key); !deferred.Until.Equal(claimUntil) {
		t.Errorf("deferred until %v, want the lease's end, %v", deferred.Until, claimUntil)
	}
	postgres.Exec(t, g.db, `UPDATE github_repository_access SET claim_until = now() - interval '1 second' WHERE app_id = $1`, g.app)

	lease, err := g.state.Acquire(t.Context(), key)
	if err != nil || lease == nil {
		t.Fatalf("lease after the first expired = %v, %v", lease, err)
	}
	requireDeferred(t, g.state.CompleteAccess(t.Context(), *old, nil))
	_, err = g.state.Fail(t.Context(), *old, model.FailureUnavailable, "stale failure", protosettings.Fixed(time.Minute))
	requireDeferred(t, err)
	if status := g.status(t, subject); status.Access[0].Failure != nil || status.Access[0].CurrentlyValid {
		t.Errorf("the replaced holder changed the grant: %+v", status.Access[0])
	}

	// A failure is shared: its backoff holds every worker off, and it is one episode for as long as its kind lasts.
	until, err := g.state.Fail(t.Context(), *lease, model.FailureRateLimited, "limited", protosettings.Fixed(2*time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	initial := g.status(t, subject).Access[0]
	if initial.RetryAt == nil || !initial.RetryAt.Equal(until) || initial.CurrentlyValid || initial.Failure == nil {
		t.Errorf("status after the failure = %+v, want a retry at %v and no valid grant", initial, until)
	}
	if deferred := requireDeferredAcquire(t, g, key); !deferred.Until.Equal(until) {
		t.Errorf("deferred until %v, want the backoff's end, %v", deferred.Until, until)
	}

	postgres.Exec(t, g.db, `UPDATE github_repository_access SET next_attempt = now() WHERE app_id = $1`, g.app)
	lease, err = g.state.Acquire(t.Context(), key)
	if err != nil || lease == nil {
		t.Fatalf("lease after the backoff = %v, %v", lease, err)
	}
	if _, err := g.state.Fail(t.Context(), *lease, model.FailureRateLimited, "still limited", protosettings.Fixed(2*time.Minute)); err != nil {
		t.Fatal(err)
	}
	again := g.status(t, subject).Access[0]
	if !again.Failure.Since.Equal(initial.Failure.Since) || again.Failure.ObservedAt.Before(initial.Failure.ObservedAt) {
		t.Errorf("failure %+v after %+v, want the same episode, observed again", again.Failure, initial.Failure)
	}
	postgres.Exec(t, g.db, `UPDATE github_repository_access SET next_attempt = now() WHERE app_id = $1`, g.app)
	lease, err = g.state.Acquire(t.Context(), key)
	if err != nil || lease == nil {
		t.Fatalf("lease after the second backoff = %v, %v", lease, err)
	}
	if _, err := g.state.Fail(t.Context(), *lease, model.FailureUnavailable, "now unavailable", protosettings.Fixed(2*time.Minute)); err != nil {
		t.Fatal(err)
	}
	if other := g.status(t, subject).Access[0]; other.Failure.Kind != model.FailureUnavailable || !other.Failure.Since.After(initial.Failure.Since) {
		t.Errorf("failure %+v, want a new episode of another kind", other.Failure)
	}

	postgres.Exec(t, g.db, `UPDATE github_repository_access SET next_attempt = now() WHERE app_id = $1`, g.app)
	lease, err = g.state.Acquire(t.Context(), key)
	if err != nil || lease == nil {
		t.Fatalf("lease after the third backoff = %v, %v", lease, err)
	}
	if err := g.state.CompleteAccess(t.Context(), *lease, nil); err != nil {
		t.Fatal(err)
	}
	healed := g.status(t, subject).Access[0]
	if !healed.CurrentlyValid || healed.Failure != nil || healed.RetryAt != nil || healed.RefreshingUntil != nil {
		t.Errorf("status after success = %+v, want a valid grant without failure", healed)
	}
}

func TestFreshRowsAreNotLeasedUntilTheyAreStale(t *testing.T) {
	g := newFixture(t)
	subject := g.subject(t, 7)
	base := g.validate(t, g.access())
	g.refreshSubject(t, subject, base)

	for name, key := range map[string]RefreshKey{"access": g.access(), "subject": subject} {
		if lease, err := g.state.Acquire(t.Context(), key); err != nil || lease != nil {
			t.Errorf("%s: lease = %v, %v, want none while fresh", name, lease, err)
		}
	}
	postgres.Exec(t, g.db, `UPDATE github_repository_access SET valid_until = now() - interval '1 second' WHERE app_id = $1`, g.app)
	postgres.Exec(t, g.db, `UPDATE github_subject SET last_success_at = now() - $2::interval WHERE repository_id = $1`, g.repository, "11 minutes")
	for name, key := range map[string]RefreshKey{"access": g.access(), "subject": subject} {
		if lease, err := g.state.Acquire(t.Context(), key); err != nil || lease == nil {
			t.Errorf("%s: lease = %v, %v, want one once stale", name, lease, err)
		}
	}
}

func TestFreshRefreshesSkipTheGitHubLock(t *testing.T) {
	g := newFixture(t)
	ctx := t.Context()
	subject := g.subject(t, 7)
	base := g.validate(t, g.access())
	checks := CommitRefreshKey{AppID: g.app, InstallationID: g.installation, Subject: subject, Event: githubmodel.EventCheckRun}
	reviews := ReviewRefreshKey{AppID: g.app, InstallationID: g.installation, Subject: subject}

	for _, key := range []RefreshKey{checks, reviews} {
		if lease, err := g.state.Acquire(ctx, key); err != nil || lease != nil {
			t.Fatalf("%T without an observed PR: lease = %v, %v, want none", key, lease, err)
		}
	}
	prLease, err := g.state.Acquire(ctx, subject)
	if err != nil || prLease == nil {
		t.Fatalf("subject lease = %v, %v", prLease, err)
	}
	pr := githubmodel.PullRequestObservation{
		BaseRef: "main", HeadSHA: commitA, BaseSHA: strings.Repeat("b", 40),
		State: githubmodel.PullRequestClosed, Mergeability: githubmodel.MergeabilityUnknown,
	}
	if err := g.state.CompleteSubject(ctx, *prLease, base, SubjectObservation{PullRequest: &pr}); err != nil {
		t.Fatal(err)
	}
	checkLease, err := g.state.Acquire(ctx, checks)
	if err != nil || checkLease == nil {
		t.Fatalf("check lease = %v, %v", checkLease, err)
	}
	if err := g.state.CompleteCheckRuns(ctx, *checkLease, base, nil); err != nil {
		t.Fatal(err)
	}
	reviewLease, err := g.state.Acquire(ctx, reviews)
	if err != nil || reviewLease == nil {
		t.Fatalf("review lease = %v, %v", reviewLease, err)
	}
	if err := g.state.CompleteReviews(ctx, *reviewLease, base, nil); err != nil {
		t.Fatal(err)
	}

	blocker, err := g.db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer blocker.Rollback()
	if _, err := blocker.ExecContext(ctx, `SELECT pg_advisory_xact_lock($1)`, githubIngressLock); err != nil {
		t.Fatal(err)
	}
	hitCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	keys := []RefreshKey{g.access(), subject, checks, reviews}
	for _, key := range keys {
		if lease, err := g.state.Acquire(hitCtx, key); err != nil || lease != nil {
			t.Fatalf("%T: lease = %v, %v while the GitHub lock is held, want a cache hit", key, lease, err)
		}
	}
	if err := blocker.Rollback(); err != nil {
		t.Fatal(err)
	}

	g.invalidateInstallation(t)
	for _, key := range keys {
		if lease, err := g.state.Acquire(ctx, key); err != nil || lease == nil {
			t.Errorf("%T: lease = %v, %v after invalidation, want a refresh", key, lease, err)
		}
	}
}

// A deferral, from a live lease or a backoff, never queues behind the GitHub lock.
func TestDeferredRefreshesSkipTheGitHubLock(t *testing.T) {
	g := newFixture(t)
	ctx := t.Context()
	subject := g.subject(t, 7)
	base := g.validate(t, g.access())
	checks := CommitRefreshKey{AppID: g.app, InstallationID: g.installation, Subject: subject, Event: githubmodel.EventCheckRun}
	reviews := ReviewRefreshKey{AppID: g.app, InstallationID: g.installation, Subject: subject}
	prLease, err := g.state.Acquire(ctx, subject)
	if err != nil || prLease == nil {
		t.Fatalf("subject lease = %v, %v", prLease, err)
	}
	pr := githubmodel.PullRequestObservation{
		BaseRef: "main", HeadSHA: commitA, BaseSHA: strings.Repeat("b", 40),
		State: githubmodel.PullRequestClosed, Mergeability: githubmodel.MergeabilityUnknown,
	}
	if err := g.state.CompleteSubject(ctx, *prLease, base, SubjectObservation{PullRequest: &pr}); err != nil {
		t.Fatal(err)
	}
	postgres.Exec(t, g.db, `UPDATE github_subject SET last_success_at = now() - $2::interval WHERE repository_id = $1`, g.repository, "11 minutes")

	// Subject, CI and review rows are deferred by live leases; the access row by a backoff.
	until := map[RefreshKey]time.Time{}
	for _, key := range []RefreshKey{subject, checks, reviews} {
		lease, err := g.state.Acquire(ctx, key)
		if err != nil || lease == nil {
			t.Fatalf("%T: lease = %v, %v", key, lease, err)
		}
		until[key] = lease.held.Until
	}
	var backoff time.Time
	if err := g.db.QueryRowContext(ctx, `UPDATE github_repository_access SET valid_until = now() - interval '1 second',
		next_attempt = now() + interval '1 minute' WHERE app_id = $1 RETURNING next_attempt`, g.app).Scan(&backoff); err != nil {
		t.Fatal(err)
	}
	until[g.access()] = backoff

	blocker, err := g.db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer blocker.Rollback()
	if _, err := blocker.ExecContext(ctx, `SELECT pg_advisory_xact_lock($1)`, githubIngressLock); err != nil {
		t.Fatal(err)
	}
	hitCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	for key, want := range until {
		lease, err := g.state.Acquire(hitCtx, key)
		if lease != nil {
			t.Fatalf("%T: got lease %+v while the GitHub lock is held, want it deferred", key, lease)
		}
		if deferred := requireDeferred(t, err); !deferred.Until.Equal(want.UTC()) {
			t.Errorf("%T: deferred until %v, want %v", key, deferred.Until, want.UTC())
		}
	}
}

func TestRefreshBackoffSkipsTheLeaseWrite(t *testing.T) {
	g := newFixture(t)
	ctx := t.Context()
	key := g.access()
	lease, err := g.state.Acquire(ctx, key)
	if err != nil || lease == nil {
		t.Fatalf("access lease = %v, %v", lease, err)
	}
	postgres.Exec(t, g.db, `UPDATE github_repository_access SET next_attempt = now() + interval '1 minute'`)
	if deferred := requireDeferredAcquire(t, g, key); !deferred.Until.Equal(lease.held.Until) {
		t.Fatalf("deferred until %v, want the live lease's end %v", deferred.Until, lease.held.Until)
	}
	until, err := g.state.Fail(ctx, *lease, model.FailureUnavailable, "retry later", protosettings.Fixed(time.Minute))
	if err != nil {
		t.Fatal(err)
	}

	blocker, err := g.db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer blocker.Rollback()
	if _, err := blocker.ExecContext(ctx, `SELECT 1 FROM github_repository_access FOR UPDATE`); err != nil {
		t.Fatal(err)
	}
	backoffCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	lease, err = g.state.Acquire(backoffCtx, key)
	if lease != nil {
		t.Fatalf("got lease %+v during backoff", lease)
	}
	if deferred := requireDeferred(t, err); !deferred.Until.Equal(until) {
		t.Errorf("deferred until %v, want the backoff's end %v", deferred.Until, until)
	}
}

func TestSubjectRefreshIsNotRecordedUnderAGrantThatMovedOn(t *testing.T) {
	g := newFixture(t)
	subject := g.subject(t, 7)
	base := g.validate(t, g.access())
	lease, err := g.state.Acquire(t.Context(), subject)
	if err != nil || lease == nil {
		t.Fatalf("lease = %v, %v", lease, err)
	}

	g.invalidateInstallation(t)

	// The subject's lease died with the installation's event, and the fence it read under is no longer good.
	requireDeferred(t, g.state.CompleteSubject(t.Context(), *lease, base, SubjectObservation{}))
	lease, err = g.state.Acquire(t.Context(), subject)
	if err != nil || lease == nil {
		t.Fatalf("lease = %v, %v", lease, err)
	}
	requireDeferred(t, g.state.CompleteSubject(t.Context(), *lease, base, SubjectObservation{PullRequest: &githubmodel.PullRequestObservation{HeadSHA: commitA}}))
	if got := postgres.Count(t, g.db, `SELECT count(*) FROM github_subject_revision WHERE repository_id = $1`, g.repository); got != 0 {
		t.Errorf("%d revisions recorded under a stale fence, want none", got)
	}
}

func TestPullRequestObservationMayAdvanceItsSubjectGeneration(t *testing.T) {
	g := newFixture(t)
	subject := g.subject(t, 7)
	base := g.validate(t, g.access())
	refresh, err := g.state.Acquire(t.Context(), subject)
	if err != nil || refresh == nil {
		t.Fatalf("lease = %v, %v", refresh, err)
	}

	observation := githubmodel.PullRequestObservation{
		BaseRef: "main", HeadSHA: commitA, BaseSHA: strings.Repeat("b", 40),
		State: githubmodel.PullRequestClosed, Mergeability: githubmodel.MergeabilityUnknown,
	}
	if err := g.state.CompleteSubject(t.Context(), *refresh, base, SubjectObservation{
		PullRequest: &observation,
	}); err != nil {
		t.Fatalf("completing a changed pull request observation: %v", err)
	}
	if generation := postgres.Count(t, g.db, `SELECT generation FROM github_subject WHERE repository_id = $1 AND kind = $2 AND subject_key = $3`,
		subject.RepositoryID, subject.Kind, subject.Key); generation != 1 {
		t.Errorf("subject generation = %d, want the lifecycle observation to advance it once", generation)
	}
}

func TestSuccessfulAccessRefreshRenamesTheRepository(t *testing.T) {
	g := newFixture(t)
	subject := g.subject(t, 7)
	lease, err := g.state.Acquire(t.Context(), g.access())
	if err != nil || lease == nil {
		t.Fatalf("lease = %v, %v", lease, err)
	}
	renamed := "test-owner/renamed"
	if err := g.state.CompleteAccess(t.Context(), *lease, &renamed); err != nil {
		t.Fatal(err)
	}

	if name, err := g.state.RepositoryName(t.Context(), g.repository); err != nil || name != renamed {
		t.Errorf("repository name = %q, %v, want %q", name, err, renamed)
	}
	if !g.status(t, subject).Access[0].CurrentlyValid {
		t.Error("the grant is not valid after the refresh")
	}
}

func TestSharedFailureFieldsAreConstrained(t *testing.T) {
	g := newFixture(t)
	g.subject(t, 7)
	for _, row := range []struct {
		table, where string
		arg          int64
	}{
		{"github_repository_access", "app_id = $1", g.app},
		{"github_subject", "repository_id = $1", g.repository},
	} {
		t.Run(row.table, func(t *testing.T) {
			for name, set := range map[string]string{
				"a failure without its kind and times": "error = 'partial observation'",
				"a kind that is not one":               `error = 'bad kind', error_kind = 'healthy', error_since = now(), error_observed_at = now()`,
			} {
				t.Run(name, func(t *testing.T) {
					postgres.RejectWrite(t, g.db, "UPDATE "+row.table+" SET "+set+" WHERE "+row.where, row.arg)
				})
			}
		})
	}
}

func TestStatusReportsOnlyTheBoundRepositoryAccess(t *testing.T) {
	g := newFixture(t)
	subject := g.subject(t, 7)
	status := g.status(t, subject)
	if len(status.Access) != 1 || status.Access[0].Key != g.access() || status.Subject.Key != subject {
		t.Fatalf("status = %+v, want the repository's grant and the subject", status)
	}
	if status.Access[0].CurrentlyValid || status.Access[0].LastSuccessAt != nil || status.Access[0].CheckedAt != nil || status.Access[0].ValidUntil != nil {
		t.Errorf("a grant never checked reads as %+v", status.Access[0])
	}

	forkRepository := g.fork(1000)
	fork := g.grant(t, g.installation+1, forkRepository)
	g.validate(t, g.access())
	forkLease, err := g.state.Acquire(t.Context(), fork)
	if err != nil || forkLease == nil {
		t.Fatalf("lease = %v, %v", forkLease, err)
	}

	status = g.status(t, subject)
	if len(status.Access) != 1 || status.Access[0].Key != g.access() {
		t.Fatalf("grants = %+v, want only the bound repository", status.Access)
	}
	base := status.Access[0]
	if !base.CurrentlyValid || base.CheckedAt == nil || base.ValidUntil == nil || base.LastSuccessAt == nil {
		t.Errorf("validated grant reads as %+v", base)
	}

	// A subject's failure is projected with when it will be tried again, and ends with the next success.
	subjectLease, err := g.state.Acquire(t.Context(), subject)
	if err != nil || subjectLease == nil {
		t.Fatalf("lease = %v, %v", subjectLease, err)
	}
	until, err := g.state.Fail(t.Context(), *subjectLease, model.FailureAccessDenied, "denied", protosettings.Fixed(time.Minute))
	if err != nil {
		t.Fatal(err)
	}
	failed := g.status(t, subject).Subject
	if failed.Failure == nil || failed.Failure.Kind != model.FailureAccessDenied || failed.RetryAt == nil || !failed.RetryAt.Equal(until) {
		t.Errorf("failed subject reads as %+v, want a retry at %v", failed, until)
	}
	postgres.Exec(t, g.db, `UPDATE github_subject SET next_attempt = now() WHERE repository_id = $1`, g.repository)
	g.refreshSubject(t, subject, g.validate(t, g.access()))
	if healed := g.status(t, subject).Subject; healed.Failure != nil || healed.RetryAt != nil || healed.LastSuccessAt == nil {
		t.Errorf("recovered subject reads as %+v", healed)
	}
}

// Move only the installation generation so neither expiry nor a change to
// the grant itself can mask a missing installation check.
func TestAccessRequiresCurrentInstallationGeneration(t *testing.T) {
	g := newFixture(t)
	subject := g.subject(t, 7)
	previous := g.validate(t, g.access())
	invalidate := func() {
		t.Helper()
		postgres.Exec(t, g.db, `UPDATE github_installation SET generation = generation + 1
			WHERE app_id = $1 AND installation_id = $2`, g.app, g.installation)
	}
	invalidate()
	if g.status(t, subject).Access[0].CurrentlyValid {
		t.Fatal("status still reports the old validation as current")
	}
	_, err := g.state.Fence(t.Context(), g.access())
	requireDeferred(t, err)
	current := g.validate(t, g.access())
	if current.InstallationGeneration == previous.InstallationGeneration {
		t.Fatal("revalidation reused the stale installation generation")
	}

	invalidate()
	lease, err := g.state.Acquire(t.Context(), g.access())
	if err != nil || lease == nil {
		t.Fatalf("refresh lease = %v, %v", lease, err)
	}
	invalidate()
	requireDeferred(t, g.state.CompleteAccess(t.Context(), *lease, nil))
}

func TestCommentRefreshFencesChangedAccessAndParents(t *testing.T) {
	g := newFixture(t)
	ctx := t.Context()
	subject := g.subject(t, 7)
	fence := g.validate(t, g.access())
	key := CommentRefreshKey{
		ReviewRefreshKey: ReviewRefreshKey{AppID: g.app, InstallationID: g.installation, Subject: subject},
		Event:            githubmodel.EventIssueComment,
	}
	if claim, err := g.state.Acquire(ctx, key); claim != nil || err != nil {
		t.Fatalf("missing parent: %v, %v", claim, err)
	}
	parent, err := g.state.Acquire(ctx, subject)
	if err != nil || parent == nil {
		t.Fatalf("subject lease: %v, %v", parent, err)
	}
	pr := githubmodel.PullRequestObservation{BaseRef: "main", HeadSHA: commitA, BaseSHA: strings.Repeat("b", 40), State: githubmodel.PullRequestOpen, Mergeability: githubmodel.MergeabilityUnknown}
	if err := g.state.CompleteSubject(ctx, *parent, fence, SubjectObservation{PullRequest: &pr}); err != nil {
		t.Fatal(err)
	}
	first, err := g.state.Acquire(ctx, key)
	if err != nil || first == nil {
		t.Fatalf("comment lease: %v, %v", first, err)
	}
	requireDeferredAcquire(t, g, key)
	key.Event = githubmodel.EventPullRequestReviewComment
	other, err := g.state.Acquire(ctx, key)
	if err != nil || other == nil {
		t.Fatalf("independent inline lease: %v, %v", other, err)
	}
	at := time.Now().UTC()
	comments := []githubmodel.CommentObservation{{ID: 1, CreatedAt: at, UpdatedAt: at, Body: "feedback"}}
	postgres.Exec(t, g.db, `UPDATE github_subject SET generation = generation + 1`)
	_, err = g.state.CompleteComments(ctx, *first, fence, time.Time{}, comments)
	requireDeferred(t, err)
	postgres.Exec(t, g.db, `UPDATE github_comment_refresh SET last_success_at = now() WHERE event='issue_comment'`)
	g.invalidateInstallation(t)
	if got := postgres.Count(t, g.db, `SELECT count(*) FROM github_comment_refresh WHERE event='issue_comment'
        AND last_success_at IS NOT NULL AND next_attempt <= now() AND claim IS NULL`); got != 1 {
		t.Fatal("installation change must revoke the lease and schedule a read without losing the comment cursor")
	}
	_, err = g.state.CompleteComments(ctx, *other, fence, time.Time{}, comments)
	requireDeferred(t, err)
	if n := postgres.Count(t, g.db, `SELECT count(*) FROM github_comment_event`); n != 0 {
		t.Fatalf("stale refreshes stored %d comments", n)
	}
}

func TestAPIWaitFollowsLeaseTakeoverAndBudgetScope(t *testing.T) {
	g := newFixture(t)
	ctx := t.Context()
	acquire := func() RefreshLease {
		t.Helper()
		held, err := g.state.Acquire(ctx, g.access())
		if err != nil || held == nil {
			t.Fatalf("acquire access = %v, %v", held, err)
		}
		return *held
	}
	deferScope := func(held RefreshLease, installation int64) {
		t.Helper()
		if _, err := g.state.ReleaseDeferred(ctx, held, &RefreshDeferredError{budgetInstallation: &installation}, testAPIRetry); err != nil {
			t.Fatal(err)
		}
	}
	checkWait := func(held RefreshLease, installation int64, want bool) {
		t.Helper()
		wait, err := g.state.FinishAPIWait(ctx, held, installation)
		if err != nil || (wait > 0) != want {
			t.Fatalf("installation %d wait = %v, %v, want sample = %v", installation, wait, err, want)
		}
	}

	deferScope(acquire(), 0)
	old := acquire()
	checkWait(old, g.installation, false)
	postgres.Exec(t, g.db, "UPDATE github_repository_access SET claim_until = now() - interval '1 second'")
	current := acquire()
	deferScope(old, g.installation)
	checkWait(old, 0, false)
	checkWait(current, 0, true)
	checkWait(current, 0, false)
	deferScope(current, g.installation)
	next := acquire()
	checkWait(next, 0, false)
	checkWait(next, g.installation, true)
}

var testAPIRetry = protosettings.Backoff{Initial: 5 * time.Second, Max: time.Minute, Multiplier: 2, Jitter: 0.5, MaxAttempts: math.MaxInt}

func TestBudgetDenialsRetrySpreadOutGrowAndResetOnAdmission(t *testing.T) {
	g := newFixture(t)
	ctx := t.Context()
	slot := time.Now().Add(time.Second)
	deny := func() time.Duration {
		t.Helper()
		held, err := g.state.Acquire(ctx, g.access())
		if err != nil || held == nil {
			t.Fatalf("acquire access = %v, %v", held, err)
		}
		deferred, err := g.state.ReleaseDeferred(ctx, *held, &RefreshDeferredError{Until: slot, budgetInstallation: &g.installation}, testAPIRetry)
		if err != nil {
			t.Fatal(err)
		}
		if deferred.Until.Before(slot) {
			t.Fatalf("retry at %v is before the budget's next slot %v", deferred.Until, slot)
		}
		return deferred.Until.Sub(slot)
	}
	within := func(name string, got, base time.Duration) {
		t.Helper()
		// The database clock adds a little to the recorded wait.
		if low, high := time.Duration(float64(base)*(1-testAPIRetry.Jitter)), base+time.Second; got < low || got > high {
			t.Fatalf("%s delay = %v, want within [%v, %v]", name, got, low, high)
		}
	}

	// Refreshes turned away in the same instant spread out instead of all retrying at the next slot.
	delays := map[time.Duration]bool{}
	for range 20 {
		delay := deny()
		within("first denial", delay, testAPIRetry.Initial)
		delays[delay] = true
		postgres.Exec(t, g.db, "UPDATE github_repository_access SET api_wait_since = NULL")
	}
	if len(delays) < 15 {
		t.Fatalf("20 first denials retried at only %d distinct times", len(delays))
	}

	postgres.Exec(t, g.db, "UPDATE github_repository_access SET api_wait_since = now() - interval '20 seconds'")
	within("after a 20s wait", deny(), 20*time.Second)
	postgres.Exec(t, g.db, "UPDATE github_repository_access SET api_wait_since = now() - interval '1 hour'")
	within("after an hour's wait", deny(), testAPIRetry.Max)

	held, err := g.state.Acquire(ctx, g.access())
	if err != nil || held == nil {
		t.Fatalf("acquire access = %v, %v", held, err)
	}
	if wait, err := g.state.FinishAPIWait(ctx, *held, g.installation); err != nil || wait == 0 {
		t.Fatalf("admission wait = %v, %v", wait, err)
	}
	postgres.Exec(t, g.db, "UPDATE github_repository_access SET claim_until = now() - interval '1 second'")
	within("first denial after admission", deny(), testAPIRetry.Initial)
}

func TestAPIWaitDoesNotSpanSuccessByOlderWriter(t *testing.T) {
	g := newFixture(t)
	ctx := t.Context()
	postgres.Exec(t, g.db, `UPDATE github_repository_access
		SET api_wait_since = now() - interval '2 hours', last_success_at = now() - interval '1 hour'`)
	held, err := g.state.Acquire(ctx, g.access())
	if err != nil || held == nil {
		t.Fatalf("acquire = %v, %v", held, err)
	}
	if wait, err := g.state.FinishAPIWait(ctx, *held, g.installation); err != nil || wait != 0 {
		t.Fatalf("wait after a newer success = %v, %v", wait, err)
	}
	if _, err := g.state.ReleaseDeferred(ctx, *held, &RefreshDeferredError{budgetInstallation: &g.installation}, testAPIRetry); err != nil {
		t.Fatal(err)
	}
	if count := postgres.Count(t, g.db, "SELECT count(*) FROM github_repository_access WHERE api_wait_since > last_success_at"); count != 1 {
		t.Fatal("first denial after a newer success did not start a new wait")
	}
}
