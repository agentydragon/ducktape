package state

import (
	"errors"
	"slices"
	"testing"
	"time"

	githubmodel "github.com/agentydragon/ducktape/agentplane/notification_service/internal/sources/github/model" // Distinguishes GitHub-owned types from common notification model types.
)

func TestTheSharedStateAReconcileReadsIsReadAsItWasWritten(t *testing.T) {
	g := newFixture(t)
	ctx := t.Context()
	subject := g.subject(t, 7)

	name, err := g.state.RepositoryName(ctx, g.repository)
	if err != nil || name != testRepositoryName {
		t.Fatalf("RepositoryName = %q, %v", name, err)
	}
	state, err := g.state.Subject(ctx, subject)
	if err != nil || state != (SubjectState{}) {
		t.Fatalf("Subject = %+v, %v, want an unrefreshed subject", state, err)
	}

	var deferred *RefreshDeferredError
	if _, err := g.state.Fence(ctx, g.access()); !errors.As(err, &deferred) {
		t.Fatalf("Fence of an access never validated: error = %v, want a deferral", err)
	}
	before := time.Now()
	base := g.validate(t, g.access())
	validUntil := base.ValidUntil
	if validUntil.Before(before.Add(testFreshness-time.Second)) || validUntil.After(time.Now().Add(testFreshness)) {
		t.Fatalf("fence expiry = %v, want one freshness window from the validation", validUntil)
	}
	g.refreshSubject(t, subject, base)
	if state, err = g.state.Subject(ctx, subject); err != nil || state.LastSuccessAt == nil || state.LastSuccessAt.Before(before.Add(-time.Second)) {
		t.Fatalf("Subject after a refresh = %+v, %v", state, err)
	}
}

func TestOnlyTheGrantsOnRepositoriesHoldingARevisionOfTheSubjectAreRevisionGrants(t *testing.T) {
	g := newFixture(t)
	ctx := t.Context()
	subject := g.subject(t, 7)
	other := g.subject(t, 8)
	fork := g.fork(1)
	key := g.grant(t, g.installation+1, fork)
	// The grant is a no-op the second time.
	if err := g.state.Grant(ctx, key, fork.Name); err != nil {
		t.Fatal(err)
	}
	// A grant of an App other than the subject's is not shared.
	if err := g.state.Grant(ctx, AccessKey{AppID: g.app + 1, InstallationID: g.installation + 5, RepositoryID: fork.ID}, fork.Name); err != nil {
		t.Fatal(err)
	}

	grants, err := g.state.RevisionGrants(ctx, g.app, subject)
	if err != nil || len(grants) != 0 {
		t.Fatalf("RevisionGrants = %+v, %v, want none", grants, err)
	}
	g.addRevisions(t, subject, githubmodel.HeadRevision{Repository: fork, SHA: commitA})
	// The subject's own repository holds its revisions too, and its grant is the base access, not a fork's.
	g.addRevisions(t, subject, githubmodel.HeadRevision{Repository: githubmodel.Repository{ID: g.repository, Name: testRepositoryName}, SHA: commitA})

	grants, err = g.state.RevisionGrants(ctx, g.app, subject)
	if err != nil || !slices.Equal(grants, []AccessKey{key}) {
		t.Fatalf("RevisionGrants = %+v, %v, want %+v", grants, err, []AccessKey{key})
	}
	grants, err = g.state.RevisionGrants(ctx, g.app, other)
	if err != nil || len(grants) != 0 {
		t.Fatalf("RevisionGrants = %+v, %v, want none", grants, err)
	}
}

func TestForkLookupLeaseAndInvalidationAreScopedToTheApp(t *testing.T) {
	g := newFixture(t)
	ctx := t.Context()
	acquire := func(app int64, ttl time.Duration) *ForkLookup {
		t.Helper()
		lookup, err := g.state.AcquireForkLookup(ctx, app, g.repository, ttl)
		if err != nil {
			t.Fatal(err)
		}
		return lookup
	}
	first := acquire(g.app, testFreshness)
	_, err := g.state.AcquireForkLookup(ctx, g.app, g.repository, testFreshness)
	requireDeferred(t, err)
	other := acquire(g.app+1, testFreshness)
	if _, err := g.state.CompleteForkLookup(ctx, *other, false); err != nil {
		t.Fatal(err)
	}
	g.invalidateInstallation(t)
	replacement := acquire(g.app, testFreshness)
	_, err = g.state.CompleteForkLookup(ctx, *first, false)
	requireDeferred(t, err)
	if _, err := g.state.CompleteForkLookup(ctx, *replacement, false); err != nil {
		t.Fatal(err)
	}
	if acquire(g.app+1, testFreshness) != nil {
		t.Fatal("installation change invalidated another App")
	}
	if acquire(g.app, 0) == nil {
		t.Fatal("zero TTL reused a negative result")
	}
}

func TestCoveredForkChecksStayIndependentAndLateMissesCannotRestoreTheCache(t *testing.T) {
	g := newFixture(t)
	ctx := t.Context()
	begin := func() ForkLookup {
		t.Helper()
		lookup, err := g.state.AcquireForkLookup(ctx, g.app, g.repository, testFreshness)
		if err != nil || lookup == nil {
			t.Fatalf("lookup = %+v, %v, want a live check", lookup, err)
		}
		return *lookup
	}
	if changed, err := g.state.CompleteForkLookup(ctx, begin(), true); err != nil || !changed {
		t.Fatalf("initial coverage = %v, %v", changed, err)
	}
	first, second := begin(), begin()
	if changed, err := g.state.CompleteForkLookup(ctx, second, true); err != nil || changed {
		t.Fatalf("unchanged coverage = %v, %v", changed, err)
	}
	g.invalidateInstallation(t)
	_, err := g.state.CompleteForkLookup(ctx, first, false)
	requireDeferred(t, err)
	if changed, err := g.state.CompleteForkLookup(ctx, begin(), false); err != nil || !changed {
		t.Fatalf("loss of coverage = %v, %v", changed, err)
	}
}
