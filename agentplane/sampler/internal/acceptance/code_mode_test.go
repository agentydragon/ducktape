package acceptance

import (
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	eventpb "github.com/agentydragon/ducktape/agentplane/proto/event"
	samplerpb "github.com/agentydragon/ducktape/agentplane/sampler/api/samplerpb"
	"github.com/agentydragon/ducktape/agentplane/sampler/providers/responses"
	"github.com/agentydragon/ducktape/agentplane/sampler/samplerconfig"
	"github.com/agentydragon/ducktape/agentplane/testing/eventually"
	"google.golang.org/protobuf/proto"
)

var cellID = regexp.MustCompile(`cell ID ([A-Za-z0-9_:-]+)`)

// runningCellID reads the cell ID from a yielded cell's status header.
func runningCellID(t *testing.T, output toolOutput) string {
	t.Helper()
	if len(output.parts) == 0 {
		t.Fatalf("tool output %q has no parts", output.callID)
	}
	match := cellID.FindStringSubmatch(output.parts[0])
	if match == nil {
		t.Fatalf("tool output %q header %q names no running cell", output.callID, output.parts[0])
	}
	return match[1]
}

func assertCellOutput(t *testing.T, output toolOutput, callID, header string, parts ...string) {
	t.Helper()
	if output.callID != callID || len(output.parts) == 0 || !strings.HasPrefix(output.parts[0], header) || !slices.Equal(output.parts[1:], parts) {
		t.Fatalf("tool output = %+v, want call %q with a %q header and parts %q", output, callID, header, parts)
	}
}

func assertNotification(t *testing.T, output toolOutput, callID string, parts ...string) {
	t.Helper()
	if output.callID != callID || !slices.Equal(output.parts, parts) {
		t.Fatalf("notification = %+v, want call %q with parts %q", output, callID, parts)
	}
}

func TestPoolCellRunsExecutorCallbackWithoutLegacyHost(t *testing.T) {
	h := newHarness(t, func(config *samplerconfig.Settings) {
		config.CodeModeHost = proto.String(filepath.Join(t.TempDir(), "no-legacy-host"))
	})
	sessionID := h.createSession(t, t.TempDir())
	h.submitInput(t, sessionID, "pool-only", "Run the fixture callback.")
	h.provider.next(t).respond(customToolCall("pool-callback", "exec", `const result = await tools.exec_command({cmd: "printf fixture-pool-callback"});
text(result.output);
await notify("fixture-pool-notification");`))

	exchange := h.provider.next(t)
	if parts := exchange.toolOutput(t, "pool-callback").parts; len(parts) < 2 ||
		!strings.HasPrefix(parts[0], "Script completed") || !strings.Contains(parts[1], "fixture-pool-callback") {
		t.Fatalf("pool callback output without a legacy host = %q", parts)
	}
	if !exchange.inputContains("fixture-pool-notification") {
		t.Fatal("notification was not settled by the pool owner")
	}
	exchange.respond(message(t, "finished without a legacy host"))
	h.assertTurnCompleted(t, sessionID, "pool-only")
}

func TestNotifyOutputsFollowTheStepThatEmittedThem(t *testing.T) {
	h := newHarness(t)
	cwd := t.TempDir()
	sessionID := h.createSession(t, cwd)
	h.submitInput(t, sessionID, "notify", "Notify from cells.")
	h.provider.next(t).respond(customToolCall("completed", "exec", `notify("progress"); text("final");`))

	exchange := h.provider.next(t)
	outputs := exchange.toolOutputs()
	if len(outputs) != 2 {
		t.Fatalf("tool outputs = %+v, want the cell result and its notification", outputs)
	}
	assertCellOutput(t, outputs[0], "completed", "Script completed", "final")
	assertNotification(t, outputs[1], "completed", "progress")
	// The cell outlasts its 10 ms yield until the test releases it.
	exchange.respond(customToolCall("yielded", "exec", `// @exec: {"yield_time_ms": 10}
await tools.exec_command({cmd: "while [ ! -e release-late ]; do sleep 0.05; done", yield_time_ms: 30000});
notify("late");
text("done");`))

	exchange = h.provider.next(t)
	outputs = exchange.toolOutputs()
	for _, output := range outputs {
		if slices.ContainsFunc(output.parts, func(part string) bool { return strings.Contains(part, "late") }) {
			t.Fatalf("tool outputs = %+v, want no notification before the cell continues", outputs)
		}
	}
	running := runningCellID(t, outputs[len(outputs)-1])
	if err := os.WriteFile(filepath.Join(cwd, "release-late"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
	exchange.respond(functionCall(t, "wait", "wait", map[string]any{"cell_id": running, "yield_time_ms": 10000}))

	exchange = h.provider.next(t)
	outputs = exchange.toolOutputs()
	if len(outputs) < 2 {
		t.Fatalf("tool outputs = %+v, want the wait result and the cell's notification", outputs)
	}
	// The yielded cell's notification belongs to its exec call but follows the wait output.
	assertCellOutput(t, outputs[len(outputs)-2], "wait", "Script completed", "done")
	assertNotification(t, outputs[len(outputs)-1], "yielded", "late")
	if exchange.inputContains("Active execution handles: ") {
		t.Fatal("input lists active execution handles after the cell completed")
	}
	exchange.respond(message(t, "notified"))
	h.assertTurnCompleted(t, sessionID, "notify")
}

func TestRestartPreservesLiveCellAndSavedValues(t *testing.T) {
	h := newHarness(t)
	cwd := t.TempDir()
	effect := filepath.Join(cwd, "cell-effect")
	sessionID := h.createSession(t, cwd)
	h.submitInput(t, sessionID, "yielded", "Retain a live JS cell")
	h.provider.next(t).respond(customToolCall("live-cell", "exec", `// @exec: {"yield_time_ms": 1}
await store("fixture-key", "retained");
await tools.exec_command({cmd: "printf x >> cell-effect"});
await new Promise(() => {});`))

	exchange := h.provider.next(t)
	running := runningCellID(t, exchange.toolOutput(t, "live-cell"))
	eventually.Within(t, 10*time.Second, func() (bool, string) {
		written, err := os.ReadFile(effect)
		return err == nil && string(written) == "x", "the live cell has not written its effect"
	})
	exchange.respond(message(t, "cell remains live"))
	h.assertTurnCompleted(t, sessionID, "yielded")
	before := h.events(t, sessionID)

	h.restart(t)
	h.submitInput(t, sessionID, "resume-cell", "Continue with the retained cell")
	exchange = h.provider.next(t)
	exchange.respond(functionCall(t, "stop-retained-cell", "wait", map[string]any{"cell_id": running, "terminate": true}))
	exchange = h.provider.next(t)
	assertCellOutput(t, exchange.toolOutput(t, "stop-retained-cell"), "stop-retained-cell", "Script terminated")
	exchange.respond(customToolCall("check-store", "exec", `text(await load("fixture-key"));`))
	exchange = h.provider.next(t)
	assertCellOutput(t, exchange.toolOutput(t, "check-store"), "check-store", "Script completed", "retained")
	exchange.respond(message(t, "continued with the saved state"))
	h.assertTurnCompleted(t, sessionID, "resume-cell")

	if written, err := os.ReadFile(effect); err != nil || string(written) != "x" {
		t.Fatalf("cell effect = %q err=%v, want the cell not replayed", written, err)
	}
	after := h.events(t, sessionID)
	if len(after) < len(before) || !slices.EqualFunc(before, after[:len(before)], func(a, b *eventpb.Event) bool { return proto.Equal(a, b) }) {
		t.Fatal("recovery rewrote events recorded before the restart")
	}
}

func TestInputYieldsARunningCellAndJoinsTheTurn(t *testing.T) {
	h := newHarness(t)
	sessionID := h.createSession(t, t.TempDir())
	h.submitInput(t, sessionID, "steered", "Run a long cell.")
	// The cell never settles and would hold its observation for its whole yield time.
	h.provider.next(t).respond(customToolCall("long", "exec", `// @exec: {"yield_time_ms": 300000}
await new Promise(() => {});`))
	h.submitInput(t, sessionID, "steer", "Read this instead.")

	exchange := h.provider.next(t)
	outputs := exchange.toolOutputs()
	if len(outputs) == 0 || outputs[len(outputs)-1].callID != "long" {
		t.Fatalf("tool outputs = %+v, want the long cell's output last", outputs)
	}
	running := runningCellID(t, outputs[len(outputs)-1])
	steering := exchange.positions(func(item inputItem) bool {
		return item.Type == responses.ItemMessage && item.text() == "Read this instead."
	})
	cellOutput := exchange.positions(func(item inputItem) bool {
		return item.Type == responses.ItemCustomToolOutput && item.CallID == "long"
	})
	if len(steering) != 1 || len(cellOutput) != 1 || cellOutput[0] > steering[0] {
		t.Fatalf("steering input at %v and cell output at %v, want one of each with the output first", steering, cellOutput)
	}
	exchange.respond(functionCall(t, "stop", "wait", map[string]any{"cell_id": running, "terminate": true}))

	exchange = h.provider.next(t)
	outputs = exchange.toolOutputs()
	if stop := outputs[len(outputs)-1]; stop.callID != "stop" || len(stop.parts) == 0 || !strings.HasPrefix(stop.parts[0], "Script terminated") {
		t.Fatalf("last tool output = %+v, want the terminated cell's wait result", stop)
	}
	if exchange.inputContains("Active execution handles: ") {
		t.Fatal("input lists active execution handles after the cell was terminated")
	}
	exchange.respond(message(t, "steered"))
	h.assertTurnCompleted(t, sessionID, "steered")
	if outcome := h.commandOutcome(t, sessionID, "steer"); outcome != samplerpb.CommandOutcome_COMMAND_OUTCOME_APPLIED {
		t.Fatalf("steering input outcome = %v, want applied", outcome)
	}
}
