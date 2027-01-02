package responses

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync/atomic"
	"time"

	"github.com/coder/websocket"

	"github.com/agentydragon/ducktape/agentplane/sampler/internal/providerio"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/samplermetrics"
	"github.com/agentydragon/ducktape/agentplane/sampler/protocol"
)

// SocketLifetime is the age after which a call no longer starts on a socket. OpenAI and LiteLLM close a
// socket 60 minutes after it opens; the margin leaves room for the last call.
const SocketLifetime = 50 * time.Minute

// websocketBeta is the beta header Codex sends on its handshake (`core/src/client.rs` `build_websocket_headers`).
const websocketBeta = "responses_websockets=2026-02-06"

// interruptDrain bounds how long a cancelled call waits for its interrupted response to end, as Codex's cleanup
// deadline does (`core/src/session/turn.rs`).
const interruptDrain = time.Second

// liteClientMetadataKey carries the Lite dialect flag in a frame: a socket message has no headers, so Codex sends
// header stand-ins in `client_metadata`.
const liteClientMetadataKey = "ws_request_header_x_openai_internal_codex_responses_lite"

// Socket is one Responses WebSocket (OpenAI's WebSocket mode). A call is one `response.create` frame and its
// events through the terminal one, and one call runs on a socket at a time. With `store: false` a response can
// be continued only on the socket that produced it.
type Socket struct {
	conn      *websocket.Conn
	opened    time.Time
	requestID string
	broken    bool
	// messages carries what the socket's reader receives, for the call in progress or else the next one.
	messages  <-chan providerio.Message
	stopReads context.CancelFunc
	readsDone <-chan struct{}
	complete  atomic.Pointer[func()]
}

// DialSocket opens a socket on baseURL's `/v1/responses` with the given Authorization value and handshake
// headers, and starts its reader. client must speak HTTP/1.1: a WebSocket handshake cannot upgrade an HTTP/2
// stream. A refused handshake is a ProviderFailure carrying its HTTP status. messageBuffer is how many received
// messages may wait for a call to take them.
func DialSocket(ctx context.Context, client *http.Client, baseURL, authorization string, headers map[string]string, messageBuffer int) (*Socket, error) {
	header := http.Header{"OpenAI-Beta": {websocketBeta}}
	if authorization != "" {
		header.Set("Authorization", authorization)
	}
	for name, value := range headers {
		header.Set(name, value)
	}
	conn, response, err := websocket.Dial(ctx, strings.TrimRight(baseURL, "/")+"/v1/responses", &websocket.DialOptions{HTTPClient: client, HTTPHeader: header})
	if err != nil {
		if response != nil && response.StatusCode != http.StatusSwitchingProtocols {
			// Dial keeps the first KiB of the refusal's body.
			return nil, providerio.ProviderStatusError(ctx, response, protocol.APIStyleResponses, "x-request-id", protocol.MaxProviderStreamBytes)
		}
		return nil, providerio.ProviderTransportError(ctx, err)
	}
	// One message holds a whole event, and response.completed repeats the whole output.
	conn.SetReadLimit(protocol.MaxProviderStreamBytes)
	// The connection closes when a Read's context ends, so the reader's context is the socket's own.
	readCtx, stopReads := context.WithCancel(context.Background())
	messages, readsDone := make(chan providerio.Message, messageBuffer), make(chan struct{})
	s := &Socket{
		conn: conn, opened: time.Now(), requestID: response.Header.Get("x-request-id"),
		messages: messages, stopReads: stopReads, readsDone: readsDone,
	}
	go s.read(readCtx, messages, readsDone)
	return s, nil
}

// Usable reports whether a call may start on the socket: it is open and younger than SocketLifetime.
func (s *Socket) Usable() bool {
	return !s.broken && time.Since(s.opened) < SocketLifetime
}

// Close closes the socket without a closing handshake and waits for its reader to stop.
func (s *Socket) Close() {
	s.broken = true
	s.stopReads()
	_ = s.conn.CloseNow()
	<-s.readsDone
}

// ErrSocketLost marks a socket that failed before the call's first event, as when the provider closed an idle
// socket. The frame can be resent in full on a new socket.
var ErrSocketLost = errors.New("the Responses WebSocket failed before the response started")

// Sample sends encoded, a Responses request body, as one `response.create` frame and reads its events through
// the terminal one. An `error` event in place of the response is a refusal before the stream, carrying the
// event's status, and leaves the socket usable; when ctx ends, the response is interrupted and the socket stays
// usable if the provider ends it in time. Any other failure closes the socket, and one before the first event also
// matches ErrSocketLost. The socket's handshake carried the call's headers.
func (s *Socket) Sample(ctx context.Context, encoded []byte, dialect Dialect, evidence protocol.EvidenceSink, hooks protocol.ProviderHooks) (*Response, error) {
	frame, err := createFrame(encoded, dialect)
	if err != nil {
		return nil, err
	}
	if hooks.ResponseComplete != nil {
		s.complete.Store(&hooks.ResponseComplete)
		defer s.complete.Store(nil)
	}
	samplermetrics.RequestStart(ctx)
	if err := s.conn.Write(ctx, websocket.MessageText, frame); err != nil {
		s.Close()
		return nil, s.lost(ctx, err)
	}
	head := protocol.HTTPResponseHead{HTTPStatus: http.StatusSwitchingProtocols, ProviderRequestID: s.requestID}
	if err := protocol.RecordProviderEvidence(ctx, evidence, head, false); err != nil {
		s.Close()
		return nil, err
	}
	if hooks.ResponseHeadRecorded != nil {
		hooks.ResponseHeadRecorded()
	}
	stream := newResponseStream(evidence)
	err = providerio.ReadMessages(ctx, s.messages, evidence, hooks, protocol.APIStyleResponses, stream.dispatch)
	kept := err != nil && ctx.Err() != nil && s.interrupt(stream.result.Events, hooks.InterruptedUsage)
	if refusal := socketRefusal(stream.result.Events, err); refusal != nil {
		return nil, refusal
	}
	if err != nil && !kept {
		s.Close()
	}
	if err != nil && len(stream.result.Events) == 0 {
		return nil, s.lost(ctx, err)
	}
	result, err := stream.finish(err)
	if err != nil {
		return nil, providerio.ProviderContextError(ctx, err)
	}
	return result, nil
}

// interrupt ends the response a cancelled call left running, as Codex does (`codex-api/src/endpoint/responses_websocket.rs`):
// once the response's ID is known it sends `response.interrupt`, then reads on until the response has ended and
// the interrupt is acknowledged. It reports whether that happened within interruptDrain with the response ending as
// interrupted or completed; the caller closes the socket otherwise. events are those the call already read.
func (s *Socket) interrupt(events []Event, usage func([]byte)) bool {
	ctx, cancel := context.WithTimeout(context.Background(), interruptDrain)
	defer cancel()
	responseID := ""
	for _, event := range events {
		if event.Type == EventCreated && event.Response != nil {
			responseID = event.Response.ID()
		}
	}
	sent, ended, acknowledged := false, false, false
	send := func() bool {
		frame, err := json.Marshal(map[string]string{"type": "response.interrupt", "response_id": responseID, "mode": "discard_partial_items"})
		sent = err == nil && s.conn.Write(ctx, websocket.MessageText, frame) == nil
		return sent
	}
	if responseID != "" && !send() {
		return false
	}
	for !ended || (sent && !acknowledged) {
		var message providerio.Message
		select {
		case received, open := <-s.messages:
			if !open || received.Err != nil {
				return false
			}
			message = received
		case <-ctx.Done():
			return false
		}
		var event struct {
			Type       EventType `json:"type"`
			ResponseID string    `json:"response_id"`
			Response   *struct {
				ID                string          `json:"id"`
				Usage             json.RawMessage `json:"usage"`
				IncompleteDetails *struct {
					Reason string `json:"reason"`
				} `json:"incomplete_details"`
			} `json:"response"`
		}
		if json.Unmarshal(message.Data, &event) != nil {
			return false
		}
		if usage != nil && event.Response != nil && len(event.Response.Usage) != 0 && string(event.Response.Usage) != "null" {
			usage(event.Response.Usage)
		}
		switch event.Type {
		case EventCreated:
			if event.Response == nil || responseID != "" {
				return false
			}
			responseID = event.Response.ID
			if !send() {
				return false
			}
		case EventInterruptAccepted:
			if !sent || event.ResponseID != responseID {
				return false
			}
			acknowledged = true
		case EventCompleted:
			ended = true
		case EventIncomplete:
			if event.Response == nil || event.Response.IncompleteDetails == nil || event.Response.IncompleteDetails.Reason != "interrupted" {
				return false
			}
			ended = true
		case EventInterruptFailed, EventFailed, EventError:
			return false
		}
	}
	return true
}

// lost is err, a failure before the call's first event. A transport failure while the call's context lives
// matches ErrSocketLost.
func (s *Socket) lost(ctx context.Context, err error) error {
	if err == io.EOF {
		err = &protocol.ProviderFailure{Kind: protocol.ProviderFailureTruncated, Message: "the Responses WebSocket closed before the response started"}
	}
	err = providerio.ProviderTransportError(ctx, err)
	var failure *protocol.ProviderFailure
	if ctx.Err() == nil && errors.As(err, &failure) &&
		(failure.Kind == protocol.ProviderFailureTransport || failure.Kind == protocol.ProviderFailureTruncated) {
		return fmt.Errorf("%w: %w", ErrSocketLost, err)
	}
	return err
}

// read delivers every message the socket receives until a read fails or ctx ends. It reads between calls too:
// the connection answers pings only while a Read is pending, and LiteLLM's server closes a socket whose ping goes
// unanswered for 20 seconds. A message that arrives between calls waits for the next one.
func (s *Socket) read(ctx context.Context, messages chan<- providerio.Message, done chan<- struct{}) {
	defer close(done)
	defer close(messages)
	for {
		_, data, err := s.conn.Read(ctx)
		if complete := s.complete.Load(); err == nil && complete != nil && providerio.IsCompletionFrame(protocol.APIStyleResponses, data) {
			(*complete)()
		}
		select {
		case messages <- providerio.Message{Data: data, Err: err, At: time.Now()}:
		case <-ctx.Done():
			return
		}
		if err != nil {
			return
		}
	}
}

// socketRefusal is the refusal a lone `error` event reports in place of a response, as Codex reads it
// (`codex-api/src/endpoint/responses_websocket.rs`): the provider, LiteLLM or the proxy rejected the frame
// before any output, for example `previous_response_not_found`. Nil for any other outcome.
func socketRefusal(events []Event, err error) *protocol.ProviderFailure {
	var failure *protocol.ProviderFailure
	if len(events) != 1 || events[0].Type != EventError || !errors.As(err, &failure) {
		return nil
	}
	var wire struct {
		Status     int `json:"status"`
		StatusCode int `json:"status_code"`
	}
	if json.Unmarshal(events[0].Raw, &wire) != nil {
		return nil
	}
	status := max(wire.Status, wire.StatusCode)
	if status < http.StatusBadRequest {
		return nil
	}
	refusal := *failure
	refusal.HTTPStatus = status
	return &refusal
}

// createFrame is encoded as a `response.create` frame. The Lite dialect's header becomes a `client_metadata`
// member, since a frame has no headers.
func createFrame(encoded []byte, dialect Dialect) ([]byte, error) {
	var request map[string]json.RawMessage
	if err := json.Unmarshal(encoded, &request); err != nil {
		return nil, fmt.Errorf("Responses request is not a JSON object: %w", err)
	}
	if _, present := request["type"]; present {
		return nil, fmt.Errorf("Responses request already has a type: %w", protocol.ErrInvalid)
	}
	request["type"] = json.RawMessage(`"response.create"`)
	if dialect == DialectLite {
		metadata := map[string]json.RawMessage{}
		if raw, present := request["client_metadata"]; present {
			if err := json.Unmarshal(raw, &metadata); err != nil {
				return nil, fmt.Errorf("Responses client_metadata is not a JSON object: %w", err)
			}
		}
		metadata[liteClientMetadataKey] = json.RawMessage(`"true"`)
		raw, err := json.Marshal(metadata)
		if err != nil {
			return nil, err
		}
		request["client_metadata"] = raw
	}
	return json.Marshal(request)
}
