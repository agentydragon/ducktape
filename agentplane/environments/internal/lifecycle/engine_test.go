package lifecycle

import (
	"context"
	"errors"
	"reflect"
	"testing"

	"github.com/agentydragon/ducktape/agentplane/environments/internal/compute"
	"github.com/agentydragon/ducktape/agentplane/environments/workloadtype"
)

type fakeCompute struct {
	capabilities compute.Capabilities
	state        compute.ComputeState
	calls        []string
	progress     compute.Progress
}

func TestEngineBlocksOnlyTheUnavailableWorkloadTypeBeforeObservation(t *testing.T) {
	assignment := compute.Assignment{EnvironmentUID: "env-1", Installation: "cluster-a", Epoch: "assignment-1"}
	backend := &fakeCompute{
		capabilities: compute.Capabilities{
			Managed: true, WorkloadType: workloadtype.KubeVirtVM,
			UnavailableReason: "KubeVirtMissing", UnavailableMessage: "KubeVirt VM and VMI APIs are not served",
		},
	}
	profile := compute.ProfileRevision{UID: "profile-1", Revision: "rev-1"}
	requirements := compute.Requirements{Control: compute.ControlManaged, WorkloadType: workloadtype.KubeVirtVM}
	intent := compute.Intent{Assignment: assignment, Goal: compute.GoalRunning}
	got, err := (Engine{Compute: backend}).Reconcile(t.Context(), profile, requirements, intent)
	if err != nil || got.Kind != compute.ProgressBlocked || got.Reason != "KubeVirtMissing" {
		t.Fatalf("unavailable VM progress = %+v, %v", got, err)
	}
	if !reflect.DeepEqual(backend.calls, []string{"capabilities"}) {
		t.Fatalf("unavailable profile caused backend effects: %v", backend.calls)
	}
}

func (f *fakeCompute) Capabilities(context.Context, compute.ProfileRevision) (compute.Capabilities, error) {
	f.calls = append(f.calls, "capabilities")
	return f.capabilities, nil
}

func (f *fakeCompute) Observe(context.Context, compute.Assignment) (compute.ComputeState, error) {
	f.calls = append(f.calls, "observe")
	return f.state, nil
}

func (f *fakeCompute) Reconcile(context.Context, compute.Intent) (compute.Progress, error) {
	f.calls = append(f.calls, "reconcile")
	return f.progress, nil
}

func TestEngineValidatesColdAndCheckpointRequirementsBeforeReconcile(t *testing.T) {
	assignment := compute.Assignment{EnvironmentUID: "env-1", Installation: "cluster-a", Epoch: "assignment-1"}
	profile := compute.ProfileRevision{UID: "profile-1", Revision: "immutable-revision"}
	for _, tt := range []struct {
		name         string
		requirement  compute.Requirements
		capabilities compute.Capabilities
		wantCalls    []string
		wantProgress compute.ProgressKind
	}{
		{
			name:         "cold resume with retained volume",
			requirement:  compute.Requirements{Control: compute.ControlManaged, NeedsStorage: true, StorageLayout: "DirectoryTree"},
			capabilities: compute.Capabilities{Managed: true, StorageLayouts: []string{"DirectoryTree"}},
			wantCalls:    []string{"capabilities", "observe", "reconcile"}, wantProgress: compute.ProgressSubmitted,
		},
		{
			name:         "volume support does not preserve the writable filesystem",
			requirement:  compute.Requirements{Control: compute.ControlManaged, NeedsStorage: true, StorageLayout: "DirectoryTree", Continuity: compute.Continuity{WritableFilesystem: true}},
			capabilities: compute.Capabilities{Managed: true, StorageLayouts: []string{"DirectoryTree"}},
			wantCalls:    []string{"capabilities"}, wantProgress: compute.ProgressBlocked,
		},
		{
			name:         "checkpoint is rejected before observation or mutation",
			requirement:  compute.Requirements{Control: compute.ControlManaged, Continuity: compute.Continuity{LiveProcesses: true}},
			capabilities: compute.Capabilities{Managed: true, StorageLayouts: []string{"DirectoryTree"}},
			wantCalls:    []string{"capabilities"}, wantProgress: compute.ProgressBlocked,
		},
	} {
		t.Run(tt.name, func(t *testing.T) {
			backend := &fakeCompute{
				capabilities: tt.capabilities,
				state:        compute.ComputeState{Assignment: assignment, Phase: compute.Absent},
				progress:     compute.Progress{Kind: compute.ProgressSubmitted},
			}
			intent := compute.Intent{Assignment: assignment, Generation: 4, Goal: compute.GoalRunning, Preserve: tt.requirement.Continuity}
			got, err := (Engine{Compute: backend}).Reconcile(t.Context(), profile, tt.requirement, intent)
			if err != nil || got.Kind != tt.wantProgress {
				t.Fatalf("Reconcile() = %+v, %v", got, err)
			}
			if !reflect.DeepEqual(backend.calls, tt.wantCalls) {
				t.Fatalf("backend calls = %v, want %v", backend.calls, tt.wantCalls)
			}
		})
	}
}

func TestEngineEnrolledOnlyDoesNotRequestComputeOrStorage(t *testing.T) {
	intent := compute.Intent{
		Assignment: compute.Assignment{EnvironmentUID: "env-1", Installation: "host-a", Epoch: "enrollment-1"},
		Goal:       compute.GoalRunning,
	}
	got, err := (Engine{}).Reconcile(t.Context(), compute.ProfileRevision{}, compute.Requirements{
		Control: compute.ControlEnrolledOnly,
	}, intent)
	if err != nil || got.Kind != compute.ProgressWaiting || got.Reason != "AwaitingEnrolledRuntime" {
		t.Fatalf("enrolled-only lifecycle = %+v, %v", got, err)
	}
	got, err = (Engine{}).Reconcile(t.Context(), compute.ProfileRevision{}, compute.Requirements{
		Control: compute.ControlEnrolledOnly, NeedsStorage: true, StorageLayout: "DirectoryTree",
	}, intent)
	if err != nil || got.Kind != compute.ProgressBlocked || got.Reason != "UnsupportedLifecycle" {
		t.Fatalf("enrolled-only with storage = %+v, %v", got, err)
	}
}

func TestEngineDelegatesUnknownObservationWithoutInferringAbsence(t *testing.T) {
	want := compute.Assignment{EnvironmentUID: "env-1", Installation: "cluster-a", Epoch: "assignment-1"}
	backend := &fakeCompute{
		capabilities: compute.Capabilities{Managed: true},
		state:        compute.ComputeState{Assignment: want, Phase: compute.Unknown},
		progress:     compute.Progress{Kind: compute.ProgressWaiting, Reason: "InventoryIncomplete"},
	}
	intent := compute.Intent{Assignment: want, Goal: compute.GoalRunning}
	profile := compute.ProfileRevision{UID: "profile-1", Revision: "rev-1"}
	got, err := (Engine{Compute: backend}).Reconcile(t.Context(), profile, compute.Requirements{
		Control: compute.ControlManaged,
	}, intent)
	if err != nil || got.Reason != "InventoryIncomplete" {
		t.Fatalf("Reconcile() = %+v, %v", got, err)
	}
	if !reflect.DeepEqual(backend.calls, []string{"capabilities", "observe", "reconcile"}) {
		t.Fatalf("backend calls = %v", backend.calls)
	}
}

func TestEngineRejectsMismatchedObservation(t *testing.T) {
	want := compute.Assignment{EnvironmentUID: "env-1", Installation: "cluster-a", Epoch: "assignment-1"}
	backend := &fakeCompute{
		capabilities: compute.Capabilities{Managed: true},
		state:        compute.ComputeState{Assignment: compute.Assignment{EnvironmentUID: want.EnvironmentUID, Installation: want.Installation, Epoch: "old"}, Phase: compute.Absent},
	}
	intent := compute.Intent{Assignment: want, Goal: compute.GoalRunning}
	profile := compute.ProfileRevision{UID: "profile-1", Revision: "rev-1"}
	_, err := (Engine{Compute: backend}).Reconcile(t.Context(), profile, compute.Requirements{
		Control: compute.ControlManaged,
	}, intent)
	if !errors.Is(err, ErrIncompleteObservation) {
		t.Fatalf("Reconcile() error = %v, want assignment mismatch", err)
	}
	if !reflect.DeepEqual(backend.calls, []string{"capabilities", "observe"}) {
		t.Fatalf("backend calls = %v", backend.calls)
	}
}

func TestEngineDelegatesColdSuspensionToBackend(t *testing.T) {
	assignment := compute.Assignment{EnvironmentUID: "env-1", Installation: "cluster-a", Epoch: "assignment-1"}
	backend := &fakeCompute{
		capabilities: compute.Capabilities{Managed: true, StorageLayouts: []string{"DirectoryTree"}},
		state:        compute.ComputeState{Assignment: assignment, Phase: compute.Absent},
		progress:     compute.Progress{Kind: compute.ProgressConverged},
	}
	intent := compute.Intent{Assignment: assignment, Goal: compute.GoalSuspended}
	profile := compute.ProfileRevision{UID: "profile-1", Revision: "rev-1"}
	got, err := (Engine{Compute: backend}).Reconcile(t.Context(), profile, compute.Requirements{
		Control: compute.ControlManaged, NeedsStorage: true, StorageLayout: "DirectoryTree",
	}, intent)
	if err != nil || got.Kind != compute.ProgressConverged {
		t.Fatalf("cold suspension = %+v, %v", got, err)
	}
	if !reflect.DeepEqual(backend.calls, []string{"capabilities", "observe", "reconcile"}) {
		t.Fatalf("backend calls = %v", backend.calls)
	}
}
