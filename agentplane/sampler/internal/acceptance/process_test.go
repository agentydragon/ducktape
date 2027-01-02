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
	"github.com/agentydragon/ducktape/agentplane/sampler/samplerconfig"
	"github.com/agentydragon/ducktape/agentplane/sampler/testing/wiretest"
	"github.com/agentydragon/ducktape/agentplane/testing/eventually"
	"google.golang.org/protobuf/proto"
)

// processResult is what exec_command and write_stdin return; SessionID is absent once the process is released.
type processResult struct {
	SessionID *int   `json:"session_id"`
	ExitCode  *int   `json:"exit_code"`
	Output    string `json:"output"`
}

// execResult decodes the process tool result that a processCall cell reported.
func execResult(t *testing.T, output toolOutput) processResult {
	t.Helper()
	if len(output.parts) != 2 || !strings.HasPrefix(output.parts[0], "Script completed") {
		t.Fatalf("tool output = %+v, want a completed cell with one result", output)
	}
	var result processResult
	if err := json.Unmarshal([]byte(output.parts[1]), &result); err != nil {
		t.Fatal(err)
	}
	return result
}

// processCall is a cell that reports what one process tool returns.
func processCall(t *testing.T, tool string, arguments map[string]any) string {
	t.Helper()
	arguments["environment_uid"] = "test-environment-uid"
	return "text(await tools." + tool + "(" + string(wiretest.MustMarshalJSON(t, arguments)) + "));"
}

func release(t *testing.T, cwd string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(cwd, "release"), nil, 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestNestedCommandInheritsExecutorEnvironment(t *testing.T) {
	h := newHarness(t)
	sessionID := h.createSession(t, t.TempDir())
	h.submitInput(t, sessionID, "env", "Show the environment.")
	h.provider.next(t).respond(customToolCall("env", "exec", `text((await tools.exec_command({environment_uid: "test-environment-uid", cmd: "env"})).output);`))
	exchange := h.provider.next(t)
	variables := map[string]string{}
	for _, part := range exchange.toolOutput(t, "env").parts {
		for line := range strings.Lines(part) {
			if name, value, ok := strings.Cut(strings.TrimSuffix(line, "\n"), "="); ok {
				variables[name] = value
			}
		}
	}
	exchange.respond(message(t, "done"))
	h.assertTurnCompleted(t, sessionID, "env")
	// PATH and HOME come from the executor's own environment; the Session's variables are set over it.
	if variables["PATH"] == "" || variables["HOME"] == "" || variables["AGENTPLANE_SESSION_ID"] != sessionID {
		t.Fatalf("command environment has PATH=%t HOME=%t AGENTPLANE_SESSION_ID=%q, want the executor's and the Session's", variables["PATH"] != "", variables["HOME"] != "", variables["AGENTPLANE_SESSION_ID"])
	}
}

func TestExitedProcessWithOpenOutputKeepsItsLateOutput(t *testing.T) {
	h := newHarness(t)
	cwd := t.TempDir()
	sessionID := h.createSession(t, cwd)
	conversationID := h.conversationID(t, sessionID)
	t.Cleanup(func() { _ = os.WriteFile(filepath.Join(cwd, "release"), nil, 0o600) })
	h.submitInput(t, sessionID, "start-open-output", "Run the command.")
	// The shell exits at once; its background child keeps the output open until released.
	h.provider.next(t).respond(customToolCall("start", "exec", processCall(t, "exec_command", map[string]any{
		"cmd": "(while [ ! -f release ]; do sleep 0.01; done; printf late-output) & printf early-output", "yield_time_ms": 1000,
	})))
	exchange := h.provider.next(t)
	started := execResult(t, exchange.toolOutput(t, "start"))
	if started.SessionID == nil || started.ExitCode == nil || *started.ExitCode != 0 || started.Output != "early-output" {
		t.Fatalf("exec_command result = %+v, want exit 0 with early output and the process still open", started)
	}
	exchange.respond(message(t, "The command exited."))
	h.assertTurnCompleted(t, sessionID, "start-open-output")

	release(t, cwd)
	eventually.Within(t, 5*time.Second, func() (bool, string) {
		process := storetest.ModelProcessState(t, h.store, conversationID, *started.SessionID)
		return process.Status == executionstate.ProcessExitedUnread && string(process.BufferedOutput) == "late-output",
			"the process's late output is not retained unread"
	})
	h.submitInput(t, sessionID, "read-late-output", "Read the late output.")
	h.provider.next(t).respond(customToolCall("read", "exec", processCall(t, "write_stdin", map[string]any{"session_id": *started.SessionID, "yield_time_ms": 1})))
	exchange = h.provider.next(t)
	read := execResult(t, exchange.toolOutput(t, "read"))
	if read.Output != "late-output" || read.ExitCode == nil || *read.ExitCode != 0 || read.SessionID != nil {
		t.Fatalf("write_stdin result = %+v, want the late output and the process released", read)
	}
	exchange.respond(message(t, "Late output read."))
	h.assertTurnCompleted(t, sessionID, "read-late-output")
}

func TestUnpolledProcessExitReleasesCapacityAndKeepsOutput(t *testing.T) {
	h := newHarness(t, func(config *samplerconfig.Settings) { config.MaxLiveSessions = proto.Int32(1) })
	cwd := t.TempDir()
	first, second := h.createSession(t, cwd), h.createSession(t, cwd)
	conversationID := h.conversationID(t, first)
	t.Cleanup(func() { _ = os.WriteFile(filepath.Join(cwd, "release"), nil, 0o600) })
	h.submitInput(t, first, "background", "Start a background process and answer.")
	h.provider.next(t).respond(customToolCall("background", "exec", processCall(t, "exec_command", map[string]any{
		"cmd": "while [ ! -f release ]; do sleep 0.01; done; printf retained-output", "yield_time_ms": 1,
	})))
	exchange := h.provider.next(t)
	processID := execResult(t, exchange.toolOutput(t, "background")).SessionID
	if processID == nil {
		t.Fatal("exec_command released a process that is still running")
	}
	exchange.respond(message(t, "Process started."))
	h.assertTurnCompleted(t, first, "background")
	if process := storetest.ModelProcessState(t, h.store, conversationID, *processID); process.Status != executionstate.ProcessRunning {
		t.Fatalf("process = %v, want running", process.Status)
	}

	// The running process holds the only live Session; its exit, never polled, frees it.
	h.submitInput(t, second, "queued", "Run once capacity is released.")
	release(t, cwd)
	exchange = h.provider.next(t)
	if !exchange.inputContains("Run once capacity is released.") {
		t.Fatal("the next request is not the queued Session's")
	}
	exchange.respond(message(t, "Queued session ran."))
	h.assertTurnCompleted(t, second, "queued")
	if process := storetest.ModelProcessState(t, h.store, conversationID, *processID); process.Status != executionstate.ProcessExitedUnread || string(process.BufferedOutput) != "retained-output" {
		t.Fatalf("process = %v with %q, want its output retained unread", process.Status, process.BufferedOutput)
	}
	if _, held := storetest.ResidentGeneration(t, h.store, first); !held {
		t.Fatal("the first Session lost its owner when its process exited")
	}

	h.submitInput(t, first, "read-retained", "Read the retained output.")
	h.provider.next(t).respond(customToolCall("read-retained", "exec", processCall(t, "write_stdin", map[string]any{"session_id": *processID})))
	exchange = h.provider.next(t)
	read := execResult(t, exchange.toolOutput(t, "read-retained"))
	if read.Output != "retained-output" || read.ExitCode == nil || *read.ExitCode != 0 || read.SessionID != nil {
		t.Fatalf("write_stdin result = %+v, want the retained output and the process released", read)
	}
	exchange.respond(message(t, "Retained output read."))
	h.assertTurnCompleted(t, first, "read-retained")
	if process := storetest.ModelProcessState(t, h.store, conversationID, *processID); process.Status != executionstate.ProcessExited || len(process.BufferedOutput) != 0 {
		t.Fatalf("process = %v with %q, want it exited with nothing left to read", process.Status, process.BufferedOutput)
	}
}
