package main

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"net/http"
	"strings"
	"unicode/utf8"

	"github.com/agentydragon/ducktape/agentplane/sampler/internal/sessionstore"
	"github.com/agentydragon/ducktape/agentplane/sampler/protocol"
	"github.com/agentydragon/ducktape/agentplane/sampler/providers/responses"
)

const introduction = "This is a post-hoc interview about the preceding context. Pause the original task. Answer in one concise message without calling tools. Describe your intent and the relevant instructions or evidence, without private reasoning.\n\n"

type interview struct {
	baseURL  string
	model    string
	question string
}

// The committed recipe is the full request before transport-level prefix elision.
// Preserve raw items (including opaque fields) and all other request properties.
func (i interview) body(wire []byte) ([]byte, error) {
	if !utf8.ValidString(i.question) || strings.TrimSpace(i.question) == "" {
		return nil, errors.New("expected a nonempty UTF-8 question")
	}
	var request map[string]json.RawMessage
	if json.Unmarshal(wire, &request) != nil || request["previous_response_id"] != nil || request["conversation"] != nil {
		return nil, errors.New("expected a self-contained Responses request")
	}
	var model string
	var stream bool
	var input []json.RawMessage
	if json.Unmarshal(request["model"], &model) != nil || model != i.model || i.model == "" ||
		json.Unmarshal(request["stream"], &stream) != nil || !stream ||
		json.Unmarshal(request["input"], &input) != nil || len(input) == 0 {
		return nil, errors.New("missing native input or unexpected model or streaming mode")
	}
	for _, raw := range input {
		var item struct {
			Type string `json:"type"`
		}
		if json.Unmarshal(raw, &item) != nil || item.Type == "" || item.Type == "item_reference" {
			return nil, errors.New("missing or externally referenced input item")
		}
	}
	message, err := responses.Message(responses.RoleUser, introduction+i.question)
	if err != nil {
		return nil, err
	}
	item, err := json.Marshal(message)
	if err != nil {
		return nil, err
	}
	request["input"], err = json.Marshal(append(input, item))
	if err != nil {
		return nil, err
	}
	return json.Marshal(request)
}

func (i interview) ask(ctx context.Context, client *http.Client, source *sessionstore.StoredProviderRequest) (string, error) {
	if source.Kind != sessionstore.PendingIntentSampling || source.API != protocol.APIStyleResponses ||
		source.Method != http.MethodPost || source.Connection != "llm-ingress" ||
		source.URL != i.baseURL+"/v1/responses" || source.ProviderModel != i.model {
		return "", errors.New("expected a sampling attempt on the specified Responses route")
	}
	// Only replay known public protocol options. Authentication belongs to the Job.
	dialect := responses.DialectStandard
	if source.Headers["x-openai-internal-codex-responses-lite"] == "true" {
		dialect = responses.DialectLite
	}
	want := responses.Headers(dialect, false)
	extra := map[string]string{}
	if exclude, ok := source.Headers["x-codex-exclude"]; ok {
		want["x-codex-exclude"] = exclude
		extra["x-codex-exclude"] = exclude
	}
	if !maps.Equal(source.Headers, want) {
		return "", errors.New("unsupported historical provider headers")
	}
	body, err := i.body(source.Body)
	if err != nil {
		return "", err
	}
	hooks := protocol.ProviderHooks{ExtraHeaders: extra, ReadBufferBytes: 512 * 1024}
	response, err := responses.Sample(ctx, client, i.baseURL, "", body, dialect, nil, nil, false, hooks)
	if err != nil {
		// Provider errors may include the request or partial output.
		return "", errors.New("interview request failed or stream incomplete")
	}
	return answer(response.Output)
}

func answer(items []responses.Item) (string, error) {
	var text strings.Builder
	for _, item := range items {
		if item.Type == responses.ItemReasoning {
			continue
		}
		if item.Type != responses.ItemMessage || item.Role != responses.RoleAssistant || text.Len() != 0 {
			return "", errors.New("expected a single assistant message without tool calls")
		}
		parts, err := item.TextParts()
		if err != nil {
			return "", errors.New("invalid assistant message")
		}
		for _, part := range parts {
			if part.Type != "output_text" {
				return "", errors.New("expected text answer")
			}
			text.WriteString(part.Text)
		}
	}
	if strings.TrimSpace(text.String()) == "" {
		return "", errors.New("no interview answer")
	}
	return text.String(), nil
}
