package recordstore

import (
	"database/sql"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/environmentapi"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
)

const (
	testNamespace = "test-sandboxes"
	firstUID      = types.UID("00000000-0000-0000-0000-000000000001")
	secondUID     = types.UID("00000000-0000-0000-0000-000000000002")
	thirdUID      = types.UID("00000000-0000-0000-0000-000000000003")
)

func openMigrated(t *testing.T) *Store {
	t.Helper()
	store, err := Open(t.Context(), integrationDatabase.Clone(t), 4)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := store.Close(); err != nil {
			t.Error(err)
		}
	})
	return store
}

func TestRenewalBlockedAcrossExpiryFencesOldObservation(t *testing.T) {
	ctx := t.Context()
	store := openMigrated(t)
	sb := testEnvironment("locked", firstUID, "pod", "1")
	put(t, store, sb)
	if ok, err := store.ClaimController(ctx, sb, "same", time.Minute); err != nil || !ok {
		t.Fatalf("initial claim: %v %v", ok, err)
	}
	next := sb.DeepCopy()
	tx, err := store.db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	var pid int
	if err := tx.QueryRowContext(ctx, "SELECT pg_backend_pid() FROM sandbox_record WHERE uid=$1 FOR UPDATE", sb.UID).Scan(&pid); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() {
		ok, err := store.ClaimController(ctx, next, "same", time.Minute)
		if err == nil && !ok {
			err = errors.New("renewal refused")
		}
		done <- err
	}()
	// Expire the claim after the renewal statement starts, without relying
	// on a particular scheduling delay or a short wall-clock deadline.
	deadline := time.Now().Add(5 * time.Second)
	for {
		var waiting bool
		if err := store.db.QueryRowContext(ctx, "SELECT EXISTS (SELECT FROM pg_stat_activity WHERE $1=ANY(pg_blocking_pids(pid)))", pid).Scan(&waiting); err != nil {
			t.Fatal(err)
		}
		if waiting {
			break
		}
		if time.Now().After(deadline) {
			t.Fatal("renewal did not wait for the row lock")
		}
		time.Sleep(10 * time.Millisecond)
	}
	if _, err := tx.ExecContext(ctx, "UPDATE sandbox_record SET controller_until=clock_timestamp() WHERE uid=$1", sb.UID); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if ok, err := store.CheckController(ctx, sb, "same"); err != nil || ok {
		t.Fatalf("stale observation after expiry: authorized=%v err=%v", ok, err)
	}
	if ok, err := store.CheckController(ctx, next, "same"); err != nil || !ok {
		t.Fatalf("fresh observation: authorized=%v err=%v", ok, err)
	}
}

func testEnvironment(name string, uid types.UID, template, resourceVersion string) *environmentapi.Environment {
	return &environmentapi.Environment{
		ObjectMeta: metav1.ObjectMeta{Namespace: testNamespace, Name: name, UID: uid, ResourceVersion: resourceVersion},
		Spec:       environmentapi.EnvironmentSpec{Template: template, Running: true},
	}
}

// recorded is the Sandbox stored under uid, or nil without a row.
func recorded(t *testing.T, db *sql.DB, uid types.UID) *environmentapi.Environment {
	t.Helper()
	var object []byte
	err := db.QueryRowContext(t.Context(), `SELECT object FROM sandbox_record WHERE uid = $1`, uid).Scan(&object)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		t.Fatal(err)
	}
	var environment environmentapi.Environment
	if err := json.Unmarshal(object, &environment); err != nil {
		t.Fatal(err)
	}
	return &environment
}

// put preserves the exact UID and revision required by fencing tests.
func put(t *testing.T, store *Store, environment *environmentapi.Environment) {
	t.Helper()
	tx, err := store.db.BeginTx(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.ExecContext(t.Context(), `INSERT INTO sandbox_record (uid, namespace, name, resource_version)
		VALUES ($1, $2, $3, $4)`, environment.UID, environment.Namespace, environment.Name, environment.ResourceVersion); err != nil {
		t.Fatal(err)
	}
	if err := ReplaceFields(t.Context(), tx, environment); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
}
