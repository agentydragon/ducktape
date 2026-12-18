package responses

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"slices"

	"github.com/agentydragon/ducktape/agentplane/sampler/internal/jsonwire"
	"github.com/agentydragon/ducktape/agentplane/sampler/protocol"
)

type digest [sha256.Size]byte

// Continuation is a completed response that a later request on the same route can continue with
// `previous_response_id`. It keeps digests of the canonical JSON of the request that produced the response and
// of the response's output items.
type Continuation struct {
	route      string
	responseID string
	// fields covers the request without `input` and `client_metadata`, which names the turn.
	fields digest
	// items covers the request's input items, then the response's output items.
	items []digest
}

// ContinuedRequest is a request body that continues an earlier response, and the record of what it left out.
type ContinuedRequest struct {
	Body   []byte
	Record protocol.ProviderRequestContinuation
}

// NewContinuation records the response to wire, sent on route, with its output items. It returns nil when the
// provider reported no response ID.
func NewContinuation(route string, wire []byte, output []json.RawMessage, responseID string) (*Continuation, error) {
	if responseID == "" {
		return nil, nil
	}
	_, fields, input, err := splitRequest(wire)
	if err != nil {
		return nil, err
	}
	items := make([]digest, 0, len(input)+len(output))
	for _, item := range slices.Concat(input, output) {
		sum, err := itemDigest(item)
		if err != nil {
			return nil, err
		}
		items = append(items, sum)
	}
	return &Continuation{route: route, responseID: responseID, fields: fields, items: items}, nil
}

// Continue returns wire as a continuation of c, or nil when wire must be sent in full: c is nil, wire is for
// another route or changes a field other than `input` and `client_metadata`, or wire's input does not start
// with c's request input and response output followed by at least one new item.
func (c *Continuation) Continue(route string, wire []byte) (*ContinuedRequest, error) {
	if c == nil || route != c.route {
		return nil, nil
	}
	request, fields, input, err := splitRequest(wire)
	if err != nil {
		return nil, err
	}
	if fields != c.fields || len(input) <= len(c.items) {
		return nil, nil
	}
	for index, want := range c.items {
		sum, err := itemDigest(input[index])
		if err != nil {
			return nil, err
		}
		if sum != want {
			return nil, nil
		}
	}
	if request["input"], err = json.Marshal(input[len(c.items):]); err != nil {
		return nil, err
	}
	if request["previous_response_id"], err = json.Marshal(c.responseID); err != nil {
		return nil, err
	}
	body, err := json.Marshal(request)
	if err != nil {
		return nil, err
	}
	return &ContinuedRequest{
		Body:   body,
		Record: protocol.ProviderRequestContinuation{PreviousResponseID: c.responseID, OmittedInputItems: len(c.items)},
	}, nil
}

// splitRequest decodes a Responses request body and returns it, the digest of its fields other than `input` and
// `client_metadata`, and its input items.
func splitRequest(wire []byte) (map[string]json.RawMessage, digest, []json.RawMessage, error) {
	var request map[string]json.RawMessage
	if err := json.Unmarshal(wire, &request); err != nil {
		return nil, digest{}, nil, fmt.Errorf("decode Responses request: %w", err)
	}
	var input []json.RawMessage
	if err := json.Unmarshal(request["input"], &input); err != nil {
		return nil, digest{}, nil, fmt.Errorf("decode Responses request input: %w", err)
	}
	rest := make(map[string]json.RawMessage, len(request))
	for name, value := range request {
		if name != "input" && name != "client_metadata" {
			rest[name] = value
		}
	}
	encoded, err := json.Marshal(rest)
	if err != nil {
		return nil, digest{}, nil, err
	}
	fields, err := itemDigest(encoded)
	return request, fields, input, err
}

func itemDigest(value json.RawMessage) (digest, error) {
	canonical, err := jsonwire.Canonical(value)
	if err != nil {
		return digest{}, err
	}
	return sha256.Sum256(canonical), nil
}
