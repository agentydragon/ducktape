package acceptance

import (
	"encoding/json"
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

func TestRestartSettlesLiveJavaScriptAndContinues(t *testing.T) {
	h := newHarness(t)
	cwd := t.TempDir()
	effect := filepath.Join(cwd, "cell-effect")
	sessionID := h.createSession(t, cwd)
	h.submitInput(t, sessionID, "yielded", "Retain a live JS cell")
	h.provider.next(t).respond(customToolCall("live-cell", "exec", `// @exec: {"yield_time_ms": 1}
await tools.exec_command({cmd: "printf x >> cell-effect"});
await new Promise(() => {});`))

	exchange := h.provider.next(t)
	if !exchange.inputContains("Script running with cell ID") {
		t.Fatal("the yielded cell's output does not report it running")
	}
	// Stop only after the pending cell has made an externally observable change.
	eventually.Within(t, 10*time.Second, func() (bool, string) {
		written, err := os.ReadFile(effect)
		return err == nil && string(written) == "x", "the live cell has not written its effect"
	})
	exchange.respond(message(t, "cell remains live"))
	h.assertTurnCompleted(t, sessionID, "yielded")
	before := h.events(t, sessionID)

	h.restart(t)
	// The new host cannot reconstruct the cell; the resident driver that picks the Session up
	// abandons it with a recorded loss and the Session stays usable.
	h.followUntil(t, sessionID, "committed code-mode host loss", func(event *eventpb.Event) bool {
		progress := event.GetExecutionProgress()
		return progress.GetKind() == eventpb.ExecutionProgress_KIND_CODE_HOST_LOSS && progress.GetPhase() == eventpb.ExecutionProgress_PHASE_COMMITTED
	})
	state, err := h.store.GetSession(t.Context(), sessionID, "")
	if err != nil || state.Blocked {
		t.Fatalf("Session after host loss: state=%+v err=%v, want it unblocked", state, err)
	}
	h.submitInput(t, sessionID, "lost-cell", "Continue after host loss")
	exchange = h.provider.next(t)
	if !exchange.inputContains("store()/load() values has been lost") {
		t.Fatal("the next request does not tell the model its JavaScript state was lost")
	}
	exchange.respond(message(t, "continued without the cell"))
	h.assertTurnCompleted(t, sessionID, "lost-cell")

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
	steering := exchange.positions(func(item responses.Item) bool {
		var text string
		return item.Type == responses.ItemMessage && json.Unmarshal(item.Content, &text) == nil && text == "Read this instead."
	})
	cellOutput := exchange.positions(func(item responses.Item) bool {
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
