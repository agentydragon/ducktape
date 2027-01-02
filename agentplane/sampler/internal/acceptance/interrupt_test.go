package acceptance

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/harness_host/harnesshostpb"
	eventpb "github.com/agentydragon/ducktape/agentplane/proto/event"
	samplerpb "github.com/agentydragon/ducktape/agentplane/sampler/api/samplerpb"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/storetest"
	"github.com/agentydragon/ducktape/agentplane/sampler/samplerconfig"
	"github.com/agentydragon/ducktape/agentplane/testing/eventually"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/durationpb"
)

func TestInterruptDuringStreamingKeepsEvidenceAndItsReceipt(t *testing.T) {
	h := newHarness(t)
	sessionID := h.createSession(t, t.TempDir())
	h.submitInput(t, sessionID, "active", "Wait for interrupt")
	h.provider.next(t).hold(map[string]string{"type": "response.output_text.delta", "item_id": "partial", "delta": "partial output"})
	delta := h.followUntil(t, sessionID, "streamed text", func(event *eventpb.Event) bool { return event.GetTextDelta() != nil })
	if len(delta.GetSourceSequences()) == 0 {
		t.Fatalf("streamed text %v names no provider evidence", delta)
	}
	receipt := h.interrupt(t, sessionID, "interrupt", "active")
	h.assertTurnStatus(t, sessionID, "active", eventpb.TurnStatus_TURN_STATUS_INTERRUPTED)
	if again := h.interrupt(t, sessionID, "interrupt", "active"); !proto.Equal(again, receipt) {
		t.Fatalf("repeated interrupt receipt = %v, want %v", again, receipt)
	}
	_, err := h.replica.host.SubmitInput(h.caller, &harnesshostpb.SubmitInputRequest{SessionId: sessionID, CommandId: "interrupt", Text: "different payload"})
	if status.Code(err) != codes.AlreadyExists {
		t.Fatalf("input reusing the interrupt's command ID: err=%v, want AlreadyExists", err)
	}
	h.submitInput(t, sessionID, "continued", "Continue")
	h.provider.next(t).respond(message(t, "continued"))
	h.assertTurnCompleted(t, sessionID, "continued")
}

func TestInterruptAdmissionSurvivesAnUnavailableExecutor(t *testing.T) {
	// Cleanup gives up on the unreachable executor at this deadline.
	h := newHarness(t, func(config *samplerconfig.Settings) {
		config.ExecutorCleanupTimeout = durationpb.New(100 * time.Millisecond)
	})
	cwd := t.TempDir()
	effect := filepath.Join(cwd, "interrupt-effect")
	sessionID := h.createSession(t, cwd)
	h.submitInput(t, sessionID, "remote", "Start a supervised process")
	h.provider.next(t).respond(customToolCall("remote-process", "exec",
		`text(await tools.exec_command({environment_uid: "test-environment-uid", cmd: "printf x >> interrupt-effect; read line", tty: true, yield_time_ms: 1}));`))
	// The next sampling step stays unanswered while the executor goes away.
	h.provider.next(t)
	h.stopExecutor()
	receipt := h.interrupt(t, sessionID, "remote-interrupt", "remote")
	if turn := receipt.GetEvent().GetCommandAdmitted().GetCommand().GetInterruptTurn().GetTurnId(); turn != "remote" {
		t.Fatalf("interrupt admission = %v, want an interrupt of turn remote", receipt)
	}
	h.assertTurnStatus(t, sessionID, "remote", eventpb.TurnStatus_TURN_STATUS_INTERRUPTED)
	if state, err := h.store.GetSession(t.Context(), sessionID, ""); err != nil || state.Blocked {
		t.Fatalf("Session state=%+v err=%v, want it unblocked", state, err)
	}
	if outcome := h.commandOutcome(t, sessionID, "remote-interrupt"); outcome != samplerpb.CommandOutcome_COMMAND_OUTCOME_UNKNOWN {
		t.Fatalf("interrupt outcome = %v, want unknown: the process could not be reached", outcome)
	}
	assertEffect := func() {
		t.Helper()
		if written, err := os.ReadFile(effect); err != nil || string(written) != "x" {
			t.Fatalf("process effect = %q err=%v, want it written once", written, err)
		}
	}
	assertEffect()

	h.submitInput(t, sessionID, "continue-after-interrupt-recovery", "Continue safely without repeating the interrupted operation.")
	exchange := h.provider.next(t)
	prompt := strings.ToLower(string(exchange.input))
	if !strings.Contains(prompt, "automatic recovery") || !strings.Contains(prompt, "not replayed") {
		t.Fatal("the next request does not explain the unknown process outcome and that it was not replayed")
	}
	exchange.respond(message(t, "continued after interrupt recovery"))
	h.assertTurnCompleted(t, sessionID, "continue-after-interrupt-recovery")
	assertEffect()
}

func TestInterruptKeepsAnotherSessionsLiveCommand(t *testing.T) {
	h := newHarness(t)
	cwd := t.TempDir()
	first, second := h.createSession(t, cwd), h.createSession(t, cwd)
	t.Cleanup(func() { _ = os.WriteFile(filepath.Join(cwd, "release"), nil, 0o600) })
	h.submitInput(t, first, "first", "Start a long cell.")
	h.provider.next(t).respond(customToolCall("pending", "exec", `// @exec: {"yield_time_ms": 10}
await new Promise(() => {});`))
	// The first Session's next step stays unanswered while the second starts a command.
	if held := h.provider.next(t); !held.inputContains("Script running") {
		t.Fatal("the first Session's cell did not yield running")
	}
	h.submitInput(t, second, "second", "Wait for release.")
	h.provider.next(t).respond(customToolCall("live", "exec", `// @exec: {"yield_time_ms": 30000}
const result = await tools.exec_command({environment_uid: "test-environment-uid", cmd: "touch started; while [ ! -e release ]; do sleep 0.05; done; echo survived", yield_time_ms: 30000});
text(result.output);`))
	eventually.Within(t, 10*time.Second, func() (bool, string) {
		_, err := os.Stat(filepath.Join(cwd, "started"))
		return err == nil, "the second Session's command has not started"
	})
	h.interrupt(t, first, "stop", "first")
	h.assertTurnStatus(t, first, "first", eventpb.TurnStatus_TURN_STATUS_INTERRUPTED)
	release(t, cwd)

	exchange := h.provider.next(t)
	if output := exchange.toolOutput(t, "live"); !slices.ContainsFunc(output.parts, func(part string) bool { return strings.Contains(part, "survived") }) {
		t.Fatalf("live command output = %+v, want it to have survived the other Session's interrupt", output)
	}
	exchange.respond(message(t, "done"))
	h.assertTurnCompleted(t, second, "second")
}

func TestInterruptDiscardsQueuedNotifyOutput(t *testing.T) {
	h := newHarness(t)
	cwd := t.TempDir()
	sessionID := h.createSession(t, cwd)
	conversationID := h.conversationID(t, sessionID)
	h.submitInput(t, sessionID, "interrupted", "Notify, then get interrupted.")
	// The cell notifies only once released, after the next step is held.
	h.provider.next(t).respond(customToolCall("pending", "exec", `// @exec: {"yield_time_ms": 10}
await tools.exec_command({environment_uid: "test-environment-uid", cmd: "while [ ! -e release ]; do sleep 0.05; done", yield_time_ms: 30000});
notify("discard" + "ed-marker");
await new Promise(() => {});`))
	// Holding this step keeps the notification queued until the interrupt.
	h.provider.next(t)
	release(t, cwd)
	eventually.Within(t, 10*time.Second, func() (bool, string) {
		return slices.Equal(storetest.QueuedNotifications(t, h.store, conversationID), []string{"discarded-marker"}), "the notification is not queued"
	})
	h.interrupt(t, sessionID, "interrupt", "interrupted")
	h.assertTurnStatus(t, sessionID, "interrupted", eventpb.TurnStatus_TURN_STATUS_INTERRUPTED)
	if queued := storetest.QueuedNotifications(t, h.store, conversationID); len(queued) != 0 {
		t.Fatalf("queued notifications after the interrupt = %q, want none", queued)
	}

	// A discarded notification neither wakes the Session on a new replica nor reaches its next request.
	h.restart(t)
	h.submitInput(t, sessionID, "next", "Continue after interruption")
	exchange := h.provider.next(t)
	if !exchange.inputContains("Continue after interruption") || exchange.inputContains("discarded-marker") {
		t.Fatal("the next request does not carry the new input alone")
	}
	exchange.respond(message(t, "continued"))
	h.assertTurnCompleted(t, sessionID, "next")
	var settled []string
	for _, event := range h.events(t, sessionID) {
		if record := event.GetBoundaryRecord(); record.GetBoundary() == "notification" {
			settled = append(settled, record.GetDirection())
		}
	}
	if !slices.Equal(settled, []string{"discarded"}) {
		t.Fatalf("notification boundary records = %q, want the one discard", settled)
	}
}
