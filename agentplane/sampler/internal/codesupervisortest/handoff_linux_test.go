//go:build linux

package codesupervisortest

import (
	"context"
	"database/sql"
	"os"
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/code_mode/codemodepb"
	"github.com/agentydragon/ducktape/agentplane/postgres/wakeups"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/codestore"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/codesupervisor"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/codeworkerfixture"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/sessionstore"
	samplersettings "github.com/agentydragon/ducktape/agentplane/sampler/internal/settings"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/testsupport"
	"github.com/agentydragon/ducktape/agentplane/sampler/migrations"
	"github.com/agentydragon/ducktape/agentplane/testing/postgres"
	"github.com/bazelbuild/rules_go/go/runfiles"
	"google.golang.org/protobuf/types/known/durationpb"
)

var database *postgres.Database

func TestMain(m *testing.M) {
	os.Exit(postgres.RunIntegrationTests(m.Run, migrations.Up, &database))
}

func TestWorkerSurvivesOwnerHandoffAndNextSupervisorReadsSavedValue(t *testing.T) {
	dsn := database.Clone(t)
	db := postgres.Open(t, dsn)
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()

	const session = "fixture-handoff-session"
	var conversation string
	if err := db.QueryRowContext(ctx, `WITH c AS (
		INSERT INTO sampler_conversation(id,api) VALUES (gen_random_uuid(),'responses') RETURNING id
	) INSERT INTO sampler_session(id,conversation_id,service_spiffe_id,configuration,model,effort,source_id)
	SELECT $1,id,'spiffe://agentplane/fixture-sessions','','fixture-model','medium','fixture-source' FROM c
	RETURNING conversation_id`, session).Scan(&conversation); err != nil {
		t.Fatal(err)
	}
	hub, err := wakeups.Listen(ctx, dsn, "code_mode_cells", "code_mode_cell_input", "code_mode_cell_activity")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = hub.Close() })
	wake, unsubscribe, err := hub.SubscribeKey("code_mode_cell_activity", session)
	if err != nil {
		t.Fatal(err)
	}
	defer unsubscribe()

	store := sessionstore.New(db, time.Second, &samplersettings.Settings{Settings: testsupport.Settings()})
	owner, err := store.Claim(ctx, conversation, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	start := func(id, source string) {
		t.Helper()
		const catalog = `[{"name":"fixture_gate","tool_name":{"name":"fixture_gate","namespace":null}}]`
		var origin string
		if err := db.QueryRowContext(ctx, `INSERT INTO sampler_intent
			(id, conversation_id, generation, effect_kind, request_proto, result_proto)
			VALUES (gen_random_uuid(), $1, $2, 'cell', '', '') RETURNING id`, owner.ConversationID, owner.Generation).Scan(&origin); err != nil {
			t.Fatal(err)
		}
		err := store.ScheduleCodeModeCell(ctx, owner, id, origin, &codemodepb.CellStart{Source: source, Limits: &codemodepb.CellLimits{
			HeapBytes: 32 * 1024 * 1024, ExternalBytes: 1024 * 1024, RunTime: durationpb.New(time.Minute),
			UnreadOutputBytes: 512, StoreValueBytes: 64, StoreSessionKeys: 4, StoreSessionBytes: 128, CallResultBytes: 512,
		}}, []byte(catalog))
		if err != nil {
			t.Fatal(err)
		}
	}
	observe := func(id string, ready func(sessionstore.CodeModeObservation) bool) sessionstore.CodeModeObservation {
		t.Helper()
		for {
			got, err := store.ReadCodeModeCell(ctx, owner, id, 10)
			if err != nil {
				t.Fatal(err)
			}
			if ready(got) {
				return got
			}
			select {
			case <-wake:
			case <-ctx.Done():
				t.Fatalf("waiting for %s: %v (last events: %v)", id, ctx.Err(), got.Events)
			}
		}
	}

	stopFirst := runSupervisor(t, ctx, db, hub)
	const first = "fixture-handoff-first"
	start(first, `
		await store("fixture-key", {value:"fixture durable store"});
		text("fixture before handoff");
		const reply = await tools.fixture_gate({});
		text(reply.value);
		store("fixture-unawaited", {value:"fixture finished store"});
	`)
	waiting := observe(first, func(got sessionstore.CodeModeObservation) bool { return got.Finished || len(got.Events) >= 2 })
	if !codeworkerfixture.LandlockAvailable(t) {
		if len(waiting.Events) != 1 || waiting.Events[0].Event.GetFinished().GetError() != "worker launch failed" {
			t.Fatalf("unsupported kernel did not refuse the worker: %v", waiting.Events)
		}
		stopFirst()
		return
	}
	if waiting.Finished {
		t.Fatalf("worker exited before the call: %v", waiting.Events)
	}
	if got := waiting.Events[0].Event.GetOutput().GetText(); got != "fixture before handoff" {
		t.Fatalf("output before handoff = %q; events = %v", got, waiting.Events)
	}
	if got := waiting.Events[1].Event.GetCall().GetInvokeTool().GetName(); got != "fixture_gate" {
		t.Fatalf("unanswered call = %q", got)
	}
	if err := store.Release(ctx, owner); err != nil {
		t.Fatal(err)
	}
	owner, err = store.Claim(ctx, conversation, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.AnswerCodeModeCall(ctx, owner, first, waiting.Events[1].Seq, &codemodepb.CallResult{
		Result: &codemodepb.CallResult_ToolResultJson{ToolResultJson: []byte(`{"value":"fixture after handoff"}`)},
	}, 512); err != nil {
		t.Fatal(err)
	}
	finished := func(got sessionstore.CodeModeObservation) bool { return got.Finished }
	after := observe(first, finished)
	if len(after.Events) != 4 ||
		after.Events[2].Event.GetOutput().GetText() != "fixture after handoff" ||
		after.Events[3].Event.GetFinished().GetStatus() != codemodepb.Finished_STATUS_SUCCEEDED {
		t.Fatalf("events after handoff = %v", after.Events)
	}
	stopFirst()

	stopSecond := runSupervisor(t, ctx, db, hub)
	const second = "fixture-handoff-second"
	start(second, `
		text((await load("fixture-key")).value);
		text((await load("fixture-unawaited")).value);
	`)
	following := observe(second, finished)
	if len(following.Events) != 3 ||
		following.Events[0].Event.GetOutput().GetText() != "fixture durable store" ||
		following.Events[1].Event.GetOutput().GetText() != "fixture finished store" ||
		following.Events[2].Event.GetFinished().GetStatus() != codemodepb.Finished_STATUS_SUCCEEDED {
		t.Fatalf("events from the second worker = %v", following.Events)
	}
	if got := postgres.Count(t, db, `SELECT count(DISTINCT supervisor_incarnation) FROM code_mode_cell
		WHERE session_id=$1 AND finished_at IS NOT NULL AND lease_holder IS NULL`, session); got != 2 {
		t.Fatalf("completed supervisor incarnations = %d", got)
	}
	stopSecond()
}

func runSupervisor(t *testing.T, ctx context.Context, db *sql.DB, hub *wakeups.Hub) func() {
	t.Helper()
	path, err := runfiles.Rlocation("_main/agentplane/code_mode/rust_worker/code_mode_worker")
	if err != nil {
		t.Fatal(err)
	}
	launcher, err := codesupervisor.NewProcessLauncher(path)
	if err != nil {
		t.Fatal(err)
	}
	supervisor, err := codesupervisor.New(codestore.New(db), hub, launcher, &codemodepb.SupervisorLimits{
		MaxLiveCells: 1, MaxLiveCellsPerSession: 1, ClaimScanSessions: 2,
		CellMaxHeapBytes: 32 * 1024 * 1024, CellMaxExternalBytes: 1024 * 1024, CellMaxUnreadOutputBytes: 512,
		CellMaxRunTime: durationpb.New(time.Minute), MaxEventBytes: 512,
		CellLeaseDuration: durationpb.New(time.Minute), CellRenewInterval: durationpb.New(10 * time.Second),
		RescanInterval: durationpb.New(time.Second), DbOperationTimeout: durationpb.New(time.Second),
		OutputFlushInterval: durationpb.New(time.Millisecond), CancelBudget: durationpb.New(time.Second),
		DrainGrace: durationpb.New(time.Second), WorkerStartTimeout: durationpb.New(time.Second),
		MaxOutputBatchBytes: 1024, MaxWorkerMessageBytes: 4096, MaxWorkerPendingRequests: 4, MaxTimers: new(int32(8)), MaxWorkerLogBytes: 4096,
		WorkerReapTimeout: durationpb.New(time.Second),
	})
	if err != nil {
		t.Fatal(err)
	}
	runCtx, cancel := context.WithCancel(ctx)
	done := make(chan error, 1)
	go func() { done <- supervisor.Run(runCtx) }()
	stopped := false
	stop := func() {
		t.Helper()
		if stopped {
			return
		}
		stopped = true
		cancel()
		select {
		case err := <-done:
			if err != nil {
				t.Error(err)
			}
		case <-ctx.Done():
			t.Errorf("supervisor did not stop: %v", ctx.Err())
		}
	}
	t.Cleanup(stop)
	return stop
}
