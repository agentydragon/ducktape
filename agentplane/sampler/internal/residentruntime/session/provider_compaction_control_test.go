package session

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/sessionconfig"

	"github.com/agentydragon/ducktape/agentplane/sampler/internal/sessionstore"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/storetest"

	sessionpb "github.com/agentydragon/ducktape/agentplane/proto/session"
	samplerpb "github.com/agentydragon/ducktape/agentplane/sampler/api/samplerpb"
	samplersettings "github.com/agentydragon/ducktape/agentplane/sampler/internal/settings"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/testsupport"
	"github.com/agentydragon/ducktape/agentplane/sampler/protocol"
	"github.com/agentydragon/ducktape/agentplane/sampler/samplerconfig"
	"github.com/google/uuid"
	"google.golang.org/protobuf/proto"
)

func TestCompactionRecoveryRejectsChangedPolicy(t *testing.T) {
	for _, field := range []string{"keep_recent_turns", "per_message_effort", "keep_recent_tokens", "replacement_role", "replacement_template"} {
		t.Run(field, func(t *testing.T) {
			store := storetest.New(t, integrationDatabase)
			api, effort := protocol.APIStyleAnthropicMessages, "high"
			if field == "keep_recent_tokens" || field == "replacement_role" || field == "replacement_template" {
				api, effort = protocol.APIStyleChatCompletions, ""
			}
			session, err := storetest.CreateSession(t, store, &sessionconfig.Configuration{
				SessionId: uuid.NewString(),
				Spec:      &sessionpb.SessionSpec{Cwd: "/fixture", Model: "fixture-model", ReasoningEffort: effort},
			},
				peertls.SessionsURI, api)
			if err != nil {
				t.Fatal(err)
			}
			owner, err := store.Claim(t.Context(), session.ConversationID, time.Minute)
			if err != nil {
				t.Fatal(err)
			}
			if err := store.AppendInput(t.Context(), owner, strings.Repeat("original conversation ", 64)); err != nil {
				t.Fatal(err)
			}
			if api == protocol.APIStyleChatCompletions {
				if err := store.AppendInput(t.Context(), owner, "retained turn"); err != nil {
					t.Fatal(err)
				}
			}
			admitProviderCommand(t, store, owner, session.ID, "compaction-control", true)
			config := testsupport.AnthropicTestConfig()
			config.AnthropicMessages.Compaction = &samplerconfig.AnthropicCompaction{MaxTokens: proto.Int32(1000)}
			connection := &samplerconfig.Connection{
				BaseUrl: proto.String("https://provider.example.invalid"),
				Auth:    testsupport.AnthropicAPIKeyAuth("fixture-key"),
			}
			if api == protocol.APIStyleChatCompletions {
				config = &samplerconfig.Model{
					Api: proto.String(string(api)), ProviderModel: proto.String("fixture-model"), Connection: proto.String("chat"), ExecToolEncoding: samplerconfig.ExecEncoding_EXEC_ENCODING_JSON.Enum(),
					ChatCompaction: &samplerconfig.ChatCompaction{
						MaxTokens: proto.Int32(1000), KeepRecentTokens: proto.Int32(32), SummaryPromptTemplate: proto.String("Write a handoff."),
						Replacement: &samplerconfig.ChatCompactionReplacement{MessageRole: samplerconfig.ChatRole_CHAT_ROLE_USER.Enum(), Template: proto.String("Handoff: {{.Summary}}")},
					},
				}
				connection.Auth = testsupport.BearerAuth("fixture-key")
			}
			conversation, err := store.Read(t.Context(), owner)
			if err != nil {
				t.Fatal(err)
			}
			adapter, err := adapterFor(config)
			if err != nil {
				t.Fatal(err)
			}
			plan, err := adapter.PrepareCompaction(conversation, session, protocol.SessionAttribution{}, storetest.Settings().Tools())
			if err != nil {
				t.Fatal(err)
			}
			request := sessionstore.ProviderRequestIntent(sessionstore.PendingIntentCompaction, connection, config)
			intentID, _, err := store.BeginCompaction(t.Context(), owner, request, conversation.Context(), plan.Preparation, *storetest.AttemptPolicy())
			if err != nil {
				t.Fatal(err)
			}
			if err := store.AbandonProviderAttempt(t.Context(), owner, intentID, sessionstore.ProviderAttemptFailure{
				Class: sessionstore.ProviderAttemptTransient, Reason: "upstream unavailable",
			}); err != nil {
				t.Fatal(err)
			}
			if _, err := store.DB().ExecContext(t.Context(), `UPDATE sampler_provider_attempt SET retry_not_before=clock_timestamp()-interval '1 second' WHERE intent_id=$1`, intentID); err != nil {
				t.Fatal(err)
			}
			// The committed request already holds the original policy; the clone is the reconfigured route.
			config = proto.Clone(config).(*samplerconfig.Model)
			switch field {
			case "keep_recent_turns":
				config.AnthropicMessages.Compaction.KeepRecentTurns = proto.Int32(1)
			case "per_message_effort":
				config.AnthropicMessages.PerMessageEffort = proto.Bool(false)
			case "keep_recent_tokens":
				config.ChatCompaction.KeepRecentTokens = proto.Int32(64)
			case "replacement_role":
				config.ChatCompaction.Replacement.MessageRole = samplerconfig.ChatRole_CHAT_ROLE_ASSISTANT.Enum()
			case "replacement_template":
				config.ChatCompaction.Replacement.Template = proto.String("<checkpoint>{{.Summary}}</checkpoint>")
			}
			runtime := &Driver{store: store, settings: samplersettings.Settings{Settings: testsupport.WithRequiredLimits(&samplerconfig.Settings{
				Models:      map[string]*samplerconfig.Model{session.Model: config},
				Connections: map[string]*samplerconfig.Connection{config.GetConnection(): connection},
			})}}
			state, err := store.ProviderAdvanceState(t.Context(), owner, session.ID)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := runtime.providerFrontier(t.Context(), owner, session, state); !errors.Is(err, errProviderCommandFailed) {
				t.Fatalf("changed compaction policy was allowed to consume a frozen request: %v", err)
			}
			command, err := store.GetCommand(t.Context(), session.ID, "compaction-control")
			if err != nil || command.Outcome != samplerpb.CommandOutcome_COMMAND_OUTCOME_FAILED ||
				!strings.Contains(command.FailureReason, "changed during recovery") {
				t.Fatalf("command=%v err=%v", command, err)
			}
			got, err := store.GetSession(t.Context(), session.ID, "")
			if err != nil || got.Blocked || got.ActiveCommand != nil {
				t.Fatalf("changed policy stranded the Session: %+v err=%v", got, err)
			}
		})
	}
}
