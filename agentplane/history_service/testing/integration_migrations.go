// Package historytesting contains integration test helpers for the history service.
package historytesting

import (
	"context"
	"database/sql"
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/history_service/internal/migrations"
	"github.com/agentydragon/ducktape/agentplane/policy_controller/testing/policyservice"
	"github.com/agentydragon/ducktape/agentplane/postgres/background"
	"github.com/agentydragon/ducktape/agentplane/testing/kubeapiserver"
	"github.com/agentydragon/ducktape/agentplane/testing/postgres"
)

func SetupIntegrationDatabase(ctx context.Context, db *sql.DB) error {
	if err := postgres.EnsureElectricRole(ctx, db); err != nil {
		return err
	}
	return migrations.Schema(background.Options{Lease: time.Minute, LockTimeout: time.Second, Poll: time.Second, MaxRetainedWAL: 1 << 30}).Up(ctx, db)
}

// RunIntegrationTests runs the package with its History database and kube-apiserver fixtures, and PolicyService on its
// database backend (policyservice.RunTests).
func RunIntegrationTests(m *testing.M, destination **postgres.Database, setUp func(*kubeapiserver.Server) error) int {
	return policyservice.RunTests(func() int {
		return postgres.RunIntegrationTests(func() int { return kubeapiserver.Run(m, setUp) }, SetupIntegrationDatabase, destination)
	})
}
