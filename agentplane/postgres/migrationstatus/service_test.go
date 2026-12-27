package migrationstatus

import (
	"context"
	"database/sql"
	"os"
	"testing"
	"testing/fstest"
	"time"

	"github.com/agentydragon/ducktape/agentplane/postgres/background"
	"github.com/agentydragon/ducktape/agentplane/postgres/background/backgroundconfig"
	"github.com/agentydragon/ducktape/agentplane/postgres/migrate"
	pb "github.com/agentydragon/ducktape/agentplane/postgres/migrationstatus/migrationspb"
	testpostgres "github.com/agentydragon/ducktape/agentplane/testing/postgres"
	"github.com/pressly/goose/v3"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/durationpb"
)

var (
	integrationDatabase *testpostgres.Database
	testSet             = background.Set{Table: "test_background_migration", Migrations: []background.Migration{
		background.New("test_copy", func(context.Context, *sql.Tx, *struct{}) (background.Step[struct{}], error) {
			return background.Step[struct{}]{}, nil
		}),
	}}
	testSchema = migrate.Schema{
		GoMigrations: []*goose.Migration{
			goose.NewGoMigration(1, &goose.GoFunc{RunTx: testSet.CreateTable}, nil),
			goose.NewGoMigration(2, &goose.GoFunc{RunTx: testSet.Enqueue("test_copy")}, nil),
		},
		Files: fstest.MapFS{}, Table: "test_goose_version", LockID: 1,
	}
)

func TestMain(m *testing.M) {
	os.Exit(testpostgres.RunIntegrationTestsWithCloneTemplate(m, testSchema.Up, &integrationDatabase))
}

type watch struct {
	grpc.ServerStream
	ctx  context.Context
	sent chan<- *pb.WatchMigrationsResponse
}

func (w watch) Context() context.Context { return w.ctx }

func (w watch) Send(response *pb.WatchMigrationsResponse) error {
	select {
	case w.sent <- response:
		return nil
	case <-w.ctx.Done():
		return w.ctx.Err()
	}
}

func startWatch(t *testing.T, db *sql.DB, stop <-chan struct{}) (<-chan *pb.WatchMigrationsResponse, <-chan error) {
	t.Helper()
	provider, err := testSchema.Provider(db)
	if err != nil {
		t.Fatal(err)
	}
	service := New(db, provider, testSet, &backgroundconfig.Runner{
		MaxRetainedWalBytes: proto.Int64(1 << 40), StatusInterval: durationpb.New(10 * time.Millisecond),
	}, stop)
	sent := make(chan *pb.WatchMigrationsResponse)
	ended := make(chan error, 1)
	go func() {
		ended <- service.WatchMigrations(&pb.WatchMigrationsRequest{}, watch{ctx: t.Context(), sent: sent})
	}()

	return sent, ended
}

func TestWatchSendsStatusThenEachChange(t *testing.T) {
	db := testpostgres.Open(t, integrationDatabase.Clone(t))
	stop := make(chan struct{})
	sent, ended := startWatch(t, db, stop)
	first := <-sent
	if first.GetSchemaVersion() != 2 || first.GetKnownSchemaVersion() != 2 || first.GetPause() != nil ||
		len(first.GetBackgroundMigrations()) != 1 || first.GetBackgroundMigrations()[0].GetWaiting() == nil {
		t.Fatalf("first status %v, want version 2 of 2 with test_copy waiting", first)
	}
	testpostgres.Exec(t, db, `UPDATE test_background_migration SET finished_at = now(), rows_done = 4`)
	// Rereads that find nothing new send nothing, so the next status carries the change.
	if next := <-sent; next.GetBackgroundMigrations()[0].GetFinished() == nil || next.GetBackgroundMigrations()[0].GetRowsDone() != 4 {
		t.Fatalf("next status %v, want test_copy finished with 4 rows", next)
	}
	// A newer replica can be running a job this one cannot drive.
	testpostgres.Exec(t, db, `INSERT INTO test_background_migration (name, lease_until) VALUES ('new_job', now() + interval '1 hour')`)
	jobs := (<-sent).GetBackgroundMigrations()
	if len(jobs) != 2 || jobs[0].GetUnknownToReplica() || !jobs[1].GetUnknownToReplica() || jobs[1].GetRunning() == nil {
		t.Fatalf("want only the running new job marked unknown, got %v", jobs)
	}
	close(stop)
	if err := <-ended; status.Code(err) != codes.Unavailable {
		t.Fatalf("watch ended with %v, want Unavailable once stopped", err)
	}
}

func TestDrainInterruptsBlockedRead(t *testing.T) {
	dsn := integrationDatabase.Clone(t)
	db := testpostgres.Open(t, dsn)
	db.SetMaxOpenConns(1)
	admin := testpostgres.Open(t, dsn)
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	reader := testpostgres.BackendPID(t, ctx, db)
	tx, err := admin.BeginTx(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, "LOCK TABLE test_background_migration IN ACCESS EXCLUSIVE MODE"); err != nil {
		t.Fatal(err)
	}
	stop := make(chan struct{})
	_, ended := startWatch(t, db, stop)
	testpostgres.WaitForBlocker(t, ctx, admin, reader, testpostgres.BackendPID(t, ctx, tx))
	close(stop)
	select {
	case err := <-ended:
		if status.Code(err) != codes.Unavailable {
			t.Fatalf("watch ended with %v, want Unavailable on drain", err)
		}
	case <-ctx.Done():
		t.Fatal("watch did not exit while the table was locked")
	}
}
