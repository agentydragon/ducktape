package view

import (
	"testing"

	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/api/environmentpb"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/client/observedstate"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/environmentapi"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

const namespace = "test-environments"

func testEnvironment(name string, mode environmentapi.OperatingMode) *environmentapi.Environment {
	return &environmentapi.Environment{
		Namespace: namespace, Name: name, UID: "environment-uid",
		Status: environmentapi.EnvironmentStatus{OperatingMode: mode},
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

func TestViewProjectsOptionalIdentityUID(t *testing.T) {
	resource := testEnvironment("worker", environmentapi.OperatingModeRunning)
	withoutIdentity, err := View(resource, nil)
	if err != nil {
		t.Fatal(err)
	}
	if withoutIdentity.IdentityUid != nil {
		t.Fatalf("identity UID without spec.identity = %q; want absent", withoutIdentity.GetIdentityUid())
	}

	resource.Spec.Identity = &environmentapi.IdentityRef{UID: "visual-agent-uid"}
	withIdentity, err := View(resource, nil)
	if err != nil {
		t.Fatal(err)
	}
	if withIdentity.IdentityUid == nil || withIdentity.GetIdentityUid() != "visual-agent-uid" {
		t.Fatalf("identity UID = %v; want visual-agent-uid", withIdentity.IdentityUid)
	}
}

func TestEnvironmentPodViewPreservesOwnerReferences(t *testing.T) {
	controller := true
	pod := &corev1.Pod{ObjectMeta: metav1.ObjectMeta{OwnerReferences: []metav1.OwnerReference{
		{APIVersion: "v1", Kind: "Environment", Name: "worker", UID: "environment-uid", Controller: &controller},
		{APIVersion: "batch/v1", Kind: "Job", Name: "cleanup", UID: "job-uid"},
	}}}
	view, err := environmentPodView(pod)
	if err != nil {
		t.Fatal(err)
	}
	owners := view.GetOwnerReferences()
	if len(owners) != 2 || owners[0].GetApiVersion() != "v1" || owners[0].GetKind() != "Environment" ||
		owners[0].GetName() != "worker" || owners[0].GetUid() != "environment-uid" || !owners[0].GetController() ||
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

func TestObservedStateProjectsControllerFactsWithoutALivePod(t *testing.T) {
	resource := testEnvironment("worker", environmentapi.OperatingModeSuspended)
	before, err := View(resource, nil)
	if err != nil {
		t.Fatal(err)
	}
	if s := before.ObservedState; s.SuspendedAtWakeGeneration != nil || s.RunnerCredentialKind != nil || s.QuiescedIncarnationUid != nil || s.WorkspaceBinding != nil || len(s.Conditions) != 0 {
		t.Fatalf("unexpected facts before binding: %v", s)
	}
	now := metav1.Now()
	const generation int64 = 1<<54 + 1
	uid := "pod-uid"
	resource.Status.SuspendedAtWakeGeneration = new(int64)
	resource.Status.QuiescedIncarnation = &uid
	resource.Status.RunnerCredential = &environmentapi.RunnerCredential{Kind: environmentapi.RunnerCredentialKindVM}
	workspace := &environmentapi.WorkspaceBinding{Name: "claim", UID: "claim-uid"}
	workspace.Layout.Type = "BlockFilesystem"
	workspace.Layout.Filesystem = "ext4"
	resource.Status.Volumes = &environmentapi.EnvironmentVolumes{Workspace: workspace}
	resource.Status.Conditions = []metav1.Condition{
		{Type: "Ready", Status: metav1.ConditionUnknown, Reason: "Waiting", Message: "no heartbeat", ObservedGeneration: generation, LastTransitionTime: now},
		{Type: "Quiesced", Status: metav1.ConditionTrue},
	}
	snapshot, err := View(resource, nil)
	if err != nil {
		t.Fatal(err)
	}
	s := snapshot.ObservedState
	if snapshot.GetKubernetesDiagnostics().GetPod() != nil || s.SuspendedAtWakeGeneration == nil || s.GetSuspendedAtWakeGeneration() != 0 || s.GetQuiescedIncarnationUid() != uid || s.GetRunnerCredentialKind() != "VM" {
		t.Fatalf("suspension facts = %v", s)
	}
	if w := s.WorkspaceBinding; w.GetName() != "claim" || w.GetUid() != "claim-uid" || w.GetLayoutType() != "BlockFilesystem" || w.GetFilesystem() != "ext4" {
		t.Fatalf("workspace = %v", w)
	}
	if len(s.Conditions) != 2 || s.Conditions[1].LastTransitionTime != nil {
		t.Fatalf("conditions = %v", s.Conditions)
	}
	if c := s.Conditions[0]; c.Type != "Ready" || c.Status != "Unknown" || c.Reason != "Waiting" || c.Message != "no heartbeat" || c.ObservedGeneration != generation || !c.LastTransitionTime.AsTime().Equal(now.Time) {
		t.Fatalf("condition = %v", c)
	}
}
