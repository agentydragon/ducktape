package residentruntime

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/agentydragon/ducktape/agentplane/sampler/api/samplerpb"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/sessionstore"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/storetest"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/testsupport"
	"github.com/agentydragon/ducktape/agentplane/sampler/protocol"
	"github.com/agentydragon/ducktape/agentplane/sampler/samplerconfig"
	"github.com/agentydragon/ducktape/agentplane/sampler/testing/wiretest"
	"google.golang.org/protobuf/proto"
)

type continuationRequest struct {
	PreviousResponseID string            `json:"previous_response_id"`
	Store              bool              `json:"store"`
	Input              []json.RawMessage `json:"input"`
}

func (request continuationRequest) input() string {
	parts := make([]string, 0, len(request.Input))
	for _, item := range request.Input {
		parts = append(parts, string(item))
	}
	return strings.Join(parts, "\n")
}

func admitAndReceive[R any](t *testing.T, store *sessionstore.Store, runtime *Runtime, sessionID, commandID, text string, requests <-chan R) R {
	t.Helper()
	storetest.AdmitInput(t, store, sessionID, commandID, text)
	runtime.Wake(sessionID)
	return receive(t, requests)
}

func receive[R any](t *testing.T, requests <-chan R) R {
	t.Helper()
	select {
	case request := <-requests:
		return request
	case <-t.Context().Done():
		t.Fatal("test ended before the provider request")
	}
	var zero R
	return zero
}

// assertOneProviderAttempt checks that a refused continuation was resent inside the command's first attempt.
func assertOneProviderAttempt(t *testing.T, store *sessionstore.Store, commandID string) {
	t.Helper()
	var attempts int
	if err := store.DB().QueryRowContext(t.Context(), `SELECT max(a.attempt_no) FROM sampler_provider_attempt a JOIN sampler_model_step s USING (step_id)
		WHERE s.command_id=$1 AND s.kind=$2`,
		commandID, string(sessionstore.IntentSampling)).Scan(&attempts); err != nil {
		t.Fatal(err)
	}
	if attempts != 1 {
		t.Fatalf("command %s used %d provider attempts, want the resend inside the first", commandID, attempts)
	}
}

func TestRuntimeContinuesPreviousResponseWithOnlyNewItems(t *testing.T) {
	store := storetest.New(t, integrationDatabase)
	session := storetest.OpenSession(t, store)
	requests := make(chan continuationRequest, 4)
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var request continuationRequest
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
			t.Errorf("decode provider request: %v", err)
			return
		}
		call := calls.Add(1)
		requests <- request
		if call == 3 {
			// OpenAI's refusal once the previous response has expired.
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusBadRequest)
			_, _ = w.Write([]byte(`{"error":{"message":"Previous response not found.","type":"invalid_request_error",` +
				`"param":"previous_response_id","code":"previous_response_not_found"}}`))
			return
		}
		if err := writeSamplingSuccess(w, fmt.Sprintf("fixture-response-%d", call), "fixture answer"); err != nil {
			t.Errorf("write provider success: %v", err)
		}
	}))
	t.Cleanup(server.Close)
	settings := providerSamplingSettings(server.URL, 1)
	route := settings.Models["fixture-model"].GetResponses()
	route.Store = proto.Bool(true)
	route.Continuation = samplerconfig.ResponsesContinuation_RESPONSES_CONTINUATION_PREVIOUS_RESPONSE.Enum()
	runtime, _ := startProviderSamplingRuntime(t, store, settings)

	const firstInput, secondInput, thirdInput = "first fixture input", "second fixture input", "third fixture input"
	first := admitAndReceive(t, store, runtime, session.ID, "first-fixture-command", firstInput, requests)
	if first.PreviousResponseID != "" || !first.Store || !strings.Contains(first.input(), firstInput) {
		t.Fatalf("first request is not a full stored request: %+v", first)
	}
	waitProviderCommandOutcome(t, store, session.ID, "first-fixture-command", samplerpb.CommandOutcome_COMMAND_OUTCOME_APPLIED)

	second := admitAndReceive(t, store, runtime, session.ID, "second-fixture-command", secondInput, requests)
	if second.PreviousResponseID != "fixture-response-1" {
		t.Fatalf("second request previous_response_id=%q, want the first response", second.PreviousResponseID)
	}
	if input := second.input(); !strings.Contains(input, secondInput) || strings.Contains(input, firstInput) || strings.Contains(input, "fixture-response-1-item") {
		t.Fatalf("second request input is not only the new items: %s", input)
	}
	waitProviderCommandOutcome(t, store, session.ID, "second-fixture-command", samplerpb.CommandOutcome_COMMAND_OUTCOME_APPLIED)

	refused := admitAndReceive(t, store, runtime, session.ID, "third-fixture-command", thirdInput, requests)
	if refused.PreviousResponseID != "fixture-response-2" {
		t.Fatalf("third request previous_response_id=%q, want the second response", refused.PreviousResponseID)
	}
	resent := receive(t, requests)
	if input := resent.input(); resent.PreviousResponseID != "" || !strings.Contains(input, firstInput) || !strings.Contains(input, secondInput) || !strings.Contains(input, thirdInput) {
		t.Fatalf("resend after the refusal is not a full request: %+v", resent)
	}
	waitProviderCommandOutcome(t, store, session.ID, "third-fixture-command", samplerpb.CommandOutcome_COMMAND_OUTCOME_APPLIED)
	assertOneProviderAttempt(t, store, "third-fixture-command")
}

type threadRequest struct {
	Beta   string  `json:"-"`
	System *string `json:"system"`
	Thread struct {
		Type              string `json:"type"`
		PreviousMessageID string `json:"previous_message_id"`
	} `json:"thread"`
	Messages []json.RawMessage `json:"messages"`
}

func (request threadRequest) messages() string {
	parts := make([]string, 0, len(request.Messages))
	for _, message := range request.Messages {
		parts = append(parts, string(message))
	}
	return strings.Join(parts, "\n")
}

func writeAnthropicSuccess(w http.ResponseWriter, messageID, text string) error {
	w.Header().Set("Content-Type", "text/event-stream")
	_, err := io.WriteString(w, wiretest.SSEEventStream(
		fmt.Sprintf(`{"type":"message_start","message":{"id":%q,"type":"message","role":"assistant","model":"claude-test","content":[],"usage":{"input_tokens":1}}}`, messageID),
		`{"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}}`,
		fmt.Sprintf(`{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":%q}}`, text),
		`{"type":"content_block_stop","index":0}`,
		`{"type":"message_delta","delta":{"stop_reason":"end_turn","stop_sequence":null},"usage":{"output_tokens":1}}`,
		`{"type":"message_stop"}`,
	))
	return err
}

func TestRuntimeContinuesAnthropicThreadWithOnlyNewMessages(t *testing.T) {
	store := storetest.New(t, integrationDatabase)
	session, err := storetest.CreateSession(t, store, testsupport.SessionConfig(""), "fixture-account", protocol.APIStyleAnthropicMessages)
	if err != nil {
		t.Fatal(err)
	}
	requests := make(chan threadRequest, 4)
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		request := threadRequest{Beta: r.Header.Get("anthropic-beta")}
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
			t.Errorf("decode provider request: %v", err)
			return
		}
		call := calls.Add(1)
		requests <- request
		if call == 3 {
			// Anthropic's refusal once the thread has expired.
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusNotFound)
			_, _ = w.Write([]byte(`{"type":"error","error":{"type":"not_found_error","message":"Thread not found.",` +
				`"details":{"error_code":"thread_not_found"}}}`))
			return
		}
		if err := writeAnthropicSuccess(w, fmt.Sprintf("msg_fixture_%d", call), "fixture answer"); err != nil {
			t.Errorf("write provider success: %v", err)
		}
	}))
	t.Cleanup(server.Close)
	settings := providerSamplingSettings(server.URL, 1)
	settings.Connections["provider"].Auth = testsupport.AnthropicAPIKeyAuth("fixture-credential")
	route := testsupport.AnthropicTestConfig()
	route.Connection = proto.String("provider")
	route.AnthropicMessages.MessageThreads = proto.Bool(true)
	settings.Models["fixture-model"] = route
	runtime, _ := startProviderSamplingRuntime(t, store, settings)

	const firstInput, secondInput, thirdInput = "first fixture input", "second fixture input", "third fixture input"
	first := admitAndReceive(t, store, runtime, session.ID, "first-fixture-command", firstInput, requests)
	if first.Thread.Type != "create" || first.System == nil || !strings.Contains(first.messages(), firstInput) || !strings.Contains(first.Beta, "message-threads-2026-08-12") {
		t.Fatalf("first request does not create a thread with the full context: %+v", first)
	}
	waitProviderCommandOutcome(t, store, session.ID, "first-fixture-command", samplerpb.CommandOutcome_COMMAND_OUTCOME_APPLIED)

	second := admitAndReceive(t, store, runtime, session.ID, "second-fixture-command", secondInput, requests)
	if second.Thread.Type != "continue" || second.Thread.PreviousMessageID != "msg_fixture_1" || second.System != nil {
		t.Fatalf("second request does not continue the first response's thread: %+v", second)
	}
	if messages := second.messages(); !strings.Contains(messages, secondInput) || strings.Contains(messages, firstInput) || strings.Contains(messages, "fixture answer") {
		t.Fatalf("second request messages are not only the new ones: %s", messages)
	}
	waitProviderCommandOutcome(t, store, session.ID, "second-fixture-command", samplerpb.CommandOutcome_COMMAND_OUTCOME_APPLIED)

	refused := admitAndReceive(t, store, runtime, session.ID, "third-fixture-command", thirdInput, requests)
	if refused.Thread.Type != "continue" || refused.Thread.PreviousMessageID != "msg_fixture_2" {
		t.Fatalf("third request does not continue the second response's thread: %+v", refused)
	}
	resent := receive(t, requests)
	if messages := resent.messages(); resent.Thread.Type != "create" || resent.System == nil || !strings.Contains(messages, firstInput) ||
		!strings.Contains(messages, secondInput) || !strings.Contains(messages, thirdInput) {
		t.Fatalf("resend after the refusal is not a full thread create: %+v", resent)
	}
	waitProviderCommandOutcome(t, store, session.ID, "third-fixture-command", samplerpb.CommandOutcome_COMMAND_OUTCOME_APPLIED)
	assertOneProviderAttempt(t, store, "third-fixture-command")
}
