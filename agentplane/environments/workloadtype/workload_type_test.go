package workloadtype

import "testing"

func TestPolicyKeepsRecoveryTypesWhileRestrictingPlacements(t *testing.T) {
	policy := Policy{
		Managed: []Type{Pod, KubeVirtVM, Firecracker},
		Enabled: []Type{Pod, Firecracker},
		Readiness: map[Type]Readiness{
			KubeVirtVM: {Available: true},
		},
	}
	if err := policy.Validate(); err != nil {
		t.Fatal(err)
	}
	if err := policy.CheckPlacement(KubeVirtVM); err == nil {
		t.Fatal("a retained recovery type accepted a new placement")
	} else if placement, ok := err.(*PlacementError); !ok || placement.Reason != "WorkloadTypeDisabled" {
		t.Fatalf("placement error = %v, want WorkloadTypeDisabled", err)
	}
	if readiness := policy.TypeReadiness(KubeVirtVM); !readiness.Available {
		t.Fatalf("disabled placement must remain available for recovery: %+v", readiness)
	}
}

func TestPolicySeparatesEnablementFromPrerequisiteReadiness(t *testing.T) {
	policy := Policy{
		Managed: []Type{Pod, KubeVirtVM},
		Enabled: []Type{Pod, KubeVirtVM},
		Readiness: map[Type]Readiness{
			KubeVirtVM: {Reason: "KubeVirtMissing", Message: "VM and VMI APIs are absent"},
		},
	}
	if err := policy.Validate(); err != nil {
		t.Fatal(err)
	}
	if !policy.Enables(KubeVirtVM) {
		t.Fatal("missing prerequisites changed configured enablement")
	}
	err := policy.CheckPlacement(KubeVirtVM)
	placement, ok := err.(*PlacementError)
	if !ok || placement.Reason != "KubeVirtMissing" {
		t.Fatalf("placement error = %v, want KubeVirtMissing", err)
	}
}

func TestPolicyRequiresPodAndRejectsUnmanagedEnablement(t *testing.T) {
	for _, policy := range []Policy{
		{Managed: []Type{KubeVirtVM}, Enabled: []Type{KubeVirtVM}},
		{Managed: []Type{Pod}, Enabled: []Type{Pod, KubeVirtVM}},
	} {
		if err := policy.Validate(); err == nil {
			t.Fatalf("accepted invalid policy: %+v", policy)
		}
	}
}
