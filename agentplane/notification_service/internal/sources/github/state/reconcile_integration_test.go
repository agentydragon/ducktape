package state

import (
	"errors"
	"testing"
	"time"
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
