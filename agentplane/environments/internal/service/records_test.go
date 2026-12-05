package service

import (
	"context"
	"database/sql"
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/environments/internal/recordstore"
	environmentpb "github.com/agentydragon/ducktape/agentplane/environments/v1"
	sandboxapi "github.com/agentydragon/ducktape/agentplane/sandboxes/api"
	"github.com/agentydragon/ducktape/agentplane/testing/postgres"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/emptypb"
	"k8s.io/apimachinery/pkg/types"
)

// listeningRecords is a listening record store on a PostgreSQL of the test's own, and that database.
func listeningRecords(t *testing.T) (*recordstore.Store, *sql.DB) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Minute)
	defer cancel()
	database, err := postgres.Start(ctx, postgres.NoMigrations)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := database.Close(); err != nil {
			t.Error(err)
		}
	})
	records, err := recordstore.Open(ctx, database.URL, 4)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := records.Close(); err != nil {
			t.Error(err)
		}
	})
	if err := records.Listen(ctx); err != nil {
		t.Fatal(err)
	}
	return records, postgres.Open(t, database.URL)
}

// TestRowsServeEnvironmentReadsAndWakeWatches changes Sandboxes only through their rows, and revalidates idle
// watches hourly, so every frame after a snapshot comes from a change notice or a listener reconnect.
func TestRowsServeEnvironmentReadsAndWakeWatches(t *testing.T) {
	records, db := listeningRecords(t)
	f := newWatchFixtureWith(t, watchFixtureOptions{records: records, authInterval: time.Hour})
	if _, err := f.rpc.GetEnvironment(f.ctx, &environmentpb.GetEnvironmentRequest{Target: f.target}); status.Code(err) != codes.NotFound {
		t.Fatalf("read of a Sandbox without a row = %v, want NotFound", err)
	}
	record := func(change func(*sandboxapi.Sandbox)) {
		t.Helper()
		sandbox := f.sandbox(t)
		if change != nil {
			change(sandbox)
			if err := f.objects.Update(f.ctx, sandbox); err != nil {
				t.Fatal(err)
			}
		}
		if err := records.Put(f.ctx, sandbox); err != nil {
			t.Fatal(err)
		}
	}
	record(nil)

	one, err := f.rpc.WatchEnvironment(f.ctx, &environmentpb.WatchEnvironmentRequest{Target: f.target})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := one.Recv(); err != nil {
		t.Fatal(err)
	}
	all, err := f.rpc.WatchEnvironments(f.readerCtx, &emptypb.Empty{})
	if err != nil {
		t.Fatal(err)
	}
	if snapshot := receiveCollection(t, all); len(snapshot) != 1 || snapshot[0].GetTarget().GetUid() != f.target.Uid {
		t.Fatalf("snapshot = %v", snapshot)
	}
	expectWakeOnSend := func(want bool, after string) {
		t.Helper()
		frame, err := one.Recv()
		if err != nil || frame.GetEnvironment().GetConfiguration().GetWakeOnSend() != want {
			t.Fatalf("Environment watch after %s = %v, %v", after, frame, err)
		}
		upsert, err := all.Recv()
		if err != nil || upsert.GetUpsert().GetConfiguration().GetWakeOnSend() != want {
			t.Fatalf("collection watch after %s = %v, %v", after, upsert, err)
		}
	}

	record(func(sandbox *sandboxapi.Sandbox) { sandbox.Spec.WakeOnSend = true })
	expectWakeOnSend(true, "a row change")

	// The notice of a change committed while the listener reconnects is lost: its connection events must surface it.
	var terminated int
	if err := db.QueryRowContext(f.ctx, `SELECT count(pg_terminate_backend(pid)) FROM pg_stat_activity
		WHERE datname = current_database() AND query ILIKE 'LISTEN %'`).Scan(&terminated); err != nil || terminated != 1 {
		t.Fatalf("terminated %d listeners, %v; want the store's one", terminated, err)
	}
	record(func(sandbox *sandboxapi.Sandbox) { sandbox.Spec.WakeOnSend = false })
	expectWakeOnSend(false, "a change during a listener reconnect")

	if err := records.Sweep(f.ctx, f.target.Namespace, func(context.Context) ([]types.UID, error) { return nil, nil }); err != nil {
		t.Fatal(err)
	}
	if _, err := one.Recv(); status.Code(err) != codes.NotFound {
		t.Fatalf("Environment watch after the row was dropped = %v, want NotFound", err)
	}
	removed, err := all.Recv()
	if err != nil || removed.GetRemoved().GetUid() != f.target.Uid {
		t.Fatalf("collection watch after the row was dropped = %v, %v", removed, err)
	}
}
