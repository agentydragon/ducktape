package responses

import (
	"encoding/json"
	"testing"

	"github.com/agentydragon/ducktape/agentplane/sampler/internal/continuation"
)

const continuationRoute = "test-route"

// A request after a completed response: earlier input, then its output (rendered with another key order), then
// new items, with a new turn in client_metadata.
const (
	firstRequest = `{"model":"test-model","store":true,"client_metadata":{"turn_id":"test-turn-1"},
		"input":[{"type":"message","role":"user","content":"test first input"}]}`
	firstOutput = `{"type":"function_call","id":"test-item","call_id":"test-call","name":"exec","arguments":"{}"}`
	nextRequest = `{"model":"test-model","store":true,"client_metadata":{"turn_id":"test-turn-2"},
		"input":[{"type":"message","role":"user","content":"test first input"},
			{"arguments":"{}","call_id":"test-call","id":"test-item","name":"exec","type":"function_call"},
			{"type":"function_call_output","call_id":"test-call","output":"test result"}]}`
)

func TestContinuationSendsOnlyItemsAfterThePreviousResponse(t *testing.T) {
	previous, err := continuation.New(&ContinuationShape, continuationRoute, []byte(firstRequest), []json.RawMessage{json.RawMessage(firstOutput)}, "test-response")
	if err != nil {
		t.Fatal(err)
	}
	continued, err := previous.Continue(continuationRoute, []byte(nextRequest))
	if err != nil {
		t.Fatal(err)
	}
	if continued == nil {
		t.Fatal("request extending the previous response was not continued")
	}
	var body struct {
		Model              string            `json:"model"`
		Store              bool              `json:"store"`
		PreviousResponseID string            `json:"previous_response_id"`
		ClientMetadata     map[string]string `json:"client_metadata"`
		Input              []struct {
			Type   ItemType `json:"type"`
			CallID string   `json:"call_id"`
		} `json:"input"`
	}
	if err := json.Unmarshal(continued.Body, &body); err != nil {
		t.Fatal(err)
	}
	if body.Model != "test-model" || !body.Store || body.PreviousResponseID != "test-response" || body.ClientMetadata["turn_id"] != "test-turn-2" {
		t.Fatalf("continued request fields = %+v", body)
	}
	if len(body.Input) != 1 || body.Input[0].Type != ItemFunctionOutput || body.Input[0].CallID != "test-call" {
		t.Fatalf("continued input = %+v, want only the tool result", body.Input)
	}
	if continued.Record.PreviousResponseID != "test-response" || continued.Record.OmittedInputItems != 2 {
		t.Fatalf("record = %+v, want 2 items omitted after test-response", continued.Record)
	}
}

func TestContinuationSendsInFull(t *testing.T) {
	previous, err := continuation.New(&ContinuationShape, continuationRoute, []byte(firstRequest), []json.RawMessage{json.RawMessage(firstOutput)}, "test-response")
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name     string
		previous *continuation.Response
		route    string
		request  string
	}{
		{"no previous response", nil, continuationRoute, nextRequest},
		{"another route", previous, "test-other-route", nextRequest},
		{"changed field", previous, continuationRoute, `{"model":"test-other-model","store":true,"input":[
			{"type":"message","role":"user","content":"test first input"},` + firstOutput + `,{"type":"message","role":"user","content":"test new"}]}`},
		{"earlier item changed", previous, continuationRoute, `{"model":"test-model","store":true,"input":[
			{"type":"message","role":"user","content":"test edited input"},` + firstOutput + `,{"type":"message","role":"user","content":"test new"}]}`},
		{"output missing", previous, continuationRoute, `{"model":"test-model","store":true,"input":[
			{"type":"message","role":"user","content":"test first input"},{"type":"message","role":"user","content":"test new"}]}`},
		{"no new items", previous, continuationRoute, `{"model":"test-model","store":true,"input":[
			{"type":"message","role":"user","content":"test first input"},` + firstOutput + `]}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			continued, err := tc.previous.Continue(tc.route, []byte(tc.request))
			if err != nil {
				t.Fatal(err)
			}
			if continued != nil {
				t.Fatalf("continued %s", continued.Body)
			}
		})
	}
}

func TestContinuationNeedsAResponseID(t *testing.T) {
	previous, err := continuation.New(&ContinuationShape, continuationRoute, []byte(firstRequest), []json.RawMessage{json.RawMessage(firstOutput)}, "")
	if err != nil || previous != nil {
		t.Fatalf("continuation = %v, %v; want none without a response ID", previous, err)
	}
}
