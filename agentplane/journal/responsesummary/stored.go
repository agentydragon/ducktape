package responsesummary

import (
	"bytes"
	"encoding/json"
	"slices"
	"strings"

	eventpb "github.com/agentydragon/ducktape/agentplane/proto/event"
)

// Records stored before summaries existed carry whole response objects. Record and ResultJSON rewrite them to the
// bytes today's writers produce: the summary, with every object's keys sorted as encoding/json writes a map.

var (
	providerBoundary  = boundaryName(eventpb.ExecutionProgress_KIND_PROVIDER.String(), "KIND_")
	receivedDirection = boundaryName(eventpb.ExecutionProgress_PHASE_RECEIVED.String(), "PHASE_")
	resultDirection   = boundaryName(eventpb.ExecutionProgress_PHASE_RESULT.String(), "PHASE_")
	resultBoundaries  = []string{
		boundaryName(eventpb.ExecutionProgress_KIND_SAMPLING.String(), "KIND_"),
		boundaryName(eventpb.ExecutionProgress_KIND_COMPACTION.String(), "KIND_"),
	}
)

// resultFields are the top-level fields of a successful Responses or Anthropic sampling or compaction result. A
// result with any other field, such as a failure's `reason`, is the evidence a failure cites and stays whole.
var resultFields = []string{"context_tokens", "http_status", "provider_request_id", "response"}

// Record summarizes, in place, the response object of a stored JSON boundary record: a Responses stream event's
// `response`, or a successful sampling or compaction result's. It reports whether the payload changed. A record
// split into fragments stays whole: no fragment is JSON on its own.
func Record(record *eventpb.BoundaryRecord) (bool, error) {
	if record.GetMediaType() != "application/json" || record.GetFragmentCount() > 1 {
		return false, nil
	}
	var summarized []byte
	var err error
	switch {
	case record.GetBoundary() == providerBoundary && record.GetDirection() == receivedDirection:
		summarized, err = eventJSON(record.GetPayload())
	case slices.Contains(resultBoundaries, record.GetBoundary()) && record.GetDirection() == resultDirection:
		summarized, err = ResultJSON(record.GetPayload())
	default:
		return false, nil
	}
	if err != nil || summarized == nil {
		return false, err
	}
	record.Payload = summarized
	return true, nil
}

// ResultJSON returns a stored successful sampling or compaction result with its response summarized, or nil when
// the result is already summarized or is not a successful one.
func ResultJSON(result []byte) ([]byte, error) {
	decoded, err := decodeObject(result)
	if err != nil {
		return nil, err
	}
	response, ok := decoded["response"].(map[string]any)
	if !ok {
		return nil, nil
	}
	for name := range decoded {
		if !slices.Contains(resultFields, name) {
			return nil, nil
		}
	}
	decoded["response"] = Of(response)
	return changed(result, decoded)
}

func eventJSON(event []byte) ([]byte, error) {
	decoded, err := decodeObject(event)
	if err != nil || !Event(decoded) {
		return nil, err
	}
	return changed(event, decoded)
}

// changed encodes value, or returns nil when that encoding is original.
func changed(original []byte, value map[string]any) ([]byte, error) {
	encoded, err := json.Marshal(value)
	if err != nil || bytes.Equal(encoded, original) {
		return nil, err
	}
	return encoded, nil
}

// boundaryName is a BoundaryRecord's spelling of a progress kind or phase, as the Sampler journal writes it.
func boundaryName(valueName, prefix string) string {
	return strings.ToLower(strings.TrimPrefix(valueName, prefix))
}
