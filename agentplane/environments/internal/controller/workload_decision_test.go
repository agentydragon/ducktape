package sandboxcontroller

import (
	"testing"

	"github.com/agentydragon/ducktape/agentplane/environments/reference"
	sandboxapi "github.com/agentydragon/ducktape/agentplane/sandboxes/api"
	corev1 "k8s.io/api/core/v1"
	kubevirtv1 "kubevirt.io/api/core/v1"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
)

func TestReplacementRequiresStorageCheck(t *testing.T) {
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

func TestShadowFlagsStalePinsBeforeReplacement(t *testing.T) {
	sb := &sandboxapi.Sandbox{}
	sb.Name, sb.Namespace, sb.UID = "worker", "test", "owner"
	sb.Spec.Running = true
	pod := &corev1.Pod{}
	pod.Name, pod.Namespace, pod.UID = sb.Name, sb.Namespace, "live"
	pod.Labels = map[string]string{reference.SandboxUIDLabel: "owner"}
	reader := fake.NewClientBuilder().WithObjects(pod).Build()
	template := testTemplate("worker")
	sb.Spec.TemplateUID = template.UID.String()
	templates := testTemplates{template.Name: *template}
	check := func(want string) {
		t.Helper()
		got, err := ShadowWorkload(t.Context(), reader, templates, sb, false)
		if err != nil || got.Action != want {
			t.Fatalf("want %s, got %+v, %v", want, got, err)
		}
	}
	check("keep")
	sb.Status.Incarnation = &sandboxapi.Incarnation{UID: "previous"}
	check("review-incarnation")
	sb.Status.Incarnation.UID = "live"
	sealed := "live"
	sb.Status.QuiescedIncarnation = &sealed
	check("replace")
	sb.Status.Volumes = &sandboxapi.SandboxVolumes{State: &sandboxapi.StateBinding{Name: "missing", UID: "pin"}}
	if _, err := ShadowWorkload(t.Context(), reader, templates, sb, false); err == nil {
		t.Fatal("missing pinned PVC counted as a successful observation")
	}
}
