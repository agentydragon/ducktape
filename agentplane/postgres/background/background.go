// Package background runs a service's resumable data migrations after the service starts serving.
//
// A Goose migration enqueues each migration by name. The serving binary's Runner then drives it in short
// transactions, each committing a batch together with its cursor, so a restart resumes after the last commit.
// See README.md for when to use one and how it sequences with Goose migrations.
package background

import (
	"bytes"
	"context"
	"database/sql"
	_ "embed"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/agentydragon/ducktape/agentplane/postgres"
	"github.com/agentydragon/ducktape/agentplane/postgres/lease"
	"github.com/lib/pq"
)

// ErrNotEnqueued means no Goose migration has enqueued the named background migration.
var ErrNotEnqueued = errors.New("background migration not enqueued")

// Step is one batch's outcome.
type Step[C any] struct {
	// Next is the cursor the following batch starts after. Nil ends the pass.
	Next *C
	// Rows counts the rows the batch changed.
	Rows int64
	// Skipped counts rows the batch left for another pass, such as rows another transaction held locked.
	Skipped int64
}

// Batch changes a bounded number of rows after cursor in tx, which commits together with the returned cursor. A nil
// cursor starts a pass. Each call must advance the cursor, and must be safe to repeat on rows an earlier pass
// already changed.
type Batch[C any] func(ctx context.Context, tx *sql.Tx, after *C) (Step[C], error)

// Migration is one registered background migration.
type Migration struct {
	// Name identifies the migration in the database. Never reuse a name for different work.
	Name string
	run  func(context.Context, *sql.Tx, []byte) (step, error)
}

// step is a Step with its cursor encoded; a nil next ends the pass.
type step struct {
	next          []byte
	rows, skipped int64
}

// New registers batch under name. Its cursor is stored as JSON, so C must round-trip through encoding/json.
func New[C any](name string, batch Batch[C]) Migration {
	return Migration{Name: name, run: func(ctx context.Context, tx *sql.Tx, cursor []byte) (step, error) {
		var after *C
		if cursor != nil {
			after = new(C)
			if err := json.Unmarshal(cursor, after); err != nil {
				return step{}, fmt.Errorf("decode cursor: %w", err)
			}
		}
		result, err := batch(ctx, tx, after)
		if err != nil {
			return step{}, err
		}
		if result.Rows < 0 || result.Skipped < 0 {
			return step{}, fmt.Errorf("batch reported %d rows and %d skipped", result.Rows, result.Skipped)
		}
		out := step{rows: result.Rows, skipped: result.Skipped}
		if result.Next != nil {
			if out.next, err = json.Marshal(result.Next); err != nil {
				return step{}, fmt.Errorf("encode cursor: %w", err)
			}
			if bytes.Equal(cursor, out.next) {
				return step{}, errors.New("batch did not advance its cursor")
			}
		}
		return out, nil
	}}
}

// Set is one database's background migrations. They run one at a time, in this order, across all replicas.
// Append a new migration at the end.
type Set struct {
	// Table is the table CreateTable makes. Like a Goose history table, it is part of the deployed database:
	// renaming it loses every migration's progress.
	Table      string
	Migrations []Migration
}

//go:embed table.sql
var tableSQL string

// CreateTable is the Goose migration that creates the Set's table. Register it once, before the first Enqueue.
func (s Set) CreateTable(ctx context.Context, tx *sql.Tx) error {
	if err := s.validate(); err != nil {
		return err
	}
	_, err := tx.ExecContext(ctx, fmt.Sprintf(tableSQL, pq.QuoteIdentifier(s.Table)))
	return err
}

// Retire is a transactional Goose step for a squash that removes the corresponding
// enqueue steps and batches. A fresh database has neither progress nor source data.
// On upgrade, require proof of completion for every name before forgetting any.
func (s Set) Retire(sources []string, names ...string) func(context.Context, *sql.Tx) error {
	return func(ctx context.Context, tx *sql.Tx) error {
		table := pq.QuoteIdentifier(s.Table)
		var missing, unfinished pq.StringArray
		query := `SELECT array_agg(w.name ORDER BY w.name) FILTER (WHERE m.name IS NULL),
			array_agg(w.name ORDER BY w.name) FILTER (WHERE m.name IS NOT NULL AND m.finished_at IS NULL)
			FROM unnest($1::text[]) AS w(name) LEFT JOIN ` + table + ` AS m USING (name)`
		if err := tx.QueryRowContext(ctx, query, pq.Array(names)).Scan(&missing, &unfinished); err != nil {
			return err
		}
		if len(missing) == 0 && len(unfinished) == 0 {
			_, err := tx.ExecContext(ctx, "DELETE FROM "+table+" WHERE name = ANY($1) AND finished_at IS NOT NULL", pq.Array(names))
			return err
		}
		if len(missing) == len(names) && len(sources) > 0 {
			empty := true
			for _, source := range sources {
				if err := tx.QueryRowContext(ctx, "SELECT NOT EXISTS (SELECT FROM "+pq.QuoteIdentifier(source)+")").Scan(&empty); err != nil {
					return err
				}
				if !empty {
					break
				}
			}
			if empty {
				return nil
			}
		}
		return fmt.Errorf("%s: missing completion records: %v; unfinished migrations: %v; run the previous release until all finish before upgrading", s.Table, missing, unfinished)
	}
}

// Enqueue returns the Goose migration that queues name for the Runner. Enqueue it in the release whose writers
// already produce the new shape, or later if the batch's correctness needs every older writer gone.
func (s Set) Enqueue(name string) func(context.Context, *sql.Tx) error {
	return func(ctx context.Context, tx *sql.Tx) error {
		if _, err := s.migration(name); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, fmt.Sprintf("INSERT INTO %s (name) VALUES ($1)", pq.QuoteIdentifier(s.Table)), name)
		return err
	}
}

// RequireFinished runs remaining work within the startup deadline, using the same
// limits as the serving Runner. A paused or leased migration blocks the contract step.
func (s Set) RequireFinished(name string, options Options) func(context.Context, *sql.DB) error {
	return func(ctx context.Context, db *sql.DB) error {
		migration, err := s.migration(name)
		if err != nil {
			return err
		}
		r, err := s.Runner(db, options)
		if err != nil {
			return err
		}
		d := s.driver(db, migration, options.Lease, options.LockTimeout)
		if err := r.finish(ctx, d); err != nil {
			return fmt.Errorf("finish background migration %q: %w", name, d.withProgress(ctx, err))
		}
		return nil
	}
}

func (s Set) migration(name string) (Migration, error) {
	if err := s.validate(); err != nil {
		return Migration{}, err
	}
	for _, migration := range s.Migrations {
		if migration.Name == name {
			return migration, nil
		}
	}
	return Migration{}, fmt.Errorf("background migration %q is not registered in %s", name, s.Table)
}

func (s Set) validate() error {
	if s.Table == "" {
		return errors.New("background migration table name is empty")
	}
	seen := make(map[string]bool, len(s.Migrations))
	for _, migration := range s.Migrations {
		if migration.Name == "" || migration.run == nil {
			return errors.New("background migrations need a name and a batch from New")
		}
		if seen[migration.Name] {
			return fmt.Errorf("background migration %q is registered twice", migration.Name)
		}
		seen[migration.Name] = true
	}
	return nil
}

func (s Set) driver(db *sql.DB, migration Migration, leaseFor, lockTimeout time.Duration) driver {
	return driver{
		db:        db,
		migration: migration,
		table:     pq.QuoteIdentifier(s.Table),
		lease: lease.Table{
			Name: s.Table, Key: []string{"name"}, Holder: "holder", Until: "lease_until",
			Generation: "generation",
		},
		leaseFor:    leaseFor,
		lockTimeout: lockTimeout,
	}
}

// driver runs one migration's batches under its row's lease, for the Runner and for RequireFinished alike.
type driver struct {
	db        *sql.DB
	migration Migration
	table     string
	lease     lease.Table
	leaseFor  time.Duration
	// lockTimeout bounds acquisition and batch lock waits, in whole milliseconds.
	lockTimeout time.Duration
}

// outcome is a committed batch's effect on its migration.
type outcome struct {
	passEnded, finished bool
	pass                int
	rowsDone            int64
}

func (d driver) setLockTimeout(ctx context.Context, tx *sql.Tx) error {
	_, err := tx.ExecContext(ctx, "SELECT set_config('lock_timeout', $1, true)", fmt.Sprintf("%dms", d.lockTimeout.Milliseconds()))
	return err
}

// acquire leases the migration's row unless it is finished. It fails with ErrNotEnqueued for a missing row and with
// *lease.HeldError while another holder's lease is live.
func (d driver) acquire(ctx context.Context) (lease.Lease, bool, error) {
	var held lease.Lease
	var finished bool
	err := postgres.Transaction(ctx, d.db, sql.TxOptions{}, func(tx *sql.Tx) error {
		if err := d.setLockTimeout(ctx, tx); err != nil {
			return err
		}
		// Serialize the completion check with acquisition. A final batch can commit
		// and release its lease while this replica is waiting for the row.
		err := tx.QueryRowContext(ctx, fmt.Sprintf("SELECT finished_at IS NOT NULL FROM %s WHERE name = $1 FOR UPDATE", d.table),
			d.migration.Name).Scan(&finished)
		if errors.Is(err, sql.ErrNoRows) {
			return fmt.Errorf("%w: %q", ErrNotEnqueued, d.migration.Name)
		}
		if err != nil || finished {
			return err
		}
		held, err = d.lease.Acquire(ctx, tx, []any{d.migration.Name}, d.leaseFor)
		return err
	})
	return held, finished, err
}

// batch runs one batch and commits it with its cursor, renewing the lease. A pass that skipped rows starts another;
// a pass that skipped none finishes the migration.
func (d driver) batch(ctx context.Context, held *lease.Lease) (outcome, error) {
	var result outcome
	err := postgres.NamedTransaction(ctx, d.db, sql.TxOptions{}, "background_migration."+d.migration.Name, func(tx *sql.Tx) error {
		if err := d.setLockTimeout(ctx, tx); err != nil {
			return err
		}
		renewed, err := d.lease.Renew(ctx, tx, *held, d.leaseFor)
		if err != nil {
			return err
		}
		var cursor []byte
		var skipped int64
		if err := tx.QueryRowContext(ctx, fmt.Sprintf("SELECT cursor, pass_skipped FROM %s WHERE name = $1 AND finished_at IS NULL", d.table),
			d.migration.Name).Scan(&cursor, &skipped); errors.Is(err, sql.ErrNoRows) {
			result.finished = true
			return nil
		} else if err != nil {
			return err
		}
		done, err := d.migration.run(ctx, tx, cursor)
		if err != nil {
			return err
		}
		skipped += done.skipped
		var next sql.NullString
		if done.next != nil {
			next = sql.NullString{String: string(done.next), Valid: true}
		}
		result.passEnded = !next.Valid && skipped > 0
		result.finished = !next.Valid && skipped == 0
		if !next.Valid {
			skipped = 0
		}
		if err := tx.QueryRowContext(ctx, fmt.Sprintf(`UPDATE %s SET cursor = $2::json, rows_done = rows_done + $3,
				pass_skipped = $4, pass = pass + CASE WHEN $5 THEN 1 ELSE 0 END,
				finished_at = CASE WHEN $6 THEN clock_timestamp() END, last_error = NULL
			WHERE name = $1 RETURNING pass, rows_done`, d.table),
			d.migration.Name, next, done.rows, skipped, result.passEnded, result.finished,
		).Scan(&result.pass, &result.rowsDone); err != nil {
			return err
		}
		*held = renewed
		return nil
	})
	return result, err
}

// recordError keeps a failed batch's error on the row while this holder still leases it.
func (d driver) recordError(ctx context.Context, held lease.Lease, failure error) error {
	return postgres.Transaction(ctx, d.db, sql.TxOptions{}, func(tx *sql.Tx) error {
		if err := d.lease.Fence(ctx, tx, held); err != nil {
			return err
		}
		_, err := tx.ExecContext(ctx, fmt.Sprintf("UPDATE %s SET last_error = $2 WHERE name = $1", d.table),
			d.migration.Name, failure.Error())
		return err
	})
}

// release hands the lease back so the next holder need not wait for it to expire, even after ctx ends.
func (d driver) release(ctx context.Context, held lease.Lease) {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	if err := postgres.Transaction(ctx, d.db, sql.TxOptions{}, func(tx *sql.Tx) error {
		return d.lease.Release(ctx, tx, held)
	}); err != nil {
		d.log().WarnContext(ctx, "Background migration lease not released", "err", err)
	}
}

func (d driver) log() *slog.Logger { return slog.With("background_migration", d.migration.Name) }

// withProgress adds the migration's stored progress to err, for an operator reading why startup failed.
func (d driver) withProgress(ctx context.Context, err error) error {
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	var pass int
	var rowsDone int64
	var lastError sql.NullString
	if readErr := d.db.QueryRowContext(ctx, fmt.Sprintf("SELECT pass, rows_done, last_error FROM %s WHERE name = $1",
		d.table), d.migration.Name).Scan(&pass, &rowsDone, &lastError); readErr != nil {
		return errors.Join(err, fmt.Errorf("read progress: %w", readErr))
	}
	if lastError.Valid {
		return fmt.Errorf("pass %d, %d rows done, last error %q: %w", pass, rowsDone, lastError.String, err)
	}
	return fmt.Errorf("pass %d, %d rows done: %w", pass, rowsDone, err)
}
