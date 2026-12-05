package sandboxcontroller

import (
	"testing"

	recordstoretesting "github.com/agentydragon/ducktape/agentplane/environments/internal/recordstore/testing"
	workloadapi "github.com/agentydragon/ducktape/agentplane/identity/credentials/api/v1alpha1"
	sandboxapi "github.com/agentydragon/ducktape/agentplane/sandboxes/api"
	"github.com/agentydragon/ducktape/agentplane/testing/eventually"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
)

// A Sandbox recorded only as a row, with no custom resource, runs from its row and keeps its status there; once its
// deletion is requested, the controller tears it down, revokes its WorkloadCredential and removes the row.
func TestSandboxRecordedOnlyAsARow(t *testing.T) {
	const ns = "sandbox-rows"
	rows, _ := recordstoretesting.Listening(t)
	f := startController(t, ns, rows)
	ctx := f.ctx
	agent := f.policy.CreateIdentityAndWait(t, "rows-agent")
	sandbox := &sandboxapi.Sandbox{ObjectMeta: metav1.ObjectMeta{Name: "row-only", Namespace: ns}, Spec: sandboxapi.SandboxSpec{
		Template: f.template.Name, Running: true, Identity: &sandboxapi.IdentityRef{Name: agent.Name},
	}}
	if err := rows.Create(ctx, sandbox); err != nil {
		t.Fatal(err)
	}
	key := client.ObjectKeyFromObject(sandbox)
	var pod corev1.Pod
	eventually.Eventually(t, "the row to bind its Pod's credential", func() bool {
		row, err := rows.Get(ctx, key)
		return err == nil && f.objects.Get(ctx, key, &pod) == nil && row.Status.RunnerCredential != nil &&
			row.Status.RunnerCredential.PodUID == string(pod.UID)
	})
	if pod.Labels[sandboxapi.SandboxUIDLabel] != string(sandbox.UID) || len(pod.OwnerReferences) != 0 {
		t.Fatalf("Pod labels %v and owners %v, want the row's UID label and no owner", pod.Labels, pod.OwnerReferences)
	}
	if err := f.objects.Get(ctx, key, &sandboxapi.Sandbox{}); !apierrors.IsNotFound(err) {
		t.Fatalf("the controller made a Sandbox custom resource: %v", err)
	}
	if err := f.objects.Get(ctx, key, &workloadapi.WorkloadCredential{}); err != nil {
		t.Fatalf("the WorkloadCredential of a Sandbox with no custom resource: %v", err)
	}

	// The controller writes the row's status meanwhile, so the deletion retries on the row it read.
	eventually.Eventually(t, "the deletion request", func() bool {
		row, err := rows.Get(ctx, key)
		if err != nil {
			t.Fatal(err)
		}
		return rows.RequestDeletion(ctx, row) == nil
	})
	stateKey := client.ObjectKey{Namespace: ns, Name: StateVolumeName(sandbox.Name)}
	eventually.Eventually(t, "the row, its Pod, its state PVC and its WorkloadCredential to go", func() bool {
		releaseDeletedClaim(t, f, stateKey)
		_, err := rows.Get(ctx, key)
		return apierrors.IsNotFound(err) && apierrors.IsNotFound(f.objects.Get(ctx, key, &corev1.Pod{})) &&
			apierrors.IsNotFound(f.objects.Get(ctx, stateKey, &corev1.PersistentVolumeClaim{})) &&
			apierrors.IsNotFound(f.objects.Get(ctx, key, &workloadapi.WorkloadCredential{}))
	})
}

// releaseDeletedClaim does what kube-controller-manager's PVC protection controller, which envtest lacks, does for a
// deleted claim no Pod uses: it removes the protection finalizer the API server added at creation.
func releaseDeletedClaim(t *testing.T, f controllerFixture, key client.ObjectKey) {
	t.Helper()
	var pvc corev1.PersistentVolumeClaim
	if err := f.objects.Get(f.ctx, key, &pvc); err != nil || pvc.DeletionTimestamp == nil {
		return
	}
	if controllerutil.RemoveFinalizer(&pvc, "kubernetes.io/pvc-protection") {
		if err := f.objects.Update(f.ctx, &pvc); client.IgnoreNotFound(err) != nil && !apierrors.IsConflict(err) {
			t.Fatal(err)
		}
	}
}
