// Package recordstoretesting runs a listening Sandbox record store for tests, and changes its rows behind its back.
package recordstoretesting

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/environmentapi"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/internal/recordstore"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/templatespec"
	"github.com/agentydragon/ducktape/agentplane/proto/volumepb"
	"github.com/agentydragon/ducktape/agentplane/testing/postgres"
	"github.com/google/uuid"
	"github.com/lib/pq"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/types"
)

// refusal is the SQLSTATE of a write RefuseWrites refuses.
const refusal = "ZR001"

var database *postgres.Database

// RunTests migrates the template once per test binary. Each store still runs its normal
// startup migration check on an isolated clone. Call it from TestMain.
func RunTests(run func() int) int {
	return postgres.RunIntegrationTests(run, recordstore.Up, &database)
}

// Listening returns a listening record store and its isolated database.
func Listening(t *testing.T) (*recordstore.Store, *sql.DB) {
	t.Helper()
	stores, db := Replicas(t, 1)
	return stores[0], db
}

// Replicas are n listening record stores on one database of the test's own, as n replicas of the service hold them,
// and that database.
func Replicas(t *testing.T, n int) ([]*recordstore.Store, *sql.DB) {
	t.Helper()
	if database == nil {
		t.Fatal("the record store requires PostgreSQL: call recordstoretesting.RunTests from TestMain")
	}
	url := database.Clone(t)
	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	defer cancel()
	stores := make([]*recordstore.Store, n)
	for i := range stores {
		records, err := recordstore.Open(ctx, url, 4)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			if err := records.Close(); err != nil {
				t.Error(err)
			}
		})
		if err := records.Listen(ctx); err != nil {
			t.Fatal(err)
		}
		stores[i] = records
	}
	return stores, postgres.Open(t, url)
}

// Record writes sandbox as its row, with the Sandbox's own UID and resource version, and notifies its change as a
// store write does. A Sandbox without a UID gets a new one, and one without a resource version the next, as a store
// write gives it; Record sets both on sandbox. Tests use it to record a Sandbox whose UID they chose, and to change a
// row behind its writers' backs.
func Record(t *testing.T, db *sql.DB, environment *environmentapi.Environment) {
	t.Helper()
	if environment.UID == "" {
		environment.UID = types.UID(uuid.NewString())
	}
	var identityName, identityUID string
	if ref := environment.Spec.Identity; ref != nil && ref.UID != "" {
		identityName, identityUID = ref.Name, ref.UID
	}
	tx, err := db.BeginTx(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.ExecContext(t.Context(), `DELETE FROM runtime_assignment WHERE environment_uid=(SELECT uid FROM sandbox_record WHERE namespace=$1 AND name=$2)`, environment.Namespace, environment.Name); err != nil {
		t.Fatal(err)
	}
	// Reusing a name replaces the parent. Cascade the old incarnation's fields
	// and receipt before inserting the successor, without mutating a UID.
	if _, err := tx.ExecContext(t.Context(), `DELETE FROM sandbox_record
		WHERE namespace=$1 AND name=$2 AND uid<>$3`, environment.Namespace, environment.Name, environment.UID); err != nil {
		t.Fatal(err)
	}
	if err := tx.QueryRowContext(t.Context(), `INSERT INTO sandbox_record
		(uid, namespace, name, resource_version, template_uid, acting_identity_name, acting_identity_uid)
		VALUES ($1, $2, $3, COALESCE(NULLIF($4, '')::bigint, nextval('sandbox_record_version')),
			NULLIF($5, '')::uuid, NULLIF($6, ''), NULLIF($7, '')::uuid)
		ON CONFLICT (namespace, name)
		DO UPDATE SET resource_version = EXCLUDED.resource_version,
			acting_identity_name = EXCLUDED.acting_identity_name, acting_identity_uid = EXCLUDED.acting_identity_uid
		WHERE sandbox_record.uid = EXCLUDED.uid
		RETURNING resource_version::text`,
		environment.UID, environment.Namespace, environment.Name, environment.Revision, environment.Spec.TemplateUID, identityName, identityUID).Scan(&environment.Revision); err != nil {
		t.Fatal(err)
	}
	if err := recordstore.ReplaceFields(t.Context(), tx, environment); err != nil {
		t.Fatal(err)
	}
	if a := environment.Status.RuntimeAssignment; a != nil {
		port := a.Port
		if port == 0 && a.IncarnationUID != "" {
			port = environmentapi.EnvironmentRuntimeServicePort
		}
		if _, err := tx.ExecContext(t.Context(), `INSERT INTO runtime_assignment
 (environment_uid,generation,incarnation_uid,host,port,expected_peer_uri,admission,accepted_boot_id)
 VALUES ($1,$2,NULLIF($3,''),NULLIF($4,''),NULLIF($5,0),NULLIF($6,''),$7,NULLIF($8,''))`,
			environment.UID, a.Generation, a.IncarnationUID, a.Host, port, a.ExpectedPeerURI, strings.TrimPrefix(a.Admission.String(), "RUNTIME_ADMISSION_"), a.AcceptedBootID); err != nil {
			t.Fatal(err)
		}
	}
	notifyAndCommit(t, tx, environment.Namespace+"/"+environment.Name)
}

// Forget deletes the named Sandbox's row and notifies its change as a store write does.
func Forget(t *testing.T, db *sql.DB, name types.NamespacedName) {
	t.Helper()
	notified(t, db, name.Namespace+"/"+name.Name, `DELETE FROM sandbox_record WHERE namespace = $1 AND name = $2
		RETURNING resource_version::text`, name.Namespace, name.Name)
}

// RefuseWrites fails the write after all dependent fields have been inserted.
// The SQL condition can inspect the new fields via NEW.environment_uid.
func RefuseWrites(t *testing.T, db *sql.DB, condition string) (allow func()) {
	t.Helper()
	if _, err := db.ExecContext(t.Context(), `CREATE FUNCTION refuse_sandbox_record_write() RETURNS trigger
		LANGUAGE plpgsql AS $$
		BEGIN
			IF `+condition+` THEN
				RAISE EXCEPTION 'the test refuses this Sandbox record write' USING ERRCODE = '`+refusal+`';
			END IF;
			RETURN NEW;
		END $$;
		CREATE TRIGGER refuse_sandbox_record_write AFTER INSERT ON environment_record_details
			FOR EACH ROW EXECUTE FUNCTION refuse_sandbox_record_write()`); err != nil {
		t.Fatal(err)
	}
	return func() {
		t.Helper()
		if _, err := db.ExecContext(t.Context(), `DROP TRIGGER refuse_sandbox_record_write ON environment_record_details;
			DROP FUNCTION refuse_sandbox_record_write()`); err != nil {
			t.Fatal(err)
		}
	}
}

// Refused reports whether err is, or wraps, a write RefuseWrites refused.
func Refused(err error) bool {
	var failed *pq.Error
	return errors.As(err, &failed) && failed.Code == refusal
}

// notified runs one statement that must change one row and return one value, which it returns, and notifies key on
// recordstore.Channel in its transaction.
func notified(t *testing.T, db *sql.DB, key, statement string, args ...any) string {
	t.Helper()
	tx, err := db.BeginTx(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback() }()
	var returned string
	if err := tx.QueryRowContext(t.Context(), statement, args...).Scan(&returned); err != nil {
		t.Fatalf("change one row: %v", err)
	}
	notifyAndCommit(t, tx, key)
	return returned
}

func notifyAndCommit(t *testing.T, tx *sql.Tx, key string) {
	t.Helper()
	if _, err := tx.ExecContext(t.Context(), `SELECT pg_notify($1, $2)`, recordstore.Channel, key); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
}

// ChangeWithLostNotice writes sandbox over its row at the next resource version, which it sets on sandbox, without the
// notice a store write sends, then ends the LISTEN connection of the store on db, which reconnects at once. The store
// is left as after a change committed while its listener was down: only the connection change tells it to read again.
func ChangeWithLostNotice(t *testing.T, db *sql.DB, environment *environmentapi.Environment) {
	t.Helper()
	tx, err := db.BeginTx(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback() }()
	if err := tx.QueryRowContext(t.Context(), `UPDATE sandbox_record SET resource_version = nextval('sandbox_record_version')
		WHERE uid = $1 RETURNING resource_version::text`, environment.UID).Scan(&environment.Revision); err != nil {
		t.Fatal(err)
	}
	if err := recordstore.ReplaceFields(t.Context(), tx, environment); err != nil {
		t.Fatal(err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	// The listener's last statement is its LISTEN unless something pinged it (Store.Ready).
	var terminated int
	if err := db.QueryRowContext(t.Context(), `SELECT count(pg_terminate_backend(pid)) FROM pg_stat_activity
		WHERE datname = current_database() AND query ILIKE 'LISTEN %'`).Scan(&terminated); err != nil || terminated != 1 {
		t.Fatalf("terminated %d listeners, %v; want the store's one", terminated, err)
	}
}

// LaunchStorage installs a state-only Pod template and pins a fresh HarnessStore.
func LaunchStorage(t *testing.T, store *recordstore.Store, namespace, template string) string {
	t.Helper()
	ctx := t.Context()
	layout := templatespec.VolumeLayout{Type: templatespec.DirectoryTree}
	spec := &templatespec.EnvironmentTemplateSpec{
		Pod:         &corev1.PodTemplateSpec{},
		StateVolume: templatespec.StateVolume{Name: "state", Layout: layout},
	}
	if _, err := store.CreateTemplate(ctx, template, spec, nil); err != nil {
		t.Fatal(err)
	}
	return HarnessStore(t, store, namespace)
}

// HarnessStore pins a pooled store for a launch against an existing template.
func HarnessStore(t *testing.T, store *recordstore.Store, namespace string) string {
	t.Helper()
	ctx := t.Context()
	layout := templatespec.VolumeLayout{Type: templatespec.DirectoryTree}
	pool, err := store.CreateStoragePool(ctx, recordstore.StoragePool{Name: "launch", Kubernetes: recordstore.KubernetesPool{StorageClass: "fast"}}, "test", "launch")
	if err != nil {
		t.Fatal(err)
	}
	v, err := store.CreatePoolVolume(ctx, recordstore.Volume{UID: uuid.New(), PoolUID: pool.UID, Purpose: volumepb.VolumePurpose_VOLUME_PURPOSE_HARNESS_STORE, Layout: layout, CapacityBytes: 1 << 30})
	if err != nil {
		t.Fatal(err)
	}
	if err := store.PinClaim(ctx, v.UID, recordstore.ClaimPin{Namespace: namespace, Name: "claim-" + v.UID.String(), UID: uuid.NewString()}); err != nil {
		t.Fatal(err)
	}
	return v.UID.String()
}
