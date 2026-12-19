package subscriptionstore

import (
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/notification_service/internal/sourceadapter"
	"github.com/agentydragon/ducktape/agentplane/notification_service/internal/wakeup"

	testwakeups "github.com/agentydragon/ducktape/agentplane/testing/wakeups"
)

func TestFollowingANewWatchWakesWorkersAndARepeatDoesNot(t *testing.T) {
	f := newFixture(t)
	observe := testwakeups.Observe(t, f.db, integrationDatabase.URL, wakeup.WorkChannel)
	check := func(name string, want bool, step func()) {
		t.Helper()
		if got := observe(step)[wakeup.WorkChannel]; got != want {
			t.Errorf("%s woke workers = %v, want %v", name, got, want)
		}
	}

	var watch Subscription
	check("following a new watch", true, func() { watch = f.follow(t, actionsSource()) })
	check("following it again", false, func() {
		if err := f.Follow(t.Context(), watch.ID, f.owner(), watch.Source, sourceadapter.ActionsAuthorization{}, time.Now().Add(time.Hour)); err != nil {
			t.Error(err)
		}
	})
}

func TestSubscriptionChangesWakeSessionWatchers(t *testing.T) {
	f := newFixture(t)
	observe := testwakeups.Observe(t, f.db, integrationDatabase.URL, wakeup.SubscriptionChannel)

	if !observe(func() { f.follow(t, actionsSource()) })[wakeup.SubscriptionChannel] {
		t.Error("creating a subscription did not wake the Session watchers")
	}
}
