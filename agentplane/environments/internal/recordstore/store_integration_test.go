package recordstore

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"testing"

	sandboxapi "github.com/agentydragon/ducktape/agentplane/sandboxes/api"
	"github.com/agentydragon/ducktape/agentplane/testing/postgres"
	"github.com/agentydragon/ducktape/agentplane/testing/testscheme"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
	"sigs.k8s.io/controller-runtime/pkg/client/interceptor"
)

const (
	testNamespace = "test-sandboxes"
	firstUID      = types.UID("00000000-0000-0000-0000-000000000001")
	secondUID     = types.UID("00000000-0000-0000-0000-000000000002")
	thirdUID      = types.UID("00000000-0000-0000-0000-000000000003")
)

func openMigrated(t *testing.T) (*Store, *sql.DB) {
	t.Helper()
	url := integrationDatabase.Clone(t)
	store, err := Open(t.Context(), url, 4)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := store.Close(); err != nil {
			t.Error(err)
		}
	})
	return store, postgres.Open(t, url)
}

func testSandbox(name string, uid types.UID, template, resourceVersion string) *sandboxapi.Sandbox {
	return &sandboxapi.Sandbox{
		ObjectMeta: metav1.ObjectMeta{Namespace: testNamespace, Name: name, UID: uid, ResourceVersion: resourceVersion},
		Spec:       sandboxapi.SandboxSpec{Template: template, Running: true},
	}
}

// recorded is the Sandbox stored under uid, or nil without a row.
func recorded(t *testing.T, db *sql.DB, uid types.UID) *sandboxapi.Sandbox {
	t.Helper()
	var object []byte
	err := db.QueryRowContext(t.Context(), `SELECT object FROM sandbox_record WHERE uid = $1`, uid).Scan(&object)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		t.Fatal(err)
	}
	var sandbox sandboxapi.Sandbox
	if err := json.Unmarshal(object, &sandbox); err != nil {
		t.Fatal(err)
	}
	return &sandbox
}

func put(t *testing.T, store *Store, sandbox *sandboxapi.Sandbox) {
	t.Helper()
	if err := store.Put(t.Context(), sandbox); err != nil {
		t.Fatal(err)
	}
}

func TestPutKeepsTheNewestRecordOfEachName(t *testing.T) {
	store, db := openMigrated(t)
	put(t, store, testSandbox("test-box", firstUID, "test-template-a", "7"))
	got := recorded(t, db, firstUID)
	if got == nil || got.Spec.Template != "test-template-a" || got.Kind != sandboxapi.SandboxKind ||
		got.APIVersion != sandboxapi.GroupVersion.String() || got.ResourceVersion != "" {
		t.Fatalf("recorded Sandbox = %+v, want the put record with its kind and no resource version", got)
	}

	put(t, store, testSandbox("test-box", firstUID, "test-template-stale", "6"))
	put(t, store, testSandbox("test-box", firstUID, "test-template-b", "8"))
	if got := recorded(t, db, firstUID); got.Spec.Template != "test-template-b" {
		t.Fatalf("template = %q, want the newest copy's", got.Spec.Template)
	}

	// The name's next Sandbox replaces the deleted one's row, and a late copy of the deleted one does not bring it
	// back. Versions compare as numbers: 10 is newer than 9.
	put(t, store, testSandbox("test-box", secondUID, "test-template-a", "10"))
	put(t, store, testSandbox("test-box", firstUID, "test-template-b", "9"))
	if recorded(t, db, firstUID) != nil || recorded(t, db, secondUID) == nil {
		t.Fatal("the row is not the recreated Sandbox's")
	}
}

func TestReplaceChangesOnlyAnExistingRow(t *testing.T) {
	store, db := openMigrated(t)
	ctx := t.Context()
	if err := store.Replace(ctx, testSandbox("test-box", firstUID, "test-template-a", "7")); err != nil {
		t.Fatal(err)
	}
	if recorded(t, db, firstUID) != nil {
		t.Fatal("an update of a Sandbox without a row inserted one")
	}
	put(t, store, testSandbox("test-box", firstUID, "test-template-a", "7"))
	for _, version := range []string{"9", "8"} {
		if err := store.Replace(ctx, testSandbox("test-box", firstUID, "test-template-"+version, version)); err != nil {
			t.Fatal(err)
		}
	}
	if got := recorded(t, db, firstUID); got.Spec.Template != "test-template-9" {
		t.Fatalf("template = %q, want the newest replacement's", got.Spec.Template)
	}
}

func TestSweepDropsRowsOfDeletedSandboxesButNotOfNewerOnes(t *testing.T) {
	store, db := openMigrated(t)
	put(t, store, testSandbox("test-kept", firstUID, "test-template-a", "7"))
	put(t, store, testSandbox("test-deleted", secondUID, "test-template-a", "7"))
	elsewhere := testSandbox("test-elsewhere", thirdUID, "test-template-a", "7")
	elsewhere.Namespace = "test-other-sandboxes"
	put(t, store, elsewhere)

	created := types.UID("00000000-0000-0000-0000-000000000004")
	err := store.Sweep(t.Context(), testNamespace, func(ctx context.Context) ([]types.UID, error) {
		// A Sandbox created after the listing is mirrored before the sweep deletes.
		put(t, store, testSandbox("test-created", created, "test-template-a", "8"))
		return []types.UID{firstUID}, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if recorded(t, db, secondUID) != nil {
		t.Fatal("the deleted Sandbox's row survived the sweep")
	}
	for _, uid := range []types.UID{firstUID, thirdUID, created} {
		if recorded(t, db, uid) == nil {
			t.Fatalf("the sweep dropped %s", uid)
		}
	}
}

func TestMirrorFollowsASandboxUntilItIsGone(t *testing.T) {
	store, db := openMigrated(t)
	sandbox := testSandbox("test-box", firstUID, "test-template-a", "7")
	objects := fake.NewClientBuilder().WithScheme(testscheme.New(t)).WithObjects(sandbox).Build()
	mirror := &Mirror{Client: objects, Objects: objects, Store: store, Namespace: testNamespace}
	request := ctrl.Request{NamespacedName: types.NamespacedName{Namespace: testNamespace, Name: "test-box"}}

	if _, err := mirror.Reconcile(t.Context(), request); err != nil {
		t.Fatal(err)
	}
	if got := recorded(t, db, firstUID); got == nil || got.Spec.Template != "test-template-a" {
		t.Fatalf("mirrored Sandbox = %+v", got)
	}
	if err := objects.Delete(t.Context(), sandbox); err != nil {
		t.Fatal(err)
	}
	if _, err := mirror.Reconcile(t.Context(), request); err != nil {
		t.Fatal(err)
	}
	if recorded(t, db, firstUID) != nil {
		t.Fatal("the deleted Sandbox's row stayed")
	}
}

// A cache that has not seen the name's next Sandbox must not cost that Sandbox its row.
func TestMirrorDropsARowOnlyOnceTheAPIServerLacksItsName(t *testing.T) {
	store, db := openMigrated(t)
	scheme := testscheme.New(t)
	cache := fake.NewClientBuilder().WithScheme(scheme).Build()
	request := ctrl.Request{NamespacedName: types.NamespacedName{Namespace: testNamespace, Name: "test-box"}}

	put(t, store, testSandbox("test-box", firstUID, "test-template-a", "7"))
	recreated := testSandbox("test-box", secondUID, "test-template-b", "9")
	objects := fake.NewClientBuilder().WithScheme(scheme).WithObjects(recreated).Build()
	mirror := &Mirror{Client: cache, Objects: objects, Store: store, Namespace: testNamespace}
	if _, err := mirror.Reconcile(t.Context(), request); err != nil {
		t.Fatal(err)
	}
	if recorded(t, db, firstUID) != nil || recorded(t, db, secondUID) == nil {
		t.Fatal("the mirror did not record the Sandbox the API server returned")
	}

	// The next create happens just after the API server answers that the name is free, and writes its row through.
	created := testSandbox("test-box", thirdUID, "test-template-a", "11")
	mirror.Objects = interceptor.NewClient(fake.NewClientBuilder().WithScheme(scheme).Build(), interceptor.Funcs{
		Get: func(ctx context.Context, c client.WithWatch, key client.ObjectKey, obj client.Object, opts ...client.GetOption) error {
			err := c.Get(ctx, key, obj, opts...)
			store.Created(ctx, created)
			return err
		},
	})
	if _, err := mirror.Reconcile(t.Context(), request); err != nil {
		t.Fatal(err)
	}
	if recorded(t, db, thirdUID) == nil {
		t.Fatal("the mirror dropped the row of a Sandbox created after it read the API server")
	}
}

func TestRefreshRecordsTheAPIServersAnswer(t *testing.T) {
	store, db := openMigrated(t)
	scheme := testscheme.New(t)
	name := types.NamespacedName{Namespace: testNamespace, Name: "test-box"}
	put(t, store, testSandbox("test-box", firstUID, "test-template-a", "7"))

	deleting := testSandbox("test-box", firstUID, "test-template-a", "8")
	deleting.Finalizers = []string{"test-finalizer"}
	store.Refresh(t.Context(), fake.NewClientBuilder().WithScheme(scheme).WithObjects(deleting).Build(), name)
	if got := recorded(t, db, firstUID); got == nil || len(got.Finalizers) != 1 {
		t.Fatalf("recorded Sandbox = %+v, want the API server's current object", got)
	}
	store.Refresh(t.Context(), fake.NewClientBuilder().WithScheme(scheme).Build(), name)
	if recorded(t, db, firstUID) != nil {
		t.Fatal("the row of a Sandbox the API server no longer has stayed")
	}
}
