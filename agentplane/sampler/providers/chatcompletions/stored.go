package chatcompletions

import (
	"encoding/json"

	"github.com/agentydragon/ducktape/agentplane/sampler/internal/content"
	"github.com/agentydragon/ducktape/agentplane/sampler/protocol"
	"github.com/agentydragon/ducktape/agentplane/sampler/samplerconfig"
)

const (
	messageKind content.ContentKind = "chat_completions_message"
	profileKind content.ContentKind = "chat_completions_request"
)

type requestProfile struct {
	Model           string `json:"model"`
	ReasoningEffort string `json:"reasoning_effort,omitempty"`
	SamplingConfig
	Tools         []tool         `json:"tools,omitempty"`
	Stream        bool           `json:"stream"`
	ToolChoice    string         `json:"tool_choice,omitempty"`
	MaxTokens     int            `json:"max_tokens,omitempty"`
	StreamOptions *streamOptions `json:"stream_options,omitempty"`
}

type streamOptions struct {
	IncludeUsage bool `json:"include_usage"`
}

type tool struct {
	Type     string         `json:"type"`
	Function toolDefinition `json:"function"`
}

type toolDefinition struct {
	Name        string          `json:"name"`
	Description string          `json:"description"`
	Parameters  json.RawMessage `json:"parameters"`
}

// PrepareRequest stores the reusable request options and the system-message prefix.
func PrepareRequest(store content.ContentWriter, model, effort string, sampling SamplingConfig, instructions *string, surface protocol.ToolSurface) (content.ContentID, content.ContentID, error) {
	if !json.Valid(surface.Parameters) {
		return "", "", protocol.ErrInvalid
	}
	system := protocol.BaseInstructions
	if instructions != nil && *instructions != "" {
		system += "\n\n" + *instructions
	}
	profileID, err := content.PutJSON(store, profileKind, requestProfile{
		Model: model, ReasoningEffort: effort, SamplingConfig: sampling,
		Stream: true, StreamOptions: &streamOptions{IncludeUsage: true},
		Tools: []tool{{Type: "function", Function: toolDefinition{Name: "exec", Description: surface.Description, Parameters: surface.Parameters}}},
	})
	if err != nil {
		return "", "", err
	}
	systemID, err := content.PutJSON(store, messageKind, message{Role: RoleSystem, Content: system})
	return profileID, systemID, err
}

// PrepareNextProfile updates the retained profile for new requests. Already
// committed attempts still render their original profile on retry or inspection.
func PrepareNextProfile(store content.ReadWriter, id content.ContentID, model, effort string, sampling SamplingConfig) (content.ContentID, error) {
	profile, err := content.GetJSON[requestProfile](store, id, profileKind)
	if err != nil {
		return "", err
	}
	if profile.StreamOptions != nil && profile.StreamOptions.IncludeUsage && profile.ReasoningEffort == effort &&
		profile.Model == model && profile.SamplingConfig.Equal(sampling) {
		return id, nil
	}
	profile.StreamOptions = &streamOptions{IncludeUsage: true}
	profile.ReasoningEffort = effort
	profile.Model = model
	profile.SamplingConfig = sampling
	return content.PutJSON(store, profileKind, profile)
}

// PrepareCompactionRequest keeps the sampling tool definitions in the prompt and
// disables their selection for the appended summary request.
func PrepareCompactionRequest(store content.ReadWriter, profileID content.ContentID, config *samplerconfig.ChatCompaction) (content.ContentID, content.ContentID, error) {
	profile, err := content.GetJSON[requestProfile](store, profileID, profileKind)
	if err != nil {
		return "", "", err
	}
	profile.ToolChoice = "none"
	profile.MaxTokens = int(config.GetMaxTokens())
	profileID, err = content.PutJSON(store, profileKind, profile)
	if err != nil {
		return "", "", err
	}
	instruction, err := summaryPrompt(config)
	if err != nil {
		return "", "", err
	}
	instructionID, err := content.PutJSON(store, messageKind, message{Role: RoleUser, Content: instruction})
	return profileID, instructionID, err
}

func StoreRecord(store content.ContentWriter, raw json.RawMessage) (content.ContentID, error) {
	return store.PutContent(messageKind, raw)
}

func RestoreRecord(store content.ContentReader, id content.ContentID) (json.RawMessage, error) {
	return content.GetPayload(store, id, messageKind)
}

func RestoreRequest(store content.ContentReader, id content.ContentID, records []json.RawMessage) ([]byte, error) {
	profile, err := content.GetJSON[requestProfile](store, id, profileKind)
	if err != nil {
		return nil, err
	}
	return json.Marshal(struct {
		requestProfile
		Messages []json.RawMessage `json:"messages"`
	}{profile, records})
}
