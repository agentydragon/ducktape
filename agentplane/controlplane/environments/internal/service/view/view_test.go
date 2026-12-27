package view

import (
	"testing"

	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/api/environmentpb"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/client/observedstate"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/environmentapi"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

const namespace = "test-sandboxes"

func testEnvironment(name string, mode environmentapi.OperatingMode) *environmentapi.Environment {
	return &environmentapi.Environment{
		ObjectMeta: metav1.ObjectMeta{Namespace: namespace, Name: name, UID: "sandbox-uid"},
		Status:     environmentapi.EnvironmentStatus{OperatingMode: mode},
	}
}

func TestEnvironmentPodViewIncludesEmptyStatus(t *testing.T) {
	resource := testEnvironment("empty", environmentapi.OperatingModeRunning)
	resource.Status.Incarnation = &environmentapi.Incarnation{Name: "empty", UID: "pod-uid"}
	snapshot, err := View(resource, &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: "empty", Namespace: namespace, UID: "pod-uid"}})
	if err != nil {
		t.Fatal(err)
	}
	if snapshot.GetKubernetesDiagnostics().GetPod().GetStatus() == nil {
		t.Fatal("empty Kubernetes Pod status lost its Struct presence")
	}
}

func TestViewProjectsOptionalIdentityName(t *testing.T) {
	resource := testEnvironment("worker", environmentapi.OperatingModeRunning)
	withoutIdentity, err := View(resource, nil)
	if err != nil {
		t.Fatal(err)
	}
	if withoutIdentity.IdentityName != nil {
		t.Fatalf("identity name without spec.identity = %q; want absent", withoutIdentity.GetIdentityName())
	}

	resource.Spec.Identity = &environmentapi.IdentityRef{Name: "visual-agent"}
	withIdentity, err := View(resource, nil)
	if err != nil {
		t.Fatal(err)
	}
	if withIdentity.IdentityName == nil || withIdentity.GetIdentityName() != "visual-agent" {
		t.Fatalf("identity name = %v; want visual-agent", withIdentity.IdentityName)
	}
}

func TestEnvironmentPodViewPreservesOwnerReferences(t *testing.T) {
	controller := true
	pod := &corev1.Pod{ObjectMeta: metav1.ObjectMeta{OwnerReferences: []metav1.OwnerReference{
		{APIVersion: "v1", Kind: "Sandbox", Name: "worker", UID: "sandbox-uid", Controller: &controller},
		{APIVersion: "batch/v1", Kind: "Job", Name: "cleanup", UID: "job-uid"},
	}}}
	view, err := environmentPodView(pod)
	if err != nil {
		t.Fatal(err)
	}
	owners := view.GetOwnerReferences()
	if len(owners) != 2 || owners[0].GetApiVersion() != "v1" || owners[0].GetKind() != "Sandbox" ||
		owners[0].GetName() != "worker" || owners[0].GetUid() != "sandbox-uid" || !owners[0].GetController() ||
		owners[1].GetUid() != "job-uid" || owners[1].GetController() {
		t.Fatalf("Pod owner references = %v", owners)
	}
}

func TestViewUsesOnlyTheReportedPodIncarnation(t *testing.T) {
	resource := testEnvironment("worker", environmentapi.OperatingModeRunning)
	resource.Status.Incarnation = &environmentapi.Incarnation{Name: "worker", UID: "current-pod"}
	current := &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Name: "worker", Namespace: namespace, UID: "current-pod"}}
	stale := current.DeepCopy()
	stale.UID = "stale-pod"

	view, err := View(resource, current)
	if err != nil || view.GetKubernetesDiagnostics().GetPod() == nil || view.GetKubernetesDiagnostics().GetPod().GetUid() != "current-pod" {
		t.Fatalf("View(current Pod) = %#v, %v", view, err)
	}
	view, err = View(resource, stale)
	if err != nil || view.GetKubernetesDiagnostics().GetPod() != nil {
		t.Fatalf("View(stale Pod) = %#v, %v; stale incarnation must not be joined", view, err)
	}
}

func TestPhaseFollowsControllerModeIncarnationAndDeletionProgress(t *testing.T) {
	for _, test := range []struct {
		name       string
		mode       environmentapi.OperatingMode
		incarnated bool
		deleting   bool
		stopStage  observedstate.StopStage
		sealed     bool
		want       environmentpb.EnvironmentPhase
	}{
		{name: "awaiting controller", want: environmentpb.EnvironmentPhase_ENVIRONMENT_PHASE_UNSPECIFIED},
		{name: "creating", mode: environmentapi.OperatingModeRunning, want: environmentpb.EnvironmentPhase_ENVIRONMENT_PHASE_CREATING},
		{name: "running", mode: environmentapi.OperatingModeRunning, incarnated: true, want: environmentpb.EnvironmentPhase_ENVIRONMENT_PHASE_RUNNING},
		{name: "suspending", mode: environmentapi.OperatingModeSuspended, incarnated: true, want: environmentpb.EnvironmentPhase_ENVIRONMENT_PHASE_SUSPENDING},
		{name: "suspended", mode: environmentapi.OperatingModeSuspended, want: environmentpb.EnvironmentPhase_ENVIRONMENT_PHASE_SUSPENDED},
		{name: "RAM suspended with retained launcher", mode: environmentapi.OperatingModeSuspended, incarnated: true, stopStage: observedstate.StopStageStopped, want: environmentpb.EnvironmentPhase_ENVIRONMENT_PHASE_SUSPENDED},
		{name: "quiescing suspension", mode: environmentapi.OperatingModeSuspended, incarnated: true, stopStage: observedstate.StopStageQuiescing, want: environmentpb.EnvironmentPhase_ENVIRONMENT_PHASE_QUIESCING},
		{name: "quiescing deletion", deleting: true, want: environmentpb.EnvironmentPhase_ENVIRONMENT_PHASE_QUIESCING},
		{name: "sealed deletion", deleting: true, sealed: true, want: environmentpb.EnvironmentPhase_ENVIRONMENT_PHASE_TEARING_DOWN},
		{name: "deleting workload", deleting: true, stopStage: observedstate.StopStageDeleting, want: environmentpb.EnvironmentPhase_ENVIRONMENT_PHASE_TEARING_DOWN},
	} {
		t.Run(test.name, func(t *testing.T) {
			resource := testEnvironment("worker", test.mode)
			resource.Status.StopStage = test.stopStage
			if test.incarnated {
				resource.Status.Incarnation = &environmentapi.Incarnation{Name: "worker", UID: "pod-uid"}
			}
			if test.deleting {
				now := metav1.Now()
				resource.DeletionTimestamp = &now
			}
			if test.sealed {
				resource.Status.Conditions = []metav1.Condition{{Type: environmentapi.ConditionQuiesced, Status: metav1.ConditionTrue}}
			}
			descriptor, err := View(resource, nil)
			if err != nil || descriptor.GetObservedState().GetPhase() != test.want {
				t.Fatalf("phase = %v, %v; want %v", descriptor.GetObservedState().GetPhase(), err, test.want)
			}
		})
	}
}
