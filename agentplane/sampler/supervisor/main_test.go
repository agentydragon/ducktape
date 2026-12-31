package main

import (
	"context"
	"net"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
	healthpb "google.golang.org/grpc/health/grpc_health_v1"
)

// Keep the settings decoder strict for both the top-level service settings
// and the nested worker limits so a misspelled limit cannot be ignored.
func TestSettingsRejectUnknownWorkerLimit(t *testing.T) {
	path := filepath.Join(t.TempDir(), "supervisor.yaml")
	if err := os.WriteFile(path, []byte("limits:\n  fixture_unknown: 1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := loadSettings(path); err == nil || !strings.Contains(err.Error(), "unknown field limits.fixture_unknown") {
		t.Fatalf("settings error = %v", err)
	}
}

func TestSettingsRequireHealthListen(t *testing.T) {
	path := filepath.Join(t.TempDir(), "supervisor.yaml")
	if err := os.WriteFile(path, []byte("{}"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := loadSettings(path); err == nil || !strings.Contains(err.Error(), "health_listen") {
		t.Fatalf("settings error = %v, want a missing health_listen violation", err)
	}
}

func TestOpenDatabaseRedactsOnlyURLParseFailure(t *testing.T) {
	tests := []struct {
		name    string
		dsn     string
		want    string
		exclude string
	}{
		{
			name:    "malformed URL",
			dsn:     "postgresql://fixture:fixture-secret%ZZ@fixture.invalid:5432/fixture",
			want:    "invalid supervisor database URL",
			exclude: "fixture-secret",
		},
		{
			name: "invalid driver setting",
			dsn:  "postgresql://fixture@fixture.invalid:5432/fixture?sslmode=fixture-invalid",
			want: "sslmode",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			db, err := openDatabase(t.Context(), tt.dsn, 1, 1)
			if err == nil {
				db.Close()
				t.Fatal("expected database startup to fail")
			}
			if !strings.Contains(err.Error(), tt.want) || (tt.exclude != "" && strings.Contains(err.Error(), tt.exclude)) {
				t.Fatalf("database error = %v, want %q and no %q", err, tt.want, tt.exclude)
			}
		})
	}
}

func TestSupervisorServesHealthAndDrainsOnCancellation(t *testing.T) {
	ctx, expire := context.WithTimeout(t.Context(), 5*time.Second)
	defer expire()
	runtime, cancel := context.WithCancel(ctx)
	defer cancel()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	client, err := grpc.NewClient(listener.Addr().String(), grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()

	draining := make(chan struct{})
	release := make(chan struct{})
	done := make(chan error, 1)
	releaseDrain := sync.OnceFunc(func() { close(release) })
	defer releaseDrain()
	go func() {
		done <- serve(runtime, listener, func(running context.Context) error {
			<-running.Done()
			close(draining)
			<-release
			return nil
		})
	}()

	health := healthpb.NewHealthClient(client)
	watch, err := health.Watch(ctx, &healthpb.HealthCheckRequest{}, grpc.WaitForReady(true))
	if err != nil {
		t.Fatal(err)
	}
	got, err := watch.Recv()
	if err != nil || got.GetStatus() != healthpb.HealthCheckResponse_SERVING {
		t.Fatalf("health before drain = %v, %v", got, err)
	}
	cancel()
	select {
	case <-draining:
	case <-done:
		t.Fatal("health server stopped without waiting for the supervisor to drain")
	case <-ctx.Done():
		t.Fatal("supervisor did not start draining")
	}
	got, err = watch.Recv()
	if err != nil || got.GetStatus() != healthpb.HealthCheckResponse_NOT_SERVING {
		t.Fatalf("health transition while draining = %v, %v", got, err)
	}
	got, err = health.Check(ctx, &healthpb.HealthCheckRequest{})
	if err != nil || got.GetStatus() != healthpb.HealthCheckResponse_NOT_SERVING {
		t.Fatalf("new probe while draining = %v, %v", got, err)
	}
	releaseDrain()
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-ctx.Done():
		t.Fatal("supervisor did not exit after draining")
	}
}
