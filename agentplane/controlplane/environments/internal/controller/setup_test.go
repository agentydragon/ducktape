package controller

import (
	"maps"
	"strings"
	"testing"

	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/environmentapi"
	recordstoretesting "github.com/agentydragon/ducktape/agentplane/controlplane/environments/internal/recordstore/testing"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/equality"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

const (
	testPodSetup = "test-pod-setup"
	testVMSetup  = "test-vm-setup"
)

func podSetupConfigMap(image string) *corev1.ConfigMap {
	return &corev1.ConfigMap{
		ObjectMeta: metav1.ObjectMeta{Namespace: namespace, Name: testPodSetup},
		Data: map[string]string{"tools": image, "pod.json": `{"metadata": {"labels": {"app.kubernetes.io/name": "test-runner"}}, "spec": {"containers": [
			{"name": "environment-runtime", "image": "tools", "volumeMounts": [{"name": "state", "mountPath": "/state"}]},
			{"name": "codex-executor", "image": "tools", "volumeMounts": [{"name": "workspace", "mountPath": "/workspace"}]}]}}`},
	}
}

var testPodResources = corev1.ResourceRequirements{
	Requests: corev1.ResourceList{corev1.ResourceCPU: resource.MustParse("250m"), corev1.ResourceMemory: resource.MustParse("1Gi")},
	Limits:   corev1.ResourceList{corev1.ResourceCPU: resource.MustParse("2"), corev1.ResourceMemory: resource.MustParse("8Gi")},
}

func podBackend() *environmentapi.Backend {
	return &environmentapi.Backend{KubernetesPod: &environmentapi.KubernetesPod{Resources: *testPodResources.DeepCopy()}}
}

const (
	attachedState     = "external-state"
	attachedWorkspace = "external-workspace"
	attachedClaimUID  = "original"
)

func attachedClaim(name string, layout environmentapi.VolumeLayout) *corev1.PersistentVolumeClaim {
	mode := corev1.PersistentVolumeFilesystem
	if layout.Type == environmentapi.BlockFilesystem {
		mode = corev1.PersistentVolumeBlock
	}
	return &corev1.PersistentVolumeClaim{
		ObjectMeta: metav1.ObjectMeta{Namespace: namespace, Name: name, UID: attachedClaimUID},
		Spec:       corev1.PersistentVolumeClaimSpec{VolumeMode: &mode},
	}
}

func vmSetupConfigMap(image string) *corev1.ConfigMap {
	return &corev1.ConfigMap{
		ObjectMeta: metav1.ObjectMeta{Namespace: namespace, Name: testVMSetup},
		Data: map[string]string{"root": image, "vm.json": `{"template": {
			"metadata": {"labels": {"app.kubernetes.io/name": "test-environment-vm"}},
			"spec": {
				"domain": {"cpu": {"cores": 1}, "devices": {"disks": [{"name": "root", "disk": {}}, {"name": "workspace", "disk": {}}]}},
				"volumes": [{"name": "root", "containerDisk": {"image": "root"}}]}}}`},
	}
}

func TestKubernetesPodCombinesTheSetupWithTheSpec(t *testing.T) {
	t.Parallel()
	setup := podSetupConfigMap("example.invalid/tools:one")
	r, c := newReconciler(t, true, setup)
	reconcileOnce(t, r)
	pod := getPod(t, c)
	if pod == nil {
		t.Fatal(getEnvironment(t, r).Status)
	}
	claims := map[string]string{}
	for _, volume := range pod.Spec.Volumes {
		if volume.PersistentVolumeClaim != nil {
			claims[volume.Name] = volume.PersistentVolumeClaim.ClaimName
		}
	}
	if len(claims) != 2 || claims["state"] != "external-state" || claims["workspace"] != "external-workspace" {
		t.Errorf("claims = %v", claims)
	}
	for _, container := range pod.Spec.Containers {
		want := corev1.ResourceRequirements{}
		if container.Name == "codex-executor" {
			want = testPodResources
		}
		if container.Image != "example.invalid/tools:one" || !equality.Semantic.DeepEqual(container.Resources, want) {
			t.Errorf("container %s: image %q, resources %v", container.Name, container.Image, container.Resources)
		}
	}

	// A broken setup must not disturb the Pod that already runs.
	uid := pod.UID
	if err := c.Delete(t.Context(), setup); err != nil {
		t.Fatal(err)
	}
	reconcileOnce(t, r)
	if pod := getPod(t, c); pod == nil || pod.UID != uid || !pod.DeletionTimestamp.IsZero() {
		t.Fatalf("running Pod = %v after its setup went away", pod)
	}
	if reason := runningReason(t, r); reason == "SetupInvalid" {
		t.Fatal("a running Environment needs the setup")
	}
}

func TestPodCarriesCallerAndSetupNodeSelectors(t *testing.T) {
	t.Parallel()
	setup := podSetupConfigMap("example.invalid/tools:one")
	setup.Data["pod.json"] = strings.Replace(setup.Data["pod.json"], `"spec": {`, `"spec": {"nodeSelector":{"test.example/zone":"test-zone"},`, 1)
	r, c := newReconciler(t, true, setup)
	environment := getEnvironment(t, r)
	environment.Spec.Backend.KubernetesPod.NodeSelector = map[string]string{"test.example/node": "test-node"}
	recordstoretesting.Record(t, recordDatabase(t, r), environment)
	reconcileOnce(t, r)
	pod := getPod(t, c)
	if pod == nil {
		t.Fatal(getEnvironment(t, r).Status)
	}
	want := map[string]string{"test.example/zone": "test-zone", "test.example/node": "test-node"}
	if !maps.Equal(pod.Spec.NodeSelector, want) {
		t.Fatalf("Pod node selector = %v, want %v", pod.Spec.NodeSelector, want)
	}
}

func TestInvalidSetupIsReadAgain(t *testing.T) {
	t.Parallel()
	r, _ := newReconciler(t, true, nil)
	reconcileOnce(t, r)
	result := reconcileResult(t, r)
	if reason := runningReason(t, r); reason != "SetupInvalid" {
		t.Fatalf("Running reason = %s", reason)
	}
	if result.RequeueAfter <= 0 || result.RequeueAfter > setupRetry {
		t.Fatalf("requeue after %s; nothing else reports a corrected setup", result.RequeueAfter)
	}
}

func TestKubernetesVMCombinesTheSetupWithTheVolumes(t *testing.T) {
	t.Parallel()
	r, c := newReconciler(t, true, vmSetupConfigMap("example.invalid/root:one"))
	reconcileOnce(t, r)
	vm := getVM(t, c)
	if vm == nil {
		t.Fatal(getEnvironment(t, r).Status)
	}
	if root := volume(vm, "root"); root == nil || root.ContainerDisk.Image != "example.invalid/root:one" {
		t.Errorf("root disk = %v", root)
	}
	for name, claim := range map[string]string{"state": "external-state", "workspace": "external-workspace"} {
		if v := volume(vm, name); v == nil || v.PersistentVolumeClaim == nil || v.PersistentVolumeClaim.ClaimName != claim {
			t.Errorf("volume %s = %v, want claim %s", name, v, claim)
		}
	}
	// The workspace is a disk; only state is shared over virtiofs.
	for _, filesystem := range vm.Spec.Template.Spec.Domain.Devices.Filesystems {
		if filesystem.Name == "workspace" {
			t.Error("the workspace disk is also a virtiofs share")
		}
	}
}

func TestKubernetesVMNeedsADeploymentWithVMs(t *testing.T) {
	t.Parallel()
	r, c := newReconciler(t, true, vmSetupConfigMap("example.invalid/root:one"))
	r.VMSetup = ""
	reconcileOnce(t, r)
	if reason := runningReason(t, r); reason != "SetupInvalid" || getVM(t, c) != nil {
		t.Fatalf("Running reason = %q", reason)
	}
}
