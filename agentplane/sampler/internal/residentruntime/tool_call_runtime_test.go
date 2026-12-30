package residentruntime

import (
	"encoding/json"
	"net/http"
	"testing"
	"time"

	samplerpb "github.com/agentydragon/ducktape/agentplane/sampler/api/samplerpb"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/storetest"
	"github.com/agentydragon/ducktape/agentplane/sampler/protocol"
	"github.com/agentydragon/ducktape/agentplane/sampler/providers/responses"
	"github.com/agentydragon/ducktape/agentplane/sampler/samplerconfig"
)

// A JSON-exec route declares only `exec`; `wait` is a tool of freeform routes alone.
func TestRuntimeAnswersUnsupportedJSONFunctionCallAndContinues(t *testing.T) {
	for _, dialect := range []samplerconfig.ResponsesDialect{
		samplerconfig.ResponsesDialect_RESPONSES_DIALECT_LITE, samplerconfig.ResponsesDialect_RESPONSES_DIALECT_STANDARD,
	} {
		for _, name := range []string{"missing_function", "wait"} {
			t.Run(dialect.String()+"/"+name, func(t *testing.T) {
				store := storetest.New(t, integrationDatabase)
				session := storetest.OpenSession(t, store)
				const commandID, callID = "unsupported-function-command", "unsupported-function-call"
				provider := newMockProviderServer(t, 2, func(w http.ResponseWriter, _ *http.Request, request recordedProviderRequest) {
					var err error
					if request.Number == 1 {
						err = writeCompactionFixtureToolCall(w, responses.Item{
							Type: responses.ItemFunctionCall, ID: "unsupported-function-item", CallID: callID, Name: name, Arguments: "{}",
						}, 12)
					} else {
						err = writeSamplingSuccess(w, "after-unsupported-function", "continued")
					}
					if err != nil {
						t.Errorf("write provider response %d: %v", request.Number, err)
					}
				})
				settings := providerSamplingSettings(provider.URL, 1)
				model := settings.Models["fixture-model"]
				model.Responses.ApiDialect = dialect.Enum()
				model.ExecToolEncoding = samplerconfig.ExecEncoding_EXEC_ENCODING_JSON.Enum()
				runtime, _ := startProviderSamplingRuntime(t, store, settings)
				storetest.AdmitInput(t, store, session.ID, commandID, "continue after an unsupported function")
				runtime.Wake(session.ID)

				receiveProviderRequest(t, provider)
				next := decodeProviderRequest[struct {
					Input []json.RawMessage `json:"input"`
				}](t, receiveRecordedProviderRequestWithin(t, provider, 10*time.Second))
				if got, want := functionCallOutputText(t, next.Input, callID, dialect), "unsupported call: "+name; got != want {
					t.Fatalf("function_call_output for %q = %q, want %q", callID, got, want)
				}
				waitProviderCommandOutcome(t, store, session.ID, commandID, samplerpb.CommandOutcome_COMMAND_OUTCOME_APPLIED)
				state, err := store.GetSession(t.Context(), session.ID, "")
				if err != nil || state.Blocked {
					t.Fatalf("unsupported function call blocked the Session: state=%+v err=%v", state, err)
				}

				entries, err := store.Events(t.Context(), session.ID, 0, 1024)
				if err != nil {
					t.Fatal(err)
				}
				completions := 0
				for _, entry := range entries {
					completed := entry.GetEvent().GetItemCompleted()
					if completed.GetItemId() != callID {
						continue
					}
					completions++
					if completed.GetTool() == nil || completed.GetTool().GetSucceeded() {
						t.Fatalf("completion for %q = %v, want a failed tool result", callID, completed)
					}
				}
				if completions != 1 {
					t.Fatalf("got %d completions for %q, want one", completions, callID)
				}
			})
		}
	}
}

// functionCallOutputText reads the text of callID's function_call_output in a Responses request's input.
func functionCallOutputText(t *testing.T, input []json.RawMessage, callID string, dialect samplerconfig.ResponsesDialect) string {
	t.Helper()
	for _, raw := range input {
		var item struct {
			Type   responses.ItemType `json:"type"`
			CallID string             `json:"call_id"`
			Output json.RawMessage    `json:"output"`
		}
		if err := json.Unmarshal(raw, &item); err != nil {
			t.Fatal(err)
		}
		if item.Type != responses.ItemFunctionOutput || item.CallID != callID {
			continue
		}
		// Standard sends text-only output as one string; Lite keeps the content parts.
		if dialect == samplerconfig.ResponsesDialect_RESPONSES_DIALECT_STANDARD {
			var text string
			if err := json.Unmarshal(item.Output, &text); err != nil {
				t.Fatalf("standard output %s: %v", item.Output, err)
			}
			return text
		}
		var parts []protocol.ContentPart
		if err := json.Unmarshal(item.Output, &parts); err != nil || len(parts) != 1 || parts[0].Type != "input_text" {
			t.Fatalf("lite output %s: parts=%+v err=%v, want one input_text part", item.Output, parts, err)
		}
		return parts[0].Text
	}
	t.Fatalf("provider request input has no function_call_output for %q", callID)
	return ""
}
