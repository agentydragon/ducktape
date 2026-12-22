package identitystore

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/agentydragon/ducktape/agentplane/postgres/lease"
)

var singletonLease = lease.Table{
	Name: "singleton_lease", Key: []string{"name"}, Holder: "holder", Until: "expires_at", Owned: true,
}

// leaseIntervals is how many intervals a Singleton's lease outlives the cycle that took or renewed it, so a
// replica that dies is replaced after that long while a live one renews before expiry.
const leaseIntervals = 3

// releaseGrace bounds handing the lease back once the process is told to stop.
const releaseGrace = 5 * time.Second

// Singleton is one replica's claim to run a named periodic job that at most one replica runs at a time.
type Singleton struct {
	db       *sql.DB
	name     string
	interval time.Duration
	held     *lease.Lease
}

// Singleton returns the claim to run the job name every interval. Replicas contend for it by name.
func (s *Store) Singleton(name string, interval time.Duration) *Singleton {
	return &Singleton{db: s.db, name: name, interval: interval}
}

// Tick runs work if this replica holds the job's lease, taking or renewing it first, and reports whether it ran
// work. Another replica's live lease is not an error.
func (s *Singleton) Tick(ctx context.Context, work func(context.Context) error) (bool, error) {
	holding, err := s.hold(ctx)
	if err != nil || !holding {
		return false, err
	}
	return true, work(ctx)
}

func (s *Singleton) hold(ctx context.Context) (bool, error) {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return false, err
	}
	defer tx.Rollback()
	duration := leaseIntervals * s.interval
	var current lease.Lease
	if s.held != nil {
		current, err = singletonLease.Renew(ctx, tx, *s.held, duration)
		if errors.Is(err, lease.ErrLost) {
			s.held = nil
		} else if err != nil {
			return false, err
		}
	}
	if s.held == nil {
		current, err = singletonLease.Acquire(ctx, tx, []any{s.name}, duration)
		if errors.As(err, new(*lease.HeldError)) {
			return false, nil
		}
		if err != nil {
			return false, err
		}
	}
	if err := tx.Commit(); err != nil {
		// Whether the commit happened is unknown; the lease is taken again or lapses.
		s.held = nil
		return false, err
	}
	s.held = &current
	return true, nil
}

// Release hands the lease back so another replica need not wait out its expiry.
func (s *Singleton) Release(ctx context.Context) error {
	if s.held == nil {
		return nil
	}
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	if err := singletonLease.Release(ctx, tx, *s.held); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	s.held = nil
	return nil
}

// Run calls Tick every interval until ctx ends, logging failures, then releases the lease.
func (s *Singleton) Run(ctx context.Context, work func(context.Context) error) error {
	ticker := time.NewTicker(s.interval)
	defer ticker.Stop()
	for {
		if _, err := s.Tick(ctx, work); err != nil && ctx.Err() == nil {
			slog.ErrorContext(ctx, "singleton job failed", "job", s.name, "error", err)
		}
		select {
		case <-ctx.Done():
			releasing, cancel := context.WithTimeout(context.WithoutCancel(ctx), releaseGrace)
			defer cancel()
			if err := s.Release(releasing); err != nil {
				return fmt.Errorf("releasing singleton %s: %w", s.name, err)
			}
			return nil
		case <-ticker.C:
		}
	}
}
