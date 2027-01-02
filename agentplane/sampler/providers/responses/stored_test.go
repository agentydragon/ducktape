package responses

import (
	"encoding/json"
	"errors"
	"reflect"
	"slices"
	"testing"

	"github.com/agentydragon/ducktape/agentplane/testing/jsonassert"

	"github.com/agentydragon/ducktape/agentplane/sampler/internal/content"
	"github.com/agentydragon/ducktape/agentplane/sampler/protocol"
	"github.com/agentydragon/ducktape/agentplane/sampler/testing/providertest"
)

func TestStoreRecordSharesCompleteNativeItemsAndPreservesProviderFields(t *testing.T) {
	memory := providertest.MemoryContent{}
	originals := []json.RawMessage{
		json.RawMessage(`{"type":"reasoning","id":"rs_1","summary":[{"type":"summary_text","text":"shared payload"}],"encrypted_content":"opaque-reasoning","provider_sequence":9007199254740993}`),
		json.RawMessage(`{"type":"custom_tool_call","call_id":"call_custom","name":"exec","input":"shared payload","provider_call_number":9007199254740993}`),
		json.RawMessage(`{"type":"function_call","call_id":"call_function","name":"exec","arguments":"{\"code\":\"shared payload\"}"}`),
		json.RawMessage(`{"type":"function_call_output","call_id":"call_result","output":"shared payload"}`),
		json.RawMessage(`{"type":"message","role":"assistant","content":[{"type":"output_text","text":"shared payload","provider_part_number":9007199254740993},{"type":"input_image","image_url":"data:image/png;base64,QUJDRA==","detail":"high"}]}`),
		json.RawMessage(`{"type":"message","role":"user","content":"shared payload"}`),
	}
	for index, original := range originals {
		id, err := StoreRecord(memory, original)
		if err != nil {
			t.Fatal(err)
		}
		jsonassert.RequireEqual(t, memory[id].Payload, original)
		roundTripped, err := RestoreRecord(memory, id)
		if err != nil {
			t.Fatal(err)
		}
		jsonassert.RequireEqual(t, roundTripped, original)
		repeatedID, err := StoreRecord(memory, original)
		if err != nil {
			t.Fatal(err)
		}
		if repeatedID != id || len(memory) != index+1 {
			t.Fatalf("repeated item added storage: first=%s second=%s rows=%d", id, repeatedID, len(memory))
		}
	}
}

func TestRestoreRecordRejectsToolReference(t *testing.T) {
	memory := providertest.MemoryContent{}
	// Tool definitions also have a type field and pass the native item shape check.
	id, err := memory.PutContent(ContentOpenAITool, json.RawMessage(`{"type":"function","name":"exec"}`))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := RestoreRecord(memory, id); !errors.Is(err, protocol.ErrInvalid) {
		t.Fatalf("RestoreRecord(tool) error = %v, want ErrInvalid", err)
	}
}

func TestStoreRequestSharesProfileContentAcrossCallsAndRendersNativeRequest(t *testing.T) {
	memory := providertest.MemoryContent{}
	items := []json.RawMessage{
		json.RawMessage(`{"type":"reasoning","id":"rs_1","summary":[{"type":"summary_text","text":"shared payload"}],"encrypted_content":"opaque","provider_number":9007199254740993}`),
		json.RawMessage(`{"type":"custom_tool_call","call_id":"call_custom","name":"exec","input":"shared payload"}`),
		json.RawMessage(`{"type":"function_call","call_id":"call_function","name":"exec","arguments":"shared payload"}`),
		json.RawMessage(`{"type":"message","role":"assistant","content":[{"type":"output_text","text":"shared payload"},{"type":"input_image","image_url":"data:image/jpeg;base64,QUJDRA==","detail":"auto"}]}`),
	}
	requestInputs := make([]RequestInput, 0, len(items)+1)
	for _, raw := range items {
		var item Item
		if err := json.Unmarshal(raw, &item); err != nil {
			t.Fatal(err)
		}
		requestInputs = append(requestInputs, item)
	}
	requestInputs = append(requestInputs, TextToolOutput{Type: ItemFunctionOutput, CallID: "call_result", Output: "shared payload"})
	parameters := json.RawMessage(`{"type":"object","properties":{"code":{"type":"string"}},"required":["code"],"additionalProperties":false}`)
	request := Request{
		Model: "fixture-model", Instructions: "shared payload", Input: requestInputs, Stream: true, Store: false,
		Include: []string{"reasoning.encrypted_content"}, PromptCacheKey: "session-1",
		ClientMetadata:    &ClientMetadata{SessionID: "session-1", ThreadID: "thread-1", TurnID: "turn-1"},
		Reasoning:         &ReasoningConfig{Effort: "high", Summary: "auto", Context: "all_turns"},
		Tools:             []AdditionalTool{{Type: "function", Name: "exec", Description: "Run code", Parameters: parameters}},
		ParallelToolCalls: false,
	}
	profileID, recordIDs, err := StoreRequest(memory, request)
	if err != nil {
		t.Fatal(err)
	}
	if len(recordIDs) != len(request.Input) {
		t.Fatalf("record count = %d, want %d", len(recordIDs), len(request.Input))
	}
	restoredRecords := make([]json.RawMessage, 0, len(recordIDs))
	for _, id := range recordIDs {
		record, err := RestoreRecord(memory, id)
		if err != nil {
			t.Fatal(err)
		}
		restoredRecords = append(restoredRecords, record)
	}
	rendered, err := RestoreRequest(memory, profileID, restoredRecords)
	if err != nil {
		t.Fatal(err)
	}
	want, err := json.Marshal(request)
	if err != nil {
		t.Fatal(err)
	}
	jsonassert.RequireEqual(t, rendered, want)

	empty, err := RestoreRequest(memory, profileID, nil)
	if err != nil {
		t.Fatal(err)
	}
	var envelope struct {
		Input json.RawMessage `json:"input"`
	}
	mustUnmarshal(t, empty, &envelope)
	jsonassert.RequireEqual(t, envelope.Input, []byte(`[]`))
	for _, invalid := range []string{`null`, `[]`, `{"type":}`, `{} {}`} {
		if _, err := RestoreRequest(memory, profileID, []json.RawMessage{json.RawMessage(invalid)}); err == nil {
			t.Errorf("accepted invalid request input %s", invalid)
		}
	}

	var firstProfile storedRequestProfile
	mustUnmarshal(t, memory[profileID].Payload, &firstProfile)
	if firstProfile.Instructions != findStringContent(t, memory, content.ContentText, "shared payload") {
		t.Fatalf("request instructions did not share the existing text content ID: %+v", firstProfile)
	}
	if len(firstProfile.Tools) != 1 {
		t.Fatalf("stored tool refs = %d, want one", len(firstProfile.Tools))
	}
	var tool AdditionalTool
	mustUnmarshal(t, memory[firstProfile.Tools[0]].Payload, &tool)
	if tool.Name != "exec" {
		t.Fatalf("restored tool name = %q, want exec", tool.Name)
	}

	second := request
	metadata := *request.ClientMetadata
	metadata.TurnID = "turn-2"
	second.ClientMetadata = &metadata
	secondID, secondRecords, err := StoreRequest(memory, second)
	if err != nil {
		t.Fatal(err)
	}
	var secondProfile storedRequestProfile
	mustUnmarshal(t, memory[secondID].Payload, &secondProfile)
	if secondID == profileID {
		t.Fatal("per-call client metadata did not produce a distinct profile")
	}
	if secondProfile.Instructions != firstProfile.Instructions || !reflect.DeepEqual(secondProfile.Tools, firstProfile.Tools) {
		t.Fatalf("per-call metadata duplicated profile content: first=%+v second=%+v", firstProfile, secondProfile)
	}
	if !reflect.DeepEqual(secondRecords, recordIDs) {
		t.Fatalf("same native items got different content IDs: first=%v second=%v", recordIDs, secondRecords)
	}
}

func TestRestoreRecordRejectsWrongContentKind(t *testing.T) {
	memory := providertest.MemoryContent{}
	id, err := memory.PutContent(content.ContentText, json.RawMessage(`"not an item"`))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := RestoreRecord(memory, id); err == nil {
		t.Fatal("RestoreRecord accepted a text row as an OpenAI item")
	}
}

func TestContentReferencesTraversesOnlyTypedResponsesReferences(t *testing.T) {
	tests := []struct {
		name    string
		kind    content.ContentKind
		payload string
		want    []content.ContentID
	}{
		{
			name:    "native item fields are not storage references",
			kind:    ContentOpenAIItem,
			payload: `{"type":"message","role":"user","content":[{"type":"input_text","text":"prompt"}],"content_refs":["provider-owned"],"provider_extension":{"ref":"ignored"}}`,
			want:    nil,
		},
		{
			name:    "request profile",
			kind:    ContentOpenAIRequest,
			payload: `{"model":"fixture","instructions_ref":"instructions-1","tool_refs":["tool-1","tool-2"]}`,
			want:    []content.ContentID{"instructions-1", "tool-1", "tool-2"},
		},
		{
			name:    "tool definitions have no traversed refs",
			kind:    ContentOpenAITool,
			payload: `{"ref":"not-a-graph-edge"}`,
			want:    nil,
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			got, err := ContentReferences(test.kind, json.RawMessage(test.payload))
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(got, test.want) {
				t.Fatalf("ContentReferences() = %v, want %v", got, test.want)
			}
		})
	}
}

func TestContentReferencesRejectsEmptyReference(t *testing.T) {
	_, err := ContentReferences(ContentOpenAIRequest, json.RawMessage(`{"instructions_ref":""}`))
	if err == nil {
		t.Fatal("ContentReferences accepted an empty instructions ID")
	}
}

func findStringContent(t *testing.T, memory providertest.MemoryContent, kind content.ContentKind, expected string) content.ContentID {
	t.Helper()
	for id, content := range memory {
		if content.Kind != kind {
			continue
		}
		var value string
		if err := json.Unmarshal(content.Payload, &value); err == nil && value == expected {
			return id
		}
	}
	t.Fatalf("no %s row contains %q", kind, expected)
	return ""
}

func mustUnmarshal(t *testing.T, raw []byte, target any) {
	t.Helper()
	if err := json.Unmarshal(raw, target); err != nil {
		t.Fatal(err)
	}
}

func TestIncrementalProjectionRecognizesOutputsInRetainedPrefix(t *testing.T) {
	for _, dialect := range []Dialect{DialectLite, DialectStandard} {
		for _, encoding := range []protocol.ExecEncoding{protocol.ExecEncodingJSON, protocol.ExecEncodingFreeform} {
			t.Run(string(dialect)+"/"+string(encoding), func(t *testing.T) {
				state := &Context{}
				if err := state.SetRecordOffset(35); err != nil {
					t.Fatal(err)
				}
				if err := state.AppendRecords([]json.RawMessage{
					json.RawMessage(`{"type":"function_call","call_id":"call_1","name":"exec","arguments":"{}"}`),
					json.RawMessage(`{"type":"function_call_output","call_id":"call_1","output":[{"type":"input_text","text":"first"}]}`),
					json.RawMessage(`{"type":"function_call_output","call_id":"call_1","output":[{"type":"input_text","text":"later"}]}`),
				}); err != nil {
					t.Fatal(err)
				}
				all, err := state.ProjectRecords(0, dialect, encoding)
				if err != nil {
					t.Fatal(err)
				}
				suffix, err := state.ProjectRecords(2, dialect, encoding)
				if err != nil {
					t.Fatal(err)
				}
				if len(suffix) != 1 {
					t.Fatalf("suffix has %d records", len(suffix))
				}
				jsonassert.RequireEqual(t, suffix[0], all[2])
				var item Item
				if err := json.Unmarshal(suffix[0], &item); err != nil {
					t.Fatal(err)
				}
				if (dialect == DialectStandard || encoding == protocol.ExecEncodingJSON) && (item.Type != ItemMessage || item.Role != "developer") {
					t.Fatal("later output did not become a developer notice")
				}
			})
		}
	}
}

func TestArchivedToolOutputsReloadAndProjectAsRepeated(t *testing.T) {
	for _, tc := range []struct {
		encoding protocol.ExecEncoding
		call     json.RawMessage
		wrong    json.RawMessage
	}{
		{protocol.ExecEncodingJSON, json.RawMessage(`{"type":"function_call","call_id":"old","name":"exec","arguments":"{}"}`), json.RawMessage(`{"type":"custom_tool_call_output","call_id":"old","output":[]}`)},
		{protocol.ExecEncodingFreeform, json.RawMessage(`{"type":"custom_tool_call","call_id":"old","name":"exec","input":"text(1)"}`), json.RawMessage(`{"type":"function_call_output","call_id":"old","output":[]}`)},
	} {
		t.Run(string(tc.encoding), func(t *testing.T) {
			full := &Context{}
			if err := full.AppendRecords([]json.RawMessage{tc.call}); err != nil {
				t.Fatal(err)
			}
			call, err := full.FindCall("old")
			if err != nil {
				t.Fatal(err)
			}
			for _, text := range []string{"first", "later"} {
				if err := full.AppendToolResult(call, []protocol.ContentPart{{Type: "input_text", Text: text}}, false, protocol.RecordOrigin{}); err != nil {
					t.Fatal(err)
				}
			}
			archived := protocol.ToolInvocation{CallID: "old", Encoding: tc.encoding, SourceRecord: 1}
			suffix := &Context{}
			if err := suffix.SetRecordOffset(2); err != nil {
				t.Fatal(err)
			}
			if err := suffix.AppendArchivedOutput(archived, []protocol.ContentPart{{Type: "input_text", Text: "later"}}); err != nil {
				t.Fatal(err)
			}
			records, err := suffix.Records()
			if err != nil || len(records) != 1 {
				t.Fatalf("archived output records = %s, err=%v", records, err)
			}
			wantRecords, err := full.RecordsFrom(2)
			if err != nil {
				t.Fatal(err)
			}
			jsonassert.RequireEqual(t, records[0], wantRecords[0])

			reloaded := &Context{}
			if err := reloaded.SetRecordOffset(2); err != nil {
				t.Fatal(err)
			}
			var unknown *protocol.UnknownEffectError
			if err := reloaded.AppendRecords(records); !errors.As(err, &unknown) {
				t.Fatalf("unseeded output error = %v, want unknown effect", err)
			}
			if err := reloaded.SeedAnsweredCall(archived); err != nil {
				t.Fatal(err)
			}
			for _, record := range []json.RawMessage{tc.call, tc.wrong} {
				if err := reloaded.AppendRecords([]json.RawMessage{record}); !errors.As(err, &unknown) {
					t.Fatalf("invalid record %s error = %v, want unknown effect", record, err)
				}
			}
			if err := reloaded.AppendRecords(records); err != nil {
				t.Fatal(err)
			}
			if err := reloaded.CheckSettled(); err != nil {
				t.Fatal(err)
			}
			if _, err := reloaded.FindCall("old"); !errors.Is(err, protocol.ErrMissing) {
				t.Fatalf("FindCall exposed archived call, err=%v", err)
			}
			for _, dialect := range []Dialect{DialectLite, DialectStandard} {
				got, err := reloaded.ProjectRecords(0, dialect, tc.encoding)
				if err != nil || len(got) != 1 {
					t.Fatalf("%s archived projection = %s, err=%v", dialect, got, err)
				}
				want, err := full.ProjectRecords(2, dialect, tc.encoding)
				if err != nil {
					t.Fatal(err)
				}
				jsonassert.RequireEqual(t, got[0], want[0])
			}
			if err := reloaded.AppendArchivedOutput(archived, []protocol.ContentPart{{Type: "input_text", Text: "again"}}); err != nil {
				t.Fatal(err)
			}
			if err := reloaded.AppendRecords([]json.RawMessage{json.RawMessage(`{"type":"function_call","call_id":"new","name":"exec","arguments":"{}"}`)}); err != nil {
				t.Fatal(err)
			}
			all := slices.Collect(reloaded.CallsAfter(0))
			if len(all) != 1 || all[0].SourceRecord != 5 || all[0].CallID != "new" {
				t.Fatalf("retained calls = %+v, want new call at record 5", all)
			}
		})
	}
}
