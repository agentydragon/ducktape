package controller

import (
	"testing"

	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/environmentapi"
	corev1 "k8s.io/api/core/v1"
	kubevirtv1 "kubevirt.io/api/core/v1"
)

func TestReplacementRequiresStorageCheck(t *testing.T) {
	t.Parallel()
	environment := &environmentapi.Environment{}
	uid := "sealed"
	environment.Status.QuiescedIncarnation = &uid
	pod := &corev1.Pod{}
	pod.UID = "sealed"
	w := workload{pod: pod}
	gate := layoutMismatch("changed disk")
	if got := decideWorkload(environment, w, true, gate, nil, false); got.action != keepWorkload || got.status != gate || got.checkWorkspace {
		t.Fatalf("blocked replacement must leave the Pod intact: %+v", got)
	}
	if got := decideWorkload(environment, w, true, nil, testTemplate("worker"), false); got.action != replaceIncarnation || !got.checkWorkspace {
		t.Fatalf("replacement skipped workspace validation: %+v", got)
	}
	pod.UID = "new"
	if got := decideWorkload(environment, w, true, nil, nil, false); got.action != keepWorkload || got.status != nil || got.checkWorkspace {
		t.Fatalf("old seal affected a new incarnation: %+v", got)
	}
}

func TestPodTransitionWaitsForVMIAndPreservesDisks(t *testing.T) {
	t.Parallel()
	environment := &environmentapi.Environment{}
	w := workload{vm: &kubevirtv1.VirtualMachine{Spec: *testVMTemplate("guest").Spec.VM}, vmi: &kubevirtv1.VirtualMachineInstance{}}
	if got := decideWorkload(environment, w, true, nil, nil, true); got.action != keepWorkload || got.checkWorkspace {
		t.Fatalf("stopping VMI must finish first: %+v", got)
	}
	w.vmi = nil
	got := decideWorkload(environment, w, true, nil, testTemplate("worker"), true)
	if got.action != keepWorkload || got.status == nil || got.status.reason != "VolumeLayoutMismatch" {
		t.Fatalf("transition would discard VM disks: %+v", got)
	}
}
