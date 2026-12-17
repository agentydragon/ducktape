package compute

import (
	"errors"
	"testing"

	"github.com/agentydragon/ducktape/agentplane/environments/workloadtype"
)

func TestRequirementsValidateContinuityAndStorageBeforeEffects(t *testing.T) {
	caps := Capabilities{
		Managed:        true,
		StorageLayouts: []string{"DirectoryTree"},
	}
	for name, requirement := range map[string]Requirements{
		"cold restart with volume": {Control: ControlManaged, NeedsStorage: true, StorageLayout: "DirectoryTree"},
		"no continuity":            {Control: ControlManaged},
	} {
		t.Run(name, func(t *testing.T) {
			if err := requirement.Validate(&caps); err != nil {
				t.Fatal(err)
			}
		})
	}
	for name, requirement := range map[string]Requirements{
		"checkpoint":     {Control: ControlManaged, Continuity: Continuity{LiveProcesses: true}},
		"unknown layout": {Control: ControlManaged, NeedsStorage: true, StorageLayout: "BlockDevice"},
		"missing layout": {Control: ControlManaged, NeedsStorage: true},
	} {
		t.Run(name, func(t *testing.T) {
			if err := requirement.Validate(&caps); !errors.Is(err, ErrUnsupportedLifecycle) && !errors.Is(err, ErrComputeUnavailable) {
				t.Fatalf("Validate() = %v, want capability rejection", err)
			}
		})
	}
	if err := (Requirements{Control: ControlManaged}).Validate(nil); !errors.Is(err, ErrComputeUnavailable) {
		t.Fatalf("missing backend = %v, want unavailable", err)
	}
}

func TestEnrolledOnlyRequiresNoComputeOrStorage(t *testing.T) {
	requirements := Requirements{Control: ControlEnrolledOnly}
	if err := requirements.Validate(nil); err != nil {
		t.Fatalf("enrolled-only without a provider = %v", err)
	}
	for _, incompatible := range []Requirements{
		{Control: ControlEnrolledOnly, WorkloadType: workloadtype.Pod},
		{Control: ControlEnrolledOnly, Continuity: Continuity{WritableFilesystem: true}},
		{Control: ControlEnrolledOnly, NeedsStorage: true, StorageLayout: "DirectoryTree"},
	} {
		if err := incompatible.Validate(nil); !errors.Is(err, ErrUnsupportedLifecycle) {
			t.Fatalf("incompatible enrolled-only requirements = %v", err)
		}
	}
}

func TestFilesystemAndProcessContinuityAreIndependent(t *testing.T) {
	fs := Continuity{WritableFilesystem: true}
	processes := Continuity{LiveProcesses: true}
	both := Continuity{WritableFilesystem: true, LiveProcesses: true}
	for _, tt := range []struct {
		offer, request Continuity
		allowed        bool
	}{
		{fs, fs, true}, {processes, processes, true}, {fs, processes, false}, {processes, fs, false}, {fs, both, false}, {both, both, true},
	} {
		err := (Requirements{Control: ControlManaged, Continuity: tt.request}).Validate(&Capabilities{Managed: true, Continuity: tt.offer})
		if (err == nil) != tt.allowed {
			t.Errorf("offer %+v, request %+v: %v", tt.offer, tt.request, err)
		}
	}
}

func TestProfileWorkloadTypeAndReadinessAreValidated(t *testing.T) {
	request := Requirements{Control: ControlManaged, WorkloadType: workloadtype.Firecracker}
	capabilities := Capabilities{Managed: true, WorkloadType: workloadtype.Pod}
	if err := request.Validate(&capabilities); !errors.Is(err, ErrUnsupportedLifecycle) {
		t.Fatalf("mismatched profile type = %v, want unsupported lifecycle", err)
	}
	capabilities.WorkloadType = workloadtype.Firecracker
	capabilities.UnavailableReason = "KubeVirtMissing"
	capabilities.UnavailableMessage = "KubeVirt VM and VMI APIs are not served"
	err := request.Validate(&capabilities)
	var unavailable *WorkloadTypeUnavailableError
	if !errors.As(err, &unavailable) || !errors.Is(err, ErrWorkloadTypeUnavailable) || unavailable.Reason != "KubeVirtMissing" {
		t.Fatalf("unavailable profile = %v, want KubeVirtMissing", err)
	}
}
