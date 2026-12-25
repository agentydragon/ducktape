package state_test

import (
	"errors"
	"testing"
	"time"

	githubstate "github.com/agentydragon/ducktape/agentplane/github_observer/internal/sources/github/state"
	"github.com/agentydragon/ducktape/agentplane/github_observer/internal/sources/github/state/statetest"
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
	if err != nil || state != (githubstate.SubjectState{}) {
		t.Fatalf("Subject = %+v, %v, want an unrefreshed subject", state, err)
	}

	var deferred *githubstate.RefreshDeferredError
	if _, err := g.state.Fence(ctx, g.access()); !errors.As(err, &deferred) {
		t.Fatalf("Fence of an access never validated: error = %v, want a deferral", err)
	}
	before := time.Now()
	base := statetest.Validate(t, g.state, g.access())
	validUntil := base.ValidUntil
	if validUntil.Before(before.Add(testFreshness-time.Second)) || validUntil.After(time.Now().Add(testFreshness)) {
		t.Fatalf("fence expiry = %v, want one freshness window from the validation", validUntil)
	}
	statetest.RefreshSubject(t, g.state, subject, base)
	if state, err = g.state.Subject(ctx, subject); err != nil || state.LastSuccessAt == nil || state.LastSuccessAt.Before(before.Add(-time.Second)) {
		t.Fatalf("Subject after a refresh = %+v, %v", state, err)
	}
}
