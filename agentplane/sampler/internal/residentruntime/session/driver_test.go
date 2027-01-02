package session

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	samplerpb "github.com/agentydragon/ducktape/agentplane/sampler/api/samplerpb"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/codemodepool"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/executionstate"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/executor"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/sessionstore"
	samplersettings "github.com/agentydragon/ducktape/agentplane/sampler/internal/settings"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/storetest"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/testsupport"
	"github.com/agentydragon/ducktape/agentplane/sampler/protocol"
	"github.com/agentydragon/ducktape/agentplane/sampler/samplerconfig"
	testwakeups "github.com/agentydragon/ducktape/agentplane/testing/wakeups"
	"github.com/google/uuid"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/durationpb"
)

func claimedDriverSession(t *testing.T) (*sessionstore.Store, *sessionstore.Session, sessionstore.Owner, string) {
	t.Helper()
	store, dsn := storetest.NewWithDSN(t, integrationDatabase)
	session := storetest.OpenSession(t, store)
	owner, err := store.Claim(t.Context(), session.ConversationID, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	return store, session, owner, dsn
}

func driverPoolFixture(t *testing.T, store *sessionstore.Store, dsn string, settings samplersettings.Settings) Dependencies {
	t.Helper()
	testsupport.WithCodeModePoolLimits(settings.Settings)
	limits := settings.GetCodeModePoolReader()
	hub := testwakeups.NewHub(t, dsn, codemodepool.ActivityChannel)
	return Dependencies{
		Store: store, Settings: settings, ClaimLease: store.Claim, ReleaseLease: store.Release,
		NewExecutor: executor.New,
		CodeModePoolReader: CodeModePoolReader{
			Observer: codemodepool.NewObserver(store, hub, limits.GetRecoveryBatch()), MaxEventWindow: limits.GetMaxEventWindow(),
		},
		CodeModePoolTools: NewCodeModeToolBinder(store, nil, settings.Tools()),
	}
}

// A table lock that outlasts the Store's deadline while a successor settles an older owner's
// sampling request leaves that work for the next claim. Failing the execution instead blocked
// the Session on a provider request, which is not an external effect.
func TestReconcileTimeoutLeavesSessionForNextClaim(t *testing.T) {
	store, session, seed, dsn := claimedDriverSession(t)
	const commandID = "cut-by-stall"
	storetest.AdmitInput(t, store, session.ID, commandID, "Start")
	if _, err := store.NextCommand(t.Context(), seed, session.ID); err != nil {
		t.Fatal(err)
	}
	if _, _, err := store.Begin(t.Context(), seed, sessionstore.IntentPayload{Kind: sessionstore.PendingIntentSampling}, nil, storetest.AttemptPolicy()); err != nil {
		t.Fatal(err)
	}
	if err := store.Release(t.Context(), seed); err != nil {
		t.Fatal(err)
	}
	// Settling the older owner's request reads its started items; nothing that failing the
	// execution does touches them.
	stall, err := store.DB().BeginTx(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer stall.Rollback()
	if _, err := stall.ExecContext(t.Context(), `LOCK TABLE sampler_intent_started_item IN ACCESS EXCLUSIVE MODE`); err != nil {
		t.Fatal(err)
	}

	timed := sessionstore.New(store.DB(), time.Second, storetest.Settings())
	deps := driverPoolFixture(t, timed, dsn, fixtureSettings())
	// Shorten the deadline for the blocked reconciliation, not for lease
	// admission and release, which use the ordinary fixture budgets.
	deps.ClaimLease, deps.ReleaseLease = store.Claim, store.Release
	driver := New(deps, drainOnlySlot{drain: make(chan struct{})})
	driver.Drive(t.Context(), session.ID)

	got, err := store.GetSession(t.Context(), session.ID, peertls.SessionsURI)
	if err != nil || got.Blocked {
		t.Fatalf("database stall blocked the Session: blocked=%v reason=%v err=%v", got.Blocked, got.BlockedReason, err)
	}
	command, err := store.GetCommand(t.Context(), session.ID, commandID)
	if err != nil || command.Outcome != samplerpb.CommandOutcome_COMMAND_OUTCOME_ACCEPTED {
		t.Fatalf("stalled command=%+v err=%v, want it left accepted for the next claim", command, err)
	}
	if err := stall.Rollback(); err != nil {
		t.Fatal(err)
	}
	successor, err := store.Claim(t.Context(), session.ConversationID, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	if changed, err := store.ReconcileCodeHostLoss(t.Context(), successor, uuid.NewString(), protocol.ExecEncodingFreeform); err != nil || !changed {
		t.Fatalf("next claim did not settle the older request: changed=%v err=%v", changed, err)
	}
}

func TestPoolReconcilesStampedLegacyHostOnce(t *testing.T) {
	ctx := t.Context()
	store, _, owner := storetest.ClaimedSession(t, integrationDatabase)
	if _, err := store.DB().ExecContext(ctx, `UPDATE sampler_conversation SET code_host_instance=$2 WHERE id=$1`, owner.ConversationID, uuid.NewString()); err != nil {
		t.Fatal(err)
	}
	if err := store.CellResult(ctx, owner, "fixture-legacy-cell", executionstate.CellLive); err != nil {
		t.Fatal(err)
	}
	config := fixtureSettings().Settings
	config.CodeModeCellLimits = fixturePoolLimits()
	config.CodeModePoolReader = &samplerconfig.CodeModePoolReaderLimits{RecoveryBatch: proto.Int32(4), MaxEventWindow: proto.Int32(4)}
	config.CodeModePoolCalls = &samplerconfig.CodeModePoolCallLimits{MaxInFlight: proto.Int32(2), RescanInterval: durationpb.New(time.Second)}
	encoded, err := protojson.Marshal(config)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "settings.json")
	if err := os.WriteFile(path, encoded, 0o600); err != nil {
		t.Fatal(err)
	}
	settings, err := samplersettings.LoadServiceSettings(path)
	if err != nil {
		t.Fatal(err)
	}
	driver := New(Dependencies{Store: store, Settings: settings, CodeModePoolReader: CodeModePoolReader{}}, nil)
	if changed, err := driver.reconcileCodeHostLoss(ctx, owner, protocol.ExecEncodingFreeform); err != nil || !changed {
		t.Fatalf("retire the marked legacy host and cell = %v, %v", changed, err)
	}
	state, err := store.ExecutionState(ctx, owner)
	if err != nil || len(state.Cells) != 0 {
		t.Fatalf("execution state after retiring legacy cell = %+v, %v; want no live cells", state, err)
	}
	if changed, err := driver.reconcileCodeHostLoss(ctx, owner, protocol.ExecEncodingFreeform); err != nil || changed {
		t.Fatalf("second reconciliation = %v, %v; want no new changes", changed, err)
	}
}
