package controlplane

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/client/reference"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/environmentapi"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/internal/controller"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/internal/environmentclaims"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/internal/recordstore"
	recordstoretesting "github.com/agentydragon/ducktape/agentplane/controlplane/environments/internal/recordstore/testing"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/testing/testscheme"
	"github.com/agentydragon/ducktape/agentplane/identity/credentials/registration"
	"github.com/agentydragon/ducktape/agentplane/identity/credentials/requester"
	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	policyservicetesting "github.com/agentydragon/ducktape/agentplane/policy/testing/policyservice"
	"github.com/agentydragon/ducktape/agentplane/proto/volumepb"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/resource"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	clientfake "sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/reconcile"
)

type delayedCredentials struct {
	requester.Lifecycle
	beforeInspect func()
	beforeRevoke  func()
}

func (d delayedCredentials) Inspect(ctx context.Context, owner requester.Owner) (*requester.Snapshot, error) {
	if d.beforeInspect != nil {
		d.beforeInspect()
	}
	return d.Lifecycle.Inspect(ctx, owner)
}

func (d delayedCredentials) Revoke(ctx context.Context, owner requester.Owner) error {
	if d.beforeRevoke != nil {
		d.beforeRevoke()
	}
	return d.Lifecycle.Revoke(ctx, owner)
}

func TestWriterLossDuringCredentialRevocation(t *testing.T) {
	t.Run("inspect", func(t *testing.T) { testWriterLoss(t, true, recordstore.ErrChanged) })
	t.Run("revoke", func(t *testing.T) { testWriterLoss(t, false, requester.ErrRecordChanged) })
}

func testWriterLoss(t *testing.T, duringInspect bool, want error) {
	ctx := t.Context()
	stores, db := recordstoretesting.Replicas(t, 2)
	key := types.NamespacedName{Namespace: "test", Name: "workspace"}
	req := reconcile.Request{NamespacedName: key}
	policy := policyservicetesting.New(t, key.Namespace, peertls.EnvironmentControllerURI)
	identity := policy.CreateIdentityAndWait(t, "worker")
	backend := &environmentapi.Backend{KubernetesPod: &environmentapi.KubernetesPod{Resources: corev1.ResourceRequirements{
		Requests: corev1.ResourceList{corev1.ResourceCPU: resource.MustParse("250m"), corev1.ResourceMemory: resource.MustParse("1Gi")},
		Limits:   corev1.ResourceList{corev1.ResourceCPU: resource.MustParse("2"), corev1.ResourceMemory: resource.MustParse("8Gi")},
	}}}
	environment := &environmentapi.Environment{
		Namespace: key.Namespace, Name: key.Name, Generation: 1,
		Spec: environmentapi.EnvironmentSpec{
			Identity:           &environmentapi.IdentityRef{UID: identity.UID},
			Backend:            backend,
			HarnessStoreUID:    recordstoretesting.Volume(t, stores[0], key.Namespace, identity.UID, volumepb.VolumePurpose_VOLUME_PURPOSE_HARNESS_STORE, backend.StateLayout()),
			WorkspaceVolumeUID: recordstoretesting.Volume(t, stores[0], key.Namespace, identity.UID, volumepb.VolumePurpose_VOLUME_PURPOSE_WORKSPACE, backend.WorkspaceLayout()),
		},
		// Its Volumes are bound, so each pass goes on to the credential.
		Status: environmentapi.EnvironmentStatus{Volumes: &environmentapi.EnvironmentVolumes{
			State:     &environmentapi.StateBinding{Name: "test-state", UID: "test-state-claim", Layout: backend.StateLayout()},
			Workspace: &environmentapi.WorkspaceBinding{Name: "test-workspace", UID: "test-workspace-claim", Layout: backend.WorkspaceLayout()},
		}},
	}
	recordstoretesting.Record(t, db, environment)
	credentials := policy.WorkloadLifecycle(t)
	owner := requester.ForEnvironment(key.Namespace, key.Name, environment.UID)
	if _, err := credentials.Ensure(ctx, requester.Request{
		Owner: owner, Subject: registration.Identity{Name: identity.Name, UID: types.UID(identity.UID)},
	}); err != nil {
		t.Fatal(err)
	}
	objects := clientfake.NewClientBuilder().WithScheme(testscheme.New(t)).Build()
	replica := func(holder string, rows *recordstore.Store) *controller.Reconciler {
		return &controller.Reconciler{
			Ownership:  controller.Ownership{Holder: holder, Duration: 2 * time.Minute},
			WithWriter: (&writerGate{namespace: key.Namespace, locks: db, timeout: time.Minute}).run,
			Kube:       controller.NewKubernetesBackend(objects, objects, false, rows),
			Rows:       rows, Namespace: key.Namespace, Now: time.Now,
			Claims: environmentclaims.Disabled(), Credentials: credentials, Identities: policy.View(),
		}
	}
	old, next := replica("old", stores[0]), replica("next", stores[1])

	// The stopping controller saw no Pod. Keep its call on the stack while
	// the new owner observes a late Pod and binds the same registration.
	pod := &corev1.Pod{ObjectMeta: metav1.ObjectMeta{
		Namespace: key.Namespace, Name: key.Name, UID: "late-pod",
		Labels: map[string]string{
			reference.EnvironmentUIDLabel:                          string(environment.UID),
			environmentapi.EnvironmentRuntimeCredentialMetadataKey: "0123456789abcdef0123456789abcdef",
		},
	}}
	takeOver := func() {
		terminateWriter(t, db, recordstore.WriterKey(key.Namespace, key.Name))
		// Advance just this claim to expiry without draining the old process.
		var uid string
		if err := db.QueryRowContext(ctx, `UPDATE environment_record SET controller_until=clock_timestamp()
			WHERE uid=$1 AND controller_owner=$2 RETURNING uid`, environment.UID, old.Ownership.Holder).Scan(&uid); err != nil {
			t.Fatal(err)
		}
		if err := objects.Create(ctx, pod); err != nil {
			t.Fatal(err)
		}
		if _, err := next.Reconcile(ctx, req); err != nil {
			t.Fatal(err)
		}
	}
	delayed := delayedCredentials{Lifecycle: credentials}
	if duringInspect {
		delayed.beforeInspect = takeOver
	} else {
		delayed.beforeRevoke = takeOver
	}
	old.Credentials = delayed
	if _, err := old.Reconcile(ctx, req); !errors.Is(err, want) {
		t.Fatalf("old pass returned %v, want %v", err, want)
	}
	current, err := next.Rows.Get(ctx, key)
	if err != nil {
		t.Fatal(err)
	}
	if ok, err := next.Rows.CheckController(ctx, current, next.Ownership.Holder); err != nil || !ok {
		t.Fatalf("successor owns Environment: %v, err: %v", ok, err)
	}
	if got, err := credentials.Inspect(ctx, owner); err != nil || got == nil || got.RequestedPodUID != pod.UID {
		t.Fatalf("successor binding after stale pass: %+v, err: %v", got, err)
	}
}
