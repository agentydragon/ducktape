// Package wakeups provides test setup for PostgreSQL notification wakeups.
package wakeups

import (
	"context"
	"database/sql"
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/postgres/wakeups"
)

const (
	// sentinel is notified after each observed step, to learn when the Hub has applied the step's notifications.
	sentinel = "wakeups_observe_sentinel"
	// awaitBound only fails a test whose wakeup never comes.
	awaitBound = 30 * time.Second
)

// NewHub listens until test cleanup. Register dependent subscriptions after the hub
// so they are removed before the connection closes.
func NewHub(t testing.TB, dsn string, channels ...string) *wakeups.Hub {
	t.Helper()
	hub, err := wakeups.Listen(t.Context(), dsn, channels...)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := hub.Close(); err != nil {
			t.Errorf("close PostgreSQL notification listener: %v", err)
		}
	})
	return hub
}

// ListenWakeups returns a signal for each channel and cleans up subscriptions before closing their shared Hub.
func ListenWakeups(t testing.TB, dsn string, channels ...string) map[string]<-chan struct{} {
	t.Helper()
	hub := NewHub(t, dsn, channels...)
	signals := make(map[string]<-chan struct{}, len(channels))
	for _, channel := range channels {
		signal, unsubscribe, err := hub.Subscribe(channel)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(unsubscribe)
		signals[channel] = signal
	}
	return signals
}

// Observe returns a function that runs a step, then reports whether the step woke each of channels and consumes
// those wakeups. The step must have committed its writes when it returns. It listens on dsn and notifies via db.
func Observe(t testing.TB, db *sql.DB, dsn string, channels ...string) func(step func()) map[string]bool {
	t.Helper()
	signals := ListenWakeups(t, dsn, append([]string{sentinel}, channels...)...)
	settled := signals[sentinel]
	delete(signals, sentinel)
	return observe(t, db, settled, signals)
}

// ObserveKeys reports which subscriptions on one channel woke during a committed step.
func ObserveKeys(t testing.TB, db *sql.DB, dsn, channel string, keys ...string) func(step func()) map[string]bool {
	t.Helper()
	hub := NewHub(t, dsn, channel, sentinel)
	settled, stop, err := hub.Subscribe(sentinel)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(stop)
	signals := make(map[string]<-chan struct{}, len(keys))
	for _, key := range keys {
		signal, unsubscribe, err := hub.SubscribeKey(channel, key)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(unsubscribe)
		signals[key] = signal
	}
	return observe(t, db, settled, signals)
}

func observe(t testing.TB, db *sql.DB, settled <-chan struct{}, signals map[string]<-chan struct{}) func(step func()) map[string]bool {
	return func(step func()) map[string]bool {
		t.Helper()
		step()
		// The hub applies notifications in the order PostgreSQL delivers them, so once the sentinel's has arrived,
		// every notification the step committed before it has too.
		ctx, cancel := context.WithTimeout(t.Context(), awaitBound)
		defer cancel()
		if _, err := db.ExecContext(ctx, `SELECT pg_notify($1, '')`, sentinel); err != nil {
			t.Fatal(err)
		}
		select {
		case <-settled:
		case <-ctx.Done():
			t.Fatal("no wakeup from the sentinel")
		}
		woken := make(map[string]bool, len(signals))
		for name, signal := range signals {
			select {
			case <-signal:
				woken[name] = true
			default:
				woken[name] = false
			}
		}
		return woken
	}
}
