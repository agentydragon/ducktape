package state

import (
	"context"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/testing/postgres"

	githubmodel "github.com/agentydragon/ducktape/agentplane/notification_service/internal/sources/github/model" // Distinguishes GitHub-owned types from common notification model types.

	"github.com/agentydragon/ducktape/agentplane/notification_service/model"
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
	_, err = g.state.Fail(t.Context(), *old, model.FailureUnavailable, "stale failure", time.Minute)
	requireDeferred(t, err)
	if status := g.status(t, subject); status.Access[0].Failure != nil || status.Access[0].CurrentlyValid {
		t.Errorf("the replaced holder changed the grant: %+v", status.Access[0])
	}

	// A failure is shared: its backoff holds every worker off, and it is one episode for as long as its kind lasts.
	until, err := g.state.Fail(t.Context(), *lease, model.FailureRateLimited, "limited", 2*time.Minute)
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
	if _, err := g.state.Fail(t.Context(), *lease, model.FailureRateLimited, "still limited", 2*time.Minute); err != nil {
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
	if _, err := g.state.Fail(t.Context(), *lease, model.FailureUnavailable, "now unavailable", 2*time.Minute); err != nil {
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
	fences := []AccessFence{base}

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
	if err := g.state.CompleteSubject(ctx, *prLease, fences, SubjectObservation{PullRequest: &pr}); err != nil {
		t.Fatal(err)
	}
	checkLease, err := g.state.Acquire(ctx, checks)
	if err != nil || checkLease == nil {
		t.Fatalf("check lease = %v, %v", checkLease, err)
	}
	if err := g.state.CompleteCheckRuns(ctx, *checkLease, fences, nil); err != nil {
		t.Fatal(err)
	}
	reviewLease, err := g.state.Acquire(ctx, reviews)
	if err != nil || reviewLease == nil {
		t.Fatalf("review lease = %v, %v", reviewLease, err)
	}
	if err := g.state.CompleteReviews(ctx, *reviewLease, fences, nil); err != nil {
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
	until, err := g.state.Fail(ctx, *lease, model.FailureUnavailable, "retry later", time.Minute)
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
	requireDeferred(t, g.state.CompleteSubject(t.Context(), *lease, []AccessFence{base}, SubjectObservation{}))
	lease, err = g.state.Acquire(t.Context(), subject)
	if err != nil || lease == nil {
		t.Fatalf("lease = %v, %v", lease, err)
	}
	requireDeferred(t, g.state.CompleteSubject(t.Context(), *lease, []AccessFence{base}, SubjectObservation{Revisions: []githubmodel.HeadRevision{{Repository: githubmodel.Repository{ID: g.repository, Name: testRepositoryName}, SHA: commitA}}}))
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
	if err := g.state.CompleteSubject(t.Context(), *refresh, []AccessFence{base}, SubjectObservation{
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

func TestStatusNamesTheGrantsAHeadInAForkAdds(t *testing.T) {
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
	// A grant on a repository that holds no revision of the subject is not the subject's.
	g.grant(t, g.installation+2, g.fork(2000))
	g.addRevisions(t, subject, githubmodel.HeadRevision{Repository: forkRepository, SHA: commitA})
	g.validate(t, g.access())
	forkLease, err := g.state.Acquire(t.Context(), fork)
	if err != nil || forkLease == nil {
		t.Fatalf("lease = %v, %v", forkLease, err)
	}

	status = g.status(t, subject)
	var keys []AccessKey
	for _, access := range status.Access {
		keys = append(keys, access.Key)
	}
	if want := []AccessKey{g.access(), fork}; !slices.Equal(keys, want) {
		t.Fatalf("grants = %+v, want %+v in repository order", keys, want)
	}
	base, forked := status.Access[0], status.Access[1]
	if !base.CurrentlyValid || base.CheckedAt == nil || base.ValidUntil == nil || base.LastSuccessAt == nil {
		t.Errorf("validated grant reads as %+v", base)
	}
	if forked.CurrentlyValid || forked.RefreshingUntil == nil {
		t.Errorf("grant being refreshed reads as %+v, want it leased and not valid", forked)
	}

	// A subject's failure is projected with when it will be tried again, and ends with the next success.
	subjectLease, err := g.state.Acquire(t.Context(), subject)
	if err != nil || subjectLease == nil {
		t.Fatalf("lease = %v, %v", subjectLease, err)
	}
	until, err := g.state.Fail(t.Context(), *subjectLease, model.FailureAccessDenied, "denied", time.Minute)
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
