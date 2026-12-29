package session

import (
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	samplerpb "github.com/agentydragon/ducktape/agentplane/sampler/api/samplerpb"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/executor"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/sessionstore"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/storetest"
	"github.com/agentydragon/ducktape/agentplane/sampler/protocol"
	"github.com/google/uuid"
)

// A table lock that outlasts the Store's deadline while a successor settles an older owner's
// sampling request leaves that work for the next claim. Failing the execution instead blocked
// the Session on a provider request, which is not an external effect.
func TestReconcileTimeoutLeavesSessionForNextClaim(t *testing.T) {
	store, session, seed := storetest.ClaimedSession(t, integrationDatabase)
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
	host, _ := newFakeCodeModeManager(t)
	host.store = timed
	driver := New(Dependencies{
		Store: timed, Settings: fixtureSettings(), ClaimLease: timed.Claim, ReleaseLease: timed.Release,
		NewExecutor: executor.New, OpenCodeSession: host.OpenSession, CodeHost: host,
	}, drainOnlySlot{drain: make(chan struct{})})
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
