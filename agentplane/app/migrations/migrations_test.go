package migrations

import (
	"context"
	"database/sql"
	"os"
	"sync"
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/postgres/migrate/migratetest"
	"github.com/agentydragon/ducktape/agentplane/testing/postgres"
)

var testDatabase *postgres.Database

func TestMain(m *testing.M) {
	os.Exit(postgres.RunIntegrationTests(m.Run, postgres.NoMigrations, &testDatabase))
}

func TestUpFreshDatabaseCreatesCurrentSchema(t *testing.T) {
	db := openDatabase(t)
	if err := Up(t.Context(), db); err != nil {
		t.Fatal(err)
	}
	assertGooseVersion(t, db)

	_, err := db.ExecContext(t.Context(), `
		INSERT INTO session_metadata (id, created_at)
		VALUES ('00000000-0000-0000-0000-000000000001', '2026-01-01T00:00:00Z')
	`)
	if err != nil {
		t.Fatal(err)
	}
	var archivedColumnExists bool
	if err := db.QueryRowContext(t.Context(), `
		SELECT EXISTS (
			SELECT 1
			  FROM information_schema.columns
			 WHERE table_schema = current_schema()
			   AND table_name = 'session_metadata'
			   AND column_name = 'archived'
		)
	`).Scan(&archivedColumnExists); err != nil {
		t.Fatal(err)
	}
	if archivedColumnExists {
		t.Fatal("current Session metadata schema retains the legacy archived column")
	}

	if err := Up(t.Context(), db); err != nil {
		t.Fatalf("second Up should be a no-op: %v", err)
	}
	assertGooseVersion(t, db)
}

func TestUpRejectsUnknownAndPartialSchemas(t *testing.T) {
	t.Run("unmarked partial app schema", func(t *testing.T) {
		db := openDatabase(t)
		postgres.Exec(t, db, `CREATE TABLE thread (id uuid PRIMARY KEY)`)
		if err := Up(t.Context(), db); err == nil {
			t.Fatal("Up accepted a partial unmarked app schema")
		}
		assertNoAppliedMigration(t, db)
		assertNotCreated(t, db, "operator_browser_session")
	})
}

func TestConcurrentUpRunnersSerialize(t *testing.T) {
	db := openDatabase(t)
	start := make(chan struct{})
	errs := make(chan error, 2)
	var runners sync.WaitGroup
	runners.Add(2)
	for range 2 {
		go func() {
			defer runners.Done()
			<-start
			ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
			defer cancel()
			errs <- Up(ctx, db)
		}()
	}
	close(start)
	runners.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatalf("concurrent Up failed: %v", err)
		}
	}
	assertGooseVersion(t, db)
}

func openDatabase(t *testing.T) *sql.DB {
	t.Helper()
	db := postgres.Open(t, testDatabase.Clone(t))
	db.SetMaxOpenConns(8)
	if err := db.PingContext(t.Context()); err != nil {
		t.Fatal(err)
	}
	return db
}

func assertGooseVersion(t *testing.T, db *sql.DB) {
	t.Helper()
	var applied int
	if err := db.QueryRowContext(t.Context(), `
		SELECT count(*) FROM agentplane_app_goose_version WHERE version_id = 18 AND is_applied
	`).Scan(&applied); err != nil {
		t.Fatal(err)
	}
	if applied != 1 {
		t.Fatalf("expected Goose version 18 applied once, got %d rows", applied)
	}
}

func assertNoAppliedMigration(t *testing.T, db *sql.DB) {
	t.Helper()
	var applied int
	if err := db.QueryRowContext(t.Context(), `
		SELECT count(*) FROM agentplane_app_goose_version WHERE version_id > 0 AND is_applied
	`).Scan(&applied); err != nil {
		t.Fatal(err)
	}
	if applied != 0 {
		t.Fatalf("rejected schema recorded %d applied migrations", applied)
	}
}

func assertNotCreated(t *testing.T, db *sql.DB, table string) {
	t.Helper()
	var exists bool
	if err := db.QueryRowContext(t.Context(), "SELECT to_regclass(current_schema() || '.' || $1) IS NOT NULL", table).Scan(&exists); err != nil {
		t.Fatal(err)
	}
	if exists {
		t.Fatalf("unexpected table %s exists", table)
	}
}

func TestSessionPayloadAcceptsLegacyWritesAndEscapedNUL(t *testing.T) {
	db := openDatabase(t)
	if err := Up(t.Context(), db); err != nil {
		t.Fatal(err)
	}
	postgres.Exec(t, db, `INSERT INTO operator_browser_session (id, expires_at, absolute_expires_at, payload)
		VALUES ('pending', now(), now(), '{}'::jsonb)`)
	const payload = `{"attempt":{"state":"a\u0000b\ud800"}}`
	var got string
	if err := db.QueryRowContext(t.Context(), `UPDATE operator_browser_session SET payload=$1::json WHERE id='pending' RETURNING payload::text`, payload).Scan(&got); err != nil {
		t.Fatal(err)
	}
	if got != payload {
		t.Fatalf("payload = %q, want %q", got, payload)
	}
}

func TestDraftWriterUpgrade(t *testing.T) {
	db := openDatabase(t)
	migratetest.UpTo(t, db, schema, 12)
	const save = `INSERT INTO thread_draft_revision(thread_id, operator_issuer, operator_subject, revision_id, body)
 VALUES ('00000000-0000-4000-8000-000000000001','issuer','subject',$1,'unsent')`
	const current = `INSERT INTO draft_revision(target_id, operator_issuer, operator_subject, revision_id, body)
 VALUES ('00000000-0000-4000-8000-000000000001','issuer','subject',$1,'unsent')`
	postgres.Exec(t, db, save, "00000000-0000-4000-8000-000000000002")
	postgres.Exec(t, db, `INSERT INTO thread_draft_legacy_replay(thread_id,operator_issuer,operator_subject,revisions,separated)
 VALUES ('00000000-0000-4000-8000-000000000001','issuer','subject',
 ARRAY['00000000-0000-4000-8000-000000000003']::uuid[],ARRAY[false])`)
	migratetest.UpTo(t, db, schema, 13)
	if err := Up(t.Context(), db); err != nil {
		t.Fatal(err)
	}
	assertNotCreated(t, db, "thread_draft_legacy_replay")
	if n := postgres.Count(t, db, "SELECT count(*) FROM draft_revision WHERE body='unsent'"); n != 1 {
		t.Fatal("lost an active draft")
	}
	postgres.Exec(t, db, "UPDATE draft_revision SET body=NULL")
	if _, err := db.ExecContext(t.Context(), current, "00000000-0000-4000-8000-000000000003"); err == nil {
		t.Fatal("accepted a delayed UUIDv4 save")
	}
	postgres.Exec(t, db, current, "00000000-0000-8000-8000-000000000003")
}

func TestCompactDraftsAcrossUpgrade(t *testing.T) {
	db := openDatabase(t)
	migratetest.UpTo(t, db, schema, 12)
	postgres.Exec(t, db, `INSERT INTO thread_draft_revision
 (thread_id,operator_issuer,operator_subject,revision_id,body,separated)
 VALUES
 ('00000000-0000-4000-8000-000000000001','issuer','subject','11111111-1111-4111-8111-111100000001',NULL,true),
 ('00000000-0000-4000-8000-000000000001','issuer','subject','11111111-1111-4111-8111-111100000003',NULL,false),
 ('00000000-0000-4000-8000-000000000001','issuer','subject','11111111-1111-4111-8111-111100000004','unsent',false)`)
	migratetest.UpTo(t, db, schema, 14)
	if err := Up(t.Context(), db); err != nil {
		t.Fatal(err)
	}
	const matches = `SELECT count(*) FROM draft_revision
 WHERE body='unsent' AND revision_id='11111111-1111-4111-8111-111100000004'`
	if postgres.Count(t, db, matches) != 1 {
		t.Fatal("upgrade lost a visible draft or changed its ID")
	}
	postgres.Exec(t, db, "UPDATE draft_revision SET body=NULL WHERE body IS NOT NULL")
	if postgres.Count(t, db, "SELECT count(*) FROM draft_revision") != 0 {
		t.Fatal("retired drafts remain in the live table")
	}
	if postgres.Count(t, db, `SELECT count(*) FROM (VALUES
 ('11111111-1111-4111-8111-111100000001'::uuid,true),
 ('11111111-1111-4111-8111-111100000002'::uuid,NULL),
 ('11111111-1111-4111-8111-111100000003'::uuid,false),
 ('11111111-1111-4111-8111-111100000004'::uuid,false)
 ) AS expected(id, forked)
 WHERE draft_replay('00000000-0000-4000-8000-000000000001','issuer','subject',id)
 IS DISTINCT FROM forked`) != 0 {
		t.Fatal("compaction lost a fork decision or filled a gap")
	}
}
