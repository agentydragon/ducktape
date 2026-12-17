package kubeobserve

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/environments/reference"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	kubevirtv1 "kubevirt.io/api/core/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
)

const (
	testNamespace = "managed"
	testName      = "env-a"
	testEnvUID    = "environment-uid"
)

func testReader(t *testing.T, objects ...client.Object) client.Reader {
	t.Helper()
	scheme := runtime.NewScheme()
	if err := corev1.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	if err := kubevirtv1.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	return fake.NewClientBuilder().WithScheme(scheme).WithObjects(objects...).Build()
}

func environmentLabels() map[string]string {
	return map[string]string{reference.SandboxLabel: testName, reference.SandboxUIDLabel: testEnvUID}
}

func TestObservePod(t *testing.T) {
	started := metav1.NewTime(time.Date(2026, 12, 17, 12, 0, 0, 0, time.UTC))
	containerStarted := metav1.NewTime(started.Add(time.Minute))
	finished := metav1.NewTime(containerStarted.Add(time.Second))
	containerRestart := corev1.ContainerRestartPolicyAlways
	pod := &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Namespace: testNamespace, Name: testName, UID: "pod-uid", Labels: environmentLabels()},
		Spec: corev1.PodSpec{
			Containers:     []corev1.Container{{Name: "runtime", Resources: corev1.ResourceRequirements{Limits: corev1.ResourceList{corev1.ResourceMemory: resource.MustParse("128Mi")}}}},
			InitContainers: []corev1.Container{{Name: "sidecar", RestartPolicy: &containerRestart, Resources: corev1.ResourceRequirements{Limits: corev1.ResourceList{corev1.ResourceMemory: resource.MustParse("64Mi")}}}},
		},
		Status: corev1.PodStatus{
			Phase: corev1.PodRunning, PodIP: "10.0.0.3", StartTime: &started,
			ContainerStatuses:     []corev1.ContainerStatus{{Name: "runtime", RestartCount: 1, State: corev1.ContainerState{Running: &corev1.ContainerStateRunning{StartedAt: containerStarted}}}},
			InitContainerStatuses: []corev1.ContainerStatus{{Name: "sidecar", State: corev1.ContainerState{Terminated: &corev1.ContainerStateTerminated{Reason: "Completed", ExitCode: 0, StartedAt: containerStarted, FinishedAt: finished}}}},
		},
	}
	got, err := ObserveWorkload(t.Context(), testReader(t, pod), testNamespace, testName, testEnvUID, false)
	if err != nil {
		t.Fatal(err)
	}
	if got.GetEnvironmentUid() != testEnvUID || got.GetPodUid() != "pod-uid" || !got.GetRunning() || got.GetTerminated() {
		t.Fatalf("identity/state = %v", got)
	}
	if got.GetEndpoint() != "10.0.0.3:9090" || got.GetRunStartedAt() == nil || !got.GetRunStartedAt().AsTime().Equal(started.Time) {
		t.Fatalf("endpoint/run start = %v / %v", got.GetEndpoint(), got.GetRunStartedAt())
	}
	if got.GetObservedAt() == nil || got.GetObservedAt().CheckValid() != nil {
		t.Fatalf("observed_at = %v", got.GetObservedAt())
	}
	if len(got.GetContainers()) != 2 {
		t.Fatalf("containers = %v, want app and restartable init containers", got.GetContainers())
	}
	runtimeContainer := got.GetContainers()[0]
	if runtimeContainer.GetName() != "runtime" || runtimeContainer.GetMemoryLimitBytes() != 128*1024*1024 ||
		!runtimeContainer.GetRunning() || runtimeContainer.GetRestartCount() != 1 || runtimeContainer.GetStartedAt() == nil ||
		!runtimeContainer.GetStartedAt().AsTime().Equal(containerStarted.Time) {
		t.Fatalf("runtime container = %v", runtimeContainer)
	}
	sidecar := got.GetContainers()[1]
	if !sidecar.GetTerminated() || sidecar.GetTerminationReason() != "Completed" || sidecar.GetFinishedAt() == nil ||
		got.GetTerminatedAt() == nil || !got.GetTerminatedAt().AsTime().Equal(finished.Time) {
		t.Fatalf("terminated sidecar = %v; workload termination time = %v", sidecar, got.GetTerminatedAt())
	}
}

func TestObservePodNotFoundAndOwnership(t *testing.T) {
	got, err := ObserveWorkload(t.Context(), testReader(t), testNamespace, testName, testEnvUID, false)
	if err != nil || got.GetEnvironmentUid() != testEnvUID || got.GetPodUid() != "" || got.GetRunning() || got.GetObservedAt() == nil {
		t.Fatalf("missing Pod = %v, %v", got, err)
	}
	foreign := &corev1.Pod{ObjectMeta: metav1.ObjectMeta{Namespace: testNamespace, Name: testName, UID: "foreign", Labels: map[string]string{
		reference.SandboxLabel: testName, reference.SandboxUIDLabel: "replaced-environment",
	}}}
	if got, err := ObserveWorkload(t.Context(), testReader(t, foreign), testNamespace, testName, testEnvUID, false); err == nil || got != nil {
		t.Fatalf("foreign Pod accepted: %v, %v", got, err)
	}
}

func TestObserveVMOwnershipChain(t *testing.T) {
	started := metav1.NewTime(time.Date(2026, 12, 17, 13, 0, 0, 0, time.UTC))
	vm := &kubevirtv1.VirtualMachine{ObjectMeta: metav1.ObjectMeta{Namespace: testNamespace, Name: testName, UID: "vm-uid", Labels: environmentLabels()}}
	vmi := &kubevirtv1.VirtualMachineInstance{
		ObjectMeta: metav1.ObjectMeta{Namespace: testNamespace, Name: testName, UID: "vmi-uid", Labels: environmentLabels(), OwnerReferences: []metav1.OwnerReference{*metav1.NewControllerRef(vm, kubevirtv1.VirtualMachineGroupVersionKind)}},
		Status:     kubevirtv1.VirtualMachineInstanceStatus{Phase: kubevirtv1.Running},
	}
	launcher := &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Namespace: testNamespace, Name: "launcher", UID: "launcher-uid", Labels: environmentLabels(), OwnerReferences: []metav1.OwnerReference{*metav1.NewControllerRef(vmi, kubevirtv1.VirtualMachineInstanceGroupVersionKind)}},
		Spec:       corev1.PodSpec{Containers: []corev1.Container{{Name: "virt-launcher", Resources: corev1.ResourceRequirements{Limits: corev1.ResourceList{corev1.ResourceMemory: resource.MustParse("1Gi")}}}}},
		Status:     corev1.PodStatus{Phase: corev1.PodRunning, PodIP: "10.0.0.5", StartTime: &started},
	}
	got, err := ObserveWorkload(t.Context(), testReader(t, vm, vmi, launcher), testNamespace, testName, testEnvUID, true)
	if err != nil {
		t.Fatal(err)
	}
	if got.GetVirtualMachineUid() != "vm-uid" || got.GetVirtualMachineInstanceUid() != "vmi-uid" || got.GetPodUid() != "launcher-uid" || !got.GetRunning() {
		t.Fatalf("VM identity/state = %v", got)
	}
	if got.GetEndpoint() != "10.0.0.5:9090" || got.GetRunStartedAt() == nil || !got.GetRunStartedAt().AsTime().Equal(started.Time) {
		t.Fatalf("VM endpoint/run start = %v / %v", got.GetEndpoint(), got.GetRunStartedAt())
	}

	staleVMI := vmi.DeepCopy()
	staleVMI.OwnerReferences[0].UID = "old-vm-uid"
	if got, err := ObserveWorkload(t.Context(), testReader(t, vm, staleVMI, launcher), testNamespace, testName, testEnvUID, true); err == nil || got != nil {
		t.Fatalf("stale VMI owner accepted: %v, %v", got, err)
	}

	staleLauncher := launcher.DeepCopy()
	staleLauncher.OwnerReferences[0].UID = "old-vmi-uid"
	if got, err := ObserveWorkload(t.Context(), testReader(t, vm, vmi, staleLauncher), testNamespace, testName, testEnvUID, true); err != nil || got.GetPodUid() != "" || got.GetRunning() {
		t.Fatalf("stale launcher was reported: %v, %v", got, err)
	}
}

type failingReader struct {
	client.Reader
	err error
}

func (r failingReader) Get(context.Context, client.ObjectKey, client.Object, ...client.GetOption) error {
	return r.err
}

func (r failingReader) List(context.Context, client.ObjectList, ...client.ListOption) error {
	return r.err
}

func TestObserveInputAndReadErrors(t *testing.T) {
	for _, tc := range []struct {
		name   string
		reader client.Reader
		ns     string
		nameID string
		uid    string
	}{
		{name: "nil reader", ns: testNamespace, nameID: testName, uid: testEnvUID},
		{name: "missing namespace", reader: testReader(t), nameID: testName, uid: testEnvUID},
		{name: "missing name", reader: testReader(t), ns: testNamespace, uid: testEnvUID},
		{name: "missing UID", reader: testReader(t), ns: testNamespace, nameID: testName},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got, err := ObserveWorkload(t.Context(), tc.reader, tc.ns, tc.nameID, tc.uid, false); err == nil || got != nil {
				t.Fatalf("invalid input accepted: %v, %v", got, err)
			}
		})
	}
	readerError := errors.New("apiserver unavailable")
	if got, err := ObserveWorkload(t.Context(), failingReader{err: readerError}, testNamespace, testName, testEnvUID, false); !errors.Is(err, readerError) || got != nil || !strings.Contains(err.Error(), "read Environment Pod") {
		t.Fatalf("read failure = %v, %v", got, err)
	}
}
