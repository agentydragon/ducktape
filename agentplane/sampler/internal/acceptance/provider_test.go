package acceptance

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/sampler/providers/responses"
)

// provider is a scripted Responses endpoint: each request waits for the test to answer it.
type provider struct {
	server    *httptest.Server
	exchanges chan *exchange
	items     atomic.Int64
}

// exchange is one provider request the test answers with respond.
type exchange struct {
	// input is the request's input array as the Sampler sent it.
	input json.RawMessage
	items []responses.Item
	reply chan []responses.Item
}

func newProvider(t *testing.T) *provider {
	t.Helper()
	p := &provider{exchanges: make(chan *exchange)}
	p.server = httptest.NewServer(http.HandlerFunc(p.serve))
	t.Cleanup(p.server.Close)
	return p
}

func (p *provider) serve(w http.ResponseWriter, r *http.Request) {
	raw, err := io.ReadAll(r.Body)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	var body struct {
		Input json.RawMessage `json:"input"`
	}
	exchange := &exchange{reply: make(chan []responses.Item, 1)}
	if err := json.Unmarshal(raw, &body); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	if err := json.Unmarshal(body.Input, &exchange.items); err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	exchange.input = body.Input
	select {
	case p.exchanges <- exchange:
	case <-r.Context().Done():
		return
	}
	select {
	case items := <-exchange.reply:
		p.stream(w, items)
	case <-r.Context().Done():
	}
}

// stream answers with each item's added and done events, then the response's completion.
func (p *provider) stream(w http.ResponseWriter, items []responses.Item) {
	w.Header().Set("Content-Type", "text/event-stream")
	write := func(event any) {
		payload, err := json.Marshal(event)
		if err != nil {
			panic(err)
		}
		_, _ = fmt.Fprintf(w, "data: %s\n\n", payload)
	}
	for _, item := range items {
		item.ID = fmt.Sprintf("test-item-%d", p.items.Add(1))
		write(responses.Event{Type: responses.EventOutputItemAdded, Item: &item})
		write(responses.Event{Type: responses.EventOutputItemDone, Item: &item})
	}
	write(map[string]any{"type": responses.EventCompleted, "response": map[string]any{
		"id": fmt.Sprintf("test-response-%d", p.items.Add(1)), "status": "completed",
		"usage": map[string]int{"input_tokens": 10, "output_tokens": 5, "total_tokens": 15},
	}})
}

// next waits for the Sampler's next provider request. The bound covers a cold code-mode host and
// several executor calls before the request.
func (p *provider) next(t *testing.T) *exchange {
	t.Helper()
	select {
	case exchange := <-p.exchanges:
		return exchange
	case <-time.After(30 * time.Second):
		t.Fatal("the Sampler sent no provider request within 30 s")
		return nil
	}
}

func (e *exchange) respond(items ...responses.Item) { e.reply <- items }

// inputContains reports whether the request input mentions text, as the provider would read it.
func (e *exchange) inputContains(text string) bool { return strings.Contains(string(e.input), text) }

type toolOutput struct {
	callID string
	parts  []string
}

// toolOutputs lists each tool output's call ID and text parts; a cell result leads with its status header.
func (e *exchange) toolOutputs() []toolOutput {
	var outputs []toolOutput
	for _, item := range e.items {
		if item.Type != responses.ItemCustomToolOutput && item.Type != responses.ItemFunctionOutput {
			continue
		}
		output := toolOutput{callID: item.CallID}
		for _, part := range item.Output {
			output.parts = append(output.parts, part.Text)
		}
		outputs = append(outputs, output)
	}
	return outputs
}

// positions lists the input positions of the items that match.
func (e *exchange) positions(matches func(responses.Item) bool) []int {
	var positions []int
	for i, item := range e.items {
		if matches(item) {
			positions = append(positions, i)
		}
	}
	return positions
}

func customToolCall(callID, name, input string) responses.Item {
	return responses.Item{Type: responses.ItemCustomToolCall, CallID: callID, Name: name, Input: input}
}

func functionCall(t *testing.T, callID, name string, arguments any) responses.Item {
	t.Helper()
	encoded, err := json.Marshal(arguments)
	if err != nil {
		t.Fatal(err)
	}
	return responses.Item{Type: responses.ItemFunctionCall, CallID: callID, Name: name, Arguments: string(encoded)}
}

func message(t *testing.T, text string) responses.Item {
	t.Helper()
	content, err := json.Marshal([]map[string]string{{"type": "output_text", "text": text}})
	if err != nil {
		t.Fatal(err)
	}
	return responses.Item{Type: responses.ItemMessage, Role: responses.RoleAssistant, Content: content}
}
