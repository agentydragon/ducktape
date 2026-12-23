package responsesummary

import (
	"testing"

	eventpb "github.com/agentydragon/ducktape/agentplane/proto/event"
)

const fullResponse = `{"id":"resp_fixture","status":"completed","instructions":"echoed instructions","output":[{"type":"message"}],` +
	`"usage":{"total_tokens":9007199254740993,"attribution":{"items":{"msg_fixture":{"input_tokens":11}}}}}`

func TestRecordRewritesStoredResponsesToTheWritersSummary(t *testing.T) {
	summary, err := JSON([]byte(fullResponse))
	if err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct {
		name, boundary, direction, payload, want string
	}{
		{
			name: "Responses event", boundary: "provider", direction: "received",
			payload: `{"type":"response.completed","sequence_number":3,"response":` + fullResponse + `}`,
			want:    `{"response":` + string(summary) + `,"sequence_number":3,"type":"response.completed"}`,
		},
		{
			name: "Responses sampling result", boundary: "sampling", direction: "result",
			payload: `{"response":` + fullResponse + `}`,
			want:    `{"response":` + string(summary) + `}`,
		},
		{
			name: "Anthropic compaction result", boundary: "compaction", direction: "result",
			payload: `{"response":` + fullResponse + `,"provider_request_id":"req_fixture","http_status":200,"context_tokens":null}`,
			want:    `{"context_tokens":null,"http_status":200,"provider_request_id":"req_fixture","response":` + string(summary) + `}`,
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			record := &eventpb.BoundaryRecord{Boundary: test.boundary, Direction: test.direction, MediaType: "application/json", FragmentCount: 1, Payload: []byte(test.payload)}
			if changed, err := Record(record); err != nil || !changed {
				t.Fatalf("Record changed=%t error=%v; want a summarized payload", changed, err)
			}
			if string(record.Payload) != test.want {
				t.Fatalf("payload\n got %s\nwant %s", record.Payload, test.want)
			}
			if changed, err := Record(record); err != nil || changed {
				t.Fatalf("second Record changed=%t error=%v; want the summary unchanged", changed, err)
			}
		})
	}
}

func TestRecordLeavesOtherRecordsWhole(t *testing.T) {
	for _, test := range []struct {
		name    string
		record  *eventpb.BoundaryRecord
		wantErr bool
	}{
		{name: "output item", record: &eventpb.BoundaryRecord{
			Boundary: "provider", Direction: "received", MediaType: "application/json",
			Payload: []byte(`{"type":"response.output_item.done","item":{"type":"message","instructions":"item field"}}`),
		}},
		{name: "failure evidence", record: &eventpb.BoundaryRecord{
			Boundary: "sampling", Direction: "result", MediaType: "application/json",
			Payload: []byte(`{"reason":"fixture failure","response":` + fullResponse + `}`),
		}},
		{name: "Anthropic event", record: &eventpb.BoundaryRecord{
			Boundary: "provider_anthropic", Direction: "received", MediaType: "application/json",
			Payload: []byte(`{"response":` + fullResponse + `}`),
		}},
		{name: "fragment", record: &eventpb.BoundaryRecord{
			Boundary: "provider", Direction: "received", MediaType: "application/json",
			FragmentCount: 2, Payload: []byte(`{"type":"response.completed","response":{"id"`),
		}},
		{name: "malformed event", record: &eventpb.BoundaryRecord{
			Boundary: "provider", Direction: "received", MediaType: "application/json",
			Payload: []byte(`{"type":`),
		}, wantErr: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			original := string(test.record.GetPayload())
			changed, err := Record(test.record)
			if changed || (err != nil) != test.wantErr || string(test.record.GetPayload()) != original {
				t.Fatalf("Record changed=%t error=%v payload=%s; want it unchanged", changed, err, test.record.GetPayload())
			}
		})
	}
}
