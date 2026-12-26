package rpc

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	"github.com/agentydragon/ducktape/agentplane/postgres/background/backgroundconfig"
	"github.com/agentydragon/ducktape/agentplane/postgres/migrationstatus"
	migrationspb "github.com/agentydragon/ducktape/agentplane/postgres/migrationstatus/migrationspb"
	"github.com/agentydragon/ducktape/agentplane/sampler/migrations"
	"github.com/agentydragon/ducktape/agentplane/testing/postgres"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/durationpb"
)

type migrationWatch struct {
	grpc.ServerStream
	ctx  context.Context
	sent chan<- *migrationspb.WatchMigrationsResponse
}

func (w migrationWatch) Context() context.Context { return w.ctx }

func (w migrationWatch) Send(response *migrationspb.WatchMigrationsResponse) error {
	select {
	case w.sent <- response:
		return nil
	case <-w.ctx.Done():
		return w.ctx.Err()
	}
}

func TestMigrationStatusAdmitsOnlyTheApp(t *testing.T) {
	db := postgres.Open(t, rpcIntegrationDatabase.Clone(t))
	provider, err := migrations.Provider(db)
	if err != nil {
		t.Fatal(err)
	}
	service := Migrations{
		Service: migrationstatus.New(db, provider, migrations.Background, &backgroundconfig.Runner{
			MaxRetainedWalBytes: proto.Int64(1 << 40), StatusInterval: durationpb.New(time.Hour),
		}, t.Context().Done()),
		AdmissionTimeout: time.Minute,
	}

	err = service.WatchMigrations(&migrationspb.WatchMigrationsRequest{}, migrationWatch{ctx: serviceContext(t, peertls.SessionsURI)})
	if status.Code(err) != codes.PermissionDenied {
		t.Fatalf("another service's watch=%v, want PermissionDenied", err)
	}

	ctx, cancel := context.WithCancel(serviceContext(t, peertls.AppURI))
	sent := make(chan *migrationspb.WatchMigrationsResponse)
	ended := make(chan error, 1)
	go func() {
		ended <- service.WatchMigrations(&migrationspb.WatchMigrationsRequest{}, migrationWatch{ctx: ctx, sent: sent})
	}()
	first := <-sent
	if first.GetSchemaVersion() == 0 || first.GetSchemaVersion() != first.GetKnownSchemaVersion() ||
		len(first.GetBackgroundMigrations()) != len(migrations.Background.Migrations) {
		t.Fatalf("App's first status %v, want the current schema and every Sampler background migration", first)
	}
	cancel()
	if err := <-ended; !errors.Is(err, context.Canceled) {
		t.Fatalf("watch ended with %v after its caller left", err)
	}
}
