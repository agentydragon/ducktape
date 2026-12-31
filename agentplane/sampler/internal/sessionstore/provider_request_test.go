package sessionstore

import (
	"encoding/json"
	"testing"

	"github.com/agentydragon/ducktape/agentplane/sampler/internal/testsupport"
	"github.com/agentydragon/ducktape/agentplane/sampler/samplerconfig"
	"google.golang.org/protobuf/proto"
)

// A compaction request that the previous release recorded as JSON keeps the settings that recovery compares with
// its route.
func TestCompactionRequestRecordedAsJSONKeepsItsRouteSettings(t *testing.T) {
	anthropic := testsupport.AnthropicTestConfig()
	anthropic.AnthropicMessages.Compaction = &samplerconfig.AnthropicCompaction{MaxTokens: proto.Int32(1000), KeepRecentTurns: proto.Int32(2)}
	chat := &samplerconfig.Model{
		Api: proto.String("chat_completions"), ProviderModel: proto.String("fixture-model"), Connection: proto.String("chat"),
		ExecToolEncoding: samplerconfig.ExecEncoding_EXEC_ENCODING_JSON.Enum(),
		ChatCompaction: &samplerconfig.ChatCompaction{
			MaxTokens: proto.Int32(1000), KeepRecentTokens: proto.Int32(32), SummaryPromptTemplate: proto.String("Write a handoff."),
			Replacement: &samplerconfig.ChatCompactionReplacement{MessageRole: samplerconfig.ChatRole_CHAT_ROLE_USER.Enum(), Template: proto.String("Handoff: {{.Summary}}")},
		},
	}
	// Routes once left message_role unset, and their recipes named no replacement role.
	unsetRole := proto.CloneOf(chat)
	unsetRole.ChatCompaction.Replacement.MessageRole = nil
	for name, test := range map[string]struct {
		config  *samplerconfig.Model
		control map[string]any
	}{
		"anthropic_messages": {config: anthropic, control: map[string]any{"keep_recent_turns": 2, "per_message_effort": true}},
		"chat_completions": {config: chat, control: map[string]any{
			"keep_recent_turns": 0, "keep_recent_tokens": 32, "chat_user_messages_only": true, "per_message_effort": false,
			"replacement_role": "user", "replacement_template": "Handoff: {{.Summary}}",
		}},
		"chat_completions without a replacement role": {config: unsetRole, control: map[string]any{
			"keep_recent_turns": 0, "keep_recent_tokens": 32, "chat_user_messages_only": true, "per_message_effort": false,
			"replacement_template": "Handoff: {{.Summary}}",
		}},
	} {
		t.Run(name, func(t *testing.T) {
			connection := &samplerconfig.Connection{BaseUrl: proto.String("https://provider.example.invalid")}
			route := ProviderRequestIntent(PendingIntentCompaction, connection, test.config)
			legacy, err := json.Marshal(route)
			if err != nil {
				t.Fatal(err)
			}
			var fields map[string]any
			if err := json.Unmarshal(legacy, &fields); err != nil {
				t.Fatal(err)
			}
			fields["compaction_control"] = test.control
			if legacy, err = json.Marshal(fields); err != nil {
				t.Fatal(err)
			}
			decoded, err := decodeProviderIntentRequest(PendingIntentCompaction, legacy, nil)
			if err != nil {
				t.Fatal(err)
			}
			if !proto.Equal(decoded.CompactionSettings, route.CompactionSettings) || route.CompactionSettings == nil {
				t.Fatalf("JSON compaction settings %v, route has %v", decoded.CompactionSettings, route.CompactionSettings)
			}
		})
	}
}
