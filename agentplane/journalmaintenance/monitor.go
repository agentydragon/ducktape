package journalmaintenance

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"time"
)

const mimirQuery = "http://mimir-gateway.monitoring.svc.cluster.local/prometheus/api/v1/query?query="

// DiskMaxAgeFlag allows one minute between scrapes plus ingestion jitter.
func DiskMaxAgeFlag(flags *flag.FlagSet) *time.Duration {
	return flags.Duration("disk-max-age", 75*time.Second, "maximum age of the oldest disk sample at the start of a health check")
}

// RunMonitor runs only as the staging Job's native sidecar. The monitor has
// its own database login and never receives either service's credentials.
func RunMonitor(ctx context.Context, args []string) error {
	flags := flag.NewFlagSet("monitor-journal-maintenance", flag.ContinueOnError)
	maxAge := DiskMaxAgeFlag(flags)
	if err := flags.Parse(args); err != nil {
		return err
	}
	if flags.NArg() != 0 || *maxAge <= 0 {
		return errors.New("expected a positive --disk-max-age and no positional arguments")
	}
	db, err := monitorDB(os.Getenv("JOURNAL_MONITOR_DATABASE_URL"))
	if err != nil {
		return err
	}
	defer db.Close()
	client := &http.Client{
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	return publishHealth(ctx, "/health", func(ctx context.Context) ([]byte, error) {
		return measure(ctx, client, db, *maxAge)
	})
}

func measure(ctx context.Context, client *http.Client, db *sql.DB, maxAge time.Duration) ([]byte, error) {
	started := time.Now().UTC()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, mimirQuery+url.QueryEscape(DiskQuery()), nil)
	if err != nil {
		return nil, err
	}
	res, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("Mimir query failed (%T)", err)
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("Mimir returned HTTP %d", res.StatusCode)
	}
	data, err := io.ReadAll(io.LimitReader(res.Body, 1<<20))
	if err != nil {
		return nil, errors.New("read Mimir response")
	}
	c, err := DiskCapacity(data, started, time.Now())
	if err != nil {
		return nil, err
	}
	if age := started.Sub(c.Observed); age > maxAge {
		return nil, fmt.Errorf("oldest disk measurement is %s old (limit %s)", age, maxAge)
	}
	raw, err := primaryHealth(ctx, db, started, c.Free, c.ArchiveFree)
	if err != nil {
		// A driver error can include connection details.
		return nil, fmt.Errorf("PostgreSQL health check failed (%T)", err)
	}
	return raw, nil
}

// Keep the primary pin in the Pod's emptyDir across sidecar restarts. Never
// repin on failover. An operator must check the new primary and start a new Job.
func installSample(dir string, raw []byte) error {
	var s sample
	if err := json.Unmarshal(raw, &s); err != nil || s.Primary == "" {
		return errors.New("missing primary identity")
	}
	pin := filepath.Join(dir, "primary")
	original, err := os.ReadFile(pin)
	switch {
	case errors.Is(err, os.ErrNotExist):
		if err := os.WriteFile(pin, []byte(s.Primary), 0o600); err != nil {
			return err
		}
	case err != nil:
		return err
	case string(original) != s.Primary:
		// Latch the pause even if the old instance is promoted again.
		if len(original) != 0 {
			if err := os.Truncate(pin, 0); err != nil {
				return err
			}
		}
		return errors.New("primary changed, recheck before starting a new Job")
	}
	tmp := filepath.Join(dir, "health.next")
	if err := os.WriteFile(tmp, raw, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, filepath.Join(dir, "health.json"))
}

func publishHealth(ctx context.Context, dir string, collect func(context.Context) ([]byte, error)) error {
	// Expiry in each reader is independent of the monitor's ability to revoke.
	revoke := func() error {
		err := os.Remove(filepath.Join(dir, "health.json"))
		if errors.Is(err, os.ErrNotExist) {
			return nil
		}
		return err
	}
	if err := revoke(); err != nil {
		return err
	}
	defer revoke()
	ticker := time.NewTicker(5 * time.Second)
	defer ticker.Stop()
	var lastError string
	var nextLog time.Time
	for {
		round, cancel := context.WithTimeout(ctx, 10*time.Second)
		raw, err := collect(round)
		if err == nil {
			err = round.Err()
		}
		cancel()
		if ctx.Err() != nil {
			return nil
		}
		if err == nil {
			err = installSample(dir, raw)
		}
		if err != nil {
			if removeErr := revoke(); removeErr != nil {
				return removeErr
			}
			if lastError != err.Error() || time.Now().After(nextLog) {
				slog.WarnContext(ctx, "journal maintenance guard withheld", "error", err)
				lastError = err.Error()
				nextLog = time.Now().Add(time.Minute)
			}
		} else if lastError != "" || time.Now().After(nextLog) {
			slog.InfoContext(ctx, "journal maintenance measurements", "sample", json.RawMessage(raw))
			lastError = ""
			nextLog = time.Now().Add(time.Minute)
		}
		select {
		case <-ctx.Done():
			return nil
		case <-ticker.C:
		}
	}
}
