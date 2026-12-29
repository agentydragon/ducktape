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
	if got := decideWorkload(environment, w, true, gate, false); got.action != keepWorkload || got.status != gate || got.checkWorkspace {
		t.Fatalf("blocked replacement must leave the Pod intact: %+v", got)
	}
	if got := decideWorkload(environment, w, true, nil, false); got.action != replaceIncarnation || !got.checkWorkspace {
		t.Fatalf("replacement skipped workspace validation: %+v", got)
	}
	pod.UID = "new"
	if got := decideWorkload(environment, w, true, nil, false); got.action != keepWorkload || got.status != nil || got.checkWorkspace {
		t.Fatalf("old seal affected a new incarnation: %+v", got)
	}
}

func TestStartWaitsForTheStoppingVMI(t *testing.T) {
	t.Parallel()
	environment := &environmentapi.Environment{Spec: environmentapi.EnvironmentSpec{Backend: &environmentapi.Backend{KubernetesVM: &environmentapi.KubernetesVM{}}}}
	w := workload{vm: &kubevirtv1.VirtualMachine{}, vmi: &kubevirtv1.VirtualMachineInstance{}}
	if got := decideWorkload(environment, w, true, nil, true); got.action != keepWorkload || got.checkWorkspace {
		t.Fatalf("stopping VMI must finish first: %+v", got)
	}
	w.vmi = nil
	if got := decideWorkload(environment, w, true, nil, true); got.action != launchVM || !got.checkWorkspace {
		t.Fatalf("start after the VMI went: %+v", got)
	}
}
