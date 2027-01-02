package residentruntime

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/coder/websocket"

	"github.com/agentydragon/ducktape/agentplane/sampler/api/samplerpb"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/intentrecord"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/storetest"
	"github.com/agentydragon/ducktape/agentplane/sampler/providers/responses"
	"github.com/agentydragon/ducktape/agentplane/sampler/samplerconfig"
	"google.golang.org/protobuf/proto"
)

// socketFrame is one `response.create` frame as the fake provider read it, with the socket it came on.
type socketFrame struct {
	continuationRequest
	Type           string            `json:"type"`
	ResponseID     string            `json:"response_id"`
	Mode           string            `json:"mode"`
	ClientMetadata map[string]string `json:"client_metadata"`
	socket         int32
}

func TestSteeringInterruptsWebSocketAndKeepsUsage(t *testing.T) {
	store := storetest.New(t, integrationDatabase)
	session := storetest.OpenSession(t, store)
	const turn, newInput = "fixture-socket-steering", "fixture notice on socket"
	frames := make(chan socketFrame, 3)
	var sockets atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if req.Method != http.MethodGet {
			t.Error("steering unexpectedly used the HTTP fallback")
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		responded := false
		acceptSocketFrames(t, w, req, sockets.Add(1), func(conn *websocket.Conn, frame socketFrame) bool {
			frames <- frame
			write := func(data string) {
				if err := conn.Write(t.Context(), websocket.MessageText, []byte(data)); err != nil {
					t.Error(err)
				}
			}
			switch {
			case !responded && frame.Type == "response.create":
				responded = true
				write(`{"type":"response.created","response":{"id":"fixture-cut-response","status":"in_progress"}}`)
				write(`{"type":"response.output_item.done","item":{"id":"fixture-cut-item","type":"message","role":"assistant","content":[{"type":"output_text","text":"fixture discarded socket content"}]}}`)
			case frame.Type == "response.interrupt":
				write(`{"type":"response.interrupt.accepted","response_id":"fixture-cut-response"}`)
				write(`{"type":"response.incomplete","response":{"id":"fixture-cut-response","status":"incomplete","incomplete_details":{"reason":"interrupted"},"usage":{"output_tokens":9}}}`)
			case frame.Type == "response.create":
				writeSocketSuccess(t, conn, "fixture-steering-replacement", "fixture kept result")
			}
			return true
		})
	}))
	t.Cleanup(server.Close)
	settings := providerSamplingSettings(server.URL, 1)
	useWebSocket(settings.Settings).Continuation = samplerconfig.ResponsesContinuation_RESPONSES_CONTINUATION_PREVIOUS_RESPONSE.Enum()
	runtime, _ := startProviderSamplingRuntimeWithOptions(t, store, settings, cutSamplingInput)
	first := admitAndReceive(t, store, runtime, session.ID, turn, "fixture original input", frames)
	storetest.AdmitInput(t, store, session.ID, "fixture-new-socket-input", newInput)
	interrupt := receive(t, frames)
	if interrupt.Type != "response.interrupt" || interrupt.Mode != "discard_partial_items" || interrupt.ResponseID != "fixture-cut-response" {
		t.Fatalf("wrong interrupt frame: %+v", interrupt)
	}
	second := receive(t, frames)
	if second.Type != "response.create" || second.socket != first.socket || second.PreviousResponseID != "" ||
		!strings.Contains(second.input(), newInput) || strings.Contains(second.input(), "fixture discarded socket content") {
		t.Fatalf("replacement response did not start on the retained socket with full context: %+v", second)
	}
	waitProviderCommandOutcome(t, store, session.ID, turn, samplerpb.CommandOutcome_COMMAND_OUTCOME_APPLIED)
	var wire []byte
	if err := store.DB().QueryRowContext(t.Context(), `SELECT i.result_proto FROM sampler_provider_attempt a
		JOIN sampler_model_step s USING (step_id) JOIN sampler_intent i ON i.id=a.intent_id
		WHERE s.command_id=$1 AND a.result_status='steered'`, turn).Scan(&wire); err != nil {
		t.Fatal(err)
	}
	var result intentrecord.ProviderResult
	if err := proto.Unmarshal(wire, &result); err != nil {
		t.Fatal(err)
	}
	usage := result.GetSteered().GetUsage()
	if len(usage) != 1 || string(usage[0]) != `{"output_tokens":9}` {
		t.Fatalf("usage in interrupt drain not retained: %q", usage)
	}
}

func writeSocketSuccess(t *testing.T, conn *websocket.Conn, responseID, text string) {
	t.Helper()
	item := responses.Item{
		Type: responses.ItemMessage, ID: responseID + "-item", Role: "assistant",
		Content: json.RawMessage(fmt.Sprintf(`[{"type":"output_text","text":%q}]`, text)),
	}
	for _, event := range []any{
		map[string]any{"type": responses.EventOutputItemDone, "item": item},
		map[string]any{"type": responses.EventCompleted, "response": map[string]any{"id": responseID, "status": "completed"}},
	} {
		wire, err := json.Marshal(event)
		if err != nil {
			t.Error(err)
			return
		}
		if err := conn.Write(t.Context(), websocket.MessageText, wire); err != nil {
			t.Errorf("write provider event: %v", err)
			return
		}
	}
}

// acceptSocketFrames accepts a WebSocket and hands each frame it reads to answer, until answer returns false or the
// socket closes.
func acceptSocketFrames(t *testing.T, w http.ResponseWriter, r *http.Request, socket int32, answer func(*websocket.Conn, socketFrame) bool) {
	t.Helper()
	conn, err := websocket.Accept(w, r, nil)
	if err != nil {
		t.Errorf("accept WebSocket: %v", err)
		return
	}
	defer conn.CloseNow()
	conn.SetReadLimit(64 << 20)
	for {
		_, data, err := conn.Read(t.Context())
		if err != nil {
			return
		}
		frame := socketFrame{socket: socket}
		if err := json.Unmarshal(data, &frame); err != nil {
			t.Errorf("decode frame: %v", err)
			return
		}
		if !answer(conn, frame) {
			return
		}
	}
}

func useWebSocket(settings *samplerconfig.Settings) *samplerconfig.Responses {
	route := settings.Models["fixture-model"].GetResponses()
	route.Transport = samplerconfig.ResponsesTransport_RESPONSES_TRANSPORT_WEBSOCKET.Enum()
	return route
}

func TestRuntimeContinuesOnItsWebSocket(t *testing.T) {
	store := storetest.New(t, integrationDatabase)
	session := storetest.OpenSession(t, store)
	frames := make(chan socketFrame, 8)
	handshakes := make(chan http.Header, 4)
	var sockets, calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			t.Errorf("provider request %s %s, want only WebSocket handshakes", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		handshakes <- r.Header.Clone()
		acceptSocketFrames(t, w, r, sockets.Add(1), func(conn *websocket.Conn, frame socketFrame) bool {
			call := calls.Add(1)
			frames <- frame
			switch call {
			case 3:
				// The refusal Codex reads as a lone error event once the socket no longer holds the response.
				if err := conn.Write(t.Context(), websocket.MessageText, []byte(`{"type":"error","status":400,"error":{"type":"invalid_request_error",`+
					`"code":"previous_response_not_found","message":"Previous response not found."}}`)); err != nil {
					t.Errorf("write refusal: %v", err)
				}
				return true
			case 5:
				writeSocketSuccess(t, conn, fmt.Sprintf("fixture-response-%d", call), "fixture answer")
				// Close the socket while it sits idle, as a provider does at its idle or age limit.
				return false
			}
			writeSocketSuccess(t, conn, fmt.Sprintf("fixture-response-%d", call), "fixture answer")
			return true
		})
	}))
	t.Cleanup(server.Close)
	settings := providerSamplingSettings(server.URL, 1)
	// Without store: the socket holds the previous response.
	useWebSocket(settings.Settings).Continuation = samplerconfig.ResponsesContinuation_RESPONSES_CONTINUATION_PREVIOUS_RESPONSE.Enum()
	runtime, _ := startProviderSamplingRuntime(t, store, settings)

	const firstInput, secondInput, thirdInput, fourthInput = "first fixture input", "second fixture input", "third fixture input", "fourth fixture input"
	first := admitAndReceive(t, store, runtime, session.ID, "first-fixture-command", firstInput, frames)
	if first.Type != "response.create" || first.PreviousResponseID != "" || first.Store || !strings.Contains(first.input(), firstInput) {
		t.Fatalf("first frame is not a full unstored response.create: %+v", first)
	}
	if first.ClientMetadata["ws_request_header_x_openai_internal_codex_responses_lite"] != "true" {
		t.Fatalf("first frame client_metadata=%v, want the Lite flag", first.ClientMetadata)
	}
	handshake := receive(t, handshakes)
	if handshake.Get("Authorization") != "Bearer fixture-credential" || handshake.Get("x-agentplane-session-id") != session.ID ||
		handshake.Get("OpenAI-Beta") != "responses_websockets=2026-02-06" {
		t.Fatalf("handshake headers=%v, want the credential, Session and WebSocket beta", handshake)
	}
	waitProviderCommandOutcome(t, store, session.ID, "first-fixture-command", samplerpb.CommandOutcome_COMMAND_OUTCOME_APPLIED)

	second := admitAndReceive(t, store, runtime, session.ID, "second-fixture-command", secondInput, frames)
	if second.socket != first.socket || second.PreviousResponseID != "fixture-response-1" {
		t.Fatalf("second frame (socket %d, previous_response_id=%q) does not continue the first response on its socket", second.socket, second.PreviousResponseID)
	}
	if input := second.input(); !strings.Contains(input, secondInput) || strings.Contains(input, firstInput) || strings.Contains(input, "fixture-response-1-item") {
		t.Fatalf("second frame input is not only the new items: %s", input)
	}
	waitProviderCommandOutcome(t, store, session.ID, "second-fixture-command", samplerpb.CommandOutcome_COMMAND_OUTCOME_APPLIED)

	refused := admitAndReceive(t, store, runtime, session.ID, "third-fixture-command", thirdInput, frames)
	if refused.PreviousResponseID != "fixture-response-2" {
		t.Fatalf("third frame previous_response_id=%q, want the second response", refused.PreviousResponseID)
	}
	resent := receive(t, frames)
	if input := resent.input(); resent.socket != first.socket || resent.PreviousResponseID != "" || !strings.Contains(input, firstInput) ||
		!strings.Contains(input, secondInput) || !strings.Contains(input, thirdInput) {
		t.Fatalf("resend after the refusal is not a full frame on the same socket: %+v", resent)
	}
	waitProviderCommandOutcome(t, store, session.ID, "third-fixture-command", samplerpb.CommandOutcome_COMMAND_OUTCOME_APPLIED)
	assertOneProviderAttempt(t, store, "third-fixture-command")

	// The fourth call's socket closes after its response, so the fifth goes on a new one.
	fourth := admitAndReceive(t, store, runtime, session.ID, "fourth-fixture-command", fourthInput, frames)
	if fourth.socket != first.socket || fourth.PreviousResponseID != "fixture-response-4" {
		t.Fatalf("fourth frame (socket %d, previous_response_id=%q) does not continue the resent response", fourth.socket, fourth.PreviousResponseID)
	}
	waitProviderCommandOutcome(t, store, session.ID, "fourth-fixture-command", samplerpb.CommandOutcome_COMMAND_OUTCOME_APPLIED)
	fifth := admitAndReceive(t, store, runtime, session.ID, "fifth-fixture-command", "fifth fixture input", frames)
	if input := fifth.input(); fifth.socket == first.socket || fifth.PreviousResponseID != "" || !strings.Contains(input, firstInput) || !strings.Contains(input, fourthInput) {
		t.Fatalf("fifth frame (socket %d) is not a full frame on a new socket: %+v", fifth.socket, fifth)
	}
	receive(t, handshakes)
	waitProviderCommandOutcome(t, store, session.ID, "fifth-fixture-command", samplerpb.CommandOutcome_COMMAND_OUTCOME_APPLIED)
	assertOneProviderAttempt(t, store, "fifth-fixture-command")
}

func TestRuntimeSamplesOverHTTPWhenTheWebSocketHandshakeFails(t *testing.T) {
	store := storetest.New(t, integrationDatabase)
	session := storetest.OpenSession(t, store)
	requests := make(chan continuationRequest, 4)
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method == http.MethodGet {
			// What a hop that does not relay WebSockets answers.
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		var request continuationRequest
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
			t.Errorf("decode provider request: %v", err)
			return
		}
		requests <- request
		if err := writeSamplingSuccess(w, fmt.Sprintf("fixture-response-%d", calls.Add(1)), "fixture answer"); err != nil {
			t.Errorf("write provider success: %v", err)
		}
	}))
	t.Cleanup(server.Close)
	settings := providerSamplingSettings(server.URL, 1)
	useWebSocket(settings.Settings).Continuation = samplerconfig.ResponsesContinuation_RESPONSES_CONTINUATION_PREVIOUS_RESPONSE.Enum()
	runtime, _ := startProviderSamplingRuntime(t, store, settings)

	const firstInput, secondInput = "first fixture input", "second fixture input"
	admitAndReceive(t, store, runtime, session.ID, "first-fixture-command", firstInput, requests)
	waitProviderCommandOutcome(t, store, session.ID, "first-fixture-command", samplerpb.CommandOutcome_COMMAND_OUTCOME_APPLIED)
	second := admitAndReceive(t, store, runtime, session.ID, "second-fixture-command", secondInput, requests)
	if input := second.input(); second.PreviousResponseID != "" || !strings.Contains(input, firstInput) || !strings.Contains(input, secondInput) {
		t.Fatalf("second HTTP request is not full: %+v", second)
	}
	waitProviderCommandOutcome(t, store, session.ID, "second-fixture-command", samplerpb.CommandOutcome_COMMAND_OUTCOME_APPLIED)
}

func TestRuntimeSendsFullFramesOnAWebSocketWithoutContinuation(t *testing.T) {
	store := storetest.New(t, integrationDatabase)
	session := storetest.OpenSession(t, store)
	frames := make(chan socketFrame, 4)
	var sockets, calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		acceptSocketFrames(t, w, r, sockets.Add(1), func(conn *websocket.Conn, frame socketFrame) bool {
			frames <- frame
			writeSocketSuccess(t, conn, fmt.Sprintf("fixture-response-%d", calls.Add(1)), "fixture answer")
			return true
		})
	}))
	t.Cleanup(server.Close)
	settings := providerSamplingSettings(server.URL, 1)
	useWebSocket(settings.Settings)
	runtime, _ := startProviderSamplingRuntime(t, store, settings)

	const firstInput, secondInput = "first fixture input", "second fixture input"
	first := admitAndReceive(t, store, runtime, session.ID, "first-fixture-command", firstInput, frames)
	waitProviderCommandOutcome(t, store, session.ID, "first-fixture-command", samplerpb.CommandOutcome_COMMAND_OUTCOME_APPLIED)
	second := admitAndReceive(t, store, runtime, session.ID, "second-fixture-command", secondInput, frames)
	if input := second.input(); second.socket != first.socket || second.PreviousResponseID != "" || !strings.Contains(input, firstInput) ||
		!strings.Contains(input, secondInput) {
		t.Fatalf("second frame is not a full frame on the first socket: %+v", second)
	}
	waitProviderCommandOutcome(t, store, session.ID, "second-fixture-command", samplerpb.CommandOutcome_COMMAND_OUTCOME_APPLIED)
}
