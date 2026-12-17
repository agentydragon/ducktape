package providerrequest

import (
	"encoding/json"

	"github.com/agentydragon/ducktape/agentplane/sampler/internal/content"
	samplersettings "github.com/agentydragon/ducktape/agentplane/sampler/internal/settings"
	"github.com/agentydragon/ducktape/agentplane/sampler/protocol"
	"github.com/agentydragon/ducktape/agentplane/sampler/providers/anthropic"
	"github.com/agentydragon/ducktape/agentplane/sampler/providers/chatcompletions"
	"github.com/agentydragon/ducktape/agentplane/sampler/providers/responses"
	"github.com/agentydragon/ducktape/agentplane/sampler/samplerconfig"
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
	prepare(content.ReadWriter, Snapshot, Preparation) (Recipe, error)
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

func (chatNative) ProjectionKey(*samplerconfig.Model) ProjectionKey { return chatProjectionKey }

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

func (chatNative) ProjectRecords(native protocol.Context, _ *samplerconfig.Model, start int) ([]json.RawMessage, error) {
	source, ok := native.(*chatcompletions.Context)
	if !ok {
		return nil, protocol.ErrInvalid
	}
	return source.ProjectRecords(start)
}
