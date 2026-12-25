package hostresources

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/internal/resourcemetrics"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
)

type metricsStub struct {
	calls []string
	rows  map[string][]resourcemetrics.Series
	errs  map[string]error
}

func (m *metricsStub) Current(_ context.Context, namespace string) ([]resourcemetrics.Series, error) {
	m.calls = append(m.calls, namespace)
	return m.rows[namespace], m.errs[namespace]
}

func TestReadBatchBatchesAndFencesHostSamples(t *testing.T) {
	now := time.Now().UTC().Truncate(time.Second)
	started := metav1.NewTime(now.Add(-time.Minute))
	created := metav1.NewTime(now.Add(-time.Hour))
	pod := &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Name: "worker", Namespace: "envs", UID: "current-pod"},
		Spec: corev1.PodSpec{Containers: []corev1.Container{{
			Name: "executor", Resources: corev1.ResourceRequirements{Limits: corev1.ResourceList{
				corev1.ResourceMemory: resource.MustParse("4Gi"),
			}},
		}}},
		Status: corev1.PodStatus{Phase: corev1.PodRunning, ContainerStatuses: []corev1.ContainerStatus{{
			Name: "executor", State: corev1.ContainerState{Running: &corev1.ContainerStateRunning{StartedAt: started}},
		}}},
	}
	pvc := &corev1.PersistentVolumeClaim{
		ObjectMeta: metav1.ObjectMeta{Name: "workspace", Namespace: "envs", UID: "current-pvc", CreationTimestamp: created},
		Status:     corev1.PersistentVolumeClaimStatus{Phase: corev1.ClaimBound},
	}
	series := []resourcemetrics.Series{
		metric(resourcemetrics.MemoryWorkingSet, "envs", now.Add(-2*time.Minute), 100, map[string]string{
			"pod": "worker", "container": "executor", "id": "/kubepods.slice/kubepods-podcurrent-pod.slice/cri-containerd-old.scope",
		}),
		metric(resourcemetrics.MemoryWorkingSet, "envs", now, 4000<<20, map[string]string{
			"pod": "worker", "container": "executor", "id": "/kubepods.slice/kubepods-podcurrent-pod.slice/cri-containerd-current.scope",
		}),
		metric(resourcemetrics.VolumeCapacity, "envs", created.Add(-time.Minute), 10<<30, volumeLabels("workspace")),
		metric(resourcemetrics.VolumeAvailable, "envs", created.Add(-time.Minute), 10<<30, volumeLabels("workspace")),
		metric(resourcemetrics.VolumeCapacity, "envs", now, 10<<30, volumeLabels("workspace")),
		metric(resourcemetrics.VolumeAvailable, "envs", now, 512<<20, volumeLabels("workspace")),
		metric(resourcemetrics.VolumeInodes, "envs", now, 1000, volumeLabels("workspace")),
		metric(resourcemetrics.VolumeInodesFree, "envs", now, 400, volumeLabels("workspace")),
	}
	metrics := &metricsStub{rows: map[string][]resourcemetrics.Series{"envs": series}}
	provider := New(fakeObjects(t, pod, pvc), metrics)
	results, err := provider.ReadBatch(t.Context(), []Target{
		{EnvironmentUID: "env-a", Namespace: "envs", Incarnation: &Incarnation{Name: "worker", UID: "current-pod"}, Backings: []Backing{{Role: "Workspace", Name: "workspace", UID: "current-pvc"}}},
		{EnvironmentUID: "env-b", Namespace: "envs", Incarnation: &Incarnation{Name: "worker", UID: "old-pod"}, Backings: []Backing{{Role: "Workspace", Name: "workspace", UID: "old-pvc"}}},
	})
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(metrics.calls, []string{"envs"}) {
		t.Fatalf("Mimir calls = %v, want one query for the namespace", metrics.calls)
	}
	if len(results) != 2 || results[0].EnvironmentUID != "env-a" || results[1].EnvironmentUID != "env-b" {
		t.Fatalf("results lost request order: %+v", results)
	}
	if !results[0].WorkloadRunning || len(results[0].Readings) != 2 {
		t.Fatalf("first target readings = %+v", results[0])
	}
	memory := results[0].Readings[0]
	if memory.GetContainerMemory().GetWorkingSetBytes() != 4000<<20 || memory.SampledAt == nil || memory.Warning == nil || !memory.Warning.Critical {
		t.Fatalf("container attribution or pressure warning is wrong: %+v", memory)
	}
	filesystem := results[0].Readings[1]
	if filesystem.GetBackingFilesystem().GetAvailableBytes() != 512<<20 || filesystem.SampledAt == nil || filesystem.Warning == nil {
		t.Fatalf("backing attribution or pressure warning is wrong: %+v", filesystem)
	}
	if results[1].WorkloadRunning || len(results[1].Readings) != 1 || results[1].Readings[0].SampledAt != nil || results[1].Readings[0].Warning != nil {
		t.Fatalf("replaced Pod or claim inherited a prior resource sample: %+v", results[1])
	}
}

func TestReadBatchReturnsUnsampledHostRowsAfterMetricsFailure(t *testing.T) {
	now := time.Now().UTC()
	pod := &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Name: "worker", Namespace: "envs", UID: "pod-uid"},
		Spec:       corev1.PodSpec{Containers: []corev1.Container{{Name: "executor"}}},
		Status:     corev1.PodStatus{Phase: corev1.PodRunning, ContainerStatuses: []corev1.ContainerStatus{{Name: "executor", State: corev1.ContainerState{Running: &corev1.ContainerStateRunning{StartedAt: metav1.NewTime(now.Add(-time.Minute))}}}}},
	}
	pvc := &corev1.PersistentVolumeClaim{
		ObjectMeta: metav1.ObjectMeta{Name: "workspace", Namespace: "envs", UID: "pvc-uid", CreationTimestamp: metav1.NewTime(now.Add(-time.Hour))},
		Status:     corev1.PersistentVolumeClaimStatus{Phase: corev1.ClaimBound},
	}
	metrics := &metricsStub{errs: map[string]error{"envs": errors.New("Mimir unavailable")}}
	provider := New(fakeObjects(t, pod, pvc), metrics)
	results, err := provider.ReadBatch(t.Context(), []Target{{
		EnvironmentUID: "env-a", Namespace: "envs", Incarnation: &Incarnation{Name: "worker", UID: "pod-uid"},
		Backings: []Backing{{Role: "Workspace", Name: "workspace", UID: "pvc-uid"}},
	}})
	if err != nil {
		t.Fatal(err)
	}
	if len(results) != 1 || len(results[0].Readings) != 2 {
		t.Fatalf("independent host readings were dropped: %+v", results)
	}
	for _, reading := range results[0].Readings {
		if reading.SampledAt != nil || reading.Warning != nil {
			t.Errorf("failed source produced a sample or warning: %+v", reading)
		}
	}
}

func TestReadBatchLeavesUnsupportedCSIStatisticsUnknown(t *testing.T) {
	pvc := &corev1.PersistentVolumeClaim{
		ObjectMeta: metav1.ObjectMeta{Name: "workspace", Namespace: "envs", UID: "pvc-uid", CreationTimestamp: metav1.NewTime(time.Now().Add(-time.Hour))},
		Status:     corev1.PersistentVolumeClaimStatus{Phase: corev1.ClaimBound},
	}
	provider := New(fakeObjects(t, pvc), &metricsStub{})
	results, err := provider.ReadBatch(t.Context(), []Target{{
		EnvironmentUID: "env-a", Namespace: "envs", Backings: []Backing{{Role: "Workspace", Name: "workspace", UID: "pvc-uid"}},
	}})
	if err != nil {
		t.Fatal(err)
	}
	if len(results) != 1 || len(results[0].Readings) != 1 || results[0].Readings[0].SampledAt != nil || results[0].Readings[0].Warning != nil {
		t.Fatalf("missing CSI statistics were treated as measured zeroes: %+v", results)
	}
}

func TestContainerReadingsIncludesNativeSidecars(t *testing.T) {
	now := time.Now()
	always := corev1.ContainerRestartPolicyAlways
	withLimit := func(name, limit string) corev1.Container {
		return corev1.Container{Name: name, Resources: corev1.ResourceRequirements{
			Limits: corev1.ResourceList{corev1.ResourceMemory: resource.MustParse(limit)},
		}}
	}
	sidecar := withLimit("egress-sidecar", "128Mi")
	sidecar.RestartPolicy = &always
	running := func(name string) corev1.ContainerStatus {
		return corev1.ContainerStatus{Name: name, State: corev1.ContainerState{
			Running: &corev1.ContainerStateRunning{StartedAt: metav1.NewTime(now.Add(-time.Minute))},
		}}
	}
	pod := corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Name: "dev", UID: "91fa64d5-99a4-4604-9db0-f23eb5150b33"},
		Spec: corev1.PodSpec{
			Containers:     []corev1.Container{withLimit("environment-runtime", "4Gi"), withLimit("codex-executor", "4Gi")},
			InitContainers: []corev1.Container{sidecar, {Name: "setup"}},
		},
		Status: corev1.PodStatus{
			ContainerStatuses: []corev1.ContainerStatus{running("environment-runtime"), running("codex-executor")},
			InitContainerStatuses: []corev1.ContainerStatus{running("egress-sidecar"), {
				Name: "setup", State: corev1.ContainerState{Terminated: &corev1.ContainerStateTerminated{Reason: "Completed"}},
			}},
		},
	}
	sample := func(name string, bytes int64) resourcemetrics.Series {
		return resourcemetrics.Series{Labels: map[string]string{
			"__name__": resourcemetrics.MemoryWorkingSet, "pod": pod.Name, "container": name,
			"id": "/kubepods.slice/kubepods-burstable-pod91fa64d5_99a4_4604_9db0_f23eb5150b33.slice/cri-containerd-example.scope",
		}, Latest: resourcemetrics.Sample{At: now, Value: bytes}}
	}
	readings := containerReadings(&pod, []resourcemetrics.Series{
		sample("environment-runtime", 800<<20), sample("codex-executor", 3700<<20),
		sample("egress-sidecar", 36<<20), sample("setup", 4<<20),
	})
	var names, warned []string
	for _, reading := range readings {
		memory := reading.GetContainerMemory()
		names = append(names, memory.GetContainer())
		if memory.WorkingSetBytes == nil {
			t.Errorf("no working set for %q", reading.Id)
		}
		if reading.Warning != nil {
			warned = append(warned, reading.Warning.GetResourceId())
		}
	}
	if !slices.Equal(names, []string{"environment-runtime", "codex-executor", "egress-sidecar"}) {
		t.Fatalf("wrong containers: %v", names)
	}
	if !slices.Equal(warned, []string{"container/codex-executor"}) {
		t.Fatalf("wrong warnings: %v", warned)
	}
}

func TestReadBatchQueriesEachNamespaceOnceAndBoundsTargets(t *testing.T) {
	metrics := &metricsStub{}
	provider := New(fakeObjects(t), metrics)
	_, err := provider.ReadBatch(t.Context(), []Target{
		{EnvironmentUID: "env-a", Namespace: "a"},
		{EnvironmentUID: "env-b", Namespace: "b"},
		{EnvironmentUID: "env-c", Namespace: "a"},
	})
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(metrics.calls, []string{"a", "b"}) {
		t.Fatalf("Mimir calls = %v, want one call per namespace", metrics.calls)
	}
	tooMany := make([]Target, maxBatchSize+1)
	if _, err := provider.ReadBatch(t.Context(), tooMany); err == nil {
		t.Fatal("oversized host batch succeeded")
	}
}

func metric(name, namespace string, at time.Time, value int64, labels map[string]string) resourcemetrics.Series {
	allLabels := map[string]string{"__name__": name, "namespace": namespace, "instance": "node-exporter", "node": "node-a"}
	for key, value := range labels {
		allLabels[key] = value
	}
	return resourcemetrics.Series{Labels: allLabels, Latest: resourcemetrics.Sample{At: at, Value: value}}
}

func volumeLabels(name string) map[string]string {
	return map[string]string{"persistentvolumeclaim": name}
}

func fakeObjects(t *testing.T, objects ...client.Object) client.Client {
	t.Helper()
	scheme := runtime.NewScheme()
	if err := corev1.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	builder := fake.NewClientBuilder().WithScheme(scheme)
	for _, object := range objects {
		builder.WithObjects(object)
	}
	return builder.Build()
}
