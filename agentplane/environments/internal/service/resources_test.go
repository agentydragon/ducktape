package service

import (
	"slices"
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/environments/internal/resourcemetrics"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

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
				Name:  "setup",
				State: corev1.ContainerState{Terminated: &corev1.ContainerStateTerminated{Reason: "Completed"}},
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
