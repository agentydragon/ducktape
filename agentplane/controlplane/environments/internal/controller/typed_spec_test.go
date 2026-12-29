package sandboxcontroller

import (
	"testing"

	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/environmentapi"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/templatespec"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/equality"
	"k8s.io/apimachinery/pkg/api/meta"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

const (
	testPodSetup = "test-pod-setup"
	testVMSetup  = "test-vm-setup"
)

func podSetupConfigMap(image string) *corev1.ConfigMap {
	return &corev1.ConfigMap{
		ObjectMeta: metav1.ObjectMeta{Namespace: namespace, Name: testPodSetup},
		Data: map[string]string{"tools": image, "pod.json": `{"spec": {"containers": [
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

// typedReconciler has the fixture Environment created from a spec, with both Volumes attached.
func typedReconciler(t *testing.T, backend *environmentapi.Backend, objects ...client.Object) (*Reconciler, client.WithWatch) {
	t.Helper()
	modes := map[templatespec.VolumeLayoutType]corev1.PersistentVolumeMode{
		templatespec.DirectoryTree: corev1.PersistentVolumeFilesystem, templatespec.BlockFilesystem: corev1.PersistentVolumeBlock,
	}
	for name, layout := range map[string]templatespec.VolumeLayout{
		"external-state": backend.StateLayout(), "external-workspace": backend.WorkspaceLayout(),
	} {
		mode := modes[layout.Type]
		objects = append(objects, &corev1.PersistentVolumeClaim{
			ObjectMeta: metav1.ObjectMeta{Namespace: namespace, Name: name, UID: "original"},
			Spec:       corev1.PersistentVolumeClaimSpec{VolumeMode: &mode},
		})
	}
	r, c := newReconciler(t, true, nil, objects...)
	r.PodSetup, r.VMSetup = testPodSetup, testVMSetup
	recordLegacySpec(t, r, func(spec *environmentapi.EnvironmentSpec) {
		spec.Template = ""
		spec.Backend = backend
		spec.HarnessStoreUID, spec.WorkspaceVolumeUID = "store", "workspace"
	})
	box := getEnvironment(t, r)
	box.Status.Volumes = &environmentapi.EnvironmentVolumes{
		State:     &environmentapi.StateBinding{Name: "external-state", UID: "original", Layout: backend.StateLayout()},
		Workspace: &environmentapi.WorkspaceBinding{Name: "external-workspace", UID: "original", Layout: backend.WorkspaceLayout()},
	}
	recordLegacyEnvironment(t, r, box)
	return r, c
}

func TestKubernetesPodCombinesTheSetupWithTheSpec(t *testing.T) {
	t.Parallel()
	setup := podSetupConfigMap("example.invalid/tools:one")
	r, c := typedReconciler(t, podBackend(), setup)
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

// Migration 40 gives an Environment on a template a spec while its Pod runs.
func TestConvertingATemplateEnvironmentKeepsItsPodUntilTheNextStart(t *testing.T) {
	t.Parallel()
	r, c := typedReconciler(t, podBackend(), podSetupConfigMap("example.invalid/tools:setup"))
	template := testTemplate("example.invalid/tools:template")
	template.Spec.WorkspaceVolume = &templatespec.WorkspaceVolume{Name: "workspace", Layout: podBackend().WorkspaceLayout(), Claim: testClaim()}
	runtime := &template.Spec.Pod.Spec.Containers[0]
	runtime.VolumeMounts = append(runtime.VolumeMounts, corev1.VolumeMount{Name: "workspace", MountPath: "/workspace"})
	r.Templates.(testTemplates)[template.Name] = *template
	recordLegacySpec(t, r, func(spec *environmentapi.EnvironmentSpec) {
		spec.Template, spec.TemplateUID, spec.Backend = template.Name, template.UID.String(), nil
	})
	reconcileOnce(t, r)
	before := getPod(t, c)
	if before == nil || before.Spec.Containers[0].Image != "example.invalid/tools:template" {
		t.Fatalf("template Pod = %v, status %+v", before, getEnvironment(t, r).Status)
	}

	recordLegacySpec(t, r, func(spec *environmentapi.EnvironmentSpec) { spec.Backend = podBackend() })
	reconcileOnce(t, r)
	if pod := getPod(t, c); pod == nil || pod.UID != before.UID || !pod.DeletionTimestamp.IsZero() {
		t.Fatalf("conversion disturbed the running Pod: %v", pod)
	}

	if err := c.Delete(t.Context(), getPod(t, c)); err != nil {
		t.Fatal(err)
	}
	reconcileOnce(t, r)
	if pod := getPod(t, c); pod == nil || pod.Spec.Containers[0].Image != "example.invalid/tools:setup" {
		t.Fatalf("next Pod = %v, status %+v; want one from the setup", pod, getEnvironment(t, r).Status)
	}
}

func TestKubernetesPodWaitsForAUsableSetup(t *testing.T) {
	t.Parallel()
	incomplete := podSetupConfigMap("")
	noExecutor := podSetupConfigMap("example.invalid/tools:one")
	noExecutor.Data["pod.json"] = `{"spec": {"containers": [{"name": "environment-runtime", "image": "tools"}]}}`
	for name, objects := range map[string][]client.Object{
		"missing": nil, "incomplete": {incomplete}, "no executor": {noExecutor},
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			r, c := typedReconciler(t, podBackend(), objects...)
			result, err := r.Reconcile(t.Context(), request)
			if err != nil {
				t.Fatal(err)
			}
			condition := meta.FindStatusCondition(getEnvironment(t, r).Status.Conditions, environmentapi.ConditionRunning)
			if condition == nil || condition.Reason != "SetupInvalid" || getPod(t, c) != nil {
				t.Fatalf("Running condition = %v", condition)
			}
			if result.RequeueAfter <= 0 || result.RequeueAfter > setupRetry {
				t.Fatalf("requeue after %s; nothing else reports a corrected setup", result.RequeueAfter)
			}
		})
	}
}

func TestKubernetesVMCombinesTheSetupWithTheVolumes(t *testing.T) {
	t.Parallel()
	setup := &corev1.ConfigMap{
		ObjectMeta: metav1.ObjectMeta{Namespace: namespace, Name: testVMSetup},
		Data: map[string]string{"root": "example.invalid/root:one", "vm.json": `{"template": {"spec": {
			"domain": {"cpu": {"cores": 1}, "devices": {"disks": [{"name": "root", "disk": {}}, {"name": "workspace", "disk": {}}]}},
			"volumes": [{"name": "root", "containerDisk": {"image": "root"}}]}}}`},
	}
	r, c := typedReconciler(t, &environmentapi.Backend{KubernetesVM: &environmentapi.KubernetesVM{}}, setup)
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
	r, c := typedReconciler(t, &environmentapi.Backend{KubernetesVM: &environmentapi.KubernetesVM{}})
	r.VMSetup = ""
	if _, err := r.Reconcile(t.Context(), request); err != nil {
		t.Fatal(err)
	}
	if reason := runningReason(t, r); reason != "SetupInvalid" || getVM(t, c) != nil {
		t.Fatalf("Running reason = %q", reason)
	}
}
