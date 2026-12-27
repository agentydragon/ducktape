package sandboxcontroller

import (
	"errors"
	"slices"
	"testing"

	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/client/reference"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/environmentapi"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/internal/recordstore"
	"github.com/agentydragon/ducktape/agentplane/identity/credentials/registration"
	"github.com/agentydragon/ducktape/agentplane/testing/eventually"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
)

// A Sandbox runs from its row and keeps its status there; once its deletion is requested, the controller tears it down,
// revokes its registration and removes the row.
func TestEnvironmentRunsFromItsRow(t *testing.T) {
	const ns = "sandbox-rows"
	f := startController(t, ns)
	ctx, rows := f.ctx, f.rows
	agent := f.policy.CreateIdentityAndWait(t, "rows-agent")
	environment := &environmentapi.Environment{ObjectMeta: metav1.ObjectMeta{Name: "row-only", Namespace: ns}, Spec: environmentapi.EnvironmentSpec{
		Template: f.template.Name, Running: true, Identity: &environmentapi.IdentityRef{Name: agent.Name, UID: agent.UID},
	}}
	if err := rows.Create(ctx, environment); err != nil {
		t.Fatal(err)
	}
	key := client.ObjectKeyFromObject(environment)
	var pod corev1.Pod
	eventually.Eventually(t, "the row to bind its Pod's credential", func() bool {
		row, err := rows.Get(ctx, key)
		return err == nil && f.objects.Get(ctx, key, &pod) == nil && row.Status.RunnerCredential != nil &&
			row.Status.RunnerCredential.PodUID == string(pod.UID)
	})
	if pod.Labels[reference.SandboxUIDLabel] != string(environment.UID) || len(pod.OwnerReferences) != 0 {
		t.Fatalf("Pod labels %v and owners %v, want the row's UID label and no owner", pod.Labels, pod.OwnerReferences)
	}
	if _, err := f.policy.WorkloadRecords().Get(ctx, key.Namespace, key.Name); err != nil {
		t.Fatalf("the registration of a Sandbox with no custom resource: %v", err)
	}

	// The controller writes the row's status meanwhile, so the deletion retries on the row it read.
	eventually.Eventually(t, "the deletion request", func() bool {
		row, err := rows.Get(ctx, key)
		if err != nil {
			t.Fatal(err)
		}
		return rows.RequestDeletion(ctx, row) == nil
	})
	claims := []client.ObjectKey{
		{Namespace: ns, Name: StateVolumeName(environment.Name)},
		{Namespace: ns, Name: RuntimeVolumeName(environment.Name)},
	}
	eventually.Eventually(t, "the row, its Pod, its PVCs and its registration to go", func() bool {
		for _, claim := range claims {
			releaseDeletedClaim(t, f, claim)
		}
		_, err := rows.Get(ctx, key)
		return errors.Is(err, recordstore.ErrNotFound) && apierrors.IsNotFound(f.objects.Get(ctx, key, &corev1.Pod{})) &&
			!slices.ContainsFunc(claims, func(claim client.ObjectKey) bool {
				return !apierrors.IsNotFound(f.objects.Get(ctx, claim, &corev1.PersistentVolumeClaim{}))
			}) &&
			func() bool {
				_, err := f.policy.WorkloadRecords().Get(ctx, key.Namespace, key.Name)
				return errors.Is(err, registration.ErrNotFound)
			}()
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
