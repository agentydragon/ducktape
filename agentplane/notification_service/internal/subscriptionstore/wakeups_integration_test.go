package subscriptionstore

import (
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/notification_service/internal/sourceadapter"
	"github.com/agentydragon/ducktape/agentplane/notification_service/internal/wakeup"

	"github.com/agentydragon/ducktape/agentplane/testing/postgres"
	testwakeups "github.com/agentydragon/ducktape/agentplane/testing/wakeups"
)

func wakeChecker(t *testing.T, f fixture) func(name string, want bool, step func()) {
	observe := testwakeups.Observe(t, f.db, integrationDatabase.URL, wakeup.WorkChannel)
	return func(name string, want bool, step func()) {
		t.Helper()
		if got := observe(step)[wakeup.WorkChannel]; got != want {
			t.Errorf("%s woke workers = %v, want %v", name, got, want)
		}
	}
}

func TestFollowingANewWatchWakesWorkersAndARepeatDoesNot(t *testing.T) {
	f := newFixture(t)
	check := wakeChecker(t, f)

	var watch Subscription
	check("following a new watch", true, func() { watch = f.follow(t, actionsSource()) })
	check("following it again", false, func() {
		if err := f.Follow(t.Context(), watch.ID, f.owner(), watch.Source, sourceadapter.ActionsAuthorization{}, time.Now().Add(time.Hour)); err != nil {
			t.Error(err)
		}
	})
}

func TestRefreshingWakesWorkersOnlyWhenItRevivesAnExpiredWatch(t *testing.T) {
	f := newFixture(t)
	check := wakeChecker(t, f)
	var watch Subscription
	check("following a new watch", true, func() { watch = f.follow(t, actionsSource()) })
	refresh := func() {
		if ok, err := f.RefreshFollow(t.Context(), watch.ID, f.owner(), time.Now().Add(time.Hour)); err != nil || !ok {
			t.Errorf("refreshed = %v, %v; want true", ok, err)
		}
	}
	check("refreshing a live watch", false, refresh)
	postgres.Exec(t, f.db, `UPDATE subscription SET expires_at = now() - interval '1 second' WHERE id = $1`, watch.ID)
	check("refreshing an expired watch", true, refresh)
}
