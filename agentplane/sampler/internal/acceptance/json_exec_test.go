package acceptance

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/sampler/internal/executionstate"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/storetest"
	"github.com/agentydragon/ducktape/agentplane/sampler/providers/responses"
	"github.com/agentydragon/ducktape/agentplane/sampler/samplerconfig"
	"github.com/agentydragon/ducktape/agentplane/testing/eventually"
)

func TestJSONExecRunsShellResumesAndRecovers(t *testing.T) {
	for _, dialect := range []samplerconfig.ResponsesDialect{
		samplerconfig.ResponsesDialect_RESPONSES_DIALECT_LITE, samplerconfig.ResponsesDialect_RESPONSES_DIALECT_STANDARD,
	} {
		t.Run(dialect.String(), func(t *testing.T) {
			h := newHarness(t, func(config *samplerconfig.Settings) {
				model := config.Models["test-model"]
				model.Responses.ApiDialect = dialect.Enum()
				model.ExecToolEncoding = samplerconfig.ExecEncoding_EXEC_ENCODING_JSON.Enum()
			})
			cwd := t.TempDir()
			writePNG(t, filepath.Join(cwd, "small.png"), 1, 1)
			t.Cleanup(func() { _ = os.WriteFile(filepath.Join(cwd, "release"), nil, 0o600) })
			sessionID := h.createSession(t, cwd)
			h.submitInput(t, sessionID, "json", "Run a shell command.")
			exchange := h.provider.next(t)
			if tools := exchange.tools(t); len(tools) != 1 || tools[0].Type != "function" || tools[0].Name != "exec" {
				t.Fatalf("offered tools = %+v, want the exec function alone", tools)
			}
			// The cell yields while its command waits for release.
			exchange.respond(functionCall(t, "json-exec", "exec", map[string]any{"yield_time_ms": 100, "max_output_tokens": 1000, "code": `text("before shell");
notify("shell notification");
const result = await tools.exec_command({cmd: "while [ ! -f release ]; do sleep 0.01; done; printf json-shell-output", yield_time_ms: 30000});
text("quoted argument: \"value\"");
text(result.output);`}))

			exchange = h.provider.next(t)
			running := strings.Join(exchange.toolOutput(t, "json-exec").parts, "\n")
			cellID := regexp.MustCompile(`Script running with cell ID ([A-Za-z0-9_:-]+)`).FindStringSubmatch(running)
			if cellID == nil {
				t.Fatalf("exec output %q names no running cell", running)
			}
			// notify() reaches the model once, as an asynchronous developer message.
			notifications := exchange.positions(func(item inputItem) bool {
				return item.Type == responses.ItemMessage && item.Role == string(responses.RoleDeveloper) && strings.Contains(string(item.Content), "shell notification")
			})
			if len(notifications) != 1 {
				t.Fatalf("shell notification messages at %v, want one", notifications)
			}
			release(t, cwd)
			exchange.respond(functionCall(t, "json-resume", "exec", map[string]any{"cell_id": cellID[1], "yield_time_ms": 30000, "max_output_tokens": 1000}))

			exchange = h.provider.next(t)
			resumed := strings.Join(exchange.toolOutput(t, "json-resume").parts, "\n")
			for _, want := range []string{"Script completed", `quoted argument: "value"`, "json-shell-output"} {
				if !strings.Contains(resumed, want) {
					t.Fatalf("resumed output %q lacks %q", resumed, want)
				}
			}
			exchange.respond(functionCall(t, "json-error", "exec", map[string]any{"code": `throw new Error("recoverable script error");`}))

			exchange = h.provider.next(t)
			if failed := strings.Join(exchange.toolOutput(t, "json-error").parts, "\n"); !strings.Contains(failed, "Script failed") || !strings.Contains(failed, "recoverable script error") {
				t.Fatalf("failed cell output = %q, want the script's error", failed)
			}
			exchange.respond(functionCall(t, "json-image", "exec", map[string]any{"code": `const viewed = await tools.view_image({path: "small.png"}); image(viewed);`}))

			exchange = h.provider.next(t)
			if images := exchange.toolOutput(t, "json-image").images; len(images) != 1 {
				t.Fatalf("image cell output has %d images, want one", len(images))
			}
			exchange.respond(message(t, "Recovered after the script error and saw the image."))
			h.assertTurnCompleted(t, sessionID, "json")
		})
	}
}

func TestStaleJSONExecCellIDIsAToolErrorAndKeepsLiveState(t *testing.T) {
	h := newHarness(t, func(config *samplerconfig.Settings) {
		config.Models["test-model"].ExecToolEncoding = samplerconfig.ExecEncoding_EXEC_ENCODING_JSON.Enum()
	})
	cwd := t.TempDir()
	t.Cleanup(func() { _ = os.WriteFile(filepath.Join(cwd, "release"), nil, 0o600) })
	sessionID := h.createSession(t, cwd)
	conversationID := h.conversationID(t, sessionID)
	var sampled []json.RawMessage
	sample := func() *exchange {
		t.Helper()
		exchange := h.provider.next(t)
		sampled = append(sampled, exchange.input)
		return exchange
	}
	h.submitInput(t, sessionID, "stale-json-cell", "Start a process and continue.")
	// A TTY keeps the process's stdin open, so a write reaches it without waiting out an empty poll's 5 s floor.
	sample().respond(functionCall(t, "start-process", "exec", map[string]any{"code": `await store("validation-state", "preserved");
const process = await tools.exec_command({cmd: "while [ ! -f release ]; do sleep 0.01; done; printf retained-output", tty: true, yield_time_ms: 1});
await store("validation-process", process.session_id);
text("process=" + process.session_id);`}))

	exchange := sample()
	started := regexp.MustCompile(`process=(\d+)`).FindStringSubmatch(strings.Join(exchange.toolOutput(t, "start-process").parts, "\n"))
	if started == nil {
		t.Fatal("the cell reported no process")
	}
	processID, err := strconv.Atoi(started[1])
	if err != nil {
		t.Fatal(err)
	}
	assertRunning := func() {
		t.Helper()
		if process := storetest.ModelProcessState(t, h.store, conversationID, processID); process.Status != executionstate.ProcessRunning {
			t.Fatalf("process = %v, want it still running", process.Status)
		}
	}
	assertRunning()
	before := len(h.entries(t, sessionID))
	exchange.respond(functionCall(t, "stale-cell-id", "exec", map[string]any{"cell_id": "00000000-0000-4000-8000-000000000001", "terminate": true}))

	exchange = sample()
	refused := strings.Join(exchange.toolOutput(t, "stale-cell-id").parts, "\n")
	if !strings.Contains(refused, "known live cell_id") || !strings.Contains(refused, "process session_id is not accepted") {
		t.Fatalf("stale cell ID output = %q, want the refusal", refused)
	}
	// The refusal reached neither the JavaScript host nor the executor.
	for _, entry := range h.entries(t, sessionID)[before:] {
		record := entry.GetEvent().GetBoundaryRecord()
		if record.GetBoundary() == "javascript" && record.GetDirection() == "send" && bytes.Contains(record.GetPayload(), []byte("session/terminate")) ||
			record.GetBoundary() == "executor" && record.GetDirection() == "dispatch" {
			t.Fatalf("the stale cell ID was dispatched: %v", record)
		}
	}
	assertRunning()
	exchange.respond(functionCall(t, "valid-after-stale", "exec", map[string]any{"code": `const saved = await load("validation-state");
const processId = await load("validation-process");
const current = await tools.write_stdin({session_id: processId, chars: "\n", yield_time_ms: 0});
if (saved !== "preserved" || current.session_id !== processId) throw new Error("live JavaScript or process handle was lost");
text("state=" + saved + " process=" + current.session_id);`}))

	exchange = sample()
	valid := strings.Join(exchange.toolOutput(t, "valid-after-stale").parts, "\n")
	want := fmt.Sprintf("state=preserved process=%d", processID)
	if !strings.Contains(valid, "Script completed") || !strings.Contains(valid, want) {
		t.Fatalf("cell output = %q, want %q", valid, want)
	}
	assertRunning()
	exchange.respond(message(t, "Continued after the invalid cell ID."))
	h.assertTurnCompleted(t, sessionID, "stale-json-cell")
	// Turn completion can be visible while the executor still records an intent's result.
	eventually.Within(t, 15*time.Second, func() (bool, string) {
		return !slices.ContainsFunc(storetest.Intents(t, h.store, conversationID), func(intent storetest.Intent) bool { return !intent.Resolved }),
			"an intent is unresolved"
	})
	h.assertUnblocked(t, sessionID)
	assertRunning()

	h.submitInput(t, sessionID, "after-stale-json-cell", "Continue once more.")
	exchange = sample()
	if output := strings.Join(exchange.toolOutput(t, "valid-after-stale").parts, "\n"); !strings.Contains(output, want) {
		t.Fatalf("the next input's request lost the earlier output %q", want)
	}
	exchange.respond(message(t, "The next input still works."))
	h.assertTurnCompleted(t, sessionID, "after-stale-json-cell")
	assertInputsExtend(t, sampled)
}
