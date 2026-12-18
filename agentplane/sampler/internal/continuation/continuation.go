// Package continuation sends a provider request as a continuation of the provider's previous response: only the
// history items after it, which the provider already holds.
package continuation

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"slices"

	"github.com/agentydragon/ducktape/agentplane/sampler/internal/jsonwire"
	"github.com/agentydragon/ducktape/agentplane/sampler/protocol"
)

// Shape is how one provider API carries history and continues a response.
type Shape struct {
	// History names the request field that holds the conversation items.
	History string
	// Volatile names request fields that may differ between a request and the one that continues it.
	Volatile []string
	// Open returns the body that sends a full request, and whether the provider keeps the response to it for a
	// later request to continue.
	Open func(wire []byte) (body []byte, stored bool, err error)
	// Item returns a response record as the history of a later request carries it.
	Item func(record json.RawMessage) (json.RawMessage, error)
	// Continue rewrites request, whose history already holds only the new items, to continue previousID.
	Continue func(request map[string]json.RawMessage, previousID string) error
}

type digest [sha256.Size]byte

// Response is a completed response that a later request on the same route can continue. It keeps digests of the
// canonical JSON of the request that produced it and of its records.
type Response struct {
	shape *Shape
	route string
	id    string
	// fields covers the request without its history and volatile fields.
	fields digest
	// items covers the request's history items, then the response's records as a later history carries them.
	items []digest
}

// Request is a request body that continues an earlier response, and the record of what it left out.
type Request struct {
	Body   []byte
	Record protocol.ProviderRequestContinuation
}

// New records the response with id and records to the full request wire, sent on route. It returns nil when the
// provider reported no response ID.
func New(shape *Shape, route string, wire []byte, records []json.RawMessage, id string) (*Response, error) {
	if id == "" {
		return nil, nil
	}
	_, fields, history, err := shape.split(wire)
	if err != nil {
		return nil, err
	}
	items := make([]json.RawMessage, 0, len(history)+len(records))
	items = append(items, history...)
	for _, record := range records {
		item, err := shape.Item(record)
		if err != nil {
			return nil, err
		}
		items = append(items, item)
	}
	sums := make([]digest, 0, len(items))
	for _, item := range items {
		sum, err := itemDigest(item)
		if err != nil {
			return nil, err
		}
		sums = append(sums, sum)
	}
	return &Response{shape: shape, route: route, id: id, fields: fields, items: sums}, nil
}

// Continue returns the full request wire as a continuation of r, or nil when wire must be sent in full: r is nil,
// wire is for another route or changes a field that is neither history nor volatile, or wire's history does not
// start with r's request history and response records followed by at least one new item.
func (r *Response) Continue(route string, wire []byte) (*Request, error) {
	if r == nil || route != r.route {
		return nil, nil
	}
	request, fields, history, err := r.shape.split(wire)
	if err != nil {
		return nil, err
	}
	if fields != r.fields || len(history) <= len(r.items) {
		return nil, nil
	}
	for index, want := range r.items {
		sum, err := itemDigest(history[index])
		if err != nil {
			return nil, err
		}
		if sum != want {
			return nil, nil
		}
	}
	if request[r.shape.History], err = json.Marshal(history[len(r.items):]); err != nil {
		return nil, err
	}
	if err := r.shape.Continue(request, r.id); err != nil {
		return nil, err
	}
	body, err := json.Marshal(request)
	if err != nil {
		return nil, err
	}
	return &Request{
		Body:   body,
		Record: protocol.ProviderRequestContinuation{PreviousResponseID: r.id, OmittedInputItems: len(r.items)},
	}, nil
}

// split decodes a request body and returns it, the digest of its fields other than history and volatile ones, and
// its history items.
func (s *Shape) split(wire []byte) (map[string]json.RawMessage, digest, []json.RawMessage, error) {
	var request map[string]json.RawMessage
	if err := json.Unmarshal(wire, &request); err != nil {
		return nil, digest{}, nil, fmt.Errorf("decode provider request: %w", err)
	}
	var history []json.RawMessage
	if err := json.Unmarshal(request[s.History], &history); err != nil {
		return nil, digest{}, nil, fmt.Errorf("decode provider request %s: %w", s.History, err)
	}
	rest := make(map[string]json.RawMessage, len(request))
	for name, value := range request {
		if name != s.History && !slices.Contains(s.Volatile, name) {
			rest[name] = value
		}
	}
	encoded, err := json.Marshal(rest)
	if err != nil {
		return nil, digest{}, nil, err
	}
	fields, err := itemDigest(encoded)
	return request, fields, history, err
}

func itemDigest(value json.RawMessage) (digest, error) {
	canonical, err := jsonwire.Canonical(value)
	if err != nil {
		return digest{}, err
	}
	return sha256.Sum256(canonical), nil
}
