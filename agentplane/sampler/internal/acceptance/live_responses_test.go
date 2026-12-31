package acceptance

// A real model on a Responses route, through LiteLLM. Run it explicitly; live_responses_test carries the
// OPENAI_API_KEY secret:
//
//	bbr test //agentplane/sampler/internal/acceptance:live_responses_test --config=live-openai --test_tag_filters=live_openai_api
//
// OPENAI_MODEL serves the full-context route. OPENAI_API_MODEL (default "openai/oai-responses/gpt-6-luna") serves the
// continued route and must be a route whose provider keeps responses: an OpenAI API route, since ChatGPT
// subscription routes refuse `store`.

import (
	"cmp"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	eventpb "github.com/agentydragon/ducktape/agentplane/proto/event"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/testsupport"
	"github.com/agentydragon/ducktape/agentplane/sampler/samplerconfig"
	"google.golang.org/protobuf/proto"
)

// A live turn samples the model several times and runs a nested command.
const responsesTurnBound = 270 * time.Second

func TestLiveResponsesAgentRunsANestedCommandAndContinues(t *testing.T) {
	for _, route := range []struct {
		name  string
		model string
		// continuation is whether the route continues the previous stored response instead of resending it.
		continuation bool
		encoding     samplerconfig.ExecEncoding
	}{
		{name: "full", model: os.Getenv("OPENAI_MODEL"), encoding: samplerconfig.ExecEncoding_EXEC_ENCODING_FREEFORM},
		{
			name: "stored", model: cmp.Or(os.Getenv("OPENAI_API_MODEL"), "openai/oai-responses/gpt-6-luna"),
			continuation: true, encoding: samplerconfig.ExecEncoding_EXEC_ENCODING_JSON,
		},
	} {
		t.Run(route.name, func(t *testing.T) {
			if route.model == "" {
				t.Fatal("OPENAI_MODEL is unset; run this through its live target")
			}
			credential := requiredEnv(t, "OPENAI_API_KEY")
			baseURL := strings.TrimSuffix(strings.TrimRight(requiredEnv(t, "OPENAI_BASE_URL"), "/"), "/v1")
			responses := &samplerconfig.Responses{ApiDialect: samplerconfig.ResponsesDialect_RESPONSES_DIALECT_LITE.Enum()}
			if route.continuation {
				responses.Store = proto.Bool(true)
				responses.Continuation = samplerconfig.ResponsesContinuation_RESPONSES_CONTINUATION_PREVIOUS_RESPONSE.Enum()
			}
			h := newHarness(t, func(config *samplerconfig.Settings) {
				config.Connections["provider"] = &samplerconfig.Connection{BaseUrl: proto.String(baseURL), Auth: testsupport.BearerAuth(credential)}
				config.Models[route.model] = &samplerconfig.Model{
					Connection: proto.String("provider"), ProviderModel: proto.String(route.model), Api: proto.String("responses"),
					ReasoningEfforts: []string{"low"}, Responses: responses, ExecToolEncoding: route.encoding.Enum(),
				}
			})
			sessionID := h.liveSession(t, route.model, "low")
			token := "sampler-live-" + randomHex()
			first := h.submitTurn(t, sessionID, "first",
				"Use exec_command to run the shell command `echo "+token+"`, then tell me exactly what it printed.", responsesTurnBound)
			second := h.submitTurn(t, sessionID, "second",
				"What exact token did the command print? Answer with only the token.", responsesTurnBound)

			h.requireCommandPrinted(t, sessionID, token)
			// The model's own answers: the first reports the command output, the second recalls it from the continued
			// conversation (encrypted reasoning, `reasoning.context=all_turns`).
			requireSaid(t, first, token)
			requireSaid(t, second, token)

			intents := h.providerIntents(t, sessionID)
			calls := h.samplingCalls(t, sessionID, intents)
			if !route.continuation {
				if got := continued(calls); !slices.EqualFunc(got, make([][]string, len(calls)), slices.Equal) {
					t.Fatalf("calls continued %q without continuation", got)
				}
				return
			}
			responseIDs := map[string]string{}
			for _, intent := range intentsOfKind(intents, eventpb.ExecutionProgress_KIND_SAMPLING) {
				var response struct {
					ID string `json:"id"`
				}
				decode(t, intent.result.GetResponses().GetResponse(), &response)
				responseIDs[intent.id] = response.ID
			}
			var chain []string
			for _, call := range calls {
				chain = append(chain, responseIDs[call.intentID])
			}
			requireChain(t, calls, chain)
		})
	}
}
