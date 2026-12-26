package rpc

import (
	"time"

	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	"github.com/agentydragon/ducktape/agentplane/postgres/migrationstatus"
	migrationspb "github.com/agentydragon/ducktape/agentplane/postgres/migrationstatus/migrationspb"
	"google.golang.org/grpc"
)

// Migrations serves the Sampler database's migration status to the App only.
type Migrations struct {
	*migrationstatus.Service
	AdmissionTimeout time.Duration
}

func (m Migrations) WatchMigrations(request *migrationspb.WatchMigrationsRequest, stream grpc.ServerStreamingServer[migrationspb.WatchMigrationsResponse]) error {
	_, cancel, _, err := admitted(stream.Context(), m.AdmissionTimeout, []string{peertls.AppURI})
	cancel()
	if err != nil {
		return err
	}
	return m.Service.WatchMigrations(request, stream)
}
