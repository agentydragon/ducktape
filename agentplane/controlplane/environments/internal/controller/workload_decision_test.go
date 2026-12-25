package sandboxcontroller

import (
	"testing"

	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/sandboxapi"
	corev1 "k8s.io/api/core/v1"
	kubevirtv1 "kubevirt.io/api/core/v1"
)

func TestReplacementRequiresStorageCheck(t *testing.T) {
	t.Parallel()
	sb := &sandboxapi.Sandbox{}
	uid := "sealed"
	sb.Status.QuiescedIncarnation = &uid
	pod := &corev1.Pod{}
	pod.UID = "sealed"
	w := workload{pod: pod}
	gate := layoutMismatch("changed disk")
	if got := decideWorkload(sb, w, true, gate, nil, false); got.action != keepWorkload || got.status != gate || got.checkWorkspace {
		t.Fatalf("blocked replacement must leave the Pod intact: %+v", got)
	}
	if got := decideWorkload(sb, w, true, nil, testTemplate("worker"), false); got.action != replaceIncarnation || !got.checkWorkspace {
		t.Fatalf("replacement skipped workspace validation: %+v", got)
	}
	pod.UID = "new"
	if got := decideWorkload(sb, w, true, nil, nil, false); got.action != keepWorkload || got.status != nil || got.checkWorkspace {
		t.Fatalf("old seal affected a new incarnation: %+v", got)
	}
}

func TestMissingLauncherPrecedesStartGate(t *testing.T) {
	t.Parallel()
	sb := &sandboxapi.Sandbox{}
	sb.Status.RunnerCredential = &sandboxapi.RunnerCredential{PodUID: "gone"}
	gate := &unready{reason: "RunnerCredentialMissing"}
	if got := decideWorkload(sb, workload{}, true, gate, nil, false); got.action != loadTemplate {
		t.Fatalf("lost launcher requires template inspection: %+v", got)
	}
	got := decideWorkload(sb, workload{}, true, gate, firecrackerTemplate(), false)
	if got.action != keepWorkload || got.checkWorkspace || got.status == nil || got.status.reason != "FirecrackerLauncherLost" {
		t.Fatalf("lost checkpoint must block cold boot: %+v", got)
	}
}

func TestPodTransitionWaitsForVMIAndPreservesDisks(t *testing.T) {
	t.Parallel()
	sb := &sandboxapi.Sandbox{}
	w := workload{vm: &kubevirtv1.VirtualMachine{Spec: *testVMTemplate("guest").Spec.VM}, vmi: &kubevirtv1.VirtualMachineInstance{}}
	if got := decideWorkload(sb, w, true, nil, nil, true); got.action != keepWorkload || got.checkWorkspace {
		t.Fatalf("stopping VMI must finish first: %+v", got)
	}
	w.vmi = nil
	got := decideWorkload(sb, w, true, nil, testTemplate("worker"), true)
	if got.action != keepWorkload || got.status == nil || got.status.reason != "VolumeLayoutMismatch" {
		t.Fatalf("transition would discard VM disks: %+v", got)
	}
}
