package recordstore

import (
	"context"
	"testing"
	"time"
)

func TestRestoreAndMove(t *testing.T) {
	ctx := t.Context()
	old := openMigrated(t)
	src := old.db
	url, dst := prepareSessions(t)
	mustExec(t, src, `INSERT INTO sandbox_record(uid,namespace,name,object,resource_version)
 SELECT gen_random_uuid(),'ns','box-'||i,json_build_object('payload',repeat('x',4096)),nextval('sandbox_record_version') FROM generate_series(1,5000) i`)
	restoreOld := integrationDatabase.DumpClone(t, src)
	restoreNew := integrationDatabase.DumpClone(t, dst)
	mustExec(t, src, "DELETE FROM sandbox_record")
	mustExec(t, dst, "DELETE FROM public.runner_gateway_dispatcher_goose_version")
	restoreOld()
	restoreNew()
	if err := Prepare(ctx, url); err != nil {
		t.Fatal(err)
	}
	if err := old.Listen(ctx); err != nil {
		t.Fatal(err)
	}
	signal, stop, err := old.Subscribe()
	if err != nil {
		t.Fatal(err)
	}
	defer stop()
	start := time.Now()
	if err := Copy(ctx, src, dst); err != nil {
		t.Fatal(err)
	}
	t.Log("initial copy", time.Since(start))
	tx, err := src.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, "DELETE FROM sandbox_record WHERE name='box-1'; NOTIFY sandbox_record_changes"); err != nil {
		t.Fatal(err)
	}
	short, cancel := context.WithTimeout(ctx, 500*time.Millisecond)
	defer cancel()
	if err := Cutover(short, src, dst); err == nil || short.Err() == nil {
		t.Fatalf("blocked cutover: %v", err)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	select {
	case <-signal:
	case <-time.After(5 * time.Second):
		t.Fatal("old listener")
	}
	start = time.Now()
	if err := Cutover(ctx, src, dst); err != nil {
		t.Fatal(err)
	}
	t.Log("final cutover", time.Since(start))
	raw, err := PublishedURL(ctx, dst, url)
	if err != nil || raw == "" {
		t.Fatal("publication", err)
	}
	next, err := Open(ctx, raw, 4)
	if err != nil {
		t.Fatal(err)
	}
	defer next.Close()
	if err := next.Listen(ctx); err != nil {
		t.Fatal(err)
	}
	wake, unsub, err := next.Subscribe()
	if err != nil {
		t.Fatal(err)
	}
	defer unsub()
	var n, revision int
	if err := next.db.QueryRowContext(ctx, "SELECT count(*),nextval('sandbox_record_version') FROM sandbox_record").Scan(&n, &revision); err != nil || n != 4999 || revision != 5001 {
		t.Fatalf("snapshot %d next %d: %v", n, revision, err)
	}
	mustExec(t, next.db, "NOTIFY sandbox_record_changes")
	select {
	case <-wake:
	case <-time.After(5 * time.Second):
		t.Fatal("new listener")
	}
	t.Log("cutover plus LISTEN and snapshot", time.Since(start))
}
