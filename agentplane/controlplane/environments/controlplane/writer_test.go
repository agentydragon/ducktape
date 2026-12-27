package controlplane

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/client/reference"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/environmentapi"
	sandboxcontroller "github.com/agentydragon/ducktape/agentplane/controlplane/environments/internal/controller"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/internal/environmentclaims"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/internal/recordstore"
	recordstoretesting "github.com/agentydragon/ducktape/agentplane/controlplane/environments/internal/recordstore/testing"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/testing/testscheme"
	"github.com/agentydragon/ducktape/agentplane/identity/credentials/registration"
	"github.com/agentydragon/ducktape/agentplane/identity/credentials/requester"
	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	policyservicetesting "github.com/agentydragon/ducktape/agentplane/policy/testing/policyservice"
	corev1 "k8s.io/api/core/v1"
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
	policy := policyservicetesting.New(t, key.Namespace, peertls.SandboxControllerURI)
	identity := policy.CreateIdentityAndWait(t, "worker")
	sb := &environmentapi.Environment{
		ObjectMeta: metav1.ObjectMeta{Namespace: key.Namespace, Name: key.Name, Generation: 1},
		Spec: environmentapi.EnvironmentSpec{
			Template: "runner", TemplateUID: "00000000-0000-4000-8000-000000000001",
			Identity: &environmentapi.IdentityRef{Name: identity.Name, UID: identity.UID},
		},
	}
	recordstoretesting.Record(t, db, sb)
	credentials := policy.WorkloadLifecycle(t)
	owner := requester.ForEnvironment(key.Namespace, key.Name, sb.UID)
	if _, err := credentials.Ensure(ctx, requester.Request{
		Owner: owner, Subject: registration.Identity{Name: identity.Name, UID: types.UID(identity.UID)},
	}); err != nil {
		t.Fatal(err)
	}
	objects := clientfake.NewClientBuilder().WithScheme(testscheme.New(t)).Build()
	replica := func(holder string, rows *recordstore.Store) *sandboxcontroller.Reconciler {
		return &sandboxcontroller.Reconciler{
			Ownership:  sandboxcontroller.Ownership{Holder: holder, Duration: 2 * time.Minute},
			WithWriter: (&writerGate{namespace: key.Namespace, locks: db, timeout: time.Minute}).run,
			Kube:       sandboxcontroller.NewKubernetesBackend(objects, objects, false, rows),
			Rows:       rows, Templates: rows, Namespace: key.Namespace, Now: time.Now,
			Claims: environmentclaims.Disabled(), Credentials: credentials, Identities: policy.View(),
		}
	}
	old, next := replica("old", stores[0]), replica("next", stores[1])

	// The stopping controller saw no Pod. Keep its call on the stack while
	// the new owner observes a late Pod and binds the same registration.
	pod := &corev1.Pod{ObjectMeta: metav1.ObjectMeta{
		Namespace: key.Namespace, Name: key.Name, UID: "late-pod",
		Labels: map[string]string{
			reference.SandboxUIDLabel:                              string(sb.UID),
			environmentapi.EnvironmentRuntimeCredentialMetadataKey: "0123456789abcdef0123456789abcdef",
		},
	}}
	takeOver := func() {
		terminateWriter(t, db, recordstore.WriterKey(key.Namespace, key.Name))
		// Advance just this claim to expiry without draining the old process.
		var uid string
		if err := db.QueryRowContext(ctx, `UPDATE sandbox_record SET controller_until=clock_timestamp()
			WHERE uid=$1 AND controller_owner=$2 RETURNING uid`, sb.UID, old.Ownership.Holder).Scan(&uid); err != nil {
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
		t.Fatalf("successor owns Sandbox: %v, err: %v", ok, err)
	}
	if got, err := credentials.Inspect(ctx, owner); err != nil || got == nil || got.RequestedPodUID != pod.UID {
		t.Fatalf("successor binding after stale pass: %+v, err: %v", got, err)
	}
}
