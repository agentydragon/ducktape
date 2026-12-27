package environmentinventory

import (
	"context"
	"errors"
	"io"
	"maps"
	"slices"
	"testing"

	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/api/environmentpb"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/client/observedstate"
	"github.com/agentydragon/ducktape/agentplane/controlplane/session_dispatcher/dispatcher"
	"google.golang.org/protobuf/types/known/emptypb"
)

const environmentTestUID = "00000000-0000-4000-8000-000000000001"

func idleSuspended() *environmentpb.EnvironmentDescriptor {
	return &environmentpb.EnvironmentDescriptor{
		Name: "test-box", Uid: environmentTestUID,
		Configuration: &environmentpb.EnvironmentConfiguration{Running: true, WakeOnSend: true},
		ObservedState: &environmentpb.EnvironmentObservedState{
			Readiness:     &environmentpb.Readiness{State: environmentpb.ReadinessState_READINESS_STATE_NOT_READY, Reason: "Stopped", Detail: "idle"},
			OperatingMode: environmentpb.OperatingMode_OPERATING_MODE_SUSPENDED,
			StopStage:     string(observedstate.StopStageStopped),
			SuspendedBy:   new(string(observedstate.SuspendedByIdle)),
		},
		Actions: &environmentpb.EnvironmentActions{WakeGeneration: 4},
	}
}

func TestEnvironmentSnapshotPreservesWakeAndStopFacts(t *testing.T) {
	environment := idleSuspended()
	inventory := &Inventory{namespace: "test-namespace"}
	view := inventory.environmentSnapshot(environment)
	if view.Blocker != "sandbox_suspended" || view.UID != environmentTestUID || view.Namespace != "test-namespace" ||
		!view.WakeOnSend || view.WakeGeneration != 4 || view.ManualStop || view.Deleting {
		t.Fatalf("wrong live Sandbox view: %+v", view)
	}
	environment.ObservedState.SuspendedBy = new(string(observedstate.SuspendedByRequested))
	if view := inventory.environmentSnapshot(environment); !view.ManualStop {
		t.Fatalf("requested stop was not preserved: %+v", view)
	}
	// A Sandbox still stopping is not ready, but cannot be woken yet.
	environment.ObservedState.StopStage = string(observedstate.StopStageQuiescing)
	if view := inventory.environmentSnapshot(environment); view.Blocker != "sandbox_not_ready" {
		t.Fatalf("quiescing Sandbox blocker = %q", view.Blocker)
	}
	environment.ObservedState.Readiness.State = environmentpb.ReadinessState_READINESS_STATE_READY
	if view := inventory.environmentSnapshot(environment); view.Blocker != "" {
		t.Fatalf("ready Sandbox blocker = %q", view.Blocker)
	}
}

// scriptedSource sends its frames on one WatchEnvironments stream, then ends it. Its reads are unused.
type scriptedSource struct {
	Source
	frames []*environmentpb.WatchEnvironmentsResponse
}

func (s scriptedSource) Follow(_ context.Context, send func(*environmentpb.WatchEnvironmentsResponse) error) error {
	for _, frame := range s.frames {
		if err := send(frame); err != nil {
			return err
		}
	}
	return io.EOF
}

func TestFollowOpensFromUpsertsAndKeepsChangesThroughACheckpoint(t *testing.T) {
	upsert := func(name, uid string) *environmentpb.WatchEnvironmentsResponse {
		return &environmentpb.WatchEnvironmentsResponse{Frame: &environmentpb.WatchEnvironmentsResponse_Upsert{
			Upsert: &environmentpb.EnvironmentDescriptor{Name: name, Uid: uid},
		}}
	}
	caughtUp := &environmentpb.WatchEnvironmentsResponse{Frame: &environmentpb.WatchEnvironmentsResponse_CaughtUp{CaughtUp: &emptypb.Empty{}}}
	inventory := &Inventory{
		environments: scriptedSource{frames: []*environmentpb.WatchEnvironmentsResponse{
			upsert("test-a", "uid-a"), caughtUp, upsert("test-b", "uid-b"), caughtUp,
		}},
		namespace: "test-namespace", synced: make(chan struct{}),
		// test-gone is from an earlier stream: the opening upserts replace it.
		current:  map[string]*environmentpb.EnvironmentDescriptor{"uid-gone": {Name: "test-gone", Uid: "uid-gone"}},
		handlers: map[int]func(dispatcher.EnvironmentKey){},
	}
	if synced, err := inventory.follow(t.Context()); !synced || !errors.Is(err, io.EOF) {
		t.Fatalf("follow = %v, %v; want a synced stream that ended", synced, err)
	}
	if name, ok, err := inventory.LookupEnvironmentName("uid-a"); err != nil || !ok || name != "test-a" {
		t.Fatalf("lookup by UID: %q %v %v", name, ok, err)
	}
	if _, ok, err := inventory.LookupEnvironmentName("uid-gone"); err != nil || ok {
		t.Fatalf("removed UID: %v %v", ok, err)
	}
	if got := slices.Sorted(maps.Keys(inventory.current)); !slices.Equal(got, []string{"uid-a", "uid-b"}) {
		t.Fatalf("inventory holds %v, want uid-a and uid-b", got)
	}
}

type exactSource struct {
	Source
	result *environmentpb.EnvironmentDescriptor
}

func (s exactSource) GetEnvironment(_ context.Context, request *environmentpb.GetEnvironmentRequest) (*environmentpb.EnvironmentDescriptor, error) {
	if request.GetEnvironmentUid() != environmentTestUID {
		return nil, errors.New("wrong UID lookup")
	}
	return s.result, nil
}

func TestResolvePlacementByUIDRequiresExactLiveResponse(t *testing.T) {
	live := idleSuspended()
	inventory := &Inventory{namespace: "test-namespace", environments: exactSource{result: live}}
	view, found, err := inventory.GetEnvironmentByUID(t.Context(), live.Uid)
	if err != nil || !found || view.UID != live.Uid || view.Name != live.Name || view.Namespace != inventory.namespace {
		t.Fatalf("live UID lookup: %+v, %v, %v", view, found, err)
	}
	for _, wrong := range []*environmentpb.EnvironmentDescriptor{nil, {Name: live.Name, Uid: "replacement"}, {Uid: live.Uid}} {
		inventory.environments = exactSource{result: wrong}
		if _, found, err := inventory.GetEnvironmentByUID(t.Context(), live.Uid); err == nil || found {
			t.Fatalf("accepted response %v", wrong)
		}
	}
}
