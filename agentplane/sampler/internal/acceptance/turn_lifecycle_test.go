package acceptance

import (
	"bytes"
	"encoding/json"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"testing"

	"github.com/agentydragon/ducktape/agentplane/harness_host/harnesshostpb"
	eventpb "github.com/agentydragon/ducktape/agentplane/proto/event"
	samplerpb "github.com/agentydragon/ducktape/agentplane/sampler/api/samplerpb"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/sessionstore"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/storetest"
	"github.com/agentydragon/ducktape/agentplane/sampler/providers/responses"
	"google.golang.org/protobuf/proto"
)

func TestWaitStdinSteeringCompactionAndRestart(t *testing.T) {
	h := newHarness(t)
	sessionID := h.createSession(t, t.TempDir())
	conversationID := h.conversationID(t, sessionID)
	request := &harnesshostpb.SubmitInputRequest{SessionId: sessionID, CommandId: "first", Text: strings.Repeat("Exercise execution. ", 100)}
	submitFirst := func() *harnesshostpb.SubmitInputResponse {
		t.Helper()
		response, err := h.replica.host.SubmitInput(h.caller, request)
		if err != nil {
			t.Fatal(err)
		}
		return response
	}
	first := submitFirst()
	if again := submitFirst(); !proto.Equal(again, first) {
		t.Fatalf("repeated input receipt = %v, want %v", again, first)
	}

	// Each request within the turn extends the input the previous one sent.
	var sampled []json.RawMessage
	sample := func() *exchange {
		t.Helper()
		exchange := h.provider.next(t)
		if len(sampled) > 0 {
			var previous, items []json.RawMessage
			if err := json.Unmarshal(sampled[len(sampled)-1], &previous); err != nil {
				t.Fatal(err)
			}
			if err := json.Unmarshal(exchange.input, &items); err != nil {
				t.Fatal(err)
			}
			if len(items) < len(previous) || !slices.EqualFunc(previous, items[:len(previous)], func(a, b json.RawMessage) bool { return bytes.Equal(a, b) }) {
				t.Fatalf("request %d does not extend the previous request's input", len(sampled)+1)
			}
		}
		sampled = append(sampled, exchange.input)
		return exchange
	}

	// Only a TTY process keeps stdin open.
	sample().respond(
		responses.Item{Type: responses.ItemReasoning, EncryptedContent: "wait-stdin-opaque-reasoning", Summary: json.RawMessage(`[{"type":"summary_text","text":"Start the terminal."}]`)},
		customToolCall("start", "exec", `text(await tools.exec_command({cmd: "read line; printf received:%s \"$line\"", tty: true, yield_time_ms: 1}));`),
	)
	exchange := sample()
	var reasoning []string
	for _, item := range exchange.items {
		if item.Type == responses.ItemReasoning {
			reasoning = append(reasoning, item.EncryptedContent)
		}
	}
	if !slices.Equal(reasoning, []string{"wait-stdin-opaque-reasoning"}) {
		t.Fatalf("reasoning sent back = %q, want the opaque item once", reasoning)
	}
	if outputs := exchange.toolOutputs(); len(outputs) != 1 {
		t.Fatalf("tool outputs = %+v, want the start call's alone", outputs)
	}
	process := execResult(t, exchange.toolOutput(t, "start")).SessionID
	if process == nil {
		t.Fatal("exec_command released the TTY process waiting for input")
	}
	// An exit code can arrive before the PTY closes. Empty writes drain the remaining output and release the
	// model-facing handle.
	exchange.respond(customToolCall("stdin", "exec", fmt.Sprintf(`yield_control();
let result = await tools.write_stdin({session_id: %d, chars: "hello\n", yield_time_ms: 1000});
for (let polls = 0; polls < 3 && result.session_id !== undefined; polls++) {
  const next = await tools.write_stdin({session_id: result.session_id, chars: "", yield_time_ms: 5000});
  result = {...next, output: result.output + next.output};
}
text(result);`, *process)))

	running := regexp.MustCompile(`^Script running with cell ID (\S+)\n`)
	for callID := "stdin"; ; {
		exchange = sample()
		outputs := exchange.toolOutputs()
		if last := outputs[len(outputs)-1]; last.callID != callID || len(last.parts) == 0 {
			t.Fatalf("last tool output = %+v, want %s's", last, callID)
		}
		output := outputs[len(outputs)-1]
		if callID != "stdin" && strings.HasPrefix(output.parts[0], "Script completed") {
			completed := execResult(t, output)
			if !strings.Contains(completed.Output, "received:hello") || completed.ExitCode == nil || *completed.ExitCode != 0 || completed.SessionID != nil {
				t.Fatalf("drained process = %+v, want its echo, exit 0 and its handle released", completed)
			}
			break
		}
		match := running.FindStringSubmatch(output.parts[0])
		if match == nil {
			t.Fatalf("%s output %q is neither complete nor running", callID, output.parts[0])
		}
		if len(sampled) > 20 {
			t.Fatal("the drain cell did not complete within 20 waits")
		}
		callID = fmt.Sprintf("wait-%d", len(sampled))
		exchange.respond(functionCall(t, callID, "wait", map[string]any{"cell_id": match[1], "yield_time_ms": 1000}))
	}
	// Input admitted while the provider is held steers the running turn.
	if queued := h.submitInput(t, sessionID, "queued", "Also mention the steering input."); queued.GetCursor() <= first.GetAdmission().GetCursor() {
		t.Fatalf("steering admission cursor %d, want it after the first input's %d", queued.GetCursor(), first.GetAdmission().GetCursor())
	}
	exchange.respond(message(t, "first answer"))

	// Pending input keeps a turn whose model already answered; it follows that answer once.
	exchange = sample()
	steering := exchange.positions(func(item inputItem) bool { return item.text() == "Also mention the steering input." })
	answers := exchange.positions(func(item inputItem) bool {
		return item.Role == string(responses.RoleAssistant) && strings.Contains(item.text(), "first answer")
	})
	if len(steering) != 1 || len(answers) != 1 || answers[0] > steering[0] {
		t.Fatalf("steering input at %v and the first answer at %v, want the input once, after the answer", steering, answers)
	}
	exchange.respond(message(t, "first complete"))
	h.assertTurnCompleted(t, sessionID, "first")
	if outcome := h.commandOutcome(t, sessionID, "queued"); outcome != samplerpb.CommandOutcome_COMMAND_OUTCOME_APPLIED {
		t.Fatalf("steering input outcome = %v, want applied", outcome)
	}
	if len(sampled) < 5 {
		t.Fatalf("the turn sent %d requests, want at least the first, the wait loop's and the steered ones", len(sampled))
	}
	for i, input := range sampled {
		if bytes.Contains(input, []byte("Active execution handles: ")) {
			t.Fatalf("request %d carries an execution handle inventory within its turn", i+1)
		}
	}

	h.compact(t, sessionID, "compact")
	exchange = h.provider.next(t)
	if last := exchange.items[len(exchange.items)-1]; last.Type != responses.ItemCompactionTrigger {
		t.Fatalf("compaction request ends with %s, want its trigger", last.Type)
	}
	exchange.respond(responses.Item{Type: responses.ItemCompaction, EncryptedContent: "test-opaque"})
	h.followUntil(t, sessionID, "completed compaction", func(event *eventpb.Event) bool {
		progress := event.GetExecutionProgress()
		return progress.GetOperationId() == "compact" && progress.GetPhase() == eventpb.ExecutionProgress_PHASE_COMPLETED
	})

	// A new replica resumes the compacted context and keeps the input's receipt.
	h.restart(t)
	if again := submitFirst(); !proto.Equal(again, first) {
		t.Fatalf("input receipt after restart = %v, want %v", again, first)
	}
	h.submitInput(t, sessionID, "after", "After compaction")
	exchange = h.provider.next(t)
	if compacted := exchange.positions(func(item inputItem) bool { return item.EncryptedContent == "test-opaque" }); len(compacted) == 0 {
		t.Fatal("the request after restart lost the compacted context")
	}
	inventories := exchange.positions(func(item inputItem) bool { return strings.Contains(item.text(), "Active execution handles: ") })
	if len(inventories) != 1 {
		t.Fatalf("execution handle inventories at %v, want one", inventories)
	}
	if inventory := exchange.items[inventories[0]]; inventory.Role != string(responses.RoleDeveloper) || !strings.Contains(inventory.text(), `Active execution handles: {"cells":[],"processes":[]}`) {
		t.Fatalf("inventory = %s %q, want an empty developer inventory", inventory.Role, inventory.text())
	}
	exchange.respond(message(t, "resumed"))
	h.assertTurnCompleted(t, sessionID, "after")

	entries := h.entries(t, sessionID)
	sources := map[string]bool{}
	providerRecords := 0
	for i, entry := range entries {
		if entry.GetCursor() != uint64(i+1) {
			t.Fatalf("entry %d has cursor %d: the journal has a gap", i, entry.GetCursor())
		}
		sources[entry.GetOrigin().GetSourceId()] = true
		if entry.GetEvent().GetBoundaryRecord().GetBoundary() == "provider" {
			providerRecords++
		}
	}
	if len(sources) != 1 || providerRecords == 0 {
		t.Fatalf("journal sources %v with %d provider records, want one source across the restart and the provider evidence", sources, providerRecords)
	}
	var sampling, compactions int
	for _, intent := range storetest.Intents(t, h.store, conversationID) {
		if !intent.Resolved {
			t.Fatalf("%s intent is unresolved", intent.Kind)
		}
		switch intent.Kind {
		case string(sessionstore.IntentSampling):
			sampling++
		case string(sessionstore.IntentCompaction):
			compactions++
		}
	}
	if sampling == 0 || compactions != 1 {
		t.Fatalf("%d sampling and %d compaction intents, want sampling and one compaction", sampling, compactions)
	}
}
