package kubernetessetup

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
		pod, err := LoadPod(t.Context(), kube, key)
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
			if pod, err := parse(bad, podKey, podImages); err == nil {
				t.Fatalf("parse returned %+v", pod)
			}
		})
	}
}

func TestMissingConfigMapIsAnError(t *testing.T) {
	if _, err := LoadPod(t.Context(), fake.NewClientBuilder().Build(), key); err == nil {
		t.Fatal("LoadPod succeeded without a ConfigMap")
	}
}

func TestLoadVMFillsEveryImage(t *testing.T) {
	stored := &corev1.ConfigMap{ObjectMeta: metav1.ObjectMeta{Namespace: key.Namespace, Name: key.Name}, Data: map[string]string{
		"root": "example.invalid/root:one", "tools": "example.invalid/tools:one", "kernel": "example.invalid/kernel:one",
		vmKey: `{"template": {"spec": {
			"domain": {"devices": {}, "firmware": {"kernelBoot": {"container": {"image": "kernel"}}}},
			"volumes": [{"name": "root", "containerDisk": {"image": "root"}}, {"name": "config", "configMap": {"name": "guest"}},
				{"name": "tools", "containerDisk": {"image": "tools"}}]}}}`,
	}}
	vm, err := LoadVM(t.Context(), fake.NewClientBuilder().WithObjects(stored).Build(), key)
	if err != nil {
		t.Fatal(err)
	}
	instance := vm.Template.Spec
	if root, tools := instance.Volumes[0].ContainerDisk.Image, instance.Volumes[2].ContainerDisk.Image; root != "example.invalid/root:one" || tools != "example.invalid/tools:one" {
		t.Errorf("disk images = %q, %q", root, tools)
	}
	if got := instance.Domain.Firmware.KernelBoot.Container.Image; got != "example.invalid/kernel:one" {
		t.Errorf("kernel image = %q", got)
	}
}
