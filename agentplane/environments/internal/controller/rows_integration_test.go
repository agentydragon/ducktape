package sandboxcontroller

import (
	"testing"

	recordstoretesting "github.com/agentydragon/ducktape/agentplane/environments/internal/recordstore/testing"
	sandboxapi "github.com/agentydragon/ducktape/agentplane/sandboxes/api"
	"github.com/agentydragon/ducktape/agentplane/testing/eventually"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/controller/controllerutil"
)

func TestRowsRecordSandboxesUnderTheirAnchors(t *testing.T) {
	const ns = "sandbox-rows"
	records, _ := recordstoretesting.Listening(t)
	f := startController(t, ns, records)
	ctx := f.ctx
	agent := f.policy.CreateIdentityAndWait(t, "rows-agent")
	for _, deletion := range []struct {
		name   string
		delete func(sandbox, anchor *sandboxapi.Sandbox) error
	}{
		{"row-deleted", func(sandbox, _ *sandboxapi.Sandbox) error {
			// DeleteEnvironment deletes the exact Sandbox.
			return f.sandboxes.Delete(ctx, sandbox, client.Preconditions{UID: &sandbox.UID})
		}},
		{"anchor-deleted", func(_, anchor *sandboxapi.Sandbox) error {
			// As deleting the custom resource did before the rows held the records.
			return f.objects.Delete(ctx, anchor)
		}},
	} {
		t.Run(deletion.name, func(t *testing.T) {
			sandbox := &sandboxapi.Sandbox{ObjectMeta: metav1.ObjectMeta{Name: deletion.name, Namespace: ns}, Spec: sandboxapi.SandboxSpec{
				Template: f.template.Name, Running: true, Identity: &sandboxapi.IdentityRef{Name: agent.Name},
			}}
			if err := f.sandboxes.Create(ctx, sandbox); err != nil {
				t.Fatal(err)
			}
			key := client.ObjectKeyFromObject(sandbox)
			var pod corev1.Pod
			eventually.Eventually(t, "a Pod the anchor owns", func() bool {
				return f.objects.Get(ctx, key, &pod) == nil && metav1.IsControlledBy(&pod, sandbox)
			})
			var anchor sandboxapi.Sandbox
			eventually.Eventually(t, "the anchor to hold the finalizer", func() bool {
				return f.objects.Get(ctx, key, &anchor) == nil && controllerutil.ContainsFinalizer(&anchor, StateVolumeFinalizer)
			})
			var row sandboxapi.Sandbox
			eventually.Eventually(t, "the row's Running condition", func() bool {
				return f.sandboxes.Get(ctx, key, &row) == nil && meta.FindStatusCondition(row.Status.Conditions, sandboxapi.ConditionRunning) != nil
			})
			if err := f.objects.Get(ctx, key, &anchor); err != nil {
				t.Fatal(err)
			}
			if anchor.UID != row.UID || anchor.Generation != 1 || len(anchor.Status.Conditions) > 0 {
				t.Fatalf("the controller wrote the anchor beyond its finalizer: %+v", anchor)
			}

			if err := deletion.delete(&row, &anchor); err != nil {
				t.Fatal(err)
			}
			t.Cleanup(func() {
				if t.Failed() {
					t.Logf("the row's status when the test gave up: %+v", row.Status)
				}
			})
			stateKey := client.ObjectKey{Namespace: ns, Name: StateVolumeName(deletion.name)}
			eventually.Eventually(t, "the row, its anchor, its Pod and its state PVC to go", func() bool {
				releaseDeletedClaim(t, f, stateKey)
				return apierrors.IsNotFound(f.sandboxes.Get(ctx, key, &row)) && apierrors.IsNotFound(f.objects.Get(ctx, key, &anchor)) &&
					apierrors.IsNotFound(f.objects.Get(ctx, key, &pod)) && apierrors.IsNotFound(f.objects.Get(ctx, stateKey, &corev1.PersistentVolumeClaim{}))
			})
		})
	}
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
