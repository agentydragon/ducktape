// Package statetest exercises GitHub refresh leases against a real State.
package statetest

import (
	"errors"
	"testing"

	"github.com/agentydragon/ducktape/agentplane/github_observer/internal/sources/github/observation"
	githubstate "github.com/agentydragon/ducktape/agentplane/github_observer/internal/sources/github/state"
)

// Validate refreshes the grant as a successful call to GitHub would, unless it is fresh, and returns its fence.
func Validate(t *testing.T, store *githubstate.State, key githubstate.AccessKey) githubstate.AccessFence {
	t.Helper()
	lease, err := store.Acquire(t.Context(), key)
	if err != nil {
		t.Fatal(err)
	}
	if lease != nil {
		if err := store.CompleteAccess(t.Context(), *lease, nil); err != nil {
			t.Fatal(err)
		}
	}
	fence, err := store.Fence(t.Context(), key)
	if err != nil {
		t.Fatal(err)
	}
	return fence
}

// RefreshSubject refreshes the subject as a successful call to GitHub would, unless it is fresh.
func RefreshSubject(t *testing.T, store *githubstate.State, subject githubstate.SubjectKey, base githubstate.AccessFence) {
	t.Helper()
	lease, err := store.Acquire(t.Context(), subject)
	if err != nil {
		t.Fatal(err)
	}
	if lease != nil {
		if err := store.CompleteSubject(t.Context(), *lease, base, githubstate.SubjectObservation{}); err != nil {
			t.Fatal(err)
		}
	}
}

// Grant gives the installation access to the repository and returns the key.
func Grant(t *testing.T, store *githubstate.State, app, installation int64, repository observation.Repository) githubstate.AccessKey {
	t.Helper()
	key := githubstate.AccessKey{AppID: app, InstallationID: installation, RepositoryID: repository.ID}
	if err := store.Grant(t.Context(), key, repository.Name); err != nil {
		t.Fatal(err)
	}
	return key
}

func RequireDeferred(t *testing.T, err error) *githubstate.RefreshDeferredError {
	t.Helper()
	var deferred *githubstate.RefreshDeferredError
	if !errors.As(err, &deferred) {
		t.Fatalf("error = %v, want *githubstate.RefreshDeferredError", err)
	}
	return deferred
}

// Acquire requires a new lease. Cache hits and deferrals are unexpected during this setup.
func Acquire(t *testing.T, store *githubstate.State, key githubstate.RefreshKey) *githubstate.RefreshLease {
	t.Helper()
	lease, err := store.Acquire(t.Context(), key)
	if err != nil || lease == nil {
		t.Fatalf("acquire refresh lease for %+v: got %v, %v", key, lease, err)
	}
	return lease
}
