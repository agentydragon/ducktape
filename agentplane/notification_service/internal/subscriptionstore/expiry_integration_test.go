package subscriptionstore

import (
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/notification_service/internal/sourceadapter"
	"github.com/agentydragon/ducktape/agentplane/testing/postgres"
	"github.com/google/uuid"
)

func TestDeleteExpiredRemovesOnlyUnclaimedWatchesPastRetentionWithTheirCheckpoints(t *testing.T) {
	f := newIsolatedFixture(t)
	abandoned := f.follow(t, actionsSource())
	postgres.Exec(t, f.db, `UPDATE subscription SET expires_at = now() - interval '8 days' WHERE id = $1`, abandoned.ID)
	postgres.Exec(t, f.db, `INSERT INTO github_subscription_observation (subscription_id, event, sequence) VALUES ($1, 'check_run', 1)`, abandoned.ID)
	postgres.Exec(t, f.db, `INSERT INTO github_branch_subscription_checkpoint (subscription_id, version) VALUES ($1, 1)`, abandoned.ID)
	withinRetention := f.follow(t, actionsSource())
	postgres.Exec(t, f.db, `UPDATE subscription SET expires_at = now() - interval '1 hour' WHERE id = $1`, withinRetention.ID)
	claimed := f.follow(t, actionsSource())
	postgres.Exec(t, f.db, `UPDATE subscription SET expires_at = now() - interval '8 days',
		claim = gen_random_uuid(), claim_until = now() + interval '1 hour' WHERE id = $1`, claimed.ID)
	live := f.follow(t, actionsSource())

	deleted, err := f.DeleteExpired(t.Context(), time.Now().Add(-7*24*time.Hour))
	if err != nil {
		t.Fatal(err)
	}
	if deleted != 1 {
		t.Fatalf("deleted %d watches, want only the abandoned one", deleted)
	}
	for name, id := range map[string]uuid.UUID{"within retention": withinRetention.ID, "claimed": claimed.ID, "live": live.ID} {
		if count := postgres.Count(t, f.db, `SELECT count(*) FROM subscription WHERE id = $1`, id); count != 1 {
			t.Fatalf("%s watch: %d rows, want it kept", name, count)
		}
	}
	for _, table := range []string{"subscription", "github_subscription_observation", "github_branch_subscription_checkpoint"} {
		column := "subscription_id"
		if table == "subscription" {
			column = "id"
		}
		if count := postgres.Count(t, f.db, `SELECT count(*) FROM `+table+` WHERE `+column+` = $1`, abandoned.ID); count != 0 {
			t.Fatalf("%s kept %d rows of the deleted watch", table, count)
		}
	}
}

func TestADeletedWatchIsRecreatedWhenDispatcherFollowsItAgain(t *testing.T) {
	f := newIsolatedFixture(t)
	watch := f.follow(t, actionsSource())
	postgres.Exec(t, f.db, `UPDATE subscription SET expires_at = now() - interval '8 days' WHERE id = $1`, watch.ID)
	if _, err := f.DeleteExpired(t.Context(), time.Now().Add(-7*24*time.Hour)); err != nil {
		t.Fatal(err)
	}
	// The provider stream renews an accepted watch first, and follows it again when the renewal finds no row.
	if ok, err := f.RefreshFollow(t.Context(), watch.ID, f.owner(), time.Now().Add(time.Hour)); err != nil || ok {
		t.Fatalf("refreshed = %v, %v; want false for a deleted watch", ok, err)
	}
	if err := f.Follow(t.Context(), watch.ID, f.owner(), actionsSource(), sourceadapter.ActionsAuthorization{}, time.Now().Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	if recreated := f.get(t, watch.ID); !recreated.ExpiresAt.After(time.Now()) {
		t.Fatalf("recreated watch expires at %s, want a live lease", recreated.ExpiresAt)
	}
}
