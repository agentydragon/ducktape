package background

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/agentydragon/ducktape/agentplane/postgres"
	"github.com/agentydragon/ducktape/agentplane/postgres/lease"
	testpostgres "github.com/agentydragon/ducktape/agentplane/testing/postgres"
)

func TestOpenPoolSkipsEmptyRegistry(t *testing.T) {
	db, err := (Set{Table: "test_background"}).OpenPool(t.Context(), "invalid postgres URL", 2, 1)
	if err != nil {
		t.Fatalf("OpenPool() error = %v", err)
	}
	if db != nil {
		_ = db.Close()
		t.Fatal("OpenPool() returned a pool for an empty migration registry")
	}
}

func TestOpenPoolWithMigrationsAttemptsDatabaseOpen(t *testing.T) {
	set := Set{Table: "test_background", Migrations: []Migration{{Name: "migration"}}}
	db, err := set.OpenPool(t.Context(), "invalid postgres URL", 2, 1)
	if err == nil {
		if db != nil {
			_ = db.Close()
		}
		t.Fatal("OpenPool() succeeded for an invalid PostgreSQL URL")
	}
	if db != nil {
		_ = db.Close()
		t.Fatal("OpenPool() returned a pool along with an error")
	}
}

type itemCursor struct {
	ID int64 `json:"id"`
}

// upperItems fills test_item.converted from value, pageSize keys per batch, and records the cursor of each call.
func upperItems(pageSize int, calls *[]*itemCursor) Batch[itemCursor] {
	return func(ctx context.Context, tx *sql.Tx, after *itemCursor) (Step[itemCursor], error) {
		*calls = append(*calls, after)
		var start int64
		if after != nil {
			start = after.ID
		}
		var last sql.NullInt64
		var step Step[itemCursor]
		// The page is fixed before filtering, so a sparse remainder cannot stretch one batch over the table.
		err := tx.QueryRowContext(ctx, `
			WITH page AS MATERIALIZED (
				SELECT id FROM test_item WHERE id > $1 ORDER BY id LIMIT $2
			), pending AS MATERIALIZED (
				SELECT i.id FROM test_item i JOIN page USING (id) WHERE i.converted IS NULL
			), ready AS MATERIALIZED (
				SELECT i.id FROM test_item i JOIN pending USING (id) FOR UPDATE OF i SKIP LOCKED
			), updated AS (
				UPDATE test_item i SET converted = upper(i.value) FROM ready WHERE i.id = ready.id RETURNING i.id
			)
			SELECT (SELECT max(id) FROM page), (SELECT count(*) FROM updated),
				(SELECT count(*) FROM pending) - (SELECT count(*) FROM updated)`, start, pageSize,
		).Scan(&last, &step.Rows, &step.Skipped)
		if last.Valid {
			step.Next = &itemCursor{ID: last.Int64}
		}
		return step, err
	}
}

func testSet(migrations ...Migration) Set { return Set{Table: testTable, Migrations: migrations} }

var testOptions = Options{
	Lease: time.Minute, LockTimeout: time.Second, Poll: time.Second, MaxRetainedWAL: 1 << 40,
}

func insertItems(t *testing.T, db *sql.DB, count int) {
	t.Helper()
	testpostgres.Exec(t, db, `INSERT INTO test_item (id, value) SELECT n, 'item ' || n FROM generate_series(1, $1) AS n`, count)
}

func enqueue(t *testing.T, db *sql.DB, set Set, name string) {
	t.Helper()
	if err := postgres.Transaction(t.Context(), db, sql.TxOptions{}, func(tx *sql.Tx) error {
		return set.Enqueue(name)(t.Context(), tx)
	}); err != nil {
		t.Fatal(err)
	}
}

type progress struct {
	pass             int
	rowsDone         int64
	cursor           sql.NullString
	finished         bool
	converted, total int
}

func readProgress(t *testing.T, db *sql.DB, name string) progress {
	t.Helper()
	var p progress
	if err := db.QueryRowContext(t.Context(), `SELECT pass, rows_done, cursor::text, finished_at IS NOT NULL,
			(SELECT count(*) FILTER (WHERE converted IS NOT NULL) FROM test_item), (SELECT count(*) FROM test_item)
		FROM `+testTable+` WHERE name = $1`, name).Scan(&p.pass, &p.rowsDone, &p.cursor, &p.finished, &p.converted, &p.total); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestRunnerResumesAfterInterruption(t *testing.T) {
	admin, db := clone(t)
	insertItems(t, admin, 25)
	ctx, stop := context.WithCancel(t.Context())
	var calls []*itemCursor
	batch := upperItems(10, &calls)
	interrupted := New("upper", func(ctx context.Context, tx *sql.Tx, after *itemCursor) (Step[itemCursor], error) {
		if len(calls) == 2 {
			stop() // the replica stops during its third batch
		}
		return batch(ctx, tx, after)
	})
	set := testSet(interrupted)
	enqueue(t, admin, set, "upper")
	runner, err := set.Runner(db, testOptions)
	if err != nil {
		t.Fatal(err)
	}
	if finished, err := runner.runNext(ctx); finished || err != nil {
		t.Fatalf("interrupted run finished=%t err=%v", finished, err)
	}
	if got := readProgress(t, db, "upper"); got.rowsDone != 20 || got.converted != 20 || got.cursor.String != `{"id":20}` || got.finished {
		t.Fatalf("after interruption: %+v", got)
	}

	calls = nil
	resumed := testSet(New("upper", upperItems(10, &calls)))
	runner, err = resumed.Runner(db, testOptions)
	if err != nil {
		t.Fatal(err)
	}
	if finished, err := runner.runNext(t.Context()); !finished || err != nil {
		t.Fatalf("resumed run finished=%t err=%v", finished, err)
	}
	if calls[0] == nil || calls[0].ID != 20 {
		t.Fatalf("resumed at %+v, want after id 20", calls[0])
	}
	if got := readProgress(t, db, "upper"); got.rowsDone != 25 || got.converted != 25 || got.pass != 1 || !got.finished {
		t.Fatalf("after resuming: %+v", got)
	}
}

func TestLockedRowsTakeAnotherPass(t *testing.T) {
	admin, db := clone(t)
	insertItems(t, admin, 5)
	var calls []*itemCursor
	set := testSet(New("upper", upperItems(10, &calls)))
	enqueue(t, admin, set, "upper")
	locker, err := admin.BeginTx(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer locker.Rollback()
	if _, err := locker.ExecContext(t.Context(), `SELECT * FROM test_item WHERE id = 3 FOR UPDATE`); err != nil {
		t.Fatal(err)
	}
	d := set.driver(db, set.Migrations[0], time.Minute, time.Second)
	held, _, err := d.acquire(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	var result outcome
	for !result.passEnded {
		if result, err = d.batch(t.Context(), &held); err != nil {
			t.Fatal(err)
		}
		if result.finished {
			t.Fatal("finished while a row was locked")
		}
	}
	if got := readProgress(t, db, "upper"); got.pass != 2 || got.converted != 4 || got.cursor.Valid {
		t.Fatalf("after the first pass: %+v", got)
	}
	if err := locker.Commit(); err != nil {
		t.Fatal(err)
	}
	for !result.finished {
		if result, err = d.batch(t.Context(), &held); err != nil {
			t.Fatal(err)
		}
	}
	if got := readProgress(t, db, "upper"); got.pass != 2 || got.converted != 5 || got.rowsDone != 5 {
		t.Fatalf("after the second pass: %+v", got)
	}
}

func TestRequireFinished(t *testing.T) {
	t.Run("finishes the remaining work inline", func(t *testing.T) {
		admin, db := clone(t)
		insertItems(t, admin, 25)
		var calls []*itemCursor
		set := testSet(New("upper", upperItems(10, &calls)))
		enqueue(t, admin, set, "upper")
		if err := set.RequireFinished("upper", testOptions)(t.Context(), db); err != nil {
			t.Fatal(err)
		}
		if got := readProgress(t, db, "upper"); got.converted != 25 || !got.finished {
			t.Fatalf("after RequireFinished: %+v", got)
		}
		ran := len(calls)
		if err := set.RequireFinished("upper", testOptions)(t.Context(), db); err != nil || len(calls) != ran {
			t.Fatalf("finished migration rerun: err=%v, %d more batches", err, len(calls)-ran)
		}
	})
	t.Run("refuses while another replica runs it", func(t *testing.T) {
		admin, db := clone(t)
		var calls []*itemCursor
		set := testSet(New("upper", upperItems(10, &calls)))
		enqueue(t, admin, set, "upper")
		if _, _, err := set.driver(db, set.Migrations[0], time.Minute, time.Second).acquire(t.Context()); err != nil {
			t.Fatal(err)
		}
		var held *lease.HeldError
		if err := set.RequireFinished("upper", testOptions)(t.Context(), db); !errors.As(err, &held) {
			t.Fatalf("got %v, want a held lease", err)
		}
	})
	t.Run("refuses a migration no release enqueued", func(t *testing.T) {
		_, db := clone(t)
		var calls []*itemCursor
		set := testSet(New("upper", upperItems(10, &calls)))
		if err := set.RequireFinished("upper", testOptions)(t.Context(), db); !errors.Is(err, ErrNotEnqueued) {
			t.Fatalf("got %v, want ErrNotEnqueued", err)
		}
	})
}

func TestMigrationsRunInRegistrationOrder(t *testing.T) {
	admin, db := clone(t)
	insertItems(t, admin, 5)
	var first, second []*itemCursor
	set := testSet(New("first", upperItems(10, &first)), New("second", upperItems(10, &second)))
	enqueue(t, admin, set, "second")
	enqueue(t, admin, set, "first")
	runner, err := set.Runner(db, testOptions)
	if err != nil {
		t.Fatal(err)
	}
	if finished, err := runner.runNext(t.Context()); !finished || err != nil {
		t.Fatalf("finished=%t err=%v", finished, err)
	}
	if len(first) == 0 || len(second) != 0 {
		t.Fatalf("first ran %d batches and second %d, want only first", len(first), len(second))
	}
	if finished, err := runner.runNext(t.Context()); !finished || err != nil || len(second) == 0 {
		t.Fatalf("second: finished=%t err=%v after %d batches", finished, err, len(second))
	}
}

func TestRunnerPausesWhileSlotRetainsWAL(t *testing.T) {
	admin, db := clone(t)
	runner, err := testSet().Runner(db, Options{
		Lease: time.Minute, LockTimeout: time.Second, Poll: time.Second, MaxRetainedWAL: 1,
	})
	if err != nil {
		t.Fatal(err)
	}
	if paused, err := runner.pause(t.Context()); paused || err != nil {
		t.Fatalf("paused=%t err=%v without a slot", paused, err)
	}
	testpostgres.Exec(t, admin, `SELECT pg_create_physical_replication_slot('test_background_pause', true)`)
	t.Cleanup(func() {
		if _, err := admin.Exec(`SELECT pg_drop_replication_slot('test_background_pause')`); err != nil {
			t.Error(err)
		}
	})
	insertItems(t, admin, 1) // advances WAL past the slot's restart point
	if paused, err := runner.pause(t.Context()); !paused || err != nil {
		t.Fatalf("paused=%t err=%v with retained WAL", paused, err)
	}
	var calls []*itemCursor
	set := testSet(New("upper", upperItems(1, &calls)))
	checkStatus := func(wantPaused bool) {
		t.Helper()
		got, err := set.Status(t.Context(), db, runner.options.MaxRetainedWAL)
		if err != nil {
			t.Fatal(err)
		}
		if (got.Pause != nil) != wantPaused {
			t.Fatalf("status %+v under WAL pressure, want paused=%t", got, wantPaused)
		}
	}
	checkStatus(false)
	enqueue(t, admin, set, "upper")
	checkStatus(true)
	if err := set.RequireFinished("upper", runner.options)(t.Context(), db); !errors.Is(err, errPaused) {
		t.Fatalf("startup under WAL pressure: %v, want a replication pause", err)
	}
	if got := readProgress(t, db, "upper"); len(calls) != 0 || got.finished || got.converted != 0 {
		t.Fatalf("startup ran %d batches under WAL pressure: %+v", len(calls), got)
	}
	testpostgres.Exec(t, admin, "UPDATE "+testTable+" SET finished_at=now() WHERE name='upper'")
	checkStatus(false)
}

func TestRunnerPausesWhileSlotLosesWAL(t *testing.T) {
	admin, db := clone(t)
	runner, err := testSet().Runner(db, testOptions)
	if err != nil {
		t.Fatal(err)
	}
	testpostgres.Exec(t, admin, `SELECT pg_create_physical_replication_slot('test_background_lost', true)`)
	t.Cleanup(func() {
		if _, err := admin.Exec(`SELECT pg_drop_replication_slot('test_background_lost')`); err != nil {
			t.Error(err)
		}
	})
	if paused, err := runner.pause(t.Context()); paused || err != nil {
		t.Fatalf("paused=%t err=%v with a reserved slot under the retention limit", paused, err)
	}
	// The smallest slot limit keeps no segment for the slot once WAL moves to the next one.
	setSlotLimit(t, admin, "1MB")
	for id := range 2 { // pg_switch_wal does nothing without WAL since the last switch
		testpostgres.Exec(t, admin, `INSERT INTO test_item (id, value) VALUES ($1, 'wal')`, id)
		testpostgres.Exec(t, admin, `SELECT pg_switch_wal()`)
	}
	testpostgres.Exec(t, admin, `CHECKPOINT`)
	if paused, err := runner.pause(t.Context()); !paused || err != nil {
		t.Fatalf("paused=%t err=%v with a slot past max_slot_wal_keep_size", paused, err)
	}
}

// setSlotLimit sets the cluster's max_slot_wal_keep_size until the test ends.
func setSlotLimit(t *testing.T, admin *sql.DB, limit string) {
	t.Helper()
	testpostgres.Exec(t, admin, `ALTER SYSTEM SET max_slot_wal_keep_size = '`+limit+`'`)
	testpostgres.Exec(t, admin, `SELECT pg_reload_conf()`)
	t.Cleanup(func() {
		if _, err := admin.Exec(`ALTER SYSTEM RESET max_slot_wal_keep_size`); err != nil {
			t.Error(err)
		}
		if _, err := admin.Exec(`SELECT pg_reload_conf()`); err != nil {
			t.Error(err)
		}
	})
}

func TestEnqueueRefusesUnregisteredMigration(t *testing.T) {
	admin, _ := clone(t)
	err := postgres.Transaction(t.Context(), admin, sql.TxOptions{}, func(tx *sql.Tx) error {
		return testSet().Enqueue("unregistered")(t.Context(), tx)
	})
	if err == nil {
		t.Fatal("enqueued an unregistered migration")
	}
}

func TestStatusReportsEachMigrationsState(t *testing.T) {
	admin, db := clone(t)
	var calls []*itemCursor
	set := testSet(New("failing", upperItems(10, &calls)), New("running", upperItems(10, &calls)),
		New("finished", upperItems(10, &calls)))
	for _, name := range []string{"finished", "running", "failing"} {
		enqueue(t, admin, set, name)
	}
	// Enqueued by a newer release, so this Set does not register it.
	testpostgres.Exec(t, admin, `INSERT INTO `+testTable+` (name, cursor) VALUES ('unregistered', '{"id": 7}')`)
	testpostgres.Exec(t, admin, `UPDATE `+testTable+` SET last_error = 'batch failed' WHERE name = 'failing'`)
	testpostgres.Exec(t, admin, `UPDATE `+testTable+` SET finished_at = '2026-01-02T03:04:05Z', rows_done = 3
		WHERE name = 'finished'`)
	if _, _, err := set.driver(db, set.Migrations[1], time.Minute, time.Second).acquire(t.Context()); err != nil {
		t.Fatal(err)
	}

	got, err := set.Status(t.Context(), db, testOptions.MaxRetainedWAL)
	if err != nil {
		t.Fatal(err)
	}
	want := []MigrationStatus{
		{Name: "failing", Pass: 1, State: Failing{Error: "batch failed"}},
		{Name: "running", Pass: 1, State: Running{}},
		{Name: "finished", Pass: 1, RowsDone: 3, State: Finished{At: time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)}},
		{Name: "unregistered", UnknownToReplica: true, Pass: 1, Cursor: []byte(`{"id": 7}`), State: Waiting{}},
	}
	if got.Pause != nil || len(got.Migrations) != len(want) {
		t.Fatalf("status %+v, want no pause and %+v", got, want)
	}
	for i, m := range got.Migrations {
		finished, isFinished := m.State.(Finished)
		wantFinished, wantIsFinished := want[i].State.(Finished)
		sameState := m.State == want[i].State || isFinished && wantIsFinished && finished.At.Equal(wantFinished.At)
		if m.Name != want[i].Name || m.Pass != want[i].Pass || m.RowsDone != want[i].RowsDone ||
			m.UnknownToReplica != want[i].UnknownToReplica || string(m.Cursor) != string(want[i].Cursor) || !sameState {
			t.Errorf("migration %d is %+v, want %+v", i, m, want[i])
		}
	}
}

func TestAcquireWaitsForConcurrentCompletion(t *testing.T) {
	admin, db := clone(t)
	var calls []*itemCursor
	set := testSet(New("upper", upperItems(1, &calls)))
	enqueue(t, admin, set, "upper")
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	// Hold the finishing replica's update open. Another replica can see the old
	// unfinished version until this transaction commits.
	tx, err := admin.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, "UPDATE "+testTable+" SET finished_at = clock_timestamp() WHERE name='upper'"); err != nil {
		t.Fatal(err)
	}
	db.SetMaxOpenConns(1)
	blocked := testpostgres.BackendPID(t, ctx, db)
	blocker := testpostgres.BackendPID(t, ctx, tx)
	result := make(chan error, 1)
	go func() {
		_, finished, err := set.driver(db, set.Migrations[0], time.Minute, 5*time.Second).acquire(ctx)
		if err == nil && !finished {
			err = errors.New("second replica acquired a completed migration")
		}
		result <- err
	}()
	testpostgres.WaitForBlocker(t, ctx, admin, blocked, blocker)
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	if err := <-result; err != nil {
		t.Fatal(err)
	}
}

func TestRepeatedCursorRollsBackAndRecordsError(t *testing.T) {
	admin, db := clone(t)
	insertItems(t, admin, 2)
	var calls []*itemCursor
	advance := upperItems(1, &calls)
	set := testSet(New("stuck", func(ctx context.Context, tx *sql.Tx, after *itemCursor) (Step[itemCursor], error) {
		step, err := advance(ctx, tx, after)
		if len(calls) == 2 {
			step.Next = after
		}
		return step, err
	}))
	enqueue(t, admin, set, "stuck")
	runner, err := set.Runner(db, testOptions)
	if err != nil {
		t.Fatal(err)
	}
	if finished, err := runner.runNext(t.Context()); err == nil || finished {
		t.Fatalf("repeated cursor: finished=%t err=%v", finished, err)
	}
	if got := readProgress(t, db, "stuck"); got.finished || got.converted != 1 || got.rowsDone != 1 || got.cursor.String != `{"id":1}` {
		t.Fatalf("failed batch changed data or progress: %+v", got)
	}
	if testpostgres.Count(t, admin, "SELECT count(*) FROM "+testTable+" WHERE last_error LIKE '%cursor%'") != 1 {
		t.Fatal("missing cursor error")
	}
}

func TestEmptyRunnerWaitsForCancellationWithoutDatabase(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		runner, err := testSet().Runner(nil, testOptions)
		if err != nil {
			t.Fatal(err)
		}
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		done := make(chan struct{})
		go func() {
			defer close(done)
			runner.Run(ctx)
		}()
		synctest.Wait()
		select {
		case <-done:
			t.Fatal("empty runner exited before shutdown")
		default:
		}
		cancel()
		<-done
	})
}

func TestRetire(t *testing.T) {
	admin, _ := clone(t)
	retire := func() error {
		return postgres.Transaction(t.Context(), admin, sql.TxOptions{}, func(tx *sql.Tx) error {
			return testSet().Retire([]string{"test_item"}, "first", "second")(t.Context(), tx)
		})
	}
	if err := retire(); err != nil {
		t.Fatalf("empty bootstrap: %v", err)
	}
	// A baseline can register a job that never ran. With no source rows there is nothing to backfill.
	testpostgres.Exec(t, admin, "INSERT INTO "+testTable+" (name) VALUES ('first')")
	if err := retire(); err != nil {
		t.Fatalf("registered job on an empty source: %v", err)
	}
	if testpostgres.Count(t, admin, "SELECT count(*) FROM "+testTable) != 0 {
		t.Fatal("retirement must remove the registered job")
	}
	insertItems(t, admin, 1)
	if err := retire(); err == nil {
		t.Fatal("accepted retained data without completion records")
	}
	testpostgres.Exec(t, admin, "INSERT INTO "+testTable+" (name, finished_at) VALUES ('first',now()),('other',now())")
	if err := retire(); err == nil || !strings.Contains(err.Error(), "missing completion records: [second]") {
		t.Fatalf("want only second missing, got %v", err)
	}
	testpostgres.Exec(t, admin, "INSERT INTO "+testTable+" (name) VALUES ('second')")
	if err := retire(); err == nil || !strings.Contains(err.Error(), "unfinished migrations: [second]") {
		t.Fatalf("want only second unfinished, got %v", err)
	}
	testpostgres.Exec(t, admin, "UPDATE "+testTable+" SET finished_at=now() WHERE name='second'")
	if err := retire(); err != nil {
		t.Fatal(err)
	}
	if testpostgres.Count(t, admin, "SELECT count(*) FROM "+testTable+" WHERE name != 'other'") != 0 ||
		testpostgres.Count(t, admin, "SELECT count(*) FROM "+testTable+" WHERE name = 'other'") != 1 {
		t.Fatal("retirement must remove only the named rows")
	}
}
