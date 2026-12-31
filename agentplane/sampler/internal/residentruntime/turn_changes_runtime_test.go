package residentruntime

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"

	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	commandpb "github.com/agentydragon/ducktape/agentplane/proto/command"
	samplerpb "github.com/agentydragon/ducktape/agentplane/sampler/api/samplerpb"
	samplersettings "github.com/agentydragon/ducktape/agentplane/sampler/internal/settings"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/storetest"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/testsupport"
	"github.com/agentydragon/ducktape/agentplane/sampler/protocol"
	"github.com/agentydragon/ducktape/agentplane/sampler/providers/responses"
	"github.com/agentydragon/ducktape/agentplane/sampler/testing/wiretest"
	"google.golang.org/protobuf/proto"
)

func changeModel(id, model string) *commandpb.Command {
	return &commandpb.Command{CommandId: id, Operation: &commandpb.Command_ChangeModel{ChangeModel: &commandpb.ChangeModel{Model: model}}}
}

func changeEffort(id, effort string) *commandpb.Command {
	return &commandpb.Command{CommandId: id, Operation: &commandpb.Command_ChangeReasoningEffort{ChangeReasoningEffort: &commandpb.ChangeReasoningEffort{Effort: effort}}}
}

// heldFirst holds the first provider request until release closes, then answers it with first.
func heldFirst(release <-chan struct{}, first func(http.ResponseWriter) error, rest func(http.ResponseWriter, int32) error) func(context.Context, http.ResponseWriter, int32) error {
	return func(ctx context.Context, w http.ResponseWriter, number int32) error {
		if number != 1 {
			return rest(w, number)
		}
		select {
		case <-release:
			return first(w)
		case <-ctx.Done():
			return nil
		}
	}
}

// assertOneTurnAndApplied checks that every command applied and the changes joined the input's turn.
func (f *turnFixture) assertOneTurnAndApplied(t *testing.T, turnID string, commandIDs ...string) {
	t.Helper()
	waitProviderCommandOutcome(t, f.store, f.session.ID, turnID, samplerpb.CommandOutcome_COMMAND_OUTCOME_APPLIED)
	for _, id := range commandIDs {
		if command, err := f.store.GetCommand(t.Context(), f.session.ID, id); err != nil || command.Outcome != samplerpb.CommandOutcome_COMMAND_OUTCOME_APPLIED {
			t.Fatalf("command %s=%+v err=%v, want applied", id, command, err)
		}
	}
	var started []string
	for _, event := range f.events(t) {
		if turn := event.GetTurnStarted(); turn != nil {
			started = append(started, turn.GetTurnId())
		}
	}
	if len(started) != 1 || started[0] != turnID {
		t.Fatalf("turns started=%v, want only %s", started, turnID)
	}
}

// Changes admitted while a step samples wait for its tool result, then the turn's next step uses them.
func TestRuntimeAppliesModelAndEffortChangedDuringAStepAtItsNextStep(t *testing.T) {
	store := storetest.New(t, integrationDatabase)
	session := storetest.OpenSession(t, store)
	const turnID, callID = "turn-with-changes", "changes-call"
	release := make(chan struct{})
	f := startTurnFixture(t, store, session, func(settings *samplersettings.Settings) {
		replacement := proto.CloneOf(settings.Models["fixture-model"])
		replacement.ProviderModel = proto.String("fixture-model-2")
		settings.Models["fixture-model-2"] = replacement
	}, heldFirst(release, func(w http.ResponseWriter) error {
		return writeCompactionFixtureToolCall(w, responses.Item{Type: responses.ItemCustomToolCall, ID: "changes-item", CallID: callID, Name: "exec", Input: "text(42)"}, 12)
	}, func(w http.ResponseWriter, number int32) error {
		return writeSamplingSuccess(w, fmt.Sprintf("changes-response-%d", number), "done")
	}))
	storetest.AdmitInput(t, store, session.ID, turnID, "use the tool")
	f.runtime.Wake(session.ID)
	type request struct {
		Model     string `json:"model"`
		Reasoning *struct {
			Effort string `json:"effort"`
		} `json:"reasoning"`
		Input []json.RawMessage `json:"input"`
	}
	first := decodeProviderRequest[request](t, f.next(t))
	f.admit(t, changeModel("model", "fixture-model-2"))
	f.admit(t, changeEffort("effort", "high"))
	close(release)
	f.finishCell(t, "42")
	second := decodeProviderRequest[request](t, f.next(t))

	if first.Model != "fixture-model" || first.Reasoning.Effort != "" {
		t.Fatalf("first step model=%q effort=%q, want the Session's own", first.Model, first.Reasoning.Effort)
	}
	if second.Model != "fixture-model-2" || second.Reasoning.Effort != "high" {
		t.Fatalf("next step model=%q effort=%q, want the changed ones", second.Model, second.Reasoning.Effort)
	}
	var output struct {
		Type   responses.ItemType `json:"type"`
		CallID string             `json:"call_id"`
		Output json.RawMessage    `json:"output"`
	}
	if err := json.Unmarshal(second.Input[len(second.Input)-1], &output); err != nil {
		t.Fatal(err)
	}
	if output.Type != responses.ItemCustomToolOutput || output.CallID != callID || !strings.Contains(string(output.Output), "42") {
		t.Fatalf("next step ends with %s, want the call's output", second.Input[len(second.Input)-1])
	}
	f.assertOneTurnAndApplied(t, turnID, "model", "effort")
}

// A per-message-effort Anthropic route keeps the launch effort in output_config and appends the changed
// effort as a control message after the tool result, so the signed prefix stays unchanged.
func TestRuntimeAppliesAnthropicEffortChangedDuringAStepAsAControlMessage(t *testing.T) {
	store := storetest.New(t, integrationDatabase)
	configuration := testsupport.SessionConfig("")
	configuration.Spec.ReasoningEffort = "low"
	session, err := storetest.CreateSession(t, store, configuration, peertls.SessionsURI, protocol.APIStyleAnthropicMessages)
	if err != nil {
		t.Fatal(err)
	}
	const turnID = "anthropic-turn-with-effort"
	release := make(chan struct{})
	f := startTurnFixture(t, store, session, func(settings *samplersettings.Settings) {
		settings.Connections["provider"].Auth = testsupport.AnthropicAPIKeyAuth("fixture-credential")
		route := testsupport.AnthropicTestConfig()
		route.Connection = proto.String("provider")
		settings.Models["fixture-model"] = route
	}, heldFirst(release, func(w http.ResponseWriter) error {
		w.Header().Set("Content-Type", "text/event-stream")
		_, err := io.WriteString(w, wiretest.SSEEventStream(
			`{"type":"message_start","message":{"id":"msg_tool","type":"message","role":"assistant","model":"claude-test","content":[],"usage":{"input_tokens":1}}}`,
			`{"type":"content_block_start","index":0,"content_block":{"type":"tool_use","id":"call_tool","name":"exec","input":{}}}`,
			`{"type":"content_block_delta","index":0,"delta":{"type":"input_json_delta","partial_json":"{\"code\":\"text(42)\"}"}}`,
			`{"type":"content_block_stop","index":0}`,
			`{"type":"message_delta","delta":{"stop_reason":"tool_use","stop_sequence":null},"usage":{"output_tokens":4}}`,
			`{"type":"message_stop"}`,
		))
		return err
	}, func(w http.ResponseWriter, number int32) error {
		return writeAnthropicSuccess(w, fmt.Sprintf("msg_done_%d", number), "done")
	}))
	storetest.AdmitInput(t, store, session.ID, turnID, "use the tool")
	f.runtime.Wake(session.ID)
	f.next(t)
	f.admit(t, changeEffort("raise", "high"))
	close(release)
	f.finishCell(t, "42")
	next := decodeProviderRequest[struct {
		OutputConfig json.RawMessage   `json:"output_config"`
		Messages     []json.RawMessage `json:"messages"`
	}](t, f.next(t))

	if string(next.OutputConfig) != `{"effort":"low"}` || len(next.Messages) < 2 {
		t.Fatalf("next step output_config=%s messages=%s, want the launch effort", next.OutputConfig, next.Messages)
	}
	result, control := string(next.Messages[len(next.Messages)-2]), string(next.Messages[len(next.Messages)-1])
	if !strings.Contains(result, `"tool_use_id":"call_tool"`) || !strings.Contains(result, "42") {
		t.Fatalf("next step's tool result=%s", result)
	}
	if control != `{"content":[],"output_config":{"effort":"high"},"role":"system"}` {
		t.Fatalf("next step's control message=%s, want the changed effort", control)
	}
	f.assertOneTurnAndApplied(t, turnID, "raise")
}
