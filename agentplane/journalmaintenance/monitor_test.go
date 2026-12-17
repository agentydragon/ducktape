package journalmaintenance

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"
)

func TestPublishHealth(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		g := newGuard(t)
		dir := filepath.Dir(g.path)
		g.minArchiveFree = 88 << 30
		ctx, stop := context.WithCancel(t.Context())
		defer stop()
		var round atomic.Int64
		paused := func(want bool) {
			t.Helper()
			if reason, err := g.pauseReason(); err != nil || (reason != "") != want {
				t.Fatalf("round %d: pause reason %q, error %v, want pause %t", round.Load(), reason, err, want)
			}
		}
		done := make(chan error, 1)
		go func() {
			done <- publishHealth(ctx, dir, func(ctx context.Context) ([]byte, error) {
				step := round.Add(1)
				s := healthy()
				s["primary"] = "first"
				s["archive_free_bytes"] = 88 << 30
				switch step {
				case 2:
					return nil, errors.New("no telemetry")
				case 3:
					s["archive_free_bytes"] = (88 << 30) - 1
				case 4:
					s["slots_ok"] = false
				case 5:
					delete(s, "primary")
				case 6:
					return []byte("{"), nil
				case 8:
					s["primary"] = "other"
				}
				return json.Marshal(s)
			})
		}()
		for i, want := range []bool{false, true, true, true, true, true, false, true} {
			if i > 0 {
				time.Sleep(5 * time.Second)
			}
			synctest.Wait()
			if round.Load() != int64(i+1) {
				t.Fatalf("got %d probes after %d ticks", round.Load(), i)
			}
			paused(want)
		}
		stop()
		if err := <-done; err != nil {
			t.Fatal(err)
		}
		// The primary pin survives a native sidecar restart in the same Pod.
		if err := installSample(dir, []byte(`{"primary":"other"}`)); err == nil {
			t.Fatal("accepted a replacement primary")
		}
		if err := installSample(dir, []byte(`{"primary":"first"}`)); err == nil {
			t.Fatal("resumed after failback without operator review")
		}
		paused(true)
	})
}

func TestMonitorRevokesOnShutdown(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		dir := t.TempDir()
		ctx, cancel := context.WithCancel(t.Context())
		defer cancel()
		done := make(chan error, 1)
		go func() {
			done <- publishHealth(ctx, dir, func(context.Context) ([]byte, error) {
				return []byte(`{"primary":"one"}`), nil
			})
		}()
		synctest.Wait()
		path := filepath.Join(dir, "health.json")
		if _, err := os.Stat(path); err != nil {
			t.Fatal(err)
		}
		cancel()
		if err := <-done; err != nil {
			t.Fatal(err)
		}
		if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
			t.Fatal("sample still published at shutdown")
		}
	})
}

func TestMonitorRejectsOtherCredentials(t *testing.T) {
	for _, uri := range []string{"", "postgres://host/postgres", "postgres://postgres:secret@host/postgres", "postgres://http_body_monitor:secret@host/app", "not%a%url"} {
		if _, err := monitorDB(uri); err == nil || strings.Contains(err.Error(), "secret") {
			t.Fatal("accepted or exposed incorrect credentials")
		}
	}
	for _, arg := range []string{"--apply", "--disk-max-age=0", "--disk-max-age=-1s", "unexpected"} {
		if err := RunMonitor(t.Context(), []string{arg}); err == nil || (!strings.Contains(err.Error(), "disk-max-age") && !strings.Contains(err.Error(), "apply")) {
			t.Fatalf("invalid monitor argument %q: %v", arg, err)
		}
	}
}
