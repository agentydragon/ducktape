// Package maintenance paces the temporary Sampler and History inline HTTP
// body cleanup commands. It is never started by the serving processes.
package maintenance

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"os"
	"time"
)

// Guard is used by one sequential scan. Wait outside the database transaction
// and revalidate the source under the Session lock after BeforeBatch returns.
type Guard struct {
	path, pauseFile                 string
	maxAge, interval                time.Duration
	rate                            int64
	minFree, minArchiveFree         int64
	maxLag, maxRetained, maxPending int64
	next                            time.Time
}

func (g *Guard) Flags(flags *flag.FlagSet) {
	flags.StringVar(&g.path, "guard-file", "", "fresh PostgreSQL and archive health JSON, required for --apply")
	flags.StringVar(&g.pauseFile, "pause-file", "", "pause while this file exists")
	flags.DurationVar(&g.maxAge, "guard-max-age", 30*time.Second, "pause if health measurements are older than this")
	flags.DurationVar(&g.interval, "guard-check-interval", 5*time.Second, "time between checks while paused")
	flags.Int64Var(&g.rate, "bytes-per-second", 1<<20, "pace source bytes per second across Sessions")
	flags.Int64Var(&g.minFree, "min-free-bytes", 40<<30, "minimum available bytes on each database filesystem")
	flags.Int64Var(&g.minArchiveFree, "min-archive-free-bytes", 8<<30, "minimum usable bytes above reserve per archive disk")
	flags.Int64Var(&g.maxLag, "max-replica-lag-bytes", 64<<20, "maximum physical replay lag in bytes")
	flags.Int64Var(&g.maxRetained, "max-retained-wal-bytes", 128<<20, "maximum WAL retained by any slot in bytes")
	flags.Int64Var(&g.maxPending, "max-pending-archive-segments", 16, "maximum WAL segments awaiting archival")
}

func (g *Guard) Validate(apply bool) error {
	if apply && g.path == "" {
		return errors.New("--apply requires --guard-file")
	}
	if g.interval <= 0 || g.maxAge <= 0 || g.rate <= 0 || g.minFree <= 0 || g.minArchiveFree <= 0 ||
		g.maxLag < 0 || g.maxRetained < 0 || g.maxPending < 0 {
		return errors.New("invalid HTTP cleanup guard interval, rate or threshold")
	}
	return nil
}

// Zero lag and an empty archive queue are healthy. Missing measurements must
// never be interpreted as either.
type sample struct {
	Primary     string    `json:"primary"`
	Pause       bool      `json:"pause"`
	UpdatedAt   time.Time `json:"updated_at"`
	SlotsOK     bool      `json:"slots_ok"`
	ArchiveOK   bool      `json:"archive_ok"`
	Free        *int64    `json:"free_bytes"`
	ArchiveFree *int64    `json:"archive_free_bytes"`
	Lag         *int64    `json:"replica_lag_bytes"`
	Retained    *int64    `json:"retained_wal_bytes"`
	Pending     *int64    `json:"pending_archive_segments"`
}

func (g *Guard) pauseReason() (string, error) {
	if g.pauseFile != "" {
		if _, err := os.Stat(g.pauseFile); err == nil {
			return "operator pause", nil
		} else if !errors.Is(err, os.ErrNotExist) {
			return "", err
		}
	}
	if g.path == "" {
		return "", nil // unguarded preview
	}
	data, err := os.ReadFile(g.path)
	if errors.Is(err, os.ErrNotExist) {
		return "missing guard file", nil
	}
	if err != nil {
		return "", err
	}
	var s sample
	if json.Unmarshal(data, &s) != nil {
		return "invalid guard file", nil
	}
	if age := time.Since(s.UpdatedAt); age < 0 || age > g.maxAge {
		return "stale or future measurement", nil
	}
	switch {
	case s.Pause:
		return "guard requested pause", nil
	case !s.SlotsOK:
		return "replication slots unavailable", nil
	case !s.ArchiveOK:
		return "archiving unhealthy", nil
	case s.Free == nil || *s.Free < g.minFree:
		return "database free space low or unknown", nil
	case s.ArchiveFree == nil || *s.ArchiveFree < g.minArchiveFree:
		return "archive free space low or unknown", nil
	case s.Lag == nil || *s.Lag < 0 || *s.Lag > g.maxLag:
		return "physical replay lag high or unknown", nil
	case s.Retained == nil || *s.Retained < 0 || *s.Retained > g.maxRetained:
		return "retained WAL high or unknown", nil
	case s.Pending == nil || *s.Pending < 0 || *s.Pending > g.maxPending:
		return "archive queue high or unknown", nil
	}
	return "", nil
}

func (g *Guard) BeforeBatch(ctx context.Context, sourceBytes int64) error {
	if sourceBytes < 0 || g.rate <= 0 {
		return fmt.Errorf("invalid cleanup batch size %d or rate %d", sourceBytes, g.rate)
	}
	// Charge the previous batch before reading the file. Never authorize a
	// write with a sample that went stale during the rate-limit wait.
	if delay := time.Until(g.next); delay > 0 {
		if err := wait(ctx, delay); err != nil {
			return err
		}
	}
	var paused string
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		reason, err := g.pauseReason()
		if err != nil {
			return fmt.Errorf("check HTTP cleanup guard: %w", err)
		}
		if reason == "" {
			if paused != "" {
				slog.InfoContext(ctx, "HTTP cleanup resumed")
			}
			g.next = time.Now().Add(time.Duration(float64(time.Second) * float64(sourceBytes) / float64(g.rate)))
			return nil
		}
		if reason != paused {
			slog.WarnContext(ctx, "HTTP cleanup paused", "reason", reason)
			paused = reason
		}
		if err := wait(ctx, g.interval); err != nil {
			return err
		}
	}
}

func wait(ctx context.Context, delay time.Duration) error {
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}
