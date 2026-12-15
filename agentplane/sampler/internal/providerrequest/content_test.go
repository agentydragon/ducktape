package providerrequest

import (
	"encoding/json"
	"reflect"
	"testing"

	"github.com/agentydragon/ducktape/agentplane/sampler/internal/content"
	"github.com/agentydragon/ducktape/agentplane/sampler/providers/anthropic"
	"github.com/agentydragon/ducktape/agentplane/sampler/providers/responses"
)

func TestContentReferencesDispatchesOnlyProviderReferenceKinds(t *testing.T) {
	tests := []struct {
		name    string
		kind    content.ContentKind
		payload string
		want    []content.ContentID
	}{
		{
			name:    "Responses request profile",
			kind:    responses.ContentOpenAIRequest,
			payload: `{"instructions_ref":"instructions","tool_refs":["tool"]}`,
			want:    []content.ContentID{"instructions", "tool"},
		},
		{
			name:    "Anthropic request profile",
			kind:    anthropic.ContentAnthropicRequest,
			payload: `{"system_id":"system","tools":["tool"]}`,
			want:    []content.ContentID{"system", "tool"},
		},
		{
			name:    "Anthropic message with repeated blocks",
			kind:    anthropic.ContentAnthropicMessage,
			payload: `{"content_mode":"array","blocks":["b","a","b"]}`,
			want:    []content.ContentID{"b", "a", "b"},
		},
		{
			name:    "provider leaf",
			kind:    responses.ContentOpenAIItem,
			payload: `{"type":"message","content_refs":["ignored"]}`,
			want:    nil,
		},
		{
			name:    "generic content",
			kind:    content.ContentText,
			payload: `"text"`,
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

func TestContentReferencesReturnsMalformedProviderReferenceErrors(t *testing.T) {
	for _, tc := range []struct {
		kind    content.ContentKind
		payload string
	}{
		{responses.ContentOpenAIRequest, `{"instructions_ref":""}`},
		{responses.ContentOpenAIRequest, `{"instructions_ref":"i","tool_refs":["t",""]}`},
		{anthropic.ContentAnthropicRequest, `{"system_id":""}`},
		{anthropic.ContentAnthropicRequest, `{"system_id":"s","tools":["t",""]}`},
		{anthropic.ContentAnthropicMessage, `{"content_mode":"array","blocks":["b",""]}`},
	} {
		if _, err := ContentReferences(tc.kind, json.RawMessage(tc.payload)); err == nil {
			t.Errorf("accepted missing reference in %s: %s", tc.kind, tc.payload)
		}
	}
}
