package recordstore

import (
	"testing"

	sandboxapi "github.com/agentydragon/ducktape/agentplane/sandboxes/api"
	"github.com/agentydragon/ducktape/agentplane/testing/testscheme"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
)

// Authoritative Records write rows alone and refuse a write with the API server's error, so callers' conflict retries
// and name checks work unchanged.
func TestAuthoritativeRecordsWriteRowsAndRefuseAsTheAPIServerWould(t *testing.T) {
	store, _ := openMigrated(t)
	ctx := t.Context()
	objects := fake.NewClientBuilder().WithScheme(testscheme.New(t)).Build()
	records := Records{Objects: objects, Store: store, Authoritative: true}

	sandbox := testSandbox("test-box", "", "test-template", "")
	if err := records.Create(ctx, sandbox); err != nil {
		t.Fatal(err)
	}
	if err := records.Create(ctx, testSandbox("test-box", "", "test-template", "")); !apierrors.IsAlreadyExists(err) {
		t.Fatalf("creating a taken name returned %v, want AlreadyExists", err)
	}
	stale := sandbox.DeepCopy()
	if err := records.WriteSpec(ctx, sandbox, func(spec *sandboxapi.SandboxSpec) { spec.Running = false }); err != nil {
		t.Fatal(err)
	}
	if err := records.WriteSpec(ctx, stale.DeepCopy(), func(spec *sandboxapi.SandboxSpec) { spec.WakeOnSend = true }); !apierrors.IsConflict(err) {
		t.Fatalf("a spec write at a stale version returned %v, want Conflict", err)
	}
	if err := records.RequestDeletion(ctx, stale); !apierrors.IsConflict(err) {
		t.Fatalf("a deletion request at a stale version returned %v, want Conflict", err)
	}

	var read sandboxapi.Sandbox
	if err := records.Reader().Get(ctx, client.ObjectKeyFromObject(sandbox), &read); err != nil {
		t.Fatal(err)
	}
	if read.Spec.Running || read.Spec.WakeOnSend || read.ResourceVersion != sandbox.ResourceVersion {
		t.Fatalf("read %+v, want the first spec write's record %s", read, sandbox.ResourceVersion)
	}
	if err := records.RequestDeletion(ctx, &read); err != nil {
		t.Fatal(err)
	}
	if get(t, store, sandbox).DeletionTimestamp == nil {
		t.Fatal("the deletion request left the row undeleted")
	}
	var resources sandboxapi.SandboxList
	if err := objects.List(ctx, &resources); err != nil || len(resources.Items) != 0 {
		t.Fatalf("the API server holds Sandboxes %v (%v), want none", resources.Items, err)
	}
}
