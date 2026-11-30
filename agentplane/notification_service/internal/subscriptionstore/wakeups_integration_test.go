package subscriptionstore

import (
	"errors"
	"testing"

	"github.com/agentydragon/ducktape/agentplane/notification_service/internal/sourceadapter"
	"github.com/agentydragon/ducktape/agentplane/notification_service/internal/wakeup"

	testwakeups "github.com/agentydragon/ducktape/agentplane/testing/wakeups"
)

// observeWakeups returns a check of whether a step wakes workers.
func observeWakeups(t *testing.T, f fixture) func(name string, want bool, step func()) {
	t.Helper()
	observe := testwakeups.Observe(t, f.db, integrationDatabase.URL, wakeup.WorkChannel)
	return func(name string, want bool, step func()) {
		t.Helper()
		if got := observe(step)[wakeup.WorkChannel]; got != want {
			t.Errorf("%s woke workers = %v, want %v", name, got, want)
		}
	}
}

func TestWritesThatChangeWhatWorkersFollowWakeThemAndOthersDoNot(t *testing.T) {
	f := newFixture(t, defaultQuotas())
	check := observeWakeups(t, f)

	creation := f.body("first")
	var subscription Subscription
	check("creating a subscription", true, func() { subscription = f.subscribe(t, creation) })
	check("replaying a creation", false, func() { f.subscribe(t, creation) })
	reused := creation
	reused.LifetimeDays = 30
	check("a refused creation", false, func() {
		if _, err := f.Subscribe(t.Context(), f.incarnation(), reused, sourceadapter.ActionsAuthorization{}); !errors.Is(err, ErrIdempotencyKeyReused) {
			t.Error(err)
		}
	})
	check("renewing", true, func() { f.renew(t, subscription.ID, 1, 7) })
	check("cancelling", true, func() { f.cancel(t, subscription.ID) })
	check("cancelling a cancelled subscription", false, func() { f.cancel(t, subscription.ID) })
}

// A replica of the previous image listens on the old name of the Session wake channel until the contract step
// removes it, so a subscription change must reach both.
func TestSubscriptionChangesWakeSessionWatchersOnTheCurrentAndPreviousChannel(t *testing.T) {
	const previousChannel = "agentplane_notification_inbox"
	f := newFixture(t, defaultQuotas())
	observe := testwakeups.Observe(t, f.db, integrationDatabase.URL, wakeup.SubscriptionChannel, previousChannel)

	woke := observe(func() { f.subscribe(t, f.body("first")) })

	if !woke[wakeup.SubscriptionChannel] || !woke[previousChannel] {
		t.Errorf("creating a subscription woke %v, want both the current and the previous channel", woke)
	}
}
