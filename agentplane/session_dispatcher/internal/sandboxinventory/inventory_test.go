package sandboxinventory

import (
	"testing"

	"github.com/agentydragon/ducktape/agentplane/environments/observedstate"
	environmentpb "github.com/agentydragon/ducktape/agentplane/environments/v1"
	identitypb "github.com/agentydragon/ducktape/agentplane/proto/identity"
)

const sandboxTestUID = "00000000-0000-4000-8000-000000000001"

func idleSuspended() *environmentpb.EnvironmentDescriptor {
	return &environmentpb.EnvironmentDescriptor{
		Target:        &identitypb.EnvironmentTarget{Namespace: "test-namespace", Name: "test-box", Uid: sandboxTestUID},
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

func TestSandboxSnapshotPreservesWakeAndStopFacts(t *testing.T) {
	environment := idleSuspended()
	view := sandboxSnapshot(environment)
	if view.Blocker != "sandbox_suspended" || view.UID != sandboxTestUID || view.Namespace != "test-namespace" ||
		!view.WakeOnSend || view.WakeGeneration != 4 || view.ManualStop || view.Deleting {
		t.Fatalf("wrong live Sandbox view: %+v", view)
	}
	environment.ObservedState.SuspendedBy = new(string(observedstate.SuspendedByRequested))
	if view := sandboxSnapshot(environment); !view.ManualStop {
		t.Fatalf("requested stop was not preserved: %+v", view)
	}
	// A Sandbox still stopping is not ready, but cannot be woken yet.
	environment.ObservedState.StopStage = string(observedstate.StopStageQuiescing)
	if view := sandboxSnapshot(environment); view.Blocker != "sandbox_not_ready" {
		t.Fatalf("quiescing Sandbox blocker = %q", view.Blocker)
	}
	environment.ObservedState.Readiness.State = environmentpb.ReadinessState_READINESS_STATE_READY
	if view := sandboxSnapshot(environment); view.Blocker != "" {
		t.Fatalf("ready Sandbox blocker = %q", view.Blocker)
	}
}
