package service

import (
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/api/environmentpb"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/environmentapi"
	recordstoretesting "github.com/agentydragon/ducktape/agentplane/controlplane/environments/internal/recordstore/testing"
	"github.com/agentydragon/ducktape/agentplane/testing/grpcstream"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// TestRowsServeEnvironmentReadsAndWakeWatches changes Environments only through their rows, and revalidates idle
// watches hourly, so every frame after the opening comes from a change notice or a listener reconnect.
func TestRowsServeEnvironmentReadsAndWakeWatches(t *testing.T) {
	f := newWatchFixtureWith(t, watchFixtureOptions{authInterval: time.Hour})
	changed := func(change func(*environmentapi.Environment)) *environmentapi.Environment {
		t.Helper()
		environment := f.environment(t)
		change(environment)
		return environment
	}

	one, err := f.rpc.WatchEnvironment(f.ctx, &environmentpb.WatchEnvironmentRequest{EnvironmentUid: f.target.GetUid()})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := one.Recv(); err != nil {
		t.Fatal(err)
	}
	all, err := f.rpc.WatchEnvironments(f.readerCtx, &environmentpb.WatchEnvironmentsRequest{})
	if err != nil {
		t.Fatal(err)
	}
	if snapshot := grpcstream.Opening(t, all); len(snapshot) != 1 || snapshot[0].GetUid() != f.target.Uid {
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

	f.record(t, changed(func(environment *environmentapi.Environment) { environment.Spec.WakeOnSend = true }))
	expectWakeOnSend(true, "a row change")

	// Only the listener's connection change can surface a change whose notice it lost.
	recordstoretesting.ChangeWithLostNotice(t, f.db, changed(func(environment *environmentapi.Environment) { environment.Spec.WakeOnSend = false }))
	expectWakeOnSend(false, "a change whose notice was lost")

	f.forget(t, f.environment(t))
	if _, err := one.Recv(); status.Code(err) != codes.NotFound {
		t.Fatalf("Environment watch after the row was dropped = %v, want NotFound", err)
	}
	removed, err := all.Recv()
	if err != nil || removed.GetRemoved().GetUid() != f.target.Uid {
		t.Fatalf("collection watch after the row was dropped = %v, %v", removed, err)
	}
}
