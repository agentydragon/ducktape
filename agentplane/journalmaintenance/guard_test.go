package journalmaintenance

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"os"
	"path/filepath"
	"testing"
	"testing/synctest"
	"time"
)

func newGuard(t *testing.T) *Guard {
	t.Helper()
	var g Guard
	g.Flags(flag.NewFlagSet("test", flag.ContinueOnError))
	g.path = filepath.Join(t.TempDir(), "health.json")
	return &g
}

func TestOptions(t *testing.T) {
	g := newGuard(t)
	g.path = ""
	if g.Validate(false) != nil || g.Validate(true) == nil {
		t.Fatal("require measurements on apply only")
	}
	g.path = "guard"
	if err := g.Validate(true); err != nil {
		t.Fatal(err)
	}
	g.rate = 0
	if g.Validate(false) == nil {
		t.Fatal("accepted invalid rate")
	}
}

func healthy() map[string]any {
	return map[string]any{
		"updated_at": time.Now(), "slots_ok": true, "archive_ok": true,
		"free_bytes": 40 << 30, "archive_free_bytes": 8 << 30, "replica_lag_bytes": 0,
		"retained_wal_bytes": 128 << 20, "pending_archive_segments": 16,
	}
}

func writeSample(t *testing.T, g *Guard, s map[string]any) {
	t.Helper()
	data, err := json.Marshal(s)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(g.path, data, 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestGuardFailsClosed(t *testing.T) {
	g := newGuard(t)
	check := func(wantPause bool) {
		t.Helper()
		if reason, err := g.pauseReason(); err != nil || (reason != "") != wantPause {
			t.Fatalf("pause reason = %q, error = %v, want pause %t", reason, err, wantPause)
		}
	}
	check(true)
	if err := os.WriteFile(g.path, []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	check(true)
	for key := range healthy() {
		s := healthy()
		delete(s, key)
		writeSample(t, g, s)
		check(true)
	}
	for key, bad := range map[string]any{
		"pause": true, "updated_at": time.Now().Add(time.Minute), "slots_ok": false, "archive_ok": false,
		"free_bytes": (40 << 30) - 1, "archive_free_bytes": (8 << 30) - 1,
		"replica_lag_bytes": (64 << 20) + 1, "retained_wal_bytes": (128 << 20) + 1, "pending_archive_segments": 17,
	} {
		s := healthy()
		s[key] = bad
		writeSample(t, g, s)
		check(true)
	}
	writeSample(t, g, healthy())
	check(false)
	g.pauseFile = g.path
	check(true)
}

func TestGuardRechecksAfterPacingAndResumes(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		g := newGuard(t)
		g.maxAge = time.Second
		g.interval = 2 * time.Second
		writeSample(t, g, healthy())
		if err := g.BeforeBatch(t.Context(), 2<<20); err != nil {
			t.Fatal(err)
		}
		done := make(chan error, 1)
		go func() { done <- g.BeforeBatch(t.Context(), 0) }()
		time.Sleep(3 * time.Second)
		synctest.Wait()
		select {
		case err := <-done:
			t.Fatalf("stale measurement allowed next batch: %v", err)
		default:
		}
		writeSample(t, g, healthy())
		if err := <-done; err != nil {
			t.Fatal(err)
		}
	})
}

func TestGuardCancellation(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		g := newGuard(t)
		ctx, cancel := context.WithTimeout(t.Context(), time.Second)
		defer cancel()
		if err := g.BeforeBatch(ctx, 42); !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("waiting for guard: %v", err)
		}
	})
}
