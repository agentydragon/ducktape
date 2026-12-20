package subscriptionstore

import (
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/notification_service/model"
	"github.com/agentydragon/ducktape/agentplane/protosettings"
	"github.com/agentydragon/ducktape/agentplane/testing/postgres"
)

// A deadline reads with the reason it was written with, until something moves it without one.
func TestDueReasonFollowsTheDeadlineItWasWrittenWith(t *testing.T) {
	f := newClaimFixture(t)
	sub := f.follow(t, actionsSource())
	makeDue := func() {
		t.Helper()
		postgres.Exec(t, f.db, `UPDATE subscription SET next_attempt = now(), due_reason_at = now() WHERE id = $1`, sub.ID)
	}

	claim := f.sourceClaim(t)
	if got := f.source(t, claim).DueReason; got != DueFollow {
		t.Fatalf("first read reason = %q, want %q", got, DueFollow)
	}
	if err := f.SourceFailed(t.Context(), claim, f.source(t, claim).Subscription, model.FailureUnavailable, "unavailable", protosettings.Fixed(time.Minute)); err != nil {
		t.Fatal(err)
	}
	if err := f.ReleaseSource(t.Context(), claim); err != nil {
		t.Fatal(err)
	}
	makeDue()
	claim = f.sourceClaim(t)
	due := f.source(t, claim)
	if due.DueReason != DueFailureRetry {
		t.Fatalf("after a failure reason = %q, want %q", due.DueReason, DueFailureRetry)
	}
	if err := f.SourceDeferred(t.Context(), claim, *due, time.Now().Add(time.Hour), DueBudgetDeferral); err != nil {
		t.Fatal(err)
	}
	if err := f.ReleaseSource(t.Context(), claim); err != nil {
		t.Fatal(err)
	}
	makeDue()
	claim = f.sourceClaim(t)
	if got := f.source(t, claim).DueReason; got != DueBudgetDeferral {
		t.Fatalf("after a deferral reason = %q, want %q", got, DueBudgetDeferral)
	}
	if err := f.ReleaseSource(t.Context(), claim); err != nil {
		t.Fatal(err)
	}

	// An older replica moves next_attempt without writing a reason.
	postgres.Exec(t, f.db, `UPDATE subscription SET next_attempt = now() WHERE id = $1`, sub.ID)
	claim = f.sourceClaim(t)
	if got := f.source(t, claim).DueReason; got != DueUnknown {
		t.Fatalf("deadline without its reason = %q, want %q", got, DueUnknown)
	}
	if err := f.ReleaseSource(t.Context(), claim); err != nil {
		t.Fatal(err)
	}

	// A newer replica's reason this release does not know.
	postgres.Exec(t, f.db, `UPDATE subscription SET next_attempt = now(), due_reason = 'from_the_future', due_reason_at = now() WHERE id = $1`, sub.ID)
	claim = f.sourceClaim(t)
	if got := f.source(t, claim).DueReason; got != DueUnknown {
		t.Fatalf("unrecognized reason = %q, want %q", got, DueUnknown)
	}
}
