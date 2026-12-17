package sandboxcontroller

import (
	"context"
	"testing"

	"github.com/agentydragon/ducktape/agentplane/environments/internal/compute"
	"github.com/agentydragon/ducktape/agentplane/environments/templatespec"
	"github.com/agentydragon/ducktape/agentplane/environments/workloadtype"
	sandboxapi "github.com/agentydragon/ducktape/agentplane/sandboxes/api"
	kubevirtv1 "kubevirt.io/api/core/v1"
)

func TestControllerComputeCapabilitiesUseProfileTypeAndReadiness(t *testing.T) {
	vm := testTemplate("vm:v1")
	vm.Spec.Pod = nil
	vm.Spec.VM = &kubevirtv1.VirtualMachineSpec{}
	policy := workloadtype.Policy{
		Managed: []workloadtype.Type{workloadtype.Pod, workloadtype.KubeVirtVM},
		Enabled: []workloadtype.Type{workloadtype.Pod},
		Readiness: map[workloadtype.Type]workloadtype.Readiness{
			workloadtype.KubeVirtVM: {Available: true},
		},
	}
	reconciler := &Reconciler{Templates: testTemplates{vm.Name: *vm}, Kube: KubernetesBackend{workloads: policy}}
	sandbox := &sandboxapi.Sandbox{Spec: sandboxapi.SandboxSpec{TemplateUID: vm.UID.String()}}
	adapter := &controllerCompute{reconciler: reconciler, sandbox: sandbox}
	profile := compute.ProfileRevision{UID: vm.UID.String(), Revision: vm.UID.String()}

	capabilities, err := adapter.Capabilities(context.Background(), profile)
	if err != nil || capabilities.WorkloadType != workloadtype.KubeVirtVM || capabilities.UnavailableReason != "" {
		t.Fatalf("disabled-but-managed VM profile capabilities = %+v, %v", capabilities, err)
	}
	policy.Readiness[workloadtype.KubeVirtVM] = workloadtype.Readiness{
		Reason: "KubeVirtMissing", Message: "KubeVirt VM and VMI APIs are not served",
	}
	reconciler.Kube.workloads = policy
	adapter.capability = nil
	capabilities, err = adapter.Capabilities(context.Background(), profile)
	if err != nil || capabilities.WorkloadType != workloadtype.KubeVirtVM || capabilities.UnavailableReason != "KubeVirtMissing" {
		t.Fatalf("enabled-but-unavailable VM profile capabilities = %+v, %v", capabilities, err)
	}
}

func TestControllerComputeFirecrackerCapabilitiesAreProfileSpecific(t *testing.T) {
	template := firecrackerTemplate()
	policy := workloadtype.Policy{
		Managed: []workloadtype.Type{workloadtype.Pod, workloadtype.Firecracker},
		Enabled: []workloadtype.Type{workloadtype.Pod, workloadtype.Firecracker},
	}
	reconciler := &Reconciler{
		Templates: testTemplates{template.Name: *template},
		Kube:      KubernetesBackend{workloads: policy},
	}
	sandbox := &sandboxapi.Sandbox{Spec: sandboxapi.SandboxSpec{TemplateUID: template.UID.String()}}
	capabilities, err := (&controllerCompute{reconciler: reconciler, sandbox: sandbox}).Capabilities(
		context.Background(), compute.ProfileRevision{UID: template.UID.String(), Revision: template.UID.String()},
	)
	if err != nil {
		t.Fatal(err)
	}
	if capabilities.WorkloadType != workloadtype.Firecracker ||
		capabilities.Continuity != (compute.Continuity{WritableFilesystem: true, LiveProcesses: true}) {
		t.Fatalf("Firecracker profile capabilities = %+v", capabilities)
	}
	wantLayouts := []string{string(templatespec.RawDiskImage)}
	if len(capabilities.StorageLayouts) != len(wantLayouts) || capabilities.StorageLayouts[0] != wantLayouts[0] {
		t.Fatalf("Firecracker profile storage layouts = %v, want %v", capabilities.StorageLayouts, wantLayouts)
	}
}
