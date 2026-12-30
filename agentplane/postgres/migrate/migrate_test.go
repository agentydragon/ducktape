package migrate

import (
	"context"
	"database/sql"
	"errors"
	"io"
	"net"
	"net/url"
	"sync/atomic"
	"testing"
	"testing/fstest"
	"time"

	"github.com/agentydragon/ducktape/agentplane/testing/listenertest"
	"github.com/agentydragon/ducktape/agentplane/testing/postgres"
)

// flakyFront drops the first `drop` connections it accepts, as a PostgreSQL that is still starting does, and
// forwards the rest to upstream.
type flakyFront struct {
	listener net.Listener
	upstream string
	drop     int32
	accepted atomic.Int32
}

func (f *flakyFront) serve() {
	for {
		conn, err := f.listener.Accept()
		if err != nil {
			return
		}
		if f.accepted.Add(1) <= f.drop {
			conn.Close()
			continue
		}
		go forward(conn, f.upstream)
	}
}

func forward(conn net.Conn, upstream string) {
	defer conn.Close()
	server, err := net.Dial("tcp", upstream)
	if err != nil {
		return
	}
	defer server.Close()
	go io.Copy(server, conn)
	io.Copy(conn, server)
}

func TestRunRetriesTheFirstConnection(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	database, err := postgres.Start(ctx, postgres.NoMigrations)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := database.Close(); err != nil {
			t.Error(err)
		}
	})
	target, err := url.Parse(database.URL)
	if err != nil {
		t.Fatal(err)
	}
	listener := listenertest.Loopback(t)
	defer listener.Close()
	// More drops than database/sql's own three attempts at a bad connection, so only Run's retry gets through.
	front := &flakyFront{listener: listener, upstream: target.Host, drop: 4}
	go front.serve()
	target.Host = listener.Addr().String()
	target.Scheme = "postgresql+asyncpg"

	migrated := false
	err = Run(ctx, target.String(), func(ctx context.Context, db *sql.DB) error {
		migrated = true
		_, err := db.ExecContext(ctx, "SELECT 1")
		return err
	})
	if err != nil {
		t.Fatalf("Run: %v", err)
	}
	if !migrated {
		t.Fatal("Run returned without applying the migrations")
	}
	err = Run(ctx, database.URL, func(ctx context.Context, _ *sql.DB) error {
		<-ctx.Done()
		return ctx.Err()
	}, WithMigrationTimeout(50*time.Millisecond))
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("configured migration deadline: %v", err)
	}
}

func TestSchemaMigratesUnderItsLockAndAppliesEachMigrationOnce(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	database, err := postgres.Start(ctx, postgres.NoMigrations)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := database.Close(); err != nil {
			t.Error(err)
		}
	})
	schema := Schema{
		Files: fstest.MapFS{
			"00001_create.sql": {Data: []byte("-- +goose Up\nCREATE TABLE applied (migration integer NOT NULL);\n")},
			"00002_record.sql": {Data: []byte("-- +goose Up\nINSERT INTO applied VALUES (2);\n")},
		},
		Table:  "test_schema_version",
		LockID: 7_000_001,
	}
	db := postgres.Open(t, database.URL)
	otherMigrator, err := db.Conn(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer otherMigrator.Close()
	if _, err := otherMigrator.ExecContext(ctx, "SELECT pg_advisory_lock($1)", schema.LockID); err != nil {
		t.Fatal(err)
	}
	if err := Run(ctx, database.URL, schema.Up, WithMigrationTimeout(100*time.Millisecond)); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("Run while another migrator holds the schema lock: %v", err)
	}
	if got := postgres.Count(t, db, "SELECT count(*) FROM pg_tables WHERE tablename = 'applied'"); got != 0 {
		t.Fatal("Run migrated while another migrator held the schema lock")
	}
	if _, err := otherMigrator.ExecContext(ctx, "SELECT pg_advisory_unlock($1)", schema.LockID); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		if err := Run(ctx, database.URL, schema.Up); err != nil {
			t.Fatalf("Run: %v", err)
		}
	}
	if got := postgres.Count(t, db, "SELECT count(*) FROM applied"); got != 1 {
		t.Fatalf("second migration applied %d times, want once", got)
	}
	if got := postgres.Count(t, db, "SELECT count(*) FROM test_schema_version WHERE version_id > 0 AND is_applied"); got != 2 {
		t.Fatalf("schema history records %d applied migrations, want 2", got)
	}
}
