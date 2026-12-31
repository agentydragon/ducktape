package migrations

import (
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/github_observer/internal/sources/github/storagecodec"
	"github.com/agentydragon/ducktape/agentplane/postgres/background"
	"github.com/agentydragon/ducktape/agentplane/testing/postgres"
)

func TestBinaryUpgradeAcrossWriters(t *testing.T) {
	db := cloneDatabase(t)
	ctx := t.Context()
	provider, err := schema.Provider(db)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := provider.UpTo(ctx, 65); err != nil {
		t.Fatal(err)
	}
	postgres.Exec(t, db, `INSERT INTO github_repository VALUES(1,'test-owner/test-repository')`)
	const check = `{"repositoryId":1,"headSha":"test","id":9007199254740993,"name":"a\u0000b","status":"queued","detailsUrl":"","observedAt":"2026-01-01T00:00:00.12Z"}`
	postgres.Exec(t, db, `INSERT INTO github_commit_current
 (app_id,installation_id,repository_id,head_sha,event,entity_key,last_sequence,payload_json)
 VALUES (2,3,1,'test','check_run','test',1,$1)`, check)
	const receipt = `INSERT INTO github_delivery(position,app_id,installation_id,repository_id,delivery_id,event,digest,fact_json)
 VALUES ($1,2,3,1,gen_random_uuid(),$2,'test',$3)`
	postgres.Exec(t, db, receipt, 10, "status", `{"updated_at":"2026-01-01T00:00:00Z"}`)
	postgres.Exec(t, db, receipt, 20, "push", `{"after":"test","ref":"refs/heads/test"}`)
	postgres.Exec(t, db, receipt, 25, "check_run", `{"check_run":{"id":1,"pull_requests":{}}}`)
	postgres.Exec(t, db, receipt, 30, "status", "null")
	postgres.Exec(t, db, `INSERT INTO github_delivery_work VALUES(10,'{"HeadSHA":"test","Repository":{"ID":1,"Name":"test-owner/test-repository"}}')`)
	if _, err := provider.UpTo(ctx, 69); err != nil {
		t.Fatal(err)
	}
	if postgres.Count(t, db, "SELECT count(*) FROM github_commit_current WHERE payload_proto IS NOT NULL") != 0 {
		t.Fatal("startup converted observations")
	}
	options := background.Options{Lease: time.Minute, LockTimeout: time.Second, Poll: time.Second, MaxRetainedWAL: 1 << 30}
	for _, table := range observationTables {
		if err := Background.RequireFinished(table.migrationName(), options)(ctx, db); err != nil {
			t.Fatal(err)
		}
	}
	var wire []byte
	if err := db.QueryRowContext(ctx, "SELECT payload_proto FROM github_commit_current").Scan(&wire); err != nil {
		t.Fatal(err)
	}
	if got, err := storagecodec.ReadObservation(wire); err != nil || string(got) != check {
		t.Fatalf("migrated check = %s, %v", got, err)
	}
	if postgres.Count(t, db, "SELECT count(*) FROM github_delivery_work WHERE projection_proto IS NOT NULL") != 1 {
		t.Fatal("work not migrated")
	}
	// Old upserts must not leave stale proto bytes or bypass SQL projections.
	postgres.Exec(t, db, `UPDATE github_commit_current SET payload_json='{"id":2,"status":"completed"}'`)
	if postgres.Count(t, db, `SELECT count(*) FROM github_commit_current WHERE payload_proto IS NULL AND check_status='completed' AND provider_id=2`) != 1 {
		t.Fatal("old upsert left stale state")
	}
	locked, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer locked.Rollback()
	if _, err := locked.ExecContext(ctx, "SELECT position FROM github_delivery WHERE position=10 FOR UPDATE"); err != nil {
		t.Fatal(err)
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	step, err := deliveryBatch(ctx, tx, nil)
	if err != nil {
		t.Fatal(err)
	}
	if step.Rows != 2 || step.Skipped != 1 || step.Next == nil || *step.Next != 30 {
		t.Fatalf("step %+v", step)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	if err := locked.Rollback(); err != nil {
		t.Fatal(err)
	}
	if err := Background.RequireFinished(deliveryMigration, options)(ctx, db); err != nil {
		t.Fatal(err)
	}
	// An old replica commits behind the cursor after finished_at.
	postgres.Exec(t, db, receipt, 5, "issue_comment", `{"comment":{"updated_at":"2026-01-01T00:00:00Z"}}`)
	postgres.Exec(t, db, receipt, 4, "pull_request", `{"ref":"test","after":"test","pull_request":{"number":1.5}}`)
	if err := DrainOverlap(ctx, db); err != nil {
		t.Fatal(err)
	}
	if postgres.Count(t, db, `SELECT count(*) FROM github_delivery WHERE position IN (4,25) AND fact_proto IS NOT NULL
 AND push_ref IS NULL AND push_after IS NULL AND provider_updated_at IS NULL`) != 2 {
		t.Fatal("malformed facts not isolated")
	}
	if postgres.Count(t, db, "SELECT count(*) FROM github_delivery_overlap") != 0 {
		t.Fatal("overlap queue not drained")
	}
	if postgres.Count(t, db, `SELECT count(*) FROM github_delivery WHERE fact_proto IS NOT NULL AND
 (provider_updated_at='2026-01-01T00:00:00Z' OR (push_ref='refs/heads/test' AND push_after='test'))`) != 3 {
		t.Fatal("missing delivery or derived fields")
	}
	// The initial cursor already passed the old upsert. A distinct background
	// pass after v65 retires must retain the replacement, not the original check.
	if _, err := provider.UpTo(ctx, 70); err != nil {
		t.Fatal(err)
	}
	for _, table := range observationTables {
		if err := Background.RequireFinished(table.catchUpName(), options)(ctx, db); err != nil {
			t.Fatal(err)
		}
	}
	if err := db.QueryRowContext(ctx, "SELECT payload_proto FROM github_commit_current").Scan(&wire); err != nil {
		t.Fatal(err)
	}
	if got, err := storagecodec.ReadObservation(wire); err != nil || string(got) != `{"id":2,"status":"completed"}` {
		t.Fatalf("catch-up check = %s, %v", got, err)
	}
	postgres.Exec(t, db, receipt, 3, "push", `{"after":"test"}`)
	if _, err := provider.UpTo(ctx, 72); err == nil {
		t.Fatal("cutover succeeded before last legacy receipt was converted")
	}
	if err := DrainOverlap(ctx, db); err != nil {
		t.Fatal(err)
	}
	if _, err := provider.UpTo(ctx, 72); err != nil {
		t.Fatal(err)
	}
	// An unexpected old receipt after cutover must block contraction.
	postgres.Exec(t, db, receipt, 2, "push", `{"ref":"refs/heads/test","after":"late"}`)
	if _, err := provider.UpTo(ctx, 73); err == nil {
		t.Fatal("contract discarded a late receipt")
	}
	if err := DrainOverlap(ctx, db); err != nil {
		t.Fatal(err)
	}
	if err := Up(ctx, db); err != nil {
		t.Fatal(err)
	}
	if err := db.QueryRowContext(ctx, "SELECT payload_proto FROM github_commit_current").Scan(&wire); err != nil {
		t.Fatal(err)
	}
	if got, err := storagecodec.ReadObservation(wire); err != nil || string(got) != `{"id":2,"status":"completed"}` {
		t.Fatalf("contracted current check = %s, %v", got, err)
	}
	if err := db.QueryRowContext(ctx, "SELECT fact_proto FROM github_delivery WHERE position=25").Scan(&wire); err != nil {
		t.Fatal(err)
	}
	if got, err := storagecodec.ReadFact(wire); err != nil || string(got) != `{"check_run":{"id":1,"pull_requests":{}}}` {
		t.Fatalf("contracted replay-only fact = %s, %v", got, err)
	}
	if got := postgres.Count(t, db, `SELECT count(*) FROM github_delivery WHERE push_after='late' AND position=2 AND fact_proto IS NOT NULL`); got != 1 {
		t.Fatal("contract lost late push")
	}
}

func TestObservationBatchSkipsLockedRowsAndResumes(t *testing.T) {
	db := cloneDatabase(t)
	ctx := t.Context()
	provider, err := schema.Provider(db)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := provider.UpTo(ctx, 69); err != nil {
		t.Fatal(err)
	}
	postgres.Exec(t, db, `INSERT INTO github_repository VALUES(1,'test-owner/test-repository')`)
	const comment = `{"body":"a\ud800b"}`
	postgres.Exec(t, db, `INSERT INTO github_comment_event
 (app_id,installation_id,repository_id,pull_request_number,event,comment_id,updated_at,body_digest,payload)
 SELECT 2,3,1,7,'issue_comment',id,now(),'test',CASE WHEN id=1 THEN $1::json ELSE '{}'::json END FROM generate_series(1,150) id`, comment)
	locked, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer locked.Rollback()
	if _, err := locked.ExecContext(ctx, "SELECT sequence FROM github_comment_event WHERE sequence=1 FOR UPDATE"); err != nil {
		t.Fatal(err)
	}
	table := observationTable{"github_comment_event", "sequence"}
	run := func(after *[]string) background.Step[[]string] {
		t.Helper()
		tx, err := db.BeginTx(ctx, nil)
		if err != nil {
			t.Fatal(err)
		}
		defer tx.Rollback()
		if _, err := tx.ExecContext(ctx, "SET LOCAL lock_timeout='1s'"); err != nil {
			t.Fatal(err)
		}
		step, err := table.batch(ctx, tx, after)
		if err != nil {
			t.Fatal(err)
		}
		if err := tx.Commit(); err != nil {
			t.Fatal(err)
		}
		return step
	}
	first := run(nil)
	if first.Skipped != 1 || first.Rows == 0 || first.Rows >= 149 || first.Next == nil {
		t.Fatalf("first batch %+v", first)
	}
	if err := locked.Rollback(); err != nil {
		t.Fatal(err)
	}
	second := run(first.Next)
	if first.Rows+second.Rows != 149 || second.Skipped != 0 {
		t.Fatalf("resumed batch %+v", second)
	}
	if repair := run(nil); repair.Rows != 1 || repair.Skipped != 0 {
		t.Fatalf("repair batch %+v", repair)
	}
	var wire []byte
	if err := db.QueryRowContext(ctx, "SELECT payload_proto FROM github_comment_event WHERE sequence=1").Scan(&wire); err != nil {
		t.Fatal(err)
	}
	if got, err := storagecodec.ReadObservation(wire); err != nil || string(got) != comment {
		t.Fatalf("replayed comment = %s, %v", got, err)
	}
}
