package recordstore

import (
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/controlplane/session_dispatcher/migrations"
	"github.com/agentydragon/ducktape/agentplane/testing/channeltest"
	"github.com/agentydragon/ducktape/agentplane/testing/postgres"
)

func TestPublishedSchema(t *testing.T) {
	ctx := t.Context()
	url := integrationDatabase.Clone(t)
	dst := postgres.Open(t, url)
	if err := migrations.Up(ctx, dst); err != nil {
		t.Fatal(err)
	}
	if _, err := dst.ExecContext(ctx, "CREATE SCHEMA environment_import"); err != nil {
		t.Fatal(err)
	}
	if got, err := PublishedURL(ctx, dst, url); err != nil || got != "" {
		t.Fatalf("unpublished schema: URL present=%t, error=%v", got != "", err)
	}
	if _, err := dst.ExecContext(ctx, "CREATE SCHEMA environment_records"); err != nil {
		t.Fatal(err)
	}
	raw, err := PublishedURL(ctx, dst, url)
	if err != nil || raw == "" {
		t.Fatal("publication", err)
	}
	next, err := Open(ctx, raw, 4)
	if err != nil {
		t.Fatal(err)
	}
	defer next.Close()
	if err := next.Listen(ctx); err != nil {
		t.Fatal(err)
	}
	wake, unsub, err := next.Subscribe()
	if err != nil {
		t.Fatal(err)
	}
	defer unsub()
	var isolated bool
	if err := dst.QueryRowContext(ctx, "SELECT to_regclass('environment_records.environment_record') IS NOT NULL AND to_regclass('public.environment_record') IS NULL").Scan(&isolated); err != nil || !isolated {
		t.Fatalf("Environment schema isolation: %t, error=%v", isolated, err)
	}
	if _, err := next.db.ExecContext(ctx, "NOTIFY environment_record_changes"); err != nil {
		t.Fatal(err)
	}
	channeltest.ReceiveWithin(t, 5*time.Second, wake, "new listener notification")
}
