package acceptance

import (
	"slices"
	"strings"
	"testing"
	"time"

	eventpb "github.com/agentydragon/ducktape/agentplane/proto/event"
	sampleradminpb "github.com/agentydragon/ducktape/agentplane/sampler/api/sampleradminpb"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/storetest"
	"github.com/agentydragon/ducktape/agentplane/testing/eventually"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

func TestCodeModeHostLossSettlesAndResetsJavaScriptState(t *testing.T) {
	h := newHarness(t)
	sessionID := h.createSession(t, t.TempDir())
	conversationID := h.conversationID(t, sessionID)
	h.submitInput(t, sessionID, "recover-start", "Start the operation.")
	h.provider.next(t).respond(customToolCall("faulted-cell", "exec", `store("recovery-state", "old-state"); await new Promise(() => {});`))
	eventually.Within(t, 15*time.Second, func() (bool, string) {
		return storetest.LiveCell(t, h.store, conversationID), "the cell never became live"
	})
	h.killCodeModeHost(t)
	h.assertTurnStatus(t, sessionID, "recover-start", eventpb.TurnStatus_TURN_STATUS_FAILED)

	// The restarted host is a new instance, so the next owner settles the lost cell without an operator.
	var cursor uint64
	eventually.Within(t, 15*time.Second, func() (bool, string) {
		state, err := h.store.GetSession(t.Context(), sessionID, "")
		if err != nil {
			t.Fatal(err)
		}
		cursor = state.Cursor
		return !state.Blocked, "the Session is still blocked"
	})
	if !slices.ContainsFunc(storetest.CellIntents(t, h.store, conversationID), func(intent storetest.CellIntent) bool {
		return intent.Result.GetAbandoned() != nil
	}) {
		t.Fatal("no cell intent was abandoned with the host")
	}
	// Operator recovery has nothing left to recover.
	_, err := h.replica.admin.RecoverSession(h.caller, &sampleradminpb.RecoverSessionRequest{
		SessionId: sessionID, ExpectedCursor: cursor, OperatorNote: "Nothing to review; the loss settled on its own.",
	})
	if status.Code(err) != codes.FailedPrecondition {
		t.Fatalf("operator recovery of a settled Session: err=%v, want FailedPrecondition", err)
	}

	h.submitInput(t, sessionID, "continue-after-recovery", "Continue safely.")
	exchange := h.provider.next(t)
	if output := exchange.toolOutput(t, "faulted-cell"); !slices.ContainsFunc(output.parts, func(part string) bool { return strings.Contains(part, "not replayed") }) {
		t.Fatalf("faulted cell output = %q, want an unknown outcome that was not replayed", output.parts)
	}
	for _, want := range []string{"replayed", "store()/load()", "live-cell handles are unavailable"} {
		if !exchange.inputContains(want) {
			t.Fatalf("the request after recovery does not mention %q", want)
		}
	}
	exchange.respond(customToolCall("check-reset", "exec", `text(String(load("recovery-state")));`))
	exchange = h.provider.next(t)
	if output := exchange.toolOutput(t, "check-reset"); !slices.ContainsFunc(output.parts, func(part string) bool { return strings.TrimSpace(part) == "undefined" }) {
		t.Fatalf("stored state after host loss = %q, want it reset", output.parts)
	}
	exchange.respond(message(t, "continued after recovery"))
	h.assertTurnCompleted(t, sessionID, "continue-after-recovery")
}
