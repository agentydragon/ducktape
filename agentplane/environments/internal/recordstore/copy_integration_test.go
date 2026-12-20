package recordstore

import (
	"database/sql"
	"testing"
)

func mustExec(t *testing.T, db *sql.DB, q string) {
	t.Helper()
	if _, err := db.ExecContext(t.Context(), q); err != nil {
		t.Fatal(err)
	}
}

func TestCopyCatchesUp(t *testing.T) {
	src := openMigrated(t).db
	_, dst := prepareSessions(t)
	ctx := t.Context()
	mustExec(t, src, `
 INSERT INTO environment_template VALUES ('node',gen_random_uuid(),'{"text":"\u0000"}');
 INSERT INTO environment_template_create_key(name,caller,digest,template_uid,key_bytes)
 SELECT name,'caller','digest',uid,decode('ff0001','hex') FROM environment_template;
 INSERT INTO sandbox_record(uid,namespace,name,object,resource_version)
 VALUES ('00000000-0000-0000-0000-000000000001','ns','box','{"spec":{"bootstrap":"\u0000"}}',99999999999999999999);
 INSERT INTO runtime_assignment(environment_uid,generation,admission) SELECT uid,1,'SERVING' FROM sandbox_record;
 INSERT INTO environment_volume(uid,sandbox_uid,purpose,storage_class,capacity_bytes,layout,filesystem,allocation_started_at)
 SELECT gen_random_uuid(),uid,'Workspace','disk',4096,'DirectoryTree','',now() FROM sandbox_record;
 INSERT INTO environment_volume_kubernetes_claim SELECT uid,'ns','name','pin' FROM environment_volume;
 SELECT setval('sandbox_record_version',57)`)
	copyPass := func() {
		t.Helper()
		if err := Copy(ctx, src, dst); err != nil {
			t.Fatal(err)
		}
	}
	copyPass()
	// Roll back a mutation, change a parent without changing its children,
	// and delete a template without releasing its idempotency reservation.
	mustExec(t, src, "BEGIN; DELETE FROM environment_volume_kubernetes_claim; ROLLBACK; UPDATE sandbox_record SET resource_version=resource_version+1; DELETE FROM environment_template")
	copyPass()
	copyPass()
	var verified bool
	if err := dst.QueryRowContext(ctx, `SELECT (SELECT count(*) FROM environment_import.runtime_assignment)=1
 AND NOT EXISTS (SELECT FROM environment_import.environment_template)
 AND EXISTS (SELECT FROM environment_import.environment_template_create_key WHERE key_bytes=decode('ff0001','hex'))
 AND EXISTS (SELECT FROM environment_import.environment_volume_kubernetes_claim JOIN environment_import.environment_volume v ON v.uid=volume_uid WHERE sandbox_uid IS NOT NULL AND claim_uid='pin')
 AND EXISTS (SELECT FROM environment_import.sandbox_record WHERE resource_version=100000000000000000000)
 AND nextval('environment_import.sandbox_record_version')=58`).Scan(&verified); err != nil || !verified {
		t.Fatalf("delta lost state %v: %v", verified, err)
	}
	mustExec(t, src, "DELETE FROM sandbox_record")
	copyPass()
	mustExec(t, dst, "DO $$ BEGIN IF EXISTS (SELECT FROM environment_import.runtime_assignment) THEN RAISE EXCEPTION 'stale assignment'; END IF; END $$")
}
