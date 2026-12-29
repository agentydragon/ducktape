package controller

import (
	"errors"
	"testing"

	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/client/reference"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/environmentapi"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/internal/recordstore"
	"github.com/agentydragon/ducktape/agentplane/identity/credentials/registration"
	"github.com/agentydragon/ducktape/agentplane/testing/eventually"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
)

// An Environment runs from its row and keeps its status there; once its deletion is requested, the controller tears it down,
// revokes its registration and removes the row.
func TestEnvironmentRunsFromItsRow(t *testing.T) {
	const ns = "environment-rows"
	f := startController(t, ns)
	ctx, rows := f.ctx, f.rows
	agent := f.policy.CreateIdentityAndWait(t, "rows-agent")
	environment := f.create(t, "row-only", smallPod(), &environmentapi.IdentityRef{Name: agent.Name, UID: agent.UID})
	key := environment.Key()
	var pod corev1.Pod
	eventually.Eventually(t, "the row to bind its Pod's credential", func() bool {
		row, err := rows.Get(ctx, key)
		return err == nil && f.objects.Get(ctx, key, &pod) == nil && row.Status.RunnerCredential != nil &&
			row.Status.RunnerCredential.PodUID == string(pod.UID)
	})
	if pod.Labels[reference.EnvironmentUIDLabel] != string(environment.UID) || len(pod.OwnerReferences) != 0 {
		t.Fatalf("Pod labels %v and owners %v, want the row's UID label and no owner", pod.Labels, pod.OwnerReferences)
	}
	if _, err := f.policy.WorkloadRecords().Get(ctx, key.Namespace, key.Name); err != nil {
		t.Fatalf("the registration of an Environment with no custom resource: %v", err)
	}

	// The controller writes the row's status meanwhile, so the deletion retries on the row it read.
	eventually.Eventually(t, "the deletion request", func() bool {
		row, err := rows.Get(ctx, key)
		if err != nil {
			t.Fatal(err)
		}
		return rows.RequestDeletion(ctx, row) == nil
	})
	eventually.Eventually(t, "the row, its Pod and its registration to go", func() bool {
		_, rowErr := rows.Get(ctx, key)
		_, registrationErr := f.policy.WorkloadRecords().Get(ctx, key.Namespace, key.Name)
		return errors.Is(rowErr, recordstore.ErrNotFound) && errors.Is(registrationErr, registration.ErrNotFound) &&
			apierrors.IsNotFound(f.objects.Get(ctx, key, &corev1.Pod{}))
	})
}
