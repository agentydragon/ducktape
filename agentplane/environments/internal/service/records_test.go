package service

import (
	"context"
	"testing"
	"time"

	recordstoretesting "github.com/agentydragon/ducktape/agentplane/environments/internal/recordstore/testing"
	environmentpb "github.com/agentydragon/ducktape/agentplane/environments/v1"
	sandboxapi "github.com/agentydragon/ducktape/agentplane/sandboxes/api"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/emptypb"
	"k8s.io/apimachinery/pkg/types"
)

// TestRowsServeEnvironmentReadsAndWakeWatches changes Sandboxes only through their rows, and revalidates idle
// watches hourly, so every frame after a snapshot comes from a change notice or a listener reconnect.
func TestRowsServeEnvironmentReadsAndWakeWatches(t *testing.T) {
	records, db := recordstoretesting.Listening(t)
	f := newWatchFixtureWith(t, watchFixtureOptions{records: records, authInterval: time.Hour})
	if _, err := f.rpc.GetEnvironment(f.ctx, &environmentpb.GetEnvironmentRequest{Target: f.target}); status.Code(err) != codes.NotFound {
		t.Fatalf("read of a Sandbox without a row = %v, want NotFound", err)
	}
	changed := func(change func(*sandboxapi.Sandbox)) *sandboxapi.Sandbox {
		t.Helper()
		sandbox := f.sandbox(t)
		change(sandbox)
		if err := f.objects.Update(f.ctx, sandbox); err != nil {
			t.Fatal(err)
		}
		return sandbox
	}
	if err := records.Put(f.ctx, f.sandbox(t)); err != nil {
		t.Fatal(err)
	}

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

	if err := records.Put(f.ctx, changed(func(sandbox *sandboxapi.Sandbox) { sandbox.Spec.WakeOnSend = true })); err != nil {
		t.Fatal(err)
	}
	expectWakeOnSend(true, "a row change")

	// Only the listener's connection change can surface a change whose notice it lost.
	recordstoretesting.ChangeWithLostNotice(t, db, changed(func(sandbox *sandboxapi.Sandbox) { sandbox.Spec.WakeOnSend = false }))
	expectWakeOnSend(false, "a change whose notice was lost")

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
