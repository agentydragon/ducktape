package acceptance

// Support for the real-model checks, which only the manual live_*_test targets build: they carry the provider
// credentials. The checks read what the Sampler journaled and the provider requests it stored.

import (
	"bytes"
	"encoding/json"
	"fmt"
	"maps"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	eventpb "github.com/agentydragon/ducktape/agentplane/proto/event"
	eventlogpb "github.com/agentydragon/ducktape/agentplane/proto/event_log"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/intentrecord"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/storetest"
	"github.com/agentydragon/ducktape/agentplane/sampler/protocol"
	"github.com/agentydragon/ducktape/agentplane/testing/eventually"
	"github.com/google/uuid"
	"google.golang.org/protobuf/proto"
	"k8s.io/apimachinery/pkg/util/sets"
)

// requiredEnv is a setting the live target passes in; a run without it is misconfigured.
func requiredEnv(t *testing.T, name string) string {
	t.Helper()
	value := os.Getenv(name)
	if value == "" {
		t.Fatalf("%s is unset; run this through its live target", name)
	}
	return value
}

// randomHex is a fresh marker for a prompt: 32 hex digits, which a model repeats reliably.
func randomHex() string {
	return strings.ReplaceAll(uuid.NewString(), "-", "")
}

// liveSession creates a central Session on route at effort, working in a fresh directory.
func (h *harness) liveSession(t *testing.T, route, effort string) string {
	t.Helper()
	request := sessionRequest(t.TempDir())
	request.Spec.Model = route
	request.Spec.ReasoningEffort = effort
	h.open(t, request)
	return request.SessionId
}

// liveTurn is a completed turn and the text of each assistant item it produced.
type liveTurn struct {
	id            string
	assistantText []string
}

// submitTurn admits text as commandID and waits up to bound for the turn it starts to complete.
func (h *harness) submitTurn(t *testing.T, sessionID, commandID, text string, bound time.Duration) liveTurn {
	t.Helper()
	h.submitInput(t, sessionID, commandID, text)
	turn := liveTurn{id: commandID}
	var cursor uint64
	active := false
	assistant := sets.New[string]()
	var completed []string
	texts := map[string]string{}
	eventually.Within(t, bound, func() (bool, string) {
		entries, err := h.store.Events(t.Context(), sessionID, cursor, 256)
		if err != nil {
			t.Fatal(err)
		}
		for _, entry := range entries {
			cursor = entry.GetCursor()
			event := entry.GetEvent()
			if started := event.GetTurnStarted(); started != nil {
				active = started.GetTurnId() == commandID
			}
			if !active {
				continue
			}
			if started := event.GetItemStarted(); started.GetKind() == eventpb.ItemKind_ITEM_KIND_ASSISTANT_TEXT {
				assistant.Insert(started.GetItemId())
			}
			if item, ok := event.GetItemCompleted().GetOutcome().(*eventpb.ItemCompleted_Text); ok {
				id := event.GetItemCompleted().GetItemId()
				completed = append(completed, id)
				texts[id] = item.Text
			}
			if end := event.GetTurnCompleted(); end.GetTurnId() == commandID {
				if end.GetStatus() != eventpb.TurnStatus_TURN_STATUS_COMPLETED {
					t.Fatalf("turn %s = %v", commandID, end)
				}
				for _, id := range completed {
					if assistant.Has(id) {
						turn.assistantText = append(turn.assistantText, texts[id])
					}
				}
				return true, ""
			}
		}
		return false, fmt.Sprintf("turn %s has not completed through cursor %d", commandID, cursor)
	})
	return turn
}

// requireSaid checks an assistant item of the turn contains text.
func requireSaid(t *testing.T, turn liveTurn, text string) {
	t.Helper()
	if !slices.ContainsFunc(turn.assistantText, func(said string) bool { return strings.Contains(said, text) }) {
		t.Fatalf("turn %s never said %q: %q", turn.id, text, turn.assistantText)
	}
}

// requireCommandPrinted checks an exec_command call's output, as its cell received it, contains text.
func (h *harness) requireCommandPrinted(t *testing.T, sessionID, text string) {
	t.Helper()
	var requests []*intentrecord.ToolRequest
	for _, intent := range storetest.ToolIntents(t, h.store, h.conversationID(t, sessionID)) {
		if intent.Request.GetToolName() != "exec_command" {
			continue
		}
		if bytes.Contains(intent.Result.GetOutput(), []byte(text)) {
			return
		}
		requests = append(requests, intent.Request)
	}
	t.Fatalf("no exec_command output contains %q: %v", text, requests)
}

// boundaryPayloads returns each operation's whole boundary/direction journal records, keyed by operation ID, with
// the operations in the order of their first record.
func boundaryPayloads(t *testing.T, entries []*eventlogpb.EventEntry, boundary, direction string) (order []string, payloads map[string][][]byte) {
	t.Helper()
	fragments := map[string][]byte{}
	payloads = map[string][][]byte{}
	for _, entry := range entries {
		record := entry.GetEvent().GetBoundaryRecord()
		if record.GetBoundary() != boundary || record.GetDirection() != direction {
			continue
		}
		fragments[record.GetRecordId()] = append(fragments[record.GetRecordId()], record.GetPayload()...)
		if record.GetFragmentIndex()+1 < record.GetFragmentCount() {
			continue
		}
		operation := record.GetCorrelationId()
		if _, seen := payloads[operation]; !seen {
			order = append(order, operation)
		}
		payloads[operation] = append(payloads[operation], fragments[record.GetRecordId()])
		delete(fragments, record.GetRecordId())
	}
	if len(fragments) != 0 {
		t.Fatalf("incomplete %s %s records %v", boundary, direction, slices.Collect(maps.Keys(fragments)))
	}
	return order, payloads
}

// providerIntent is a sampling or compaction intent: the request body the Sampler stored for it and the result it
// journaled.
type providerIntent struct {
	id   string
	kind eventpb.ExecutionProgress_Kind
	body []byte
	// result is nil while the intent is unresolved.
	result *intentrecord.ProviderResult
}

// providerIntents returns the Session's sampling and compaction intents in the order the Sampler dispatched them,
// after checking the Session is not blocked: a blocked one cannot continue, whatever its intents show.
func (h *harness) providerIntents(t *testing.T, sessionID string) []providerIntent {
	t.Helper()
	if state, err := h.store.GetSession(t.Context(), sessionID, ""); err != nil || state.Blocked {
		t.Fatalf("Session %s is blocked or unreadable: %+v, %v", sessionID, state, err)
	}
	entries := h.entries(t, sessionID)
	results := map[string]*intentrecord.ProviderResult{}
	for _, boundary := range []string{"sampling", "compaction"} {
		_, payloads := boundaryPayloads(t, entries, boundary, "result")
		for id, records := range payloads {
			result := &intentrecord.ProviderResult{}
			if err := proto.Unmarshal(records[len(records)-1], result); err != nil {
				t.Fatalf("intent %s result: %v", id, err)
			}
			results[id] = result
		}
	}
	var intents []providerIntent
	for _, entry := range entries {
		progress := entry.GetEvent().GetExecutionProgress()
		kind := progress.GetKind()
		if progress.GetPhase() != eventpb.ExecutionProgress_PHASE_DISPATCH ||
			(kind != eventpb.ExecutionProgress_KIND_SAMPLING && kind != eventpb.ExecutionProgress_KIND_COMPACTION) {
			continue
		}
		id := progress.GetOperationId()
		stored, err := h.store.LoadProviderRequest(t.Context(), sessionID, peertls.SessionsURI, id)
		if err != nil {
			t.Fatalf("intent %s request: %v", id, err)
		}
		intents = append(intents, providerIntent{id: id, kind: kind, body: stored.Body, result: results[id]})
	}
	return intents
}

func intentsOfKind(intents []providerIntent, kind eventpb.ExecutionProgress_Kind) []providerIntent {
	var matched []providerIntent
	for _, intent := range intents {
		if intent.kind == kind {
			matched = append(matched, intent)
		}
	}
	return matched
}

// providerCall is an intent's provider_http journal records: the response head of each provider call, and each
// continuation of an earlier provider response that a call sent.
type providerCall struct {
	intentID      string
	heads         []protocol.HTTPResponseHead
	continuations []protocol.ProviderRequestContinuation
}

// samplingCalls returns the provider calls of each sampling intent among intents in order, after checking each made
// exactly one, which the provider answered 200: a refused continuation resends the request in full, as a second call.
func (h *harness) samplingCalls(t *testing.T, sessionID string, intents []providerIntent) []providerCall {
	t.Helper()
	ids := sets.New[string]()
	for _, intent := range intentsOfKind(intents, eventpb.ExecutionProgress_KIND_SAMPLING) {
		ids.Insert(intent.id)
	}
	order, payloads := boundaryPayloads(t, h.entries(t, sessionID), "provider_http", "received")
	var calls []providerCall
	for _, id := range order {
		if !ids.Has(id) {
			continue
		}
		call := providerCall{intentID: id}
		for _, payload := range payloads[id] {
			var fields map[string]json.RawMessage
			decode(t, payload, &fields)
			switch {
			case fields["previous_response_id"] != nil:
				var continuation protocol.ProviderRequestContinuation
				decode(t, payload, &continuation)
				call.continuations = append(call.continuations, continuation)
			case fields["http_status"] != nil:
				var head protocol.HTTPResponseHead
				decode(t, payload, &head)
				call.heads = append(call.heads, head)
			default:
				t.Fatalf("unknown provider_http record %s", payload)
			}
		}
		if len(call.heads) != 1 || call.heads[0].HTTPStatus != 200 {
			t.Fatalf("intent %s provider calls %+v, want one answered 200", id, call.heads)
		}
		calls = append(calls, call)
	}
	if len(calls) != ids.Len() {
		t.Fatalf("%d of %d sampling intents made provider calls", len(calls), ids.Len())
	}
	return calls
}

// continued returns, per call, the earlier responses it continued.
func continued(calls []providerCall) [][]string {
	ids := make([][]string, len(calls))
	for index, call := range calls {
		for _, continuation := range call.continuations {
			ids[index] = append(ids[index], continuation.PreviousResponseID)
		}
	}
	return ids
}

// requireChain checks the first call continued nothing and every later one continued the response before it.
func requireChain(t *testing.T, calls []providerCall, responseIDs []string) {
	t.Helper()
	want := make([][]string, len(calls))
	for index := 1; index < len(calls); index++ {
		want[index] = []string{responseIDs[index-1]}
	}
	if got := continued(calls); !slices.EqualFunc(got, want, slices.Equal) {
		t.Fatalf("calls continued %q, want %q", got, want)
	}
}

func decode(t *testing.T, raw []byte, into any) {
	t.Helper()
	if err := json.Unmarshal(raw, into); err != nil {
		t.Fatalf("decode %s: %v", raw, err)
	}
}
