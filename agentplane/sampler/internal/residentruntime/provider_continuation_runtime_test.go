package residentruntime

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/agentydragon/ducktape/agentplane/sampler/api/samplerpb"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/sessionstore"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/storetest"
	"github.com/agentydragon/ducktape/agentplane/sampler/samplerconfig"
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

func admitAndReceive(t *testing.T, store *sessionstore.Store, runtime *Runtime, sessionID, commandID, text string, requests <-chan continuationRequest) continuationRequest {
	t.Helper()
	storetest.AdmitInput(t, store, sessionID, commandID, text)
	runtime.Wake(sessionID)
	select {
	case request := <-requests:
		return request
	case <-t.Context().Done():
		t.Fatal("test ended before the provider request")
	}
	return continuationRequest{}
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
	var resent continuationRequest
	select {
	case resent = <-requests:
	case <-t.Context().Done():
		t.Fatal("test ended before the full resend")
	}
	if input := resent.input(); resent.PreviousResponseID != "" || !strings.Contains(input, firstInput) || !strings.Contains(input, secondInput) || !strings.Contains(input, thirdInput) {
		t.Fatalf("resend after the refusal is not a full request: %+v", resent)
	}
	waitProviderCommandOutcome(t, store, session.ID, "third-fixture-command", samplerpb.CommandOutcome_COMMAND_OUTCOME_APPLIED)
	var attempts int
	if err := store.DB().QueryRowContext(t.Context(), `SELECT max(a.attempt_no) FROM sampler_provider_attempt a JOIN sampler_model_step s USING (step_id)
		WHERE s.command_id=$1 AND s.kind=$2`,
		"third-fixture-command", string(sessionstore.IntentSampling)).Scan(&attempts); err != nil {
		t.Fatal(err)
	}
	if attempts != 1 {
		t.Fatalf("third command used %d provider attempts, want the resend inside the first", attempts)
	}
}
