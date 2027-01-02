package background

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"time"

	"github.com/agentydragon/ducktape/agentplane/internal/contextwait"
	"github.com/agentydragon/ducktape/agentplane/postgres"
	"github.com/agentydragon/ducktape/agentplane/postgres/background/backgroundconfig"
	"github.com/agentydragon/ducktape/agentplane/postgres/lease"
	"github.com/lib/pq"
)

// Options are a Runner's limits. Each comes from the service's settings (runner.proto).
type Options struct {
	// Lease bounds how long a stopped replica's claim on a migration blocks the others. Each batch renews it.
	Lease time.Duration
	// LockTimeout bounds each batch's wait for a lock, so a batch gives way to serving writers.
	LockTimeout time.Duration
	// BatchDelay separates batches.
	BatchDelay time.Duration
	// PassDelay separates a pass that left rows behind from the next pass.
	PassDelay time.Duration
	// Poll is how often an idle Runner looks for enqueued migrations and expired leases.
	Poll time.Duration
	// MaxRetainedWAL pauses batches while any replication slot retains more WAL bytes than this, so a backfill
	// cannot invalidate a lagging logical slot or replica.
	MaxRetainedWAL int64
}

// OptionsFromConfig reads a service's runner.proto settings.
func OptionsFromConfig(settings *backgroundconfig.Runner) Options {
	return Options{
		Lease:          settings.GetLease().AsDuration(),
		LockTimeout:    settings.GetLockTimeout().AsDuration(),
		BatchDelay:     settings.GetBatchDelay().AsDuration(),
		PassDelay:      settings.GetPassDelay().AsDuration(),
		Poll:           settings.GetPoll().AsDuration(),
		MaxRetainedWAL: settings.GetMaxRetainedWalBytes(),
	}
}

func (o Options) validate() error {
	if o.Lease <= 0 || o.BatchDelay < 0 || o.PassDelay < 0 || o.Poll <= 0 || o.MaxRetainedWAL <= 0 {
		return fmt.Errorf("invalid background migration options %+v", o)
	}
	if o.LockTimeout < time.Millisecond || o.LockTimeout%time.Millisecond != 0 || o.LockTimeout >= o.Lease {
		return fmt.Errorf("background migration lock timeout %s must be whole milliseconds, under the lease", o.LockTimeout)
	}
	return nil
}

// Runner drives a Set's enqueued migrations from a serving replica. Every replica may run one; a migration's
// lease admits one at a time.
type Runner struct {
	set     Set
	db      *sql.DB
	options Options
	paused  string
}

// OpenPool opens and verifies the pool used by a Set's background migration worker. An empty
// registry has no worker, so it needs no pool; callers must still construct a Runner to validate
// the Set and its options.
func (s Set) OpenPool(ctx context.Context, databaseURL string, maxOpen, maxIdle int) (*sql.DB, error) {
	if len(s.Migrations) == 0 {
		return nil, nil
	}
	return postgres.Open(ctx, databaseURL, maxOpen, maxIdle)
}

// Runner returns a Runner over db, a pool of the serving binary's own. Start it after the service serves.
func (s Set) Runner(db *sql.DB, options Options) (*Runner, error) {
	if err := s.validate(); err != nil {
		return nil, err
	}
	if err := options.validate(); err != nil {
		return nil, err
	}
	return &Runner{set: s, db: db, options: options}, nil
}

// Run drives migrations until ctx ends. It logs failures and retries them after Poll.
func (r *Runner) Run(ctx context.Context) {
	// The registry is fixed for this binary. Other replicas may know jobs we cannot drive.
	if len(r.set.Migrations) == 0 {
		<-ctx.Done()
		return
	}
	for {
		progressed, err := r.runNext(ctx)
		if ctx.Err() != nil {
			return
		}
		if err != nil {
			slog.ErrorContext(ctx, "Background migration failed", "err", err)
		}
		if progressed {
			continue
		}
		if contextwait.Wait(ctx, r.options.Poll) != nil {
			return
		}
	}
}

// runNext drives the first unfinished migration in registration order, reporting whether it finished one.
// Later migrations wait, even while another replica holds the first.
func (r *Runner) runNext(ctx context.Context) (bool, error) {
	names := make([]string, len(r.set.Migrations))
	for i, migration := range r.set.Migrations {
		names[i] = migration.Name
	}
	rows, err := r.db.QueryContext(ctx, fmt.Sprintf("SELECT name FROM %s WHERE finished_at IS NULL AND name = ANY($1)",
		pq.QuoteIdentifier(r.set.Table)), pq.Array(names))
	if err != nil {
		return false, err
	}
	var unfinished []string
	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			return false, errors.Join(err, rows.Close())
		}
		unfinished = append(unfinished, name)
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return false, err
	}
	for _, migration := range r.set.Migrations {
		if slices.Contains(unfinished, migration.Name) {
			return r.drive(ctx, r.set.driver(r.db, migration, r.options.Lease, r.options.LockTimeout))
		}
	}
	return false, nil
}

// drive runs one migration's batches until it finishes, the health check pauses it, or ctx ends.
func (r *Runner) drive(ctx context.Context, d driver) (bool, error) {
	if paused, err := r.pause(ctx); paused || err != nil {
		return false, err
	}
	err := r.finish(ctx, d)
	var heldErr *lease.HeldError
	if errors.As(err, &heldErr) || errors.Is(err, lease.ErrLost) || errors.Is(err, errPaused) || ctx.Err() != nil {
		return false, nil
	}
	return err == nil, err
}

var errPaused = errors.New("background migration paused for replication")

// finish shares the lease, replication checks and pacing between serving and startup.
// Only a completed migration returns nil: Goose must not proceed on a pause or lost lease.
func (r *Runner) finish(ctx context.Context, d driver) error {
	held, finished, err := d.acquire(ctx)
	if err != nil || finished {
		return err
	}
	defer d.release(ctx, held)
	logged := time.Now()
	for {
		if paused, err := r.pause(ctx); err != nil {
			return err
		} else if paused {
			return fmt.Errorf("%w: %s", errPaused, r.paused)
		}
		outcome, err := d.batch(ctx, &held)
		if err != nil {
			if errors.Is(err, lease.ErrLost) || ctx.Err() != nil {
				return err
			}
			return errors.Join(fmt.Errorf("background migration %q: %w", d.migration.Name, err), d.recordError(ctx, held, err))
		}
		log := d.log().With("pass", outcome.pass, "rows_done", outcome.rowsDone)
		switch {
		case outcome.finished:
			log.InfoContext(ctx, "Background migration finished")
			return nil
		case outcome.passEnded:
			log.InfoContext(ctx, "Background migration pass left rows for another pass")
			if err := contextwait.Wait(ctx, r.options.PassDelay); err != nil {
				return err
			}
		default:
			if time.Since(logged) >= time.Minute {
				log.InfoContext(ctx, "Background migration progressing")
				logged = time.Now()
			}
			if err := contextwait.Wait(ctx, r.options.BatchDelay); err != nil {
				return err
			}
		}
	}
}

// pause reports whether replication health requires batches to wait, logging when that changes.
func (r *Runner) pause(ctx context.Context) (bool, error) {
	p, err := checkPause(ctx, r.db, r.options.MaxRetainedWAL)
	if err != nil {
		return false, err
	}
	reason := ""
	if p != nil {
		reason = p.reason()
	}
	if reason != r.paused {
		if p == nil {
			slog.InfoContext(ctx, "Background migrations resumed")
		} else {
			slog.WarnContext(ctx, "Background migrations paused", "reason", reason, "retained_wal_bytes", p.RetainedWAL,
				"losing_slots", p.LosingSlots)
		}
		r.paused = reason
	}
	return p != nil, nil
}
