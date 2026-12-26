package runtimeproxy

import (
	"testing"

	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/client/reference"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/internal/recordstore"
	recordstoretesting "github.com/agentydragon/ducktape/agentplane/controlplane/environments/internal/recordstore/testing"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/internal/sandboxreader"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/sandboxapi"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/testing/testscheme"
	"github.com/agentydragon/ducktape/agentplane/identity/credentials/workloadid"
	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	kubevirtv1 "kubevirt.io/api/core/v1"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
)

func TestVMRuntimeRequiresCurrentLauncherVMIAndSandboxOwnerChain(t *testing.T) {
	for _, mode := range []peertls.SecurityMode{peertls.MutualTLS, peertls.Insecure} {
		t.Run(string(mode), func(t *testing.T) {
			testVMRuntimeOwnership(t, mode)
		})
	}
}

func testVMRuntimeOwnership(t *testing.T, mode peertls.SecurityMode) {
	t.Helper()
	for name, change := range map[string]func(*sandboxapi.Sandbox, *corev1.Pod, *kubevirtv1.VirtualMachineInstance, *kubevirtv1.VirtualMachine){
		"current": func(*sandboxapi.Sandbox, *corev1.Pod, *kubevirtv1.VirtualMachineInstance, *kubevirtv1.VirtualMachine) {
		},
		"replaced launcher": func(s *sandboxapi.Sandbox, _ *corev1.Pod, _ *kubevirtv1.VirtualMachineInstance, _ *kubevirtv1.VirtualMachine) {
			s.Status.Incarnation.UID = "old-launcher-uid"
		},
		"replaced VMI": func(_ *sandboxapi.Sandbox, _ *corev1.Pod, vmi *kubevirtv1.VirtualMachineInstance, _ *kubevirtv1.VirtualMachine) {
			vmi.UID = "replacement-vmi-uid"
		},
		"replaced VM": func(_ *sandboxapi.Sandbox, _ *corev1.Pod, _ *kubevirtv1.VirtualMachineInstance, vm *kubevirtv1.VirtualMachine) {
			vm.UID = "replacement-vm-uid"
		},
		"foreign Sandbox": func(_ *sandboxapi.Sandbox, _ *corev1.Pod, _ *kubevirtv1.VirtualMachineInstance, vm *kubevirtv1.VirtualMachine) {
			vm.Labels[reference.SandboxUIDLabel] = "other-sandbox-uid"
		},
		"foreign VM group": func(_ *sandboxapi.Sandbox, _ *corev1.Pod, vmi *kubevirtv1.VirtualMachineInstance, _ *kubevirtv1.VirtualMachine) {
			vmi.OwnerReferences[0].APIVersion = "other.example/v1"
		},
		"missing credential": func(_ *sandboxapi.Sandbox, _ *corev1.Pod, vmi *kubevirtv1.VirtualMachineInstance, _ *kubevirtv1.VirtualMachine) {
			delete(vmi.Labels, sandboxapi.EnvironmentRuntimeCredentialMetadataKey)
		},
		"stale credential": func(_ *sandboxapi.Sandbox, _ *corev1.Pod, vmi *kubevirtv1.VirtualMachineInstance, _ *kubevirtv1.VirtualMachine) {
			vmi.Labels[sandboxapi.EnvironmentRuntimeCredentialMetadataKey] = "new-credential"
		},
	} {
		t.Run(name, func(t *testing.T) {
			sandbox := &sandboxapi.Sandbox{
				ObjectMeta: metav1.ObjectMeta{Name: "runner", Namespace: "test-vm", UID: "00000000-0000-4000-8000-00000000000d"},
				Status:     sandboxapi.SandboxStatus{Incarnation: &sandboxapi.Incarnation{Name: "launcher", UID: "launcher-uid"}},
			}
			vm := &kubevirtv1.VirtualMachine{ObjectMeta: metav1.ObjectMeta{
				Name: sandbox.Name, Namespace: sandbox.Namespace, UID: "vm-uid",
				Labels: map[string]string{reference.SandboxLabel: sandbox.Name, reference.SandboxUIDLabel: string(sandbox.UID)},
			}}
			vmi := &kubevirtv1.VirtualMachineInstance{ObjectMeta: metav1.ObjectMeta{
				Name: sandbox.Name, Namespace: sandbox.Namespace, UID: "vmi-uid",
				OwnerReferences: []metav1.OwnerReference{*metav1.NewControllerRef(vm, kubevirtv1.VirtualMachineGroupVersionKind)},
				Labels:          map[string]string{reference.SandboxLabel: sandbox.Name, sandboxapi.EnvironmentRuntimeCredentialMetadataKey: "current-credential"},
			}}
			pod := &corev1.Pod{
				ObjectMeta: metav1.ObjectMeta{
					Name: "launcher", Namespace: sandbox.Namespace, UID: "launcher-uid",
					OwnerReferences: []metav1.OwnerReference{*metav1.NewControllerRef(vmi, kubevirtv1.VirtualMachineInstanceGroupVersionKind)},
					Labels:          map[string]string{reference.SandboxLabel: sandbox.Name, sandboxapi.EnvironmentRuntimeCredentialMetadataKey: "untrusted-launcher-label"},
				},
				Spec:   corev1.PodSpec{ServiceAccountName: "default"},
				Status: corev1.PodStatus{Phase: corev1.PodRunning, PodIP: "192.0.2.90", Conditions: []corev1.PodCondition{{Type: corev1.PodReady, Status: corev1.ConditionTrue}}},
			}
			change(sandbox, pod, vmi, vm)
			rows, db := recordstoretesting.Listening(t)
			recordstoretesting.Record(t, db, sandbox)
			g := &Server{
				config:  Config{Namespace: sandbox.Namespace, RunnerSecurity: peertls.Security{Mode: mode}},
				objects: recordstore.Reader{Store: rows, Objects: fake.NewClientBuilder().WithScheme(testscheme.New(t)).WithObjects(vmi, vm, pod).Build()},
			}
			uri, err := workloadid.ID{Namespace: sandbox.Namespace, Name: sandbox.Name, CredentialID: "current-credential"}.URI()
			if err != nil {
				t.Fatal(err)
			}
			if mode == peertls.Insecure {
				uri = ""
			}
			err = g.validateRuntimeDestination(t.Context(), runtimeDestination{
				identity: &sandboxreader.Identity{Namespace: sandbox.Namespace, Name: sandbox.Name, Uid: string(sandbox.UID)},
				podUID:   "launcher-uid", peerURI: uri,
			})
			if name != "current" && !(mode == peertls.Insecure && (name == "stale credential" || name == "missing credential")) {
				if err == nil {
					t.Fatal("stale or foreign VM credential was accepted")
				}
				return
			}
			if err != nil {
				t.Fatalf("current VMI credential rejected: %v", err)
			}
		})
	}
}
