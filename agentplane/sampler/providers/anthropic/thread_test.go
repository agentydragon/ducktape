package anthropic

import (
	"encoding/json"
	"testing"

	"github.com/agentydragon/ducktape/agentplane/sampler/internal/continuation"
)

const threadRoute = "test-route"

// A request after a completed response: the earlier history, the response as history carries it (without its
// envelope, in another key order), then a tool result, with new cache diagnostics.
const (
	threadFirstRequest = `{"model":"test-model","max_tokens":1024,"stream":true,"system":"test system",
		"tools":[{"name":"exec"}],"output_config":{"effort":"high"},"diagnostics":{"previous_message_id":null},
		"messages":[{"role":"user","content":[{"type":"text","text":"test first input"}]}]}`
	threadResponse = `{"id":"msg_test","type":"message","role":"assistant","model":"test-model","stop_reason":"tool_use",
		"usage":{"input_tokens":1},"content":[{"type":"tool_use","id":"test-call","name":"exec","input":{"code":"1"}}]}`
	threadNextRequest = `{"model":"test-model","max_tokens":1024,"stream":true,"system":"test system",
		"tools":[{"name":"exec"}],"output_config":{"effort":"high"},"diagnostics":{"previous_message_id":"msg_test"},
		"messages":[{"role":"user","content":[{"type":"text","text":"test first input"}]},
			{"content":[{"input":{"code":"1"},"name":"exec","id":"test-call","type":"tool_use"}],"role":"assistant"},
			{"role":"user","content":[{"type":"tool_result","tool_use_id":"test-call","content":[{"type":"text","text":"1"}]}]}]}`
)

type threadBody struct {
	System   *string           `json:"system"`
	Tools    []json.RawMessage `json:"tools"`
	Thread   threadRequest     `json:"thread"`
	Messages []struct {
		Role string `json:"role"`
	} `json:"messages"`
}

func openTestThread(t *testing.T, wire string) (threadBody, bool) {
	t.Helper()
	body, stored, err := ThreadShape.Open([]byte(wire))
	if err != nil {
		t.Fatal(err)
	}
	var decoded threadBody
	if err := json.Unmarshal(body, &decoded); err != nil {
		t.Fatal(err)
	}
	return decoded, stored
}

func TestThreadCreatesThenSendsOnlyMessagesAfterThePreviousResponse(t *testing.T) {
	created, stored := openTestThread(t, threadFirstRequest)
	if !stored || created.Thread.Type != "create" || created.System == nil || len(created.Tools) != 1 {
		t.Fatalf("full request = %+v (stored %v), want a thread create with system and tools", created, stored)
	}
	previous, err := continuation.New(&ThreadShape, threadRoute, []byte(threadFirstRequest), []json.RawMessage{json.RawMessage(threadResponse)}, "msg_test")
	if err != nil {
		t.Fatal(err)
	}
	continued, err := previous.Continue(threadRoute, []byte(threadNextRequest))
	if err != nil {
		t.Fatal(err)
	}
	if continued == nil {
		t.Fatal("request extending the previous response was not continued")
	}
	var body threadBody
	if err := json.Unmarshal(continued.Body, &body); err != nil {
		t.Fatal(err)
	}
	if body.System != nil || body.Tools != nil || body.Thread != (threadRequest{Type: "continue", PreviousMessageID: "msg_test"}) {
		t.Fatalf("continued request = %s, want a thread continue without system and tools", continued.Body)
	}
	if len(body.Messages) != 1 || body.Messages[0].Role != "user" || continued.Record.OmittedInputItems != 2 {
		t.Fatalf("continued request = %s (record %+v), want only the tool result", continued.Body, continued.Record)
	}
}

func TestThreadSendsInFullWhenAFieldChanges(t *testing.T) {
	previous, err := continuation.New(&ThreadShape, threadRoute, []byte(threadFirstRequest), []json.RawMessage{json.RawMessage(threadResponse)}, "msg_test")
	if err != nil {
		t.Fatal(err)
	}
	var request map[string]json.RawMessage
	if err := json.Unmarshal([]byte(threadNextRequest), &request); err != nil {
		t.Fatal(err)
	}
	request["output_config"] = json.RawMessage(`{"effort":"low"}`)
	changed, err := json.Marshal(request)
	if err != nil {
		t.Fatal(err)
	}
	continued, err := previous.Continue(threadRoute, changed)
	if err != nil || continued != nil {
		t.Fatalf("continued = %v, %v; want a full request after output_config changed", continued, err)
	}
}

func TestThreadIsNotOpenedAfterCompaction(t *testing.T) {
	const compacted = `{"model":"test-model","system":"test system","tools":[],"messages":[
		{"role":"assistant","content":[{"type":"compaction","content":"test summary","signature":"test-signature"}]},
		{"role":"user","content":[{"type":"text","text":"test next input"}]}]}`
	body, stored, err := ThreadShape.Open([]byte(compacted))
	if err != nil {
		t.Fatal(err)
	}
	if stored || string(body) != compacted {
		t.Fatalf("request after compaction = %s (stored %v), want it unchanged and unthreaded", body, stored)
	}
}
