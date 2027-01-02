package codemodepool

import (
	"context"
	"database/sql"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/code_mode/codemodepb"
	"github.com/agentydragon/ducktape/agentplane/postgres/wakeups"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/codestore"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/sessionstore"
	samplersettings "github.com/agentydragon/ducktape/agentplane/sampler/internal/settings"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/testsupport"
	"github.com/agentydragon/ducktape/agentplane/sampler/migrations"
	"github.com/agentydragon/ducktape/agentplane/testing/postgres"
	"github.com/bazelbuild/rules_go/go/runfiles"
	"github.com/google/uuid"
	"google.golang.org/protobuf/types/known/durationpb"
)

var database *postgres.Database

func TestMain(m *testing.M) {
	os.Exit(postgres.RunIntegrationTests(m.Run, migrations.Up, &database))
}

type lossFixture struct {
	dsn      string
	db       *sql.DB
	session  string
	store    *sessionstore.Store
	owner    sessionstore.Owner
	observer *Observer
}

func newLossFixture(ctx context.Context, t *testing.T) lossFixture {
	t.Helper()
	dsn := database.Clone(t)
	db := postgres.Open(t, dsn)
	const session = "fixture-observer-session"
	var conversation string
	if err := db.QueryRowContext(ctx, `WITH c AS (
		INSERT INTO sampler_conversation(id,api) VALUES (gen_random_uuid(),'responses') RETURNING id
	) INSERT INTO sampler_session(id,conversation_id,service_spiffe_id,configuration,model,effort,source_id)
	SELECT $1,id,'spiffe://agentplane/fixture-sessions','','fixture-model','medium','fixture-source' FROM c
	RETURNING conversation_id`, session).Scan(&conversation); err != nil {
		t.Fatal(err)
	}

	hub, err := wakeups.Listen(ctx, dsn, ActivityChannel)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = hub.Close() })

	ownerStore := sessionstore.New(db, time.Second, &samplersettings.Settings{Settings: testsupport.Settings()})
	owner, err := ownerStore.Claim(ctx, conversation, time.Minute)
	if err != nil {
		t.Fatal(err)
	}

	return lossFixture{dsn: dsn, db: db, session: session, store: ownerStore, owner: owner, observer: NewObserver(ownerStore, hub, 2)}
}

func (f lossFixture) start(ctx context.Context, t *testing.T, cellID, source string) {
	t.Helper()
	var origin string
	if err := f.db.QueryRowContext(ctx, `INSERT INTO sampler_intent
		(id, conversation_id, generation, effect_kind, request_proto, result_proto)
		VALUES (gen_random_uuid(), $1, $2, 'cell', '', '') RETURNING id`, f.owner.ConversationID, f.owner.Generation).Scan(&origin); err != nil {
		t.Fatal(err)
	}
	if err := f.store.ScheduleCodeModeCell(ctx, f.owner, cellID, origin, &codemodepb.CellStart{
		Source: source,
		Limits: &codemodepb.CellLimits{
			HeapBytes: 16 << 20, ExternalBytes: 1 << 20, RunTime: durationpb.New(time.Minute),
			UnreadOutputBytes: 512, StoreValueBytes: 64, StoreSessionKeys: 4, StoreSessionBytes: 128, CallResultBytes: 512,
		},
	}, []byte("[]")); err != nil {
		t.Fatal(err)
	}
}

func TestObserverRecoversAnExpiredClaimAndReturnsPartialOutput(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	fixture := newLossFixture(ctx, t)
	const cellID = "fixture-lost-while-waiting"
	fixture.start(ctx, t, cellID, "text('fixture partial output')")

	workerStore := codestore.New(fixture.db)
	claim, err := workerStore.Claim(ctx, uuid.New(), 1, 1, time.Minute)
	if err != nil || claim == nil {
		t.Fatalf("claim = %v, %v", claim, err)
	}
	const partial = "fixture partial output"
	_, err = workerStore.Append(ctx, claim, []*codemodepb.CellEvent{{Payload: &codemodepb.CellEvent_Output{
		Output: &codemodepb.Output{Content: &codemodepb.Output_Text{Text: partial}},
	}}}, 512)
	if err != nil {
		t.Fatal(err)
	}

	req := WaitRequest{CellID: cellID, MaxEvents: 4}
	live, err := fixture.observer.Wait(ctx, fixture.owner, req)
	if err != nil || live.Finished || len(live.Events) != 1 || live.Events[0].GetOutput().GetText() != partial {
		t.Fatalf("live window = %+v, %v", live, err)
	}

	// Model the lease state after a supervisor dies; don't sleep out the lease.
	postgres.Exec(t, fixture.db, `UPDATE code_mode_cell SET lease_until=clock_timestamp()-interval '1 second'
		WHERE session_id=$1 AND cell_id=$2`, fixture.session, cellID)

	req.Timeout = time.Nanosecond
	lost, err := fixture.observer.Wait(ctx, fixture.owner, req)
	if err != nil || !lost.Finished || len(lost.Events) != 2 || lost.Events[0].GetOutput().GetText() != partial ||
		lost.Events[1].GetFinished().GetInterruptionReason() != codemodepb.Finished_INTERRUPTION_REASON_WORKER_LOST ||
		lost.Cursor == nil || lost.Cursor.AfterSeq != 0 || lost.Cursor.ThroughSeq != 2 {
		t.Fatalf("lost window = %+v, %v", lost, err)
	}
}

func TestObserverRecoversKilledSupervisor(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	requireRecoverySandbox(ctx, t)
	fixture := newLossFixture(ctx, t)
	const cellID = "fixture-supervisor-loss"
	const partial = "fixture output before supervisor loss"
	fixture.start(ctx, t, cellID, "text('"+partial+"'); for (;;) {}")
	cmd := startLossSupervisor(ctx, t, fixture.dsn)

	req := WaitRequest{CellID: cellID, MaxEvents: 1, Timeout: 8 * time.Second}
	live, err := fixture.observer.Wait(ctx, fixture.owner, req)
	if err != nil || live.Finished || len(live.Events) != 1 || live.Events[0].GetOutput().GetText() != partial {
		t.Fatalf("worker did not publish its live output: %+v, %v", live, err)
	}
	if err := cmd.Process.Kill(); err != nil {
		t.Fatal(err)
	}
	if err := cmd.Wait(); err == nil {
		t.Fatal("supervisor did not exit on SIGKILL")
	}

	// Leave the cursor unconsumed and the lease unchanged. The serving observer
	// must reconcile the lost claim and return the committed output and terminal row.
	req = WaitRequest{CellID: cellID, MaxEvents: 4, Timeout: 4 * time.Second}
	lost, err := fixture.observer.Wait(ctx, fixture.owner, req)
	if err != nil || !lost.Finished || len(lost.Events) != 2 ||
		lost.Events[0].GetOutput().GetText() != partial ||
		lost.Events[1].GetFinished().GetStatus() != codemodepb.Finished_STATUS_INTERRUPTED ||
		lost.Events[1].GetFinished().GetInterruptionReason() != codemodepb.Finished_INTERRUPTION_REASON_WORKER_LOST ||
		lost.Cursor == nil || lost.Cursor.AfterSeq != 0 || lost.Cursor.ThroughSeq != 2 {
		t.Fatalf("lost supervisor window = %+v, %v", lost, err)
	}
}

func requireRecoverySandbox(ctx context.Context, t *testing.T) {
	t.Helper()
	path, err := runfiles.Rlocation(os.Getenv("CODE_MODE_LOSS_SANDBOX_PROBE"))
	if err != nil {
		t.Fatal(err)
	}
	fixture := filepath.Join(t.TempDir(), "fixture-private")
	if err := os.WriteFile(fixture, []byte("fixture"), 0o600); err != nil {
		t.Fatal(err)
	}
	if out, err := exec.CommandContext(ctx, path, fixture).CombinedOutput(); err != nil {
		t.Fatalf("Code Mode recovery requires working Landlock ABI 6 or newer on the test runner: %v\n%s", err, out)
	}
}

func startLossSupervisor(ctx context.Context, t *testing.T, dsn string) *exec.Cmd {
	t.Helper()
	worker, err := runfiles.Rlocation(os.Getenv("CODE_MODE_LOSS_WORKER"))
	if err != nil {
		t.Fatal(err)
	}
	binary, err := runfiles.Rlocation(os.Getenv("CODE_MODE_LOSS_SUPERVISOR"))
	if err != nil {
		t.Fatal(err)
	}
	settings, err := json.Marshal(map[string]any{
		"worker_path": worker, "database_pool": map[string]int{"max_open": 4, "max_idle": 2},
		"startup_timeout": "5s", "health_listen": "127.0.0.1:0",
		"limits": map[string]any{
			"max_live_cells": 1, "max_live_cells_per_session": 1, "claim_scan_sessions": 1,
			"cell_max_heap_bytes": 16 << 20, "cell_max_external_bytes": 1 << 20,
			"cell_max_unread_output_bytes": 512, "max_event_bytes": 512, "cell_max_run_time": "60s",
			"cell_lease_duration": "3s", "cell_renew_interval": "0.1s", "rescan_interval": "0.1s",
			"db_operation_timeout": "0.5s", "output_flush_interval": "0.01s", "cancel_budget": "1s",
			"drain_grace": "1s", "worker_start_timeout": "1s", "max_output_batch_bytes": 1024,
			"max_worker_message_bytes": 4096, "max_worker_pending_requests": 4, "max_timers": 8,
			"worker_reap_timeout": "1s", "max_worker_log_bytes": 4096,
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "supervisor.json")
	if err := os.WriteFile(path, settings, 0o600); err != nil {
		t.Fatal(err)
	}
	cmd := exec.CommandContext(ctx, binary, "--config", path)
	cmd.Env = append(os.Environ(), "AGENTPLANE_CODE_MODE_SUPERVISOR_DATABASE_URL="+dsn)
	cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if cmd.ProcessState == nil {
			_ = cmd.Process.Kill()
			_ = cmd.Wait()
		}
	})
	return cmd
}
