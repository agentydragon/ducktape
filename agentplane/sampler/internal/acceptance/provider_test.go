package acceptance

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/sampler/providers/responses"
	"github.com/agentydragon/ducktape/agentplane/sampler/testing/wiretest"
)

// provider is a scripted Responses endpoint: each request waits for the test to answer it.
type provider struct {
	server    *httptest.Server
	exchanges chan *exchange
	items     atomic.Int64
	// requests counts the requests the Sampler has sent.
	requests atomic.Int64
}

// exchange is one provider request the test answers with respond or hold.
type exchange struct {
	provider *provider
	// body is the request as the Sampler sent it; input is its input array.
	body  json.RawMessage
	input json.RawMessage
	items []inputItem
	reply chan func(w http.ResponseWriter, abandoned <-chan struct{})
}

// inputItem is a request input item. Output stays raw: the standard dialect sends a tool output as a string.
type inputItem struct {
	Type             responses.ItemType `json:"type"`
	Role             string             `json:"role"`
	CallID           string             `json:"call_id"`
	Content          json.RawMessage    `json:"content"`
	Output           json.RawMessage    `json:"output"`
	EncryptedContent string             `json:"encrypted_content"`
}

type outputPart struct {
	Type     string `json:"type"`
	Text     string `json:"text"`
	ImageURL string `json:"image_url"`
}

// parts reads a tool output as content parts; a string output is one text part.
func (item inputItem) parts() []outputPart {
	var text string
	if json.Unmarshal(item.Output, &text) == nil {
		return []outputPart{{Type: "input_text", Text: text}}
	}
	var parts []outputPart
	if err := json.Unmarshal(item.Output, &parts); err != nil {
		panic(fmt.Sprintf("tool output %s is neither a string nor content parts: %v", item.Output, err))
	}
	return parts
}

// text is a message's content string, or its text parts joined; "" for an item without content.
func (item inputItem) text() string {
	if len(item.Content) == 0 {
		return ""
	}
	var text string
	if json.Unmarshal(item.Content, &text) == nil {
		return text
	}
	var parts []outputPart
	if err := json.Unmarshal(item.Content, &parts); err != nil {
		panic(fmt.Sprintf("message content %s is neither a string nor content parts: %v", item.Content, err))
	}
	var texts []string
	for _, part := range parts {
		texts = append(texts, part.Text)
	}
	return strings.Join(texts, "\n")
}

func newProvider(t *testing.T) *provider {
	t.Helper()
	p := &provider{exchanges: make(chan *exchange)}
	p.server = httptest.NewServer(http.HandlerFunc(p.serve))
	t.Cleanup(p.server.Close)
	return p
}

func (p *provider) serve(w http.ResponseWriter, r *http.Request) {
	p.requests.Add(1)
	raw, err := io.ReadAll(r.Body)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	var body struct {
		Input json.RawMessage `json:"input"`
	}
	exchange := &exchange{provider: p, body: raw, reply: make(chan func(http.ResponseWriter, <-chan struct{}), 1)}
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
	case answer := <-exchange.reply:
		answer(w, r.Context().Done())
	case <-r.Context().Done():
	}
}

func writeEvent(w http.ResponseWriter, event any) {
	payload, err := json.Marshal(event)
	if err != nil {
		panic(err)
	}
	_, _ = fmt.Fprintf(w, "data: %s\n\n", payload)
}

// stream answers with each item's added and done events, then the response's completion.
func (p *provider) stream(w http.ResponseWriter, items []responses.Item) {
	w.Header().Set("Content-Type", "text/event-stream")
	for _, item := range items {
		item.ID = fmt.Sprintf("test-item-%d", p.items.Add(1))
		writeEvent(w, responses.Event{Type: responses.EventOutputItemAdded, Item: &item})
		writeEvent(w, responses.Event{Type: responses.EventOutputItemDone, Item: &item})
	}
	writeEvent(w, map[string]any{"type": responses.EventCompleted, "response": map[string]any{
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

func (e *exchange) respond(items ...responses.Item) {
	e.reply <- func(w http.ResponseWriter, _ <-chan struct{}) { e.provider.stream(w, items) }
}

// hold streams events without completing the response, until the Sampler abandons the request.
func (e *exchange) hold(events ...any) {
	e.reply <- func(w http.ResponseWriter, abandoned <-chan struct{}) {
		w.Header().Set("Content-Type", "text/event-stream")
		for _, event := range events {
			writeEvent(w, event)
		}
		w.(http.Flusher).Flush()
		<-abandoned
	}
}

// inputContains reports whether the request input mentions text, as the provider would read it.
func (e *exchange) inputContains(text string) bool { return strings.Contains(string(e.input), text) }

type toolOutput struct {
	callID string
	// parts are the text parts; images are the image parts' URLs.
	parts  []string
	images []string
}

// toolOutputs lists each tool output's call ID and parts; a cell result leads with its status header.
func (e *exchange) toolOutputs() []toolOutput {
	var outputs []toolOutput
	for _, item := range e.items {
		if item.Type != responses.ItemCustomToolOutput && item.Type != responses.ItemFunctionOutput {
			continue
		}
		output := toolOutput{callID: item.CallID}
		for _, part := range item.parts() {
			switch part.Type {
			case "input_text":
				output.parts = append(output.parts, part.Text)
			case "input_image":
				output.images = append(output.images, part.ImageURL)
			default:
				panic(fmt.Sprintf("tool output %s has a %q part", item.CallID, part.Type))
			}
		}
		outputs = append(outputs, output)
	}
	return outputs
}

// tools lists the tools the request offers: the standard dialect sends them in the body, lite in its first input item.
func (e *exchange) tools(t *testing.T) []responses.AdditionalTool {
	t.Helper()
	var body struct {
		Tools []responses.AdditionalTool `json:"tools"`
		Input []responses.Item           `json:"input"`
	}
	if err := json.Unmarshal(e.body, &body); err != nil {
		t.Fatal(err)
	}
	if len(body.Input) > 0 && body.Input[0].Type == responses.ItemAdditionalTools {
		return append(body.Tools, body.Input[0].Tools...)
	}
	return body.Tools
}

// toolOutput is the only output for callID.
func (e *exchange) toolOutput(t *testing.T, callID string) toolOutput {
	t.Helper()
	var found []toolOutput
	for _, output := range e.toolOutputs() {
		if output.callID == callID {
			found = append(found, output)
		}
	}
	if len(found) != 1 {
		t.Fatalf("outputs for call %q = %+v, want one", callID, found)
	}
	return found[0]
}

// positions lists the input positions of the items that match.
func (e *exchange) positions(matches func(inputItem) bool) []int {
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
	return responses.Item{Type: responses.ItemFunctionCall, CallID: callID, Name: name, Arguments: string(wiretest.MustMarshalJSON(t, arguments))}
}

func message(t *testing.T, text string) responses.Item {
	t.Helper()
	return responses.Item{Type: responses.ItemMessage, Role: responses.RoleAssistant, Content: wiretest.MustMarshalJSON(t, []map[string]string{{"type": "output_text", "text": text}})}
}

// assertInputsExtend checks that each request's input starts with the input the previous one sent, and that none
// carries an execution handle inventory: within a Session's turns, the context only grows.
func assertInputsExtend(t *testing.T, inputs []json.RawMessage) {
	t.Helper()
	var previous []json.RawMessage
	for i, input := range inputs {
		if bytes.Contains(input, []byte("Active execution handles: ")) {
			t.Fatalf("request %d carries an execution handle inventory", i+1)
		}
		var items []json.RawMessage
		if err := json.Unmarshal(input, &items); err != nil {
			t.Fatal(err)
		}
		if len(items) < len(previous) || !slices.EqualFunc(previous, items[:len(previous)], func(a, b json.RawMessage) bool { return bytes.Equal(a, b) }) {
			t.Fatalf("request %d does not extend the previous request's input", i+1)
		}
		previous = items
	}
}
