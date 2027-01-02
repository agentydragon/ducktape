package providerrequest

import (
	"encoding/json"

	"github.com/agentydragon/ducktape/agentplane/sampler/internal/content"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/intentrecord"
	samplersettings "github.com/agentydragon/ducktape/agentplane/sampler/internal/settings"
	"github.com/agentydragon/ducktape/agentplane/sampler/protocol"
	"github.com/agentydragon/ducktape/agentplane/sampler/providers/anthropic"
	"github.com/agentydragon/ducktape/agentplane/sampler/providers/chatcompletions"
	"github.com/agentydragon/ducktape/agentplane/sampler/providers/responses"
	"github.com/agentydragon/ducktape/agentplane/sampler/samplerconfig"
	"google.golang.org/protobuf/proto"
)

// Native is one native API's request builder and stored-content codec. It composes the native
// package with sampler route settings; the native packages never see this interface.
type Native interface {
	NewContext() protocol.Context
	StoreRecord(content.ContentWriter, json.RawMessage) (content.ContentID, error)
	RestoreRecord(content.ContentReader, content.ContentID) (json.RawMessage, error)
	RestoreRequest(store content.ContentReader, profile content.ContentID, records []json.RawMessage) ([]byte, error)
	ProjectionKey(*samplerconfig.Model) ProjectionKey
	// ProjectRecords projects the locked native context from record start for the model's route.
	ProjectRecords(native protocol.Context, model *samplerconfig.Model, start int) ([]json.RawMessage, error)
	// Continuation reads, under the conversation lock, what this API's builder needs from the
	// active native context, as an immutable value.
	Continuation(active protocol.Context) (Continuation, error)
	FreezePolicy() FreezePolicy
	// SameRouteSettings reports whether two routes of this API have the same API-specific settings.
	SameRouteSettings(current, target *samplerconfig.Model) bool
	SupportsCompaction(*samplerconfig.Model) bool
	// EffortChangeable reports whether a Session on the route may change its reasoning effort.
	EffortChangeable(*samplerconfig.Model) bool
	Dispatch(config *samplerconfig.Model, compaction bool) Dispatch
	prepare(content.ReadWriter, Snapshot, Preparation) (Recipe, error)
}

// FreezePolicy says which earlier provider request a new request is frozen against.
type FreezePolicy struct {
	// SamplingOnly freezes against the previous sampling request, skipping compaction requests.
	SamplingOnly bool
	// FirstPrefix also freezes the previous request's first prefix entry (Snapshot.PreviousFirstID).
	FirstPrefix bool
}

// Dispatch is the durable HTTP shape of a provider request on a route.
type Dispatch struct {
	Path    string
	Headers map[string]string
	// CompactionSettings is set only for a compaction request on a route whose compaction the Sampler applies itself.
	CompactionSettings *intentrecord.CompactionSettings
}

type (
	responsesNative struct{}
	anthropicNative struct{}
	chatNative      struct{}
)

var natives = map[protocol.APIStyle]Native{
	protocol.APIStyleResponses:         responsesNative{},
	protocol.APIStyleAnthropicMessages: anthropicNative{},
	protocol.APIStyleChatCompletions:   chatNative{},
}

// For returns the native API implementation, or ErrInvalid for an unknown API.
func For(api protocol.APIStyle) (Native, error) {
	native, ok := natives[api]
	if !ok {
		return nil, protocol.ErrInvalid
	}
	return native, nil
}

func (responsesNative) NewContext() protocol.Context { return &responses.Context{} }
func (anthropicNative) NewContext() protocol.Context { return &anthropic.Context{} }
func (chatNative) NewContext() protocol.Context      { return &chatcompletions.Context{} }

func (responsesNative) StoreRecord(s content.ContentWriter, record json.RawMessage) (content.ContentID, error) {
	return responses.StoreRecord(s, record)
}

func (anthropicNative) StoreRecord(s content.ContentWriter, record json.RawMessage) (content.ContentID, error) {
	return anthropic.StoreRecord(s, record)
}

func (chatNative) StoreRecord(s content.ContentWriter, record json.RawMessage) (content.ContentID, error) {
	return chatcompletions.StoreRecord(s, record)
}

func (responsesNative) RestoreRecord(s content.ContentReader, id content.ContentID) (json.RawMessage, error) {
	return responses.RestoreRecord(s, id)
}

func (anthropicNative) RestoreRecord(s content.ContentReader, id content.ContentID) (json.RawMessage, error) {
	return anthropic.RestoreRecord(s, id)
}

func (chatNative) RestoreRecord(s content.ContentReader, id content.ContentID) (json.RawMessage, error) {
	return chatcompletions.RestoreRecord(s, id)
}

func (responsesNative) RestoreRequest(s content.ContentReader, profile content.ContentID, records []json.RawMessage) ([]byte, error) {
	return responses.RestoreRequest(s, profile, records)
}

func (anthropicNative) RestoreRequest(s content.ContentReader, profile content.ContentID, records []json.RawMessage) ([]byte, error) {
	return anthropic.RestoreRequest(s, profile, records)
}

func (chatNative) RestoreRequest(s content.ContentReader, profile content.ContentID, records []json.RawMessage) ([]byte, error) {
	return chatcompletions.RestoreRequest(s, profile, records)
}

func (responsesNative) ProjectionKey(config *samplerconfig.Model) ProjectionKey {
	return responsesProjectionVersion + ProjectionKey(samplersettings.Dialect(config)) + "/" + ProjectionKey(samplersettings.ExecEncoding(config))
}

func (anthropicNative) ProjectionKey(*samplerconfig.Model) ProjectionKey {
	return anthropicProjectionKey
}

func (chatNative) ProjectionKey(config *samplerconfig.Model) ProjectionKey {
	if config.GetChatToolResultImages() {
		return chatProjectionKey + "/tool_result_images"
	}
	return chatProjectionKey
}

func (responsesNative) ProjectRecords(native protocol.Context, config *samplerconfig.Model, start int) ([]json.RawMessage, error) {
	source, ok := native.(*responses.Context)
	if !ok {
		return nil, protocol.ErrInvalid
	}
	return source.ProjectRecords(start, samplersettings.Dialect(config), samplersettings.ExecEncoding(config))
}

func (anthropicNative) ProjectRecords(native protocol.Context, _ *samplerconfig.Model, start int) ([]json.RawMessage, error) {
	source, ok := native.(*anthropic.Context)
	if !ok {
		return nil, protocol.ErrInvalid
	}
	return source.ProjectRecords(start)
}

func (chatNative) ProjectRecords(native protocol.Context, config *samplerconfig.Model, start int) ([]json.RawMessage, error) {
	source, ok := native.(*chatcompletions.Context)
	if !ok {
		return nil, protocol.ErrInvalid
	}
	return source.ProjectRecords(start, config.GetChatToolResultImages())
}

func (responsesNative) Continuation(protocol.Context) (Continuation, error) { return nil, nil }
func (chatNative) Continuation(protocol.Context) (Continuation, error)      { return nil, nil }

// Sampling and compaction both reference the latest response in the active context. The transcript
// lacks compaction responses, so after a compaction it would skip the immediately previous response.
func (anthropicNative) Continuation(active protocol.Context) (Continuation, error) {
	source, ok := active.(*anthropic.Context)
	if !ok {
		return nil, protocol.ErrInvalid
	}
	return anthropicContinuation{previousID: anthropic.PreviousMessageID(source)}, nil
}

func (responsesNative) FreezePolicy() FreezePolicy { return FreezePolicy{FirstPrefix: true} }
func (anthropicNative) FreezePolicy() FreezePolicy { return FreezePolicy{} }

// Chat Completions keeps its system message from the previous sampling request; a compaction
// request appends its own instruction.
func (chatNative) FreezePolicy() FreezePolicy {
	return FreezePolicy{SamplingOnly: true, FirstPrefix: true}
}

func (responsesNative) Dispatch(config *samplerconfig.Model, compaction bool) Dispatch {
	return Dispatch{Path: "/v1/responses", Headers: responses.Headers(samplersettings.Dialect(config), compaction)}
}

func (anthropicNative) Dispatch(config *samplerconfig.Model, compaction bool) Dispatch {
	dispatch := Dispatch{Path: "/v1/messages", Headers: anthropic.Headers(config.GetAnthropicMessages())}
	if messages := config.GetAnthropicMessages(); compaction && messages.GetCompaction() != nil {
		dispatch.CompactionSettings = &intentrecord.CompactionSettings{Api: &intentrecord.CompactionSettings_AnthropicMessages{
			AnthropicMessages: &intentrecord.AnthropicCompactionSettings{
				KeepRecentTurns: messages.GetCompaction().GetKeepRecentTurns(), PerMessageEffort: messages.GetPerMessageEffort(),
			},
		}}
	}
	return dispatch
}

var chatRoles = map[samplerconfig.ChatRole]intentrecord.ChatRole{
	samplerconfig.ChatRole_CHAT_ROLE_ASSISTANT: intentrecord.ChatRole_CHAT_ROLE_ASSISTANT,
	samplerconfig.ChatRole_CHAT_ROLE_USER:      intentrecord.ChatRole_CHAT_ROLE_USER,
}

func (chatNative) Dispatch(config *samplerconfig.Model, compaction bool) Dispatch {
	dispatch := Dispatch{Path: chatcompletions.Path, Headers: chatcompletions.Headers()}
	if settings := config.GetChatCompaction(); compaction && settings != nil {
		dispatch.CompactionSettings = &intentrecord.CompactionSettings{Api: &intentrecord.CompactionSettings_ChatCompletions{
			ChatCompletions: &intentrecord.ChatCompactionSettings{
				KeepRecentTokens: settings.GetKeepRecentTokens(), ReplacementRole: chatRoles[settings.GetReplacement().GetMessageRole()],
				ReplacementTemplate: settings.GetReplacement().GetTemplate(),
			},
		}}
	}
	return dispatch
}

// Chat Completions sampling settings don't change what the retained context means.
// `store` and `continuation` change how requests are sent, not what the retained context means.
func (responsesNative) SameRouteSettings(current, target *samplerconfig.Model) bool {
	return samplersettings.Dialect(current) == samplersettings.Dialect(target)
}

// `message_threads` changes how requests are sent, not what the retained context means.
func (anthropicNative) SameRouteSettings(current, target *samplerconfig.Model) bool {
	return samplersettings.SameEffect(withoutThreads(current.GetAnthropicMessages()), withoutThreads(target.GetAnthropicMessages()))
}

func withoutThreads(config *samplerconfig.AnthropicMessages) *samplerconfig.AnthropicMessages {
	if config == nil {
		return nil
	}
	config = proto.CloneOf(config)
	config.MessageThreads = nil
	return config
}

func (chatNative) SameRouteSettings(current, target *samplerconfig.Model) bool {
	return samplersettings.SameEffect(current.GetChatCompaction(), target.GetChatCompaction())
}

func (responsesNative) SupportsCompaction(config *samplerconfig.Model) bool {
	return samplersettings.Dialect(config) == responses.DialectLite
}

func (anthropicNative) SupportsCompaction(config *samplerconfig.Model) bool {
	return config.GetAnthropicMessages().GetCompaction() != nil
}

func (chatNative) SupportsCompaction(config *samplerconfig.Model) bool {
	return config.GetChatCompaction() != nil
}

func (responsesNative) EffortChangeable(*samplerconfig.Model) bool { return true }
func (chatNative) EffortChangeable(*samplerconfig.Model) bool      { return true }

// Anthropic effort is fixed per request profile unless effort changes are appended as messages.
func (anthropicNative) EffortChangeable(config *samplerconfig.Model) bool {
	return config.GetAnthropicMessages().GetPerMessageEffort()
}

// Compatible reports whether a session on current can continue on target. Cross-model switches also require a
// settled session at admission.
func Compatible(current, target *samplerconfig.Model, sameContextGroup bool) bool {
	if current.GetConnection() != target.GetConnection() || current.GetApi() != target.GetApi() || samplersettings.ExecEncoding(current) != samplersettings.ExecEncoding(target) {
		return false
	}
	if current.GetProviderModel() != target.GetProviderModel() && !sameContextGroup {
		return false
	}
	native, err := For(samplersettings.API(current))
	if err != nil {
		return false
	}
	return native.SameRouteSettings(current, target)
}

// SupportsCompaction reports whether the route can compact its context.
func SupportsCompaction(config *samplerconfig.Model) bool {
	native, err := For(samplersettings.API(config))
	return err == nil && native.SupportsCompaction(config)
}
