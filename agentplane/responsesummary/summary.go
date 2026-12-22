// Package responsesummary reduces a provider's response object to the part Agentplane stores: the
// response's identity, outcome and token usage. Agentplane does not store full provider responses or
// the request fields they echo; see agentplane/docs/adr_provider_recording.md.
package responsesummary

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
)

// kept names the response-object fields a summary keeps, from a Responses response or an Anthropic message.
var kept = []string{"id", "model", "status", "created_at", "completed_at", "error", "incomplete_details", "stop_reason", "stop_sequence", "usage"}

// Of returns the kept fields of one decoded response object. Its usage keeps every field except
// `attribution`, the provider's per-input-item token breakdown.
func Of(response map[string]any) map[string]any {
	summary := map[string]any{}
	for _, name := range kept {
		if value, ok := response[name]; ok {
			summary[name] = value
		}
	}
	if usage, ok := summary["usage"].(map[string]any); ok {
		if _, ok := usage["attribution"]; ok {
			usage = maps.Clone(usage)
			delete(usage, "attribution")
			summary["usage"] = usage
		}
	}
	return summary
}

// JSON returns the summary of one encoded response object. Numbers keep their original tokens.
func JSON(response []byte) (json.RawMessage, error) {
	decoded, err := decodeObject(response)
	if err != nil {
		return nil, err
	}
	return json.Marshal(Of(decoded))
}

// Event replaces the `response` object of one decoded Responses stream event with its summary. It
// reports whether the event carried one: `response.created`, `response.in_progress` and the terminal
// events do.
func Event(event map[string]any) bool {
	response, ok := event["response"].(map[string]any)
	if ok {
		event["response"] = Of(response)
	}
	return ok
}

func decodeObject(data []byte) (map[string]any, error) {
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.UseNumber()
	var value any
	if err := decoder.Decode(&value); err != nil {
		return nil, err
	}
	if err := decoder.Decode(new(any)); err == nil {
		return nil, errors.New("response JSON has trailing data")
	} else if !errors.Is(err, io.EOF) {
		return nil, fmt.Errorf("response JSON has trailing data: %w", err)
	}
	object, ok := value.(map[string]any)
	if !ok {
		return nil, errors.New("response JSON is not an object")
	}
	return object, nil
}
