package podsetup

import (
	"maps"
	"testing"

	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
)

var (
	key  = client.ObjectKey{Namespace: "test-namespace", Name: "test-setup"}
	data = map[string]string{
		"tools":   "example.invalid/tools:one",
		"disk":    "example.invalid/disk:one",
		"sidecar": "example.invalid/sidecar:one",
		podKey: `{"metadata": {"labels": {"test-label": "kept"}}, "spec": {
			"initContainers": [{"name": "relay", "image": "sidecar"}],
			"containers": [{"name": "runtime", "image": "tools"}, {"name": "executor", "image": "tools"}],
			"volumes": [{"name": "binaries", "image": {"reference": "disk"}}, {"name": "scratch", "emptyDir": {}}]}}`,
	}
)

func with(changed, value string) map[string]string {
	next := maps.Clone(data)
	next[changed] = value
	return next
}

func TestEachLoadUsesTheImagesCurrentThen(t *testing.T) {
	stored := &corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Namespace: key.Namespace, Name: key.Name}, Data: data}
	kube := fake.NewClientBuilder().WithObjects(stored).Build()
	for _, disk := range []string{"example.invalid/disk:one", "example.invalid/disk:two"} {
		stored.Data = with("disk", disk)
		if err := kube.Update(t.Context(), stored); err != nil {
			t.Fatal(err)
		}
		pod, err := Load(t.Context(), kube, key)
		if err != nil {
			t.Fatal(err)
		}
		if got := pod.Spec.Volumes[0].Image.Reference; got != disk {
			t.Errorf("volume image = %q, want %q", got, disk)
		}
		if got := pod.Spec.InitContainers[0].Image; got != "example.invalid/sidecar:one" {
			t.Errorf("init container image = %q", got)
		}
		for _, container := range pod.Spec.Containers {
			if container.Image != "example.invalid/tools:one" {
				t.Errorf("%s image = %q", container.Name, container.Image)
			}
		}
		if pod.Labels["test-label"] != "kept" {
			t.Errorf("labels = %v", pod.Labels)
		}
	}
}

func TestIncompleteSetupIsRefused(t *testing.T) {
	missingPod := maps.Clone(data)
	delete(missingPod, podKey)
	missingImage := maps.Clone(data)
	delete(missingImage, "disk")
	for name, bad := range map[string]map[string]string{
		"no pod":        missingPod,
		"no image key":  missingImage,
		"empty image":   with("sidecar", ""),
		"unknown field": with(podKey, `{"spec": {"containerz": []}}`),
		"pod as image":  with(podKey, `{"spec": {"containers": [{"name": "runtime", "image": "pod.json"}]}}`),
	} {
		t.Run(name, func(t *testing.T) {
			if pod, err := parse(bad); err == nil {
				t.Fatalf("parse returned %+v", pod)
			}
		})
	}
}

func TestMissingConfigMapIsAnError(t *testing.T) {
	if _, err := Load(t.Context(), fake.NewClientBuilder().Build(), key); err == nil {
		t.Fatal("Load succeeded without a ConfigMap")
	}
}
