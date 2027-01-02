package acceptance

import (
	"context"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/code_mode/codemodepb"
	"github.com/agentydragon/ducktape/agentplane/postgres/background"
	"github.com/agentydragon/ducktape/agentplane/proto/databasepool"
	"github.com/agentydragon/ducktape/agentplane/sampler/migrations"
	"github.com/agentydragon/ducktape/agentplane/sampler/samplerconfig"
	"github.com/agentydragon/ducktape/agentplane/sampler/supervisor/supervisorconfig"
	"github.com/agentydragon/ducktape/agentplane/testing/postgres"
	"github.com/google/uuid"
	"github.com/lib/pq"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/durationpb"
)

func configurePool(config *samplerconfig.Settings) {
	config.CodeModeBackend = samplerconfig.CodeModeBackend_CODE_MODE_BACKEND_POSTGRES_POOL.Enum()
	config.CodeModePoolReader = &samplerconfig.CodeModePoolReaderLimits{RecoveryBatch: proto.Int32(16), MaxEventWindow: proto.Int32(32)}
	config.CodeModePoolCalls = &samplerconfig.CodeModePoolCallLimits{MaxInFlight: proto.Int32(8), RescanInterval: durationpb.New(100 * time.Millisecond)}
	config.CodeModeCellLimits = &codemodepb.CellLimits{
		HeapBytes: 16 << 20, ExternalBytes: 1 << 20, RunTime: durationpb.New(2 * time.Minute),
		UnreadOutputBytes: 1 << 20, StoreValueBytes: 64 << 10, StoreSessionKeys: 64,
		StoreSessionBytes: 1 << 20, CallResultBytes: 4 << 20,
	}
}

type poolSupervisor struct {
	dsn, config string
	cmd         *exec.Cmd
	done        chan error
}

func newPoolSupervisor(t *testing.T, dsn string, limits *codemodepb.CellLimits) *poolSupervisor {
	t.Helper()
	db := postgres.Open(t, dsn)
	role := "fixture_supervisor_" + strings.ReplaceAll(uuid.NewString(), "-", "")
	const password = "fixture-password"
	identifier := pq.QuoteIdentifier(role)
	postgres.Exec(t, db, "CREATE ROLE "+identifier+" LOGIN PASSWORD "+pq.QuoteLiteral(password))
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		if _, err := db.ExecContext(ctx, "DROP OWNED BY "+identifier+"; DROP ROLE "+identifier); err != nil {
			t.Errorf("drop fixture supervisor role: %v", err)
		}
	})
	if err := migrations.UpWithOptions(background.Options{}, role)(t.Context(), db); err != nil {
		t.Fatal(err)
	}
	roleURL := postgres.URLWithApplicationName(t, dsn, "fixture-supervisor")
	roleURL.User = url.UserPassword(role, password)
	settings := &supervisorconfig.Settings{
		WorkerPath:     runfile(t, workerRlocation),
		DatabasePool:   &databasepool.DatabasePool{MaxOpen: proto.Int32(6), MaxIdle: proto.Int32(2)},
		StartupTimeout: durationpb.New(10 * time.Second),
		HealthListen:   "127.0.0.1:0",
		Limits: &codemodepb.SupervisorLimits{
			MaxLiveCells: 4, MaxLiveCellsPerSession: 4, ClaimScanSessions: 4,
			CellMaxHeapBytes: limits.HeapBytes, CellMaxExternalBytes: limits.ExternalBytes,
			CellMaxRunTime: limits.RunTime, CellMaxUnreadOutputBytes: limits.UnreadOutputBytes,
			MaxEventBytes: 1 << 20, MaxOutputBatchBytes: 1 << 20, MaxWorkerMessageBytes: 5 << 20,
			MaxWorkerPendingRequests: 8, MaxWorkerLogBytes: 4 << 10,
			CellLeaseDuration: durationpb.New(15 * time.Second), CellRenewInterval: durationpb.New(2 * time.Second),
			RescanInterval: durationpb.New(100 * time.Millisecond), DbOperationTimeout: durationpb.New(time.Second),
			OutputFlushInterval: durationpb.New(10 * time.Millisecond), WorkerStartTimeout: durationpb.New(5 * time.Second),
			DrainGrace: durationpb.New(time.Second), CancelBudget: durationpb.New(2 * time.Second),
			WorkerReapTimeout: durationpb.New(2 * time.Second),
		},
	}
	payload, err := protojson.Marshal(settings)
	if err != nil {
		t.Fatal(err)
	}
	config := filepath.Join(t.TempDir(), "supervisor.json")
	if err := os.WriteFile(config, payload, 0o600); err != nil {
		t.Fatal(err)
	}
	return &poolSupervisor{dsn: roleURL.String(), config: config}
}

func (s *poolSupervisor) start(t *testing.T) {
	t.Helper()
	cmd := exec.Command(runfile(t, supervisorRlocation), "--config", s.config)
	cmd.Env = append(os.Environ(), "AGENTPLANE_CODE_MODE_SUPERVISOR_DATABASE_URL="+s.dsn)
	cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	s.cmd, s.done = cmd, done
	t.Cleanup(func() {
		if s.cmd == cmd {
			s.stop(t, syscall.SIGTERM)
		}
	})
}

func (s *poolSupervisor) stop(t *testing.T, signal syscall.Signal) {
	t.Helper()
	if err := s.cmd.Process.Signal(signal); err != nil {
		t.Errorf("signal Code Mode supervisor: %v", err)
	}
	select {
	case err := <-s.done:
		if (signal == syscall.SIGTERM) != (err == nil) {
			t.Errorf("Code Mode supervisor exit after %v: %v", signal, err)
		}
	case <-time.After(10 * time.Second):
		_ = s.cmd.Process.Kill()
		<-s.done
		t.Error("Code Mode supervisor did not stop")
	}
	s.cmd, s.done = nil, nil
}
