package acceptance

import (
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/env/api/executorpb"
	eventpb "github.com/agentydragon/ducktape/agentplane/proto/event"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/executionstate"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/executorintent"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/intentrecord"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/storetest"
	"github.com/agentydragon/ducktape/agentplane/sampler/testing/wiretest"
	"github.com/agentydragon/ducktape/agentplane/testing/eventually"
	"google.golang.org/protobuf/proto"
)

func containsArgument(argv []string, marker string) bool {
	return slices.ContainsFunc(argv, func(argument string) bool { return strings.Contains(argument, marker) })
}

// loseStartOf loses the reply to the first start of a process whose argv carries marker.
func (h *harness) loseStartOf(marker string) {
	h.executor.loseReplies(1, func(request, _ proto.Message) bool {
		start, ok := request.(*executorpb.StartProcessRequest)
		return ok && containsArgument(start.GetArgv(), marker)
	})
}

// startedProcess is the one process started with marker in its argv.
func (h *harness) startedProcess(t *testing.T, marker string) string {
	t.Helper()
	started := h.executor.startedProcesses(marker)
	if len(started) != 1 {
		t.Fatalf("processes started with %q = %q, want one", marker, started)
	}
	return started[0]
}

func readFile(t *testing.T, path string) string {
	t.Helper()
	content, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(content)
}

func (h *harness) assertUnblocked(t *testing.T, sessionID string) {
	t.Helper()
	if state, err := h.store.GetSession(t.Context(), sessionID, ""); err != nil || state.Blocked {
		t.Fatalf("Session state=%+v err=%v, want it unblocked", state, err)
	}
}

// assertReplyLossRecovered checks that one reply was lost and the Sampler resumed the same executor session.
func (h *harness) assertReplyLossRecovered(t *testing.T) {
	t.Helper()
	if lost := h.executor.lostReplies(); len(lost) != 1 {
		t.Fatalf("lost replies = %v, want one", lost)
	}
	sessions := h.executor.openedSessions()
	if len(sessions) != 2 {
		t.Fatalf("executor sessions opened = %d, want the first and its resume", len(sessions))
	}
	first, resumed := sessions[0], sessions[1]
	opened := first.status.GetExecutionSessionId()
	if first.request.ResumeSessionId != nil || opened == "" || resumed.request.GetResumeSessionId() != opened || resumed.status.GetExecutionSessionId() != opened {
		t.Fatalf("executor sessions = %v then %v, want a new session and then its resume", first, resumed)
	}
}

// assertIntentsSettled checks that every intent of the conversation has a result.
func (h *harness) assertIntentsSettled(t *testing.T, conversationID string) {
	t.Helper()
	for _, intent := range storetest.Intents(t, h.store, conversationID) {
		if !intent.Resolved {
			t.Fatalf("%s intent is unresolved", intent.Kind)
		}
	}
}

// assertProcessAbandoned checks the state of an executor process, whose ID leads with the model's session ID.
func (h *harness) assertProcessAbandoned(t *testing.T, conversationID, processID string) {
	t.Helper()
	modelSessionID, err := strconv.Atoi(strings.SplitN(processID, "-", 2)[0])
	if err != nil {
		t.Fatal(err)
	}
	if process := storetest.ModelProcessState(t, h.store, conversationID, modelSessionID); process.Status != executionstate.ProcessAbandoned {
		t.Fatalf("process %s = %v, want abandoned", processID, process.Status)
	}
}

// assertLostStartSettled checks that the start whose reply was lost ran once, was never read or replayed, and left an
// abandoned process.
func (h *harness) assertLostStartSettled(t *testing.T, conversationID, marker string) {
	t.Helper()
	h.assertReplyLossRecovered(t)
	processID := h.startedProcess(t, marker)
	if reads := h.executor.readsOf(processID); len(reads) != 0 {
		t.Fatalf("the process whose start was lost was read %d times", len(reads))
	}
	start := storetest.OneExecutorIntent(t, h.store, conversationID, func(request *executorintent.Request) bool {
		return containsArgument(request.GetStartProcess().GetArgv(), marker)
	})
	if start.Result.GetOutcome() != executorintent.Outcome_OUTCOME_UNKNOWN {
		t.Fatalf("lost start intent result = %v, want an unknown outcome", start.Result)
	}
	h.assertProcessAbandoned(t, conversationID, processID)
	h.assertIntentsSettled(t, conversationID)
}

func TestLostProcessReadReplyResumesTheSameProcessAndCursor(t *testing.T) {
	const output = "RECOVERED_PROCESS_OUTPUT"
	h := newHarness(t)
	h.executor.loseReplies(1, func(request, response proto.Message) bool {
		read, ok := request.(*executorpb.ReadProcessRequest)
		return ok && slices.Contains(h.executor.startedProcesses("fault-marker"), read.GetProcessId()) && strings.Contains(readOutput(response), output)
	})
	cwd := t.TempDir()
	sessionID := h.createSession(t, cwd)
	conversationID := h.conversationID(t, sessionID)
	h.submitInput(t, sessionID, "read-recovery", "Run one command.")
	h.provider.next(t).respond(customToolCall("read-recovery", "exec", `text(await tools.exec_command({environment_uid: "test-environment-uid", cmd: "printf x >> fault-marker && printf `+output+`"}));`))
	exchange := h.provider.next(t)
	if !exchange.inputContains(output) {
		t.Fatal("the output whose read reply was lost did not reach the model")
	}
	exchange.respond(message(t, "completed after reconnect"))
	h.assertTurnCompleted(t, sessionID, "read-recovery")
	h.assertUnblocked(t, sessionID)

	cells := storetest.CellIntents(t, h.store, conversationID)
	tools := storetest.ToolIntents(t, h.store, conversationID)
	if len(cells) != 1 || cells[0].Result == nil || !slices.ContainsFunc(tools, func(intent storetest.ToolIntent) bool {
		return intent.Request.GetToolName() == "exec_command" && intent.Result != nil
	}) {
		t.Fatalf("the recovered command did not settle its cell and tool intents: cells=%+v tools=%+v", cells, tools)
	}
	h.assertReplyLossRecovered(t)
	if effect := readFile(t, filepath.Join(cwd, "fault-marker")); effect != "x" {
		t.Fatalf("command effect = %q, want it once", effect)
	}
	lost := h.executor.lostReplies()[0].(*executorpb.ReadProcessRequest)
	reads := h.executor.readsOf(h.startedProcess(t, "fault-marker"))
	// The resumed session reads again from the same cursor, under the same request ID.
	at := slices.Index(reads, lost)
	if lost.GetRequestId() == "" || at < 0 || at+1 == len(reads) || !proto.Equal(reads[at+1], lost) {
		t.Fatalf("reads %v, want the lost read %v repeated next", reads, lost)
	}
	if again := slices.IndexFunc(reads[at+2:], func(read *executorpb.ReadProcessRequest) bool { return read.GetRequestId() == lost.GetRequestId() }); again >= 0 {
		t.Fatalf("read %s was sent more than twice", lost.GetRequestId())
	}
	start := storetest.OneExecutorIntent(t, h.store, conversationID, func(request *executorintent.Request) bool {
		return containsArgument(request.GetStartProcess().GetArgv(), "fault-marker")
	})
	if start.Result == nil {
		t.Fatal("the process start intent is unresolved")
	}
	h.assertIntentsSettled(t, conversationID)
}

func TestLostReadAfterObservedOutputIsCatchableWithoutReplay(t *testing.T) {
	const observed, lostOutput = "OBSERVED_BEFORE_FAILURE", "FAULT_PAGE_MARKER"
	h := newHarness(t)
	cwd := t.TempDir()
	t.Cleanup(func() { _ = os.WriteFile(filepath.Join(cwd, "release-fault-page"), nil, 0o600) })
	// The read that returned the observed output; the second page waits until a later read follows it.
	var observedRead atomic.Pointer[executorpb.ReadProcessRequest]
	h.executor.loseReplies(2, func(request, response proto.Message) bool {
		read, ok := request.(*executorpb.ReadProcessRequest)
		if !ok || !slices.Contains(h.executor.startedProcesses(lostOutput), read.GetProcessId()) {
			return false
		}
		if strings.Contains(readOutput(response), observed) {
			observedRead.CompareAndSwap(nil, read)
		}
		return strings.Contains(readOutput(response), lostOutput)
	})
	sessionID := h.createSession(t, cwd)
	conversationID := h.conversationID(t, sessionID)
	h.submitInput(t, sessionID, "observed-read-fault", "Run one command.")
	command := "printf x >> fault-marker; printf " + observed + "; while [ ! -e release-fault-page ]; do sleep 0.05; done; printf " + lostOutput
	h.provider.next(t).respond(customToolCall("observed-read-fault", "exec", `try { await tools.exec_command({environment_uid: "test-environment-uid", cmd: `+string(wiretest.MustMarshalJSON(t, command))+`, yield_time_ms: 10000}); } catch (error) {
  const failure = JSON.parse(error.message);
  text(JSON.stringify(failure));
}`))
	eventually.Within(t, 15*time.Second, func() (bool, string) {
		read := observedRead.Load()
		if read == nil {
			return false, "no read has returned the observed output"
		}
		reads := h.executor.readsOf(read.GetProcessId())
		return slices.Index(reads, read) < len(reads)-1, "the Sampler has not read past the observed output"
	})
	if err := os.WriteFile(filepath.Join(cwd, "release-fault-page"), nil, 0o600); err != nil {
		t.Fatal(err)
	}

	exchange := h.provider.next(t)
	output := exchange.toolOutput(t, "observed-read-fault")
	var failure struct {
		Message        string `json:"message"`
		ObservedOutput struct {
			Text string `json:"text"`
		} `json:"observed_output"`
		RemoteOutcome   string `json:"remote_outcome"`
		AutomaticReplay *bool  `json:"automatic_replay"`
		AfterSeq        uint64 `json:"after_seq,string"`
		IntentID        string `json:"intent_id"`
	}
	if len(output.parts) != 2 {
		t.Fatalf("tool output = %+v, want the caught failure", output)
	}
	if err := json.Unmarshal([]byte(output.parts[1]), &failure); err != nil {
		t.Fatal(err)
	}
	if failure.ObservedOutput.Text != observed || !strings.Contains(failure.Message, "command may still be running") ||
		failure.RemoteOutcome != "OUTCOME_UNKNOWN" || failure.AutomaticReplay == nil || *failure.AutomaticReplay {
		t.Fatalf("caught failure = %+v, want the observed output, an unknown outcome and no replay", failure)
	}
	exchange.respond(customToolCall("follow-up-after-read-fault", "exec", `text(await tools.exec_command({environment_uid: "test-environment-uid", cmd: "printf y >> continued-marker"}));`))
	exchange = h.provider.next(t)
	exchange.toolOutput(t, "follow-up-after-read-fault")
	exchange.respond(message(t, "continued after observed read fault"))
	h.assertTurnCompleted(t, sessionID, "observed-read-fault")
	h.assertUnblocked(t, sessionID)

	var failed []*executorintent.ExecutionFailure
	for _, intent := range storetest.ToolIntents(t, h.store, conversationID) {
		if buffered := intent.Result.GetExecutionFailure(); buffered.GetBuffered() != nil {
			failed = append(failed, buffered)
		}
	}
	if len(failed) != 1 {
		t.Fatalf("tool results with buffered output = %v, want one", failed)
	}
	result := failed[0]
	if string(result.GetBuffered().GetRetained()) != observed || result.GetRemoteOutcome() != executorintent.Outcome_OUTCOME_UNKNOWN ||
		result.AutomaticReplay == nil || result.GetAutomaticReplay() || result.GetAfterSeq() == 0 ||
		result.GetAfterSeq() != failure.AfterSeq || result.GetIntentId() != failure.IntentID {
		t.Fatalf("recorded failure = %v, want the one the model saw: %+v", result, failure)
	}
	recorded := slices.ContainsFunc(h.events(t, sessionID), func(event *eventpb.Event) bool {
		record := event.GetBoundaryRecord()
		if record.GetBoundary() != "tool" || record.GetDirection() != "result" {
			return false
		}
		var tool intentrecord.ToolResult
		return proto.Unmarshal(record.GetPayload(), &tool) == nil && proto.Equal(tool.GetExecutionFailure().GetBuffered(), result.GetBuffered())
	})
	if !recorded {
		t.Fatal("the journal has no tool result with the retained output")
	}
	if lost := h.executor.lostReplies(); len(lost) != 2 {
		t.Fatalf("lost replies = %d, want both pages", len(lost))
	}
	if effect, continued := readFile(t, filepath.Join(cwd, "fault-marker")), readFile(t, filepath.Join(cwd, "continued-marker")); effect != "x" || continued != "y" {
		t.Fatalf("effects = %q and %q, want each once", effect, continued)
	}
	h.assertProcessAbandoned(t, conversationID, h.startedProcess(t, lostOutput))
	if read := storetest.ExecutorIntents(t, h.store, conversationID); !slices.ContainsFunc(read, func(intent storetest.ExecutorIntent) bool {
		return intent.ID == failure.IntentID && intent.Result != nil
	}) {
		t.Fatalf("no resolved executor intent %s", failure.IntentID)
	}
	h.assertIntentsSettled(t, conversationID)
}

func TestLostProcessStartAckRejectsTheToolAndTheCaughtCallContinues(t *testing.T) {
	const marker = "START_EFFECT_OBSERVED"
	h := newHarness(t)
	h.loseStartOf(marker)
	cwd := t.TempDir()
	sessionID := h.createSession(t, cwd)
	conversationID := h.conversationID(t, sessionID)
	h.submitInput(t, sessionID, "start-ack-lost", "Run one command.")
	h.provider.next(t).respond(customToolCall("start-ack-lost", "exec", `await store("sentinel", "before");
try { await tools.exec_command({environment_uid: "test-environment-uid", cmd: "printf x >> fault-marker && printf `+marker+`"}); } catch (error) { await store("lost-start-error", error.message); }
await tools.exec_command({environment_uid: "test-environment-uid", cmd: "printf y >> continued-marker"});
text(await load("sentinel"));
text(await load("lost-start-error"));`))
	exchange := h.provider.next(t)
	output := strings.Join(exchange.toolOutput(t, "start-ack-lost").parts, "\n")
	for _, want := range []string{"before", "command may have started", "process"} {
		if !strings.Contains(output, want) {
			t.Fatalf("cell output %q lacks %q", output, want)
		}
	}
	exchange.respond(message(t, "caught tool error and continued"))
	h.assertTurnCompleted(t, sessionID, "start-ack-lost")
	h.assertUnblocked(t, sessionID)
	if effect, continued := readFile(t, filepath.Join(cwd, "fault-marker")), readFile(t, filepath.Join(cwd, "continued-marker")); effect != "x" || continued != "y" {
		t.Fatalf("effects = %q and %q, want each once", effect, continued)
	}
	h.assertLostStartSettled(t, conversationID, "fault-marker")
}

func TestUncaughtLostApplyPatchAckReachesTheModelAndTheTurnContinues(t *testing.T) {
	const marker = "APPLY_PATCH_EFFECT_OBSERVED"
	h := newHarness(t)
	h.loseStartOf(marker)
	cwd := t.TempDir()
	sessionID := h.createSession(t, cwd)
	conversationID := h.conversationID(t, sessionID)
	h.submitInput(t, sessionID, "uncaught-patch", "Apply one patch.")
	patch := "*** Begin Patch\n*** Add File: applied.txt\n+" + marker + "\n*** End Patch"
	h.provider.next(t).respond(customToolCall("uncaught-patch", "exec", `await store("uncaught-sentinel", "persisted"); await tools.apply_patch({environment_uid: "test-environment-uid", patch: `+string(wiretest.MustMarshalJSON(t, patch))+`});`))
	exchange := h.provider.next(t)
	failed := strings.Join(exchange.toolOutput(t, "uncaught-patch").parts, "\n")
	if !strings.Contains(failed, "Script failed") || !strings.Contains(failed, "command may have started") {
		t.Fatalf("cell output %q, want the lost start's failure", failed)
	}
	exchange.respond(customToolCall("after-uncaught", "exec", `text(await load("uncaught-sentinel")); await tools.exec_command({environment_uid: "test-environment-uid", cmd: "printf continued >> continued-marker"});`))
	exchange = h.provider.next(t)
	if output := exchange.toolOutput(t, "after-uncaught"); !slices.Contains(output.parts, "persisted") {
		t.Fatalf("cell output %q, want the stored value", output.parts)
	}
	exchange.respond(message(t, "continued after uncaught error"))
	h.assertTurnCompleted(t, sessionID, "uncaught-patch")
	h.assertUnblocked(t, sessionID)
	if applied, continued := readFile(t, filepath.Join(cwd, "applied.txt")), readFile(t, filepath.Join(cwd, "continued-marker")); applied != marker+"\n" || continued != "continued" {
		t.Fatalf("effects = %q and %q, want each once", applied, continued)
	}
	h.assertLostStartSettled(t, conversationID, marker)
}
