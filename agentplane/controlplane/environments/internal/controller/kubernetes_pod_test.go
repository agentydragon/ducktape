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

const testPodSetup = "test-pod-setup"

func podSetupConfigMap(image string) *corev1.ConfigMap {
	return &corev1.ConfigMap{
		ObjectMeta: metav1.ObjectMeta{Namespace: namespace, Name: testPodSetup},
		Data: map[string]string{"tools": image, "pod.json": `{"spec": {"containers": [
			{"name": "environment-runtime", "image": "tools", "volumeMounts": [{"name": "state", "mountPath": "/state"}]},
			{"name": "codex-executor", "image": "tools", "volumeMounts": [{"name": "workspace", "mountPath": "/workspace"}]}]}}`},
	}
}

// kubernetesPodReconciler has the fixture Environment created from a Pod spec, with both Volumes attached.
func kubernetesPodReconciler(t *testing.T, objects ...client.Object) (*Reconciler, client.WithWatch, corev1.ResourceRequirements) {
	t.Helper()
	layout := templatespec.VolumeLayout{Type: templatespec.DirectoryTree}
	claims := map[string]*corev1.PersistentVolumeClaim{}
	for _, name := range []string{"external-state", "external-workspace"} {
		claims[name] = &corev1.PersistentVolumeClaim{ObjectMeta: metav1.ObjectMeta{Namespace: namespace, Name: name, UID: "original"}}
		objects = append(objects, claims[name])
	}
	r, c := newReconciler(t, true, nil, objects...)
	r.PodSetup = testPodSetup
	resources := corev1.ResourceRequirements{
		Requests: corev1.ResourceList{corev1.ResourceCPU: resource.MustParse("250m"), corev1.ResourceMemory: resource.MustParse("1Gi")},
		Limits:   corev1.ResourceList{corev1.ResourceCPU: resource.MustParse("2"), corev1.ResourceMemory: resource.MustParse("8Gi")},
	}
	recordLegacySpec(t, r, func(spec *environmentapi.EnvironmentSpec) {
		spec.Template = ""
		spec.KubernetesPod = &environmentapi.KubernetesPod{Resources: resources}
		spec.HarnessStoreUID, spec.WorkspaceVolumeUID = "store", "workspace"
	})
	box := getEnvironment(t, r)
	box.Status.Volumes = &environmentapi.EnvironmentVolumes{
		State:     &environmentapi.StateBinding{Name: "external-state", UID: "original", Layout: layout},
		Workspace: &environmentapi.WorkspaceBinding{Name: "external-workspace", UID: "original", Layout: layout},
	}
	recordLegacyEnvironment(t, r, box)
	return r, c, resources
}

func TestKubernetesPodCombinesTheSetupWithTheSpec(t *testing.T) {
	t.Parallel()
	setup := podSetupConfigMap("example.invalid/tools:one")
	r, c, resources := kubernetesPodReconciler(t, setup)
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
			want = resources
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
	if reason := runningReason(t, r); reason == "PodSetupInvalid" {
		t.Fatal("a running Environment needs the setup")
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
			r, c, _ := kubernetesPodReconciler(t, objects...)
			result, err := r.Reconcile(t.Context(), request)
			if err != nil {
				t.Fatal(err)
			}
			condition := meta.FindStatusCondition(getEnvironment(t, r).Status.Conditions, environmentapi.ConditionRunning)
			if condition == nil || condition.Reason != "PodSetupInvalid" || getPod(t, c) != nil {
				t.Fatalf("Running condition = %v", condition)
			}
			if result.RequeueAfter <= 0 || result.RequeueAfter > podSetupRetry {
				t.Fatalf("requeue after %s; nothing else reports a corrected setup", result.RequeueAfter)
			}
		})
	}
}
