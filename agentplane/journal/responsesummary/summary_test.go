package responsesummary

import (
	"encoding/json"
	"testing"
)

func TestJSONKeepsIdentityOutcomeAndUsage(t *testing.T) {
	for _, test := range []struct {
		name, response, want string
	}{
		{
			name: "Responses response",
			response: `{"id":"resp_fixture","object":"response","status":"completed","model":"fixture-model","created_at":1,"completed_at":2,
				"instructions":"echoed instructions","tools":[{"type":"custom","name":"exec"}],"reasoning":{"effort":"high"},
				"output":[{"type":"message","content":[{"type":"output_text","text":"answer"}]}],"input_transformations":[],
				"usage":{"input_tokens":11,"output_tokens":6,"total_tokens":17,"input_tokens_details":{"cached_tokens":9007199254740993},
					"attribution":{"items":{"msg_fixture":{"input_tokens":11}}}}}`,
			want: `{"completed_at":2,"created_at":1,"id":"resp_fixture","model":"fixture-model","status":"completed",` +
				`"usage":{"input_tokens":11,"input_tokens_details":{"cached_tokens":9007199254740993},"output_tokens":6,"total_tokens":17}}`,
		},
		{
			name: "failed Responses response",
			response: `{"id":"resp_fixture","status":"failed","error":{"code":"server_error","message":"fixture failure"},` +
				`"incomplete_details":null,"instructions":"echoed instructions"}`,
			want: `{"error":{"code":"server_error","message":"fixture failure"},"id":"resp_fixture","incomplete_details":null,"status":"failed"}`,
		},
		{
			name: "Anthropic message",
			response: `{"id":"msg_fixture","type":"message","role":"assistant","model":"fixture-model","content":[{"type":"text","text":"answer"}],` +
				`"stop_reason":"end_turn","stop_sequence":null,"usage":{"input_tokens":11,"output_tokens":6,"cache_creation":{"ephemeral_5m_input_tokens":3}}}`,
			want: `{"id":"msg_fixture","model":"fixture-model","stop_reason":"end_turn","stop_sequence":null,` +
				`"usage":{"cache_creation":{"ephemeral_5m_input_tokens":3},"input_tokens":11,"output_tokens":6}}`,
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			got, err := JSON([]byte(test.response))
			if err != nil {
				t.Fatal(err)
			}
			if string(got) != test.want {
				t.Fatalf("JSON(%s)\n got %s\nwant %s", test.response, got, test.want)
			}
			again, err := JSON(got)
			if err != nil || string(again) != string(got) {
				t.Fatalf("summary of a summary = %s, %v; want it unchanged", again, err)
			}
		})
	}
}

func TestJSONRejectsNonObjects(t *testing.T) {
	for _, response := range []string{`[]`, `"response"`, `{"id":"resp_fixture"} {}`, `{`} {
		if got, err := JSON([]byte(response)); err == nil {
			t.Fatalf("JSON(%s) = %s; want an error", response, got)
		}
	}
}

func TestEventSummarizesOnlyEventsWithAResponse(t *testing.T) {
	created := map[string]any{
		"type": "response.created", "sequence_number": json.Number("0"),
		"response": map[string]any{"id": "resp_fixture", "status": "in_progress", "instructions": "echoed instructions"},
	}
	if !Event(created) {
		t.Fatal("response.created was not summarized")
	}
	if got, _ := json.Marshal(created); string(got) != `{"response":{"id":"resp_fixture","status":"in_progress"},"sequence_number":0,"type":"response.created"}` {
		t.Fatalf("summarized event = %s", got)
	}
	done := map[string]any{"type": "response.output_item.done", "item": map[string]any{"type": "message"}}
	if Event(done) {
		t.Fatal("an output item event was reported as summarized")
	}
	if got, _ := json.Marshal(done); string(got) != `{"item":{"type":"message"},"type":"response.output_item.done"}` {
		t.Fatalf("output item event changed: %s", got)
	}
}
