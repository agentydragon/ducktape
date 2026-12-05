package recordstore

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"testing"
	"time"

	sandboxapi "github.com/agentydragon/ducktape/agentplane/sandboxes/api"
	"github.com/agentydragon/ducktape/agentplane/testing/postgres"
	"github.com/agentydragon/ducktape/agentplane/testing/testscheme"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	ctrl "sigs.k8s.io/controller-runtime"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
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

func testSandbox(name string, uid types.UID, template string) *sandboxapi.Sandbox {
	return &sandboxapi.Sandbox{
		ObjectMeta: metav1.ObjectMeta{Namespace: testNamespace, Name: name, UID: uid, ResourceVersion: "7"},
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

func mirroredAt(t *testing.T, db *sql.DB, uid types.UID) time.Time {
	t.Helper()
	var at time.Time
	if err := db.QueryRowContext(t.Context(), `SELECT mirrored_at FROM sandbox_record WHERE uid = $1`, uid).Scan(&at); err != nil {
		t.Fatal(err)
	}
	return at
}

func put(t *testing.T, store *Store, sandbox *sandboxapi.Sandbox) {
	t.Helper()
	if err := store.Put(t.Context(), sandbox); err != nil {
		t.Fatal(err)
	}
}

func TestPutKeepsTheLatestRecordOfEachName(t *testing.T) {
	store, db := openMigrated(t)
	put(t, store, testSandbox("test-box", firstUID, "test-template-a"))
	got := recorded(t, db, firstUID)
	if got == nil || got.Spec.Template != "test-template-a" || got.Kind != sandboxapi.SandboxKind ||
		got.APIVersion != sandboxapi.GroupVersion.String() || got.ResourceVersion != "" {
		t.Fatalf("recorded Sandbox = %+v, want the put record with its kind and no resource version", got)
	}
	first := mirroredAt(t, db, firstUID)

	// A new resource version alone is no change.
	unchanged := testSandbox("test-box", firstUID, "test-template-a")
	unchanged.ResourceVersion = "8"
	put(t, store, unchanged)
	if at := mirroredAt(t, db, firstUID); !at.Equal(first) {
		t.Fatalf("an unchanged record was rewritten at %v", at)
	}
	put(t, store, testSandbox("test-box", firstUID, "test-template-b"))
	if got := recorded(t, db, firstUID); got.Spec.Template != "test-template-b" {
		t.Fatalf("template after the update = %q", got.Spec.Template)
	}

	// The name's next Sandbox replaces the deleted one's row.
	put(t, store, testSandbox("test-box", secondUID, "test-template-a"))
	if recorded(t, db, firstUID) != nil || recorded(t, db, secondUID) == nil {
		t.Fatal("the recreated Sandbox did not replace its predecessor's row")
	}
}

func TestSweepDropsRowsOfDeletedSandboxesButNotOfNewerOnes(t *testing.T) {
	store, db := openMigrated(t)
	put(t, store, testSandbox("test-kept", firstUID, "test-template-a"))
	put(t, store, testSandbox("test-deleted", secondUID, "test-template-a"))
	elsewhere := testSandbox("test-elsewhere", thirdUID, "test-template-a")
	elsewhere.Namespace = "test-other-sandboxes"
	put(t, store, elsewhere)

	created := types.UID("00000000-0000-0000-0000-000000000004")
	err := store.Sweep(t.Context(), testNamespace, func(ctx context.Context) ([]types.UID, error) {
		// A Sandbox created after the listing is mirrored before the sweep deletes.
		put(t, store, testSandbox("test-created", created, "test-template-a"))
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
	sandbox := testSandbox("test-box", firstUID, "test-template-a")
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
