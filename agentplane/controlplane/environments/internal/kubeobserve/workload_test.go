package kubeobserve

import (
	"testing"

	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/internal/compute"

	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/client/reference"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/sandboxapi"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/testing/testscheme"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	kubevirtv1 "kubevirt.io/api/core/v1"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
)

func TestReadDuringVMTeardown(t *testing.T) {
	sb := &sandboxapi.Sandbox{ObjectMeta: metav1.ObjectMeta{Namespace: "test", Name: "worker", UID: "current"}}
	vm := &kubevirtv1.VirtualMachine{ObjectMeta: metav1.ObjectMeta{Namespace: sb.Namespace, Name: sb.Name, UID: "gone"}}
	vmi := &kubevirtv1.VirtualMachineInstance{ObjectMeta: metav1.ObjectMeta{
		Namespace: sb.Namespace, Name: sb.Name, UID: "instance",
		OwnerReferences: []metav1.OwnerReference{*metav1.NewControllerRef(vm, kubevirtv1.GroupVersion.WithKind("VirtualMachine"))},
	}}
	launcher := func(name string) *corev1.Pod {
		return &corev1.Pod{ObjectMeta: metav1.ObjectMeta{
			Namespace: sb.Namespace, Name: name, Labels: map[string]string{reference.SandboxLabel: sb.Name},
			OwnerReferences: []metav1.OwnerReference{*metav1.NewControllerRef(vmi, kubevirtv1.GroupVersion.WithKind("VirtualMachineInstance"))},
		}}
	}
	foreign := &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Namespace: sb.Namespace, Name: sb.Name, Labels: map[string]string{reference.SandboxUIDLabel: "previous"}}}
	second := launcher("second")
	kube := fake.NewClientBuilder().WithScheme(testscheme.New(t)).WithObjects(vmi, foreign, launcher("first"), second).Build()
	w, err := Read(t.Context(), kube, sb, true)
	if err != nil || w.VM != nil || w.VMI == nil || w.VMI.UID != vmi.UID || w.Pod != nil || w.Launcher != nil {
		t.Fatalf("ambiguous launchers: %+v, %v", w, err)
	}
	if err := kube.Delete(t.Context(), second); err != nil {
		t.Fatal(err)
	}
	w, err = Read(t.Context(), kube, sb, true)
	if err != nil || w.Launcher == nil || w.Launcher.Name != "first" {
		t.Fatalf("remaining launcher: %+v, %v", w, err)
	}
}

func TestCandidateRequiresLiveIncarnation(t *testing.T) {
	a := compute.Assignment{EnvironmentUID: "env", Installation: "local"}
	pod := &corev1.Pod{ObjectMeta: metav1.ObjectMeta{UID: "pod", Labels: map[string]string{sandboxapi.EnvironmentRuntimeCredentialMetadataKey: "credential"}}, Status: corev1.PodStatus{Phase: corev1.PodRunning, PodIP: "10.0.0.1"}}
	w := Workload{Pod: pod}
	if got := w.State(a); got.Candidate == nil || got.Workload.IncarnationUID != "pod" {
		t.Fatal(got)
	}
	pod.Annotations = map[string]string{sandboxapi.FirecrackerRunningAnnotation: "false"}
	if got := w.State(a); got.Candidate != nil || got.Phase != compute.RecoveryRequired {
		t.Fatalf("checkpoint intent observation = %+v; want recovery required and no route", got)
	}
	vm := &kubevirtv1.VirtualMachine{ObjectMeta: metav1.ObjectMeta{UID: "replacement"}}
	w = Workload{VM: vm, VMI: &kubevirtv1.VirtualMachineInstance{}, Launcher: pod}
	if got := w.State(a); got.Phase != compute.Unknown || got.Candidate != nil {
		t.Fatal(got)
	}
}

func TestVMCandidateUsesInstanceCredentialAndLauncherAddress(t *testing.T) {
	vm := &kubevirtv1.VirtualMachine{ObjectMeta: metav1.ObjectMeta{UID: "vm"}}
	vmi := &kubevirtv1.VirtualMachineInstance{ObjectMeta: metav1.ObjectMeta{
		UID: "vmi", Labels: map[string]string{sandboxapi.EnvironmentRuntimeCredentialMetadataKey: "guest"},
		OwnerReferences: []metav1.OwnerReference{*metav1.NewControllerRef(vm, kubevirtv1.GroupVersion.WithKind("VirtualMachine"))},
	}}
	launcher := &corev1.Pod{ObjectMeta: metav1.ObjectMeta{
		UID: "launcher", OwnerReferences: []metav1.OwnerReference{*metav1.NewControllerRef(vmi, kubevirtv1.GroupVersion.WithKind("VirtualMachineInstance"))},
	}, Status: corev1.PodStatus{Phase: corev1.PodRunning, PodIP: "10.0.0.2"}}
	w := Workload{VM: vm, VMI: vmi, Launcher: launcher}
	a := compute.Assignment{EnvironmentUID: "env", Installation: "local"}
	s := w.State(a)
	if s.Workload.ResourceUID != "vm" || s.Workload.IncarnationUID != "launcher" || s.Candidate == nil || s.Candidate.CredentialID != "guest" || s.Candidate.Address != "10.0.0.2" {
		t.Fatal(s)
	}
	w.VM = nil
	if got := w.State(a); got.Candidate != nil || got.Phase != compute.Stopping {
		t.Fatal(got)
	}
}
