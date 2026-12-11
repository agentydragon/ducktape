package pgcancel

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"os"
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/testing/postgres"
)

var integrationDatabase *postgres.Database

func TestMain(m *testing.M) {
	os.Exit(postgres.RunIntegrationTests(m.Run, postgres.NoMigrations, &integrationDatabase))
}

func TestCancelBusRoutesAcrossReplicasAndChecksIdentity(t *testing.T) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	first, err := NewBus(t.Context(), postgres.Open(t, integrationDatabase.URL), integrationDatabase.URL, key, 10, 4, 2*time.Second, time.Second, 2*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(first.Close)
	second, err := NewBus(t.Context(), postgres.Open(t, integrationDatabase.URL), integrationDatabase.URL, key, 10, 4, 2*time.Second, time.Second, 2*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(second.Close)
	called := make(chan struct{}, 2)
	pid, secret, remove, err := first.Register("agent", "uid-1", func(context.Context) { called <- struct{}{} })
	if err != nil {
		t.Fatal(err)
	}
	defer remove()
	ctx := context.Background()
	if err := second.Cancel(ctx, "agent", "uid-2", pid, secret); err != nil {
		t.Fatal(err)
	}
	if err := second.Cancel(ctx, "agent", "uid-1", pid, secret); err != nil {
		t.Fatal(err)
	}
	select {
	case <-called:
	case <-time.After(5 * time.Second):
		t.Fatal("cross-replica cancellation was not delivered")
	}
	select {
	case <-called:
		t.Fatal("different Identity incarnation canceled the session")
	case <-time.After(100 * time.Millisecond):
	}
}

func TestCancelBusSlowCallbackDoesNotBlockAnotherCancellation(t *testing.T) {
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	bus, err := NewBus(t.Context(), postgres.Open(t, integrationDatabase.URL), integrationDatabase.URL, key, 10, 4, 2*time.Second, time.Second, 2*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer bus.Close()

	slowStarted := make(chan struct{}, 1)
	allowSlowToFinish := make(chan struct{})
	defer close(allowSlowToFinish)
	slowPID, slowSecret, removeSlow, err := bus.Register("agent", "uid-slow", func(ctx context.Context) {
		slowStarted <- struct{}{}
		select {
		case <-allowSlowToFinish:
		case <-ctx.Done():
		}
	})
	if err != nil {
		t.Fatal(err)
	}
	defer removeSlow()
	fastDelivered := make(chan struct{}, 1)
	fastPID, fastSecret, removeFast, err := bus.Register("agent", "uid-fast", func(context.Context) {
		fastDelivered <- struct{}{}
	})
	if err != nil {
		t.Fatal(err)
	}
	defer removeFast()
	if err := bus.Cancel(t.Context(), "agent", "uid-slow", slowPID, slowSecret); err != nil {
		t.Fatal(err)
	}
	select {
	case <-slowStarted:
	case <-time.After(5 * time.Second):
		t.Fatal("slow cancellation callback did not start")
	}
	if err := bus.Cancel(t.Context(), "agent", "uid-fast", fastPID, fastSecret); err != nil {
		t.Fatal(err)
	}
	select {
	case <-fastDelivered:
	case <-time.After(time.Second):
		t.Fatal("a slow upstream cancellation blocked another cancellation")
	}
}

func TestWorkerSkipsExpiredCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	bus := &Bus{ctx: ctx, queue: make(chan queuedCancel, 2)}
	called := make(chan string, 2)
	bus.queue <- queuedCancel{deadline: time.Now().Add(-time.Second), send: func(context.Context) {
		called <- "expired"
	}}
	bus.queue <- queuedCancel{deadline: time.Now().Add(5 * time.Second), send: func(context.Context) {
		called <- "live"
	}}
	bus.workers.Add(1)
	go bus.work()
	t.Cleanup(func() {
		cancel()
		bus.workers.Wait()
	})
	select {
	case got := <-called:
		if got != "live" {
			t.Fatalf("worker sent %s cancellation", got)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("worker did not deliver a live cancellation after skipping the expired one")
	}
}
