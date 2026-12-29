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
	inventory := &Inventory{}
	view := inventory.environmentSnapshot(environment)
	if view.Blocker != "environment_suspended" || view.UID != environmentTestUID || view.Name != environment.Name ||
		!view.WakeOnSend || view.WakeGeneration != 4 || view.ManualStop || view.Deleting {
		t.Fatalf("wrong live Environment view: %+v", view)
	}
	environment.ObservedState.SuspendedBy = new(string(observedstate.SuspendedByRequested))
	if view := inventory.environmentSnapshot(environment); !view.ManualStop {
		t.Fatalf("requested stop was not preserved: %+v", view)
	}
	// An Environment still stopping is not ready, but cannot be woken yet.
	environment.ObservedState.StopStage = string(observedstate.StopStageQuiescing)
	if view := inventory.environmentSnapshot(environment); view.Blocker != "environment_not_ready" {
		t.Fatalf("quiescing Environment blocker = %q", view.Blocker)
	}
	environment.ObservedState.Readiness.State = environmentpb.ReadinessState_READINESS_STATE_READY
	if view := inventory.environmentSnapshot(environment); view.Blocker != "" {
		t.Fatalf("ready Environment blocker = %q", view.Blocker)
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
		synced: make(chan struct{}),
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

func TestLiveEnvironmentRequiresExactNameAndUID(t *testing.T) {
	inventory := &Inventory{environments: exactSource{result: idleSuspended()}}
	for _, snapshot := range []dispatcher.EnvironmentSnapshot{
		{Name: "test-box"}, {UID: environmentTestUID}, {Name: "other", UID: environmentTestUID},
	} {
		if _, found, err := inventory.GetEnvironment(t.Context(), snapshot); err == nil || found {
			t.Fatalf("accepted incomplete or mismatched snapshot %v", snapshot)
		}
	}
	snapshot := dispatcher.EnvironmentSnapshot{Name: "test-box", UID: environmentTestUID}
	if _, found, err := inventory.GetEnvironment(t.Context(), snapshot); err != nil || !found {
		t.Fatalf("exact lookup = %v, %v", found, err)
	}
	replacement := idleSuspended()
	replacement.Uid = "replacement"
	inventory.environments = exactSource{result: replacement}
	if _, found, err := inventory.GetEnvironment(t.Context(), snapshot); err == nil || found {
		t.Fatal("accepted a same-name replacement")
	}
}

func TestPlacementUsesLiveUIDWhenWatchIsBehind(t *testing.T) {
	live := idleSuspended()
	stale := idleSuspended()
	stale.Uid = "old"
	inventory := &Inventory{
		environments: exactSource{result: live},
		synced:       make(chan struct{}),
		current:      map[string]*environmentpb.EnvironmentDescriptor{stale.Uid: stale},
	}
	close(inventory.synced)
	watched := Watched{Inventory: inventory}
	if _, found, err := watched.GetEnvironmentSnapshot(t.Context(), live.Uid); err != nil || found {
		t.Fatalf("watch matched a different UID: %v, %v", found, err)
	}
	if view, found, err := watched.GetEnvironmentSnapshot(t.Context(), stale.Uid); err != nil || !found || view.UID != stale.Uid {
		t.Fatalf("watch lookup: %+v, %v, %v", view, found, err)
	}
	if view, found, err := inventory.GetEnvironmentSnapshot(t.Context(), live.Uid); err != nil || !found || view.Name != live.Name || view.UID != live.Uid {
		t.Fatalf("live lookup: %+v, %v, %v", view, found, err)
	}
	for _, wrong := range []*environmentpb.EnvironmentDescriptor{nil, stale, {Uid: live.Uid}} {
		inventory.environments = exactSource{result: wrong}
		if _, found, err := inventory.GetEnvironmentSnapshot(t.Context(), live.Uid); err == nil || found {
			t.Fatalf("accepted response %v for UID %q", wrong, live.Uid)
		}
	}
}
