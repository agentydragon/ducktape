package acceptance

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/sampler/internal/executionstate"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/storetest"
	"github.com/agentydragon/ducktape/agentplane/sampler/providers/responses"
	"github.com/agentydragon/ducktape/agentplane/sampler/testing/wiretest"
	"github.com/agentydragon/ducktape/agentplane/testing/eventually"
)

// runCell runs source as the turn's only cell, checks its output and returns the lease generation
// that holds the Session once the turn ends.
func (h *harness) runCell(t *testing.T, sessionID, commandID, source, want string) int {
	t.Helper()
	h.submitInput(t, sessionID, commandID, "Run the next cell.")
	h.provider.next(t).respond(customToolCall(commandID, "exec", source))
	exchange := h.provider.next(t)
	assertCellOutput(t, exchange.toolOutput(t, commandID), commandID, "Script completed", want)
	exchange.respond(message(t, "cell complete"))
	h.assertTurnCompleted(t, sessionID, commandID)
	var generation int
	eventually.Within(t, 10*time.Second, func() (bool, string) {
		var held bool
		generation, held = storetest.ResidentGeneration(t, h.store, sessionID)
		return held, "no owner holds the Session between turns"
	})
	return generation
}

func TestJavaScriptStoreSurvivesIdleTurnsAndStaysPerSession(t *testing.T) {
	h := newHarness(t)
	first, second := h.createSession(t, t.TempDir()), h.createSession(t, t.TempDir())
	generation := h.runCell(t, first, "store-first", `await store("key", "first-value"); text("saved");`, "saved")
	h.runCell(t, second, "store-second", `await store("key", "second-value"); text("saved");`, "saved")
	if successor := h.runCell(t, first, "load-first", `text(await load("key"));`, "first-value"); successor != generation {
		t.Fatalf("lease generation %d after the idle turn, want the same owner's %d", successor, generation)
	}
	h.runCell(t, second, "load-second", `text(await load("key"));`, "second-value")
}

// startedProcess is exec_command's result for a process that is still running.
type startedProcess struct {
	SessionID int  `json:"session_id"`
	ExitCode  *int `json:"exit_code"`
}

func TestUnknownCustomCallFailsAndKeepsLiveState(t *testing.T) {
	h := newHarness(t)
	cwd := t.TempDir()
	sessionID := h.createSession(t, cwd)
	conversationID := h.conversationID(t, sessionID)
	t.Cleanup(func() { _ = os.WriteFile(filepath.Join(cwd, "release"), nil, 0o600) })
	h.submitInput(t, sessionID, "unknown-custom", "Continue after an unknown tool.")
	// Open stdin lets the sibling reach the process with a short write; an empty write_stdin polls for 5 s.
	command := wiretest.MustMarshalJSON(t, map[string]any{"environment_uid": "test-environment-uid", "cmd": "while [ ! -f release ]; do sleep 0.01; done; printf retained-output", "yield_time_ms": 1, "tty": true})
	h.provider.next(t).respond(customToolCall("start-process", "exec", `await store("unknown-tool-state", "kept");
const started = await tools.exec_command(`+string(command)+`);
await store("unknown-tool-process", String(started.session_id));
text(JSON.stringify(started));`))

	exchange := h.provider.next(t)
	started := exchange.toolOutput(t, "start-process")
	var process startedProcess
	if err := json.Unmarshal([]byte(started.parts[len(started.parts)-1]), &process); err != nil {
		t.Fatal(err)
	}
	if state := storetest.ModelProcessState(t, h.store, conversationID, process.SessionID); state.Status != executionstate.ProcessRunning {
		t.Fatalf("process %d = %v, want running", process.SessionID, state.Status)
	}
	exchange.respond(
		customToolCall("missing-custom", "missing_custom_tool", "unused input"),
		customToolCall("known-sibling", "exec", `if (await load("unknown-tool-state") !== "kept") throw new Error("JavaScript state was lost");
const process = await tools.write_stdin({environment_uid: "test-environment-uid", session_id: Number(await load("unknown-tool-process")), chars: "\n", yield_time_ms: 1});
text(JSON.stringify({state: await load("unknown-tool-state"), process}));`),
	)

	exchange = h.provider.next(t)
	const refusal = "unsupported custom tool call: missing_custom_tool"
	unknown := exchange.positions(func(item inputItem) bool {
		return item.CallID == "missing-custom" && strings.HasSuffix(string(item.Type), "_output")
	})
	if len(unknown) != 1 || exchange.items[unknown[0]].Type != responses.ItemCustomToolOutput {
		t.Fatalf("outputs for the unknown call at %v, want one custom tool output", unknown)
	}
	if output := exchange.toolOutput(t, "missing-custom"); strings.Join(output.parts, "\n") != refusal {
		t.Fatalf("unknown call output = %q, want %q", output.parts, refusal)
	}
	sibling := exchange.toolOutput(t, "known-sibling")
	var result struct {
		State   string         `json:"state"`
		Process startedProcess `json:"process"`
	}
	if err := json.Unmarshal([]byte(sibling.parts[len(sibling.parts)-1]), &result); err != nil {
		t.Fatal(err)
	}
	if result.State != "kept" || result.Process.SessionID != process.SessionID || result.Process.ExitCode != nil {
		t.Fatalf("sibling result = %+v, want the kept state and process %d still running", result, process.SessionID)
	}
	if state := storetest.ModelProcessState(t, h.store, conversationID, process.SessionID); state.Status != executionstate.ProcessRunning {
		t.Fatalf("process %d = %v, want running", process.SessionID, state.Status)
	}
	if state, err := h.store.GetSession(t.Context(), sessionID, ""); err != nil || state.Blocked {
		t.Fatalf("Session state=%+v err=%v, want it unblocked", state, err)
	}
	var unknownResults []storetest.CellIntent
	for _, intent := range storetest.CellIntents(t, h.store, conversationID) {
		if intent.Request.GetCall().GetCallId() == "missing-custom" {
			unknownResults = append(unknownResults, intent)
		}
	}
	if len(unknownResults) != 1 {
		t.Fatalf("cell intents for the unknown call=%d, want 1", len(unknownResults))
	}
	if output := unknownResults[0].Result.GetOutput(); output == nil || output.Success == nil || output.GetSuccess() || output.Dispatched == nil || output.GetDispatched() {
		t.Fatalf("unknown call's cell result = %v, want a failure that was not dispatched", unknownResults[0].Result)
	}
	exchange.respond(message(t, "continued"))
	h.assertTurnCompleted(t, sessionID, "unknown-custom")

	var failed []string
	for _, event := range h.events(t, sessionID) {
		if completed := event.GetItemCompleted(); completed.GetItemId() == "missing-custom" {
			if completed.GetTool().GetSucceeded() {
				t.Fatalf("unknown call completion = %v, want a failure", completed)
			}
			failed = append(failed, completed.GetTool().GetOutput())
		}
	}
	if len(failed) != 1 || !strings.Contains(failed[0], refusal) {
		t.Fatalf("unknown call completions = %q, want one carrying the refusal", failed)
	}
}
