// Package postgres provides the real PostgreSQL fixture for Agentplane Go integration tests.
package postgres

import (
	"context"
	"crypto/rand"
	"database/sql"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"os/exec"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/bazelbuild/rules_go/go/runfiles"
	"github.com/lib/pq"
	"github.com/testcontainers/testcontainers-go"
	"github.com/testcontainers/testcontainers-go/wait"
)

// The BUILD target supplies the loader and image references and their runfiles paths.
var loaderRlocation, postgresImage, postgresRlocation, ryukImage, ryukRlocation string

const (
	startupTimeout = 3 * time.Minute

	postgresUser = "postgres"
	postgresPass = "postgres"
	postgresDB   = "postgres"
	// templateDB is the copy of the migrated database that Clone copies.
	templateDB = "migrated_template"
)

// Database owns a PostgreSQL container and the connection migrated by the service's production Goose code.
type Database struct {
	URL       string
	container testcontainers.Container

	mu sync.Mutex
	// admin creates and drops clones once the template is ready.
	admin  *sql.DB
	clones int
}

// runIntegrationTests starts the PostgreSQL fixture, then runs the package tests and closes the fixture.
// Startup and migrations share a three-minute bound; tests run without that startup deadline.
func runIntegrationTests(migrate func(context.Context, *sql.DB) error, run func(*Database) int) int {
	ctx, cancel := context.WithTimeout(context.Background(), startupTimeout)
	database, err := Start(ctx, migrate)
	cancel()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		return 1
	}

	code := run(database)
	if err := database.Close(); err != nil {
		fmt.Fprintln(os.Stderr, "close PostgreSQL fixture:", err)
		if code == 0 {
			code = 1
		}
	}
	return code
}

// NoMigrations leaves the fixture database empty for tests that own their schema.
func NoMigrations(context.Context, *sql.DB) error { return nil }

// RunIntegrationTests sets the package fixture before running its tests.
func RunIntegrationTests(run func() int, migrate func(context.Context, *sql.DB) error, destination **Database) int {
	return runIntegrationTests(migrate, func(database *Database) int {
		*destination = database
		return run()
	})
}

// RunIntegrationTestsWithCloneTemplate snapshots the migrated database before running tests.
// Use it when tests share the migrated database and also need pristine clones.
func RunIntegrationTestsWithCloneTemplate(m *testing.M, migrate func(context.Context, *sql.DB) error, destination **Database) int {
	return runIntegrationTests(migrate, func(database *Database) int {
		ctx, cancel := context.WithTimeout(context.Background(), startupTimeout)
		err := database.prepareCloneTemplate(ctx)
		cancel()
		if err != nil {
			fmt.Fprintln(os.Stderr, "prepare PostgreSQL clone template:", err)
			return 1
		}
		*destination = database
		return m.Run()
	})
}

// Start ensures the PostgreSQL and Ryuk image tags are available, starts PostgreSQL, and applies migrate.
func Start(ctx context.Context, migrate func(context.Context, *sql.DB) error) (*Database, error) {
	if err := loadImage(ctx, postgresImage, postgresRlocation); err != nil {
		return nil, err
	}
	if err := loadImage(ctx, ryukImage, ryukRlocation); err != nil {
		return nil, err
	}

	container, err := testcontainers.Run(
		ctx, postgresImage,
		testcontainers.WithEnv(map[string]string{
			"POSTGRES_USER":     postgresUser,
			"POSTGRES_PASSWORD": postgresPass,
			"POSTGRES_DB":       postgresDB,
		}),
		testcontainers.WithExposedPorts("5432/tcp"),
		testcontainers.WithWaitStrategy(wait.ForAll(
			wait.ForLog("database system is ready to accept connections").WithOccurrence(2).WithStartupTimeout(2*time.Minute),
			wait.ForListeningPort("5432/tcp").WithStartupTimeout(2*time.Minute),
		)),
	)
	if err != nil {
		return nil, fmt.Errorf("start PostgreSQL container: %w", err)
	}

	url, db, err := openDatabase(ctx, container)
	if err != nil {
		return nil, errors.Join(err, terminate(container))
	}
	if err := migrate(ctx, db); err != nil {
		return nil, errors.Join(fmt.Errorf("apply production Goose migrations: %w", err), db.Close(), terminate(container))
	}
	if err := db.Close(); err != nil {
		return nil, errors.Join(fmt.Errorf("close migration connection: %w", err), terminate(container))
	}
	return &Database{URL: url, container: container}, nil
}

// Close terminates PostgreSQL. Testcontainers' Ryuk remains responsible for cleanup if the Go test
// process exits before this explicit shutdown runs.
func (db *Database) Close() error {
	var closeAdmin error
	if db.admin != nil {
		closeAdmin = db.admin.Close()
	}
	return errors.Join(closeAdmin, terminate(db.container))
}

func (db *Database) prepareCloneTemplate(ctx context.Context) error {
	db.mu.Lock()
	defer db.mu.Unlock()
	return db.prepareCloneTemplateLocked(ctx)
}

// Clone returns the URL of a database of the test's own, copied from the migrated one, which the test's cleanup
// drops: it starts with the schema and no rows, so queries that span every row see only the test's, and its NOTIFY
// channels reach only its own connections. Preparing the template on the first clone requires the migrated
// database to be idle. Use RunIntegrationTestsWithCloneTemplate when tests also use that database directly.
func (db *Database) Clone(t testing.TB) string {
	t.Helper()
	db.mu.Lock()
	defer db.mu.Unlock()
	if err := db.prepareCloneTemplateLocked(t.Context()); err != nil {
		t.Fatal(err)
	}
	db.clones++
	name := fmt.Sprintf("test_%d", db.clones)
	if _, err := db.admin.ExecContext(t.Context(), `CREATE DATABASE `+name+` TEMPLATE `+templateDB); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if _, err := db.admin.Exec(`DROP DATABASE ` + name + ` WITH (FORCE)`); err != nil {
			t.Error(err)
		}
	})
	return db.databaseURL(name)
}

// DumpClone takes a logical backup of one test clone and returns a function
// that restores it in place. Both clients run inside the fixture container.
// The test must keep the schema fixed and quiesce writers before restoring.
func (db *Database) DumpClone(t testing.TB, clone *sql.DB) func() {
	t.Helper()
	var name string
	if err := clone.QueryRowContext(t.Context(), `SELECT current_database() WHERE current_database() ~ '^test_[0-9]+$'`).Scan(&name); err != nil {
		t.Fatalf("identify PostgreSQL test clone: %v", err)
	}
	file := "/tmp/" + rand.Text() + ".dump"
	run := func(ctx context.Context, args ...string) error {
		code, output, err := db.container.Exec(ctx, args)
		if err != nil {
			return err
		}
		if code != 0 {
			detail, err := io.ReadAll(output)
			if err != nil {
				return err
			}
			return fmt.Errorf("%s exited %d: %s", args[0], code, detail)
		}
		return nil
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if err := run(ctx, "rm", "-f", file); err != nil {
			t.Error(err)
		}
	})
	if err := run(t.Context(), "pg_dump", "-U", postgresUser, "-Fc", "-f", file, "-d", name); err != nil {
		t.Fatal(err)
	}
	return func() {
		t.Helper()
		if err := run(t.Context(), "pg_restore", "-U", postgresUser, "--clean", "--if-exists", "--single-transaction", "-d", name, file); err != nil {
			t.Fatal(err)
		}
	}
}

// Open returns a PostgreSQL database handle for dsn and closes it when the test completes.
func Open(t testing.TB, dsn string) *sql.DB {
	t.Helper()
	db, err := sql.Open("postgres", dsn)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := db.Close(); err != nil {
			t.Errorf("close PostgreSQL connection: %v", err)
		}
	})
	return db
}

// URLWithApplicationName returns the fixture URL with an application_name for pg_stat_activity.
// An empty name leaves the existing connection parameters as supplied.
func URLWithApplicationName(t testing.TB, dsn, name string) *url.URL {
	t.Helper()
	parsed, err := url.Parse(dsn)
	if err != nil {
		t.Fatal(err)
	}
	if name != "" {
		query := parsed.Query()
		query.Set("application_name", name)
		parsed.RawQuery = query.Encode()
	}
	return parsed
}

// prepareCloneTemplateLocked initializes the clone source while db.mu is held.
func (db *Database) prepareCloneTemplateLocked(ctx context.Context) error {
	if db.admin != nil {
		return nil
	}
	admin, err := db.createTemplate(ctx)
	if err != nil {
		return err
	}
	db.admin = admin
	return nil
}

func (db *Database) databaseURL(name string) string {
	parsed, err := url.Parse(db.URL)
	if err != nil {
		panic(err)
	}
	parsed.Path = "/" + name
	return parsed.String()
}

// createTemplate copies the migrated database into templateDB, from a connection to another database.
func (db *Database) createTemplate(ctx context.Context) (*sql.DB, error) {
	admin, err := sql.Open("postgres", db.databaseURL("template1"))
	if err != nil {
		return nil, err
	}
	// The migrator's connection may still be closing on the server.
	for {
		_, err = admin.ExecContext(ctx, `CREATE DATABASE `+templateDB+` TEMPLATE `+postgresDB)
		var failure *pq.Error
		if !errors.As(err, &failure) || failure.Code != "55006" {
			break
		}
		select {
		case <-ctx.Done():
			return nil, errors.Join(err, admin.Close())
		case <-time.After(50 * time.Millisecond):
		}
	}
	if err != nil {
		return nil, errors.Join(err, admin.Close())
	}
	return admin, nil
}

func openDatabase(ctx context.Context, container testcontainers.Container) (string, *sql.DB, error) {
	endpoint, err := container.PortEndpoint(ctx, "5432/tcp", "")
	if err != nil {
		return "", nil, fmt.Errorf("get PostgreSQL endpoint: %w", err)
	}
	url := fmt.Sprintf("postgres://%s:%s@%s/%s?sslmode=disable", postgresUser, postgresPass, endpoint, postgresDB)
	db, err := sql.Open("postgres", url)
	if err != nil {
		return "", nil, fmt.Errorf("open PostgreSQL connection: %w", err)
	}
	if err := db.PingContext(ctx); err != nil {
		_ = db.Close()
		return "", nil, fmt.Errorf("ping PostgreSQL: %w", err)
	}
	return url, db, nil
}

func loadImage(ctx context.Context, image, imageRlocation string) error {
	loader, err := runfiles.Rlocation(loaderRlocation)
	if err != nil {
		return fmt.Errorf("locate shared OCI image loader for %s: %w", image, err)
	}
	return runImageLoader(ctx, image, loader, imageRlocation, image)
}

func runImageLoader(ctx context.Context, image, loader string, args ...string) error {
	runfilesEnv, err := runfiles.Env()
	if err != nil {
		return fmt.Errorf("get runfiles environment for OCI image loader: %w", err)
	}
	command := exec.CommandContext(ctx, loader, args...)
	command.Env = append(os.Environ(), runfilesEnv...)
	// The shared Python loader starts Docker as a child. Keep both in one group so cancelling this
	// context cannot leave a detached `docker load` holding the daemon busy.
	command.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	command.Cancel = func() error {
		err := syscall.Kill(-command.Process.Pid, syscall.SIGKILL)
		if errors.Is(err, syscall.ESRCH) {
			return os.ErrProcessDone
		}
		return err
	}
	command.Stdout, command.Stderr = os.Stdout, os.Stderr
	if err := command.Run(); err != nil {
		if ctx.Err() != nil {
			return fmt.Errorf("load Bazel image %s: %w", image, ctx.Err())
		}
		return fmt.Errorf("load Bazel image %s: %w", image, err)
	}
	return nil
}

func terminate(container testcontainers.Container) error {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if err := testcontainers.TerminateContainer(container, testcontainers.StopContext(ctx), testcontainers.StopTimeout(30*time.Second)); err != nil {
		return fmt.Errorf("terminate PostgreSQL container: %w", err)
	}
	return nil
}

// Exec runs setup SQL, failing the test at the call site on error.
func Exec(t testing.TB, db *sql.DB, query string, args ...any) {
	t.Helper()
	if _, err := db.ExecContext(t.Context(), query, args...); err != nil {
		t.Fatalf("%s: %v", query, err)
	}
}

// RejectWrite checks that PostgreSQL rejects a write for violating data integrity.
func RejectWrite(t testing.TB, db *sql.DB, query string, args ...any) {
	t.Helper()
	_, err := db.ExecContext(t.Context(), query, args...)
	var refused *pq.Error
	if !errors.As(err, &refused) || refused.Code.Class() != "23" {
		t.Fatalf("%s: got %v, want an integrity constraint violation", query, err)
	}
}

// Count runs a query that selects one integer, and returns it.
func Count(t testing.TB, db *sql.DB, query string, args ...any) int {
	t.Helper()
	var count int
	if err := db.QueryRowContext(t.Context(), query, args...).Scan(&count); err != nil {
		t.Fatal(err)
	}
	return count
}

// Scan runs a query and passes each row to scan, failing the test on error.
func Scan(t testing.TB, db *sql.DB, scan func(*sql.Rows) error, query string, args ...any) {
	t.Helper()
	rows, err := db.QueryContext(t.Context(), query, args...)
	if err != nil {
		t.Fatalf("%s: %v", query, err)
	}
	defer func() { _ = rows.Close() }()
	for rows.Next() {
		if err := scan(rows); err != nil {
			t.Fatal(err)
		}
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
}

// BackendPID returns the PID of the PostgreSQL backend that serves q, for WaitForBlocker. q must use
// one connection: a transaction, a *sql.Conn, or a *sql.DB with SetMaxOpenConns(1).
func BackendPID(t testing.TB, ctx context.Context, q interface {
	QueryRowContext(context.Context, string, ...any) *sql.Row
},
) int {
	t.Helper()
	var pid int
	if err := q.QueryRowContext(ctx, "SELECT pg_backend_pid()").Scan(&pid); err != nil {
		t.Fatal(err)
	}
	return pid
}

// WaitForBlocker waits until PostgreSQL identifies blockerPID as blocking blockedPID.
func WaitForBlocker(t testing.TB, ctx context.Context, db *sql.DB, blockedPID, blockerPID int) {
	t.Helper()
	ticker := time.NewTicker(10 * time.Millisecond)
	defer ticker.Stop()
	for {
		var blocked bool
		if err := db.QueryRowContext(ctx, `SELECT $2 = ANY(pg_blocking_pids($1))`, blockedPID, blockerPID).Scan(&blocked); err != nil {
			t.Fatal("inspect PostgreSQL blocker:", err)
		}
		if blocked {
			return
		}
		select {
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		case <-ticker.C:
		}
	}
}
