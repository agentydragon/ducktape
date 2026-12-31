package session

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/sessionconfig"

	"github.com/agentydragon/ducktape/agentplane/sampler/internal/sessionstore"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/storetest"

	eventpb "github.com/agentydragon/ducktape/agentplane/proto/event"
	eventlogpb "github.com/agentydragon/ducktape/agentplane/proto/event_log"
	sessionpb "github.com/agentydragon/ducktape/agentplane/proto/session"
	samplersettings "github.com/agentydragon/ducktape/agentplane/sampler/internal/settings"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/testsupport"
	"github.com/agentydragon/ducktape/agentplane/sampler/protocol"
	"github.com/agentydragon/ducktape/agentplane/sampler/providers/anthropic"
	"github.com/agentydragon/ducktape/agentplane/sampler/samplerconfig"
	"github.com/agentydragon/ducktape/agentplane/sampler/testing/wiretest"
	"github.com/agentydragon/ducktape/agentplane/testing/eventually"
	"github.com/google/uuid"
	"github.com/lib/pq"
	"google.golang.org/protobuf/proto"
)

func TestAnthropicStreamPersistsNativeHistoryObservationsWithSourceLinks(t *testing.T) {
	store, session, owner := storetest.ClaimedSession(t, integrationDatabase)
	intentID, _, err := store.Begin(t.Context(), owner, sessionstore.IntentPayload{Kind: sessionstore.PendingIntentSampling}, nil, storetest.AttemptPolicy())
	if err != nil {
		t.Fatal(err)
	}
	stream := wiretest.SSEEventStream(
		`{"type":"message_start","message":{"id":"msg_history","role":"assistant","content":[],"usage":{"input_tokens":1}}}`,
		`{"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}}`,
		`{"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"Hello"}}`,
		`{"type":"content_block_stop","index":0}`,
		`{"type":"message_delta","delta":{"stop_reason":"end_turn","stop_sequence":null},"usage":{"output_tokens":1}}`,
		`{"type":"message_stop"}`,
	)
	response, err := anthropic.ReadStream(t.Context(), strings.NewReader(stream), &sessionstore.ResponseEvidence{Store: store, Owner: owner, IntentID: intentID, ProgressLease: storetest.AttemptPolicy().Lease}, false, protocol.ProviderHooks{})
	if err != nil {
		t.Fatal(err)
	}
	if response == nil || len(response.Message) == 0 {
		t.Fatal("Anthropic response was not reconstructed")
	}

	journal, err := store.Events(t.Context(), session.ID, 0, 4096)
	if err != nil {
		t.Fatal(err)
	}
	entries := map[uint64]*eventlogpb.EventEntry{}
	var observed []*eventpb.Event
	for _, entry := range journal {
		entries[entry.GetOrigin().GetSequence()] = entry
		event := entry.GetEvent()
		if event.GetItemStarted() != nil || event.GetTextDelta() != nil || event.GetToolArgumentsDelta() != nil || event.GetToolArguments() != nil || event.GetItemCompleted() != nil {
			observed = append(observed, event)
		}
	}

	want := []struct {
		kind        string
		observation func(*eventpb.Event) bool
	}{
		{"content_block_start", func(event *eventpb.Event) bool {
			started := event.GetItemStarted()
			return started != nil && started.GetItemId() == "msg_history#0" && started.GetKind() == eventpb.ItemKind_ITEM_KIND_ASSISTANT_TEXT
		}},
		{"content_block_delta", func(event *eventpb.Event) bool {
			delta := event.GetTextDelta()
			return delta != nil && delta.GetItemId() == "msg_history#0" && delta.GetText() == "Hello"
		}},
		{"content_block_stop", func(event *eventpb.Event) bool {
			completed := event.GetItemCompleted()
			return completed != nil && completed.GetItemId() == "msg_history#0" && completed.GetText() == "Hello"
		}},
	}
	if len(observed) != len(want) {
		t.Fatalf("got %d native observations, want %d: %+v", len(observed), len(want), observed)
	}
	for index, expectation := range want {
		event := observed[index]
		if !expectation.observation(event) {
			t.Fatalf("observation %d was not normalized as expected: %+v", index, event)
		}
		if len(event.GetSourceSequences()) != 1 {
			t.Fatalf("observation %d has no single raw source link: %+v", index, event)
		}
		source := entries[event.GetSourceSequences()[0]]
		if source == nil {
			t.Fatalf("observation %d references missing source sequence %d", index, event.GetSourceSequences()[0])
		}
		boundary := source.GetEvent().GetBoundaryRecord()
		if boundary == nil || boundary.GetBoundary() != "provider_anthropic" {
			t.Fatalf("observation %d source is not a native Anthropic boundary: %+v", index, source)
		}
		var payload struct {
			WireEvent string `json:"wire_event"`
		}
		if err := json.Unmarshal(boundary.GetPayload(), &payload); err != nil {
			t.Fatal(err)
		}
		var raw struct {
			Type string `json:"type"`
		}
		if err := json.Unmarshal([]byte(payload.WireEvent), &raw); err != nil || raw.Type != expectation.kind {
			t.Fatalf("observation %d points to %q, want %q (err=%v)", index, raw.Type, expectation.kind, err)
		}
	}
}

func TestAnthropicRequestLoggingFailurePreventsDispatch(t *testing.T) {
	store := storetest.New(t, integrationDatabase)
	setup := ""
	request := &sessionconfig.Configuration{SessionId: uuid.NewString(), Spec: &sessionpb.SessionSpec{Cwd: "/fixture", Model: "fixture-model"}, SetupScript: &setup}
	session, err := storetest.CreateSession(t, store, request, peertls.SessionsURI, protocol.APIStyleAnthropicMessages)
	if err != nil {
		t.Fatal(err)
	}
	owner, err := store.Claim(t.Context(), session.ConversationID, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.AppendInput(t.Context(), owner, "must not dispatch without the request journal"); err != nil {
		t.Fatal(err)
	}
	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		requests.Add(1)
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer server.Close()
	config := testsupport.AnthropicTestConfig()
	settings := fixtureSettings()
	settings.Models = map[string]*samplerconfig.Model{session.Model: config}
	settings.Connections = map[string]*samplerconfig.Connection{"anthropic": {BaseUrl: proto.String(server.URL), Auth: testsupport.AnthropicAPIKeyAuth("fixture-key")}}
	if _, err := store.DB().ExecContext(t.Context(), `ALTER TABLE sampler_intent ADD CONSTRAINT reject_test_intent CHECK (false)`); err != nil {
		t.Fatal(err)
	}
	codeHost, _ := newFakeCodeModeManager(t)
	runtime := &Driver{store: store, settings: settings, providerClients: samplersettings.NewProviderClients(settings.Connections), codeHost: codeHost, slot: testSlot{}}
	_, dispatchErr := advanceFixture(t, runtime, owner, nil, session)
	var constraint *pq.Error
	if !errors.As(dispatchErr, &constraint) || constraint.Code != "23514" || constraint.Constraint != "reject_test_intent" {
		t.Fatalf("expected the injected intent-journal constraint failure, got %v", dispatchErr)
	}
	if requests.Load() != 0 {
		t.Fatal("provider was called before request evidence committed")
	}
	conversation, err := store.Read(t.Context(), owner)
	if err != nil {
		t.Fatal(err)
	}
	if conversation.Pending != nil {
		t.Fatal("failed intent insert left a pending remote effect")
	}
}

func TestAnthropicEvidenceFailureAfterPrefixLeavesIntentUnresolved(t *testing.T) {
	store, session, owner := storetest.ClaimedSession(t, integrationDatabase)
	intent, _, err := store.Begin(t.Context(), owner, sessionstore.IntentPayload{Kind: sessionstore.PendingIntentSampling}, nil, storetest.AttemptPolicy())
	if err != nil {
		t.Fatal(err)
	}
	resume := make(chan struct{})
	var release sync.Once
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, wiretest.SSEEventStream(`{"type":"message_start","message":{"id":"msg_evidence_failure","role":"assistant","content":[],"usage":{"input_tokens":1}}}`))
		w.(http.Flusher).Flush()
		select {
		case <-resume:
		case <-r.Context().Done():
			return
		}
		_, _ = io.WriteString(w, wiretest.SSEEventStream(`{"type":"content_block_start","index":0,"content_block":{"type":"text","text":"uncommitted"}}`))
		w.(http.Flusher).Flush()
	}))
	defer server.Close()
	defer release.Do(func() { close(resume) })
	finished := make(chan error, 1)
	go func() {
		response, err := anthropic.Sample(t.Context(), server.Client(), server.URL, testsupport.AnthropicTestConfig().GetAnthropicMessages(), []byte(`{}`), &sessionstore.ResponseEvidence{Store: store, Owner: owner, IntentID: intent, ProgressLease: storetest.AttemptPolicy().Lease}, map[string]string{"x-api-key": "fixture-key"}, false, protocol.ProviderHooks{})
		if response != nil {
			finished <- errors.New("response completed after evidence failure")
			return
		}
		finished <- err
	}()
	// Wait for a native event, rather than merely the HTTP/transport metadata, to be durable.
	eventually.Within(t, 5*time.Second, func() (bool, string) {
		journal, err := store.Events(t.Context(), session.ID, 0, 4096)
		if err != nil {
			t.Fatal(err)
		}
		for _, entry := range journal {
			if entry.GetEvent().GetBoundaryRecord().GetBoundary() == "provider_anthropic" {
				return true, ""
			}
		}
		return false, "native prefix was not committed"
	})
	current, err := store.GetSession(t.Context(), session.ID, "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.DB().ExecContext(t.Context(), fmt.Sprintf(`ALTER TABLE sampler_event ADD CONSTRAINT reject_test_event CHECK (sequence <= %d)`, current.Cursor)); err != nil {
		t.Fatal(err)
	}
	release.Do(func() { close(resume) })
	select {
	case err := <-finished:
		if err == nil {
			t.Fatal("provider evidence failure was ignored")
		}
	case <-time.After(5 * time.Second):
		t.Fatal("provider did not stop after evidence failure")
	}
	conversation, err := store.Read(t.Context(), owner)
	if err != nil {
		t.Fatal(err)
	}
	if conversation.Pending == nil || conversation.Pending.ID != intent {
		t.Fatal("dispatched request lost its unresolved intent")
	}
	var settled bool
	if err := store.DB().QueryRowContext(t.Context(), `SELECT result_proto IS NOT NULL FROM sampler_intent WHERE id=$1`, intent).Scan(&settled); err != nil {
		t.Fatal(err)
	}
	if settled {
		t.Fatal("evidence failure settled an unobserved result")
	}
}

func TestAnthropicInvalidBlockStartIsPersistedWithoutHistoryObservation(t *testing.T) {
	store, session, owner := storetest.ClaimedSession(t, integrationDatabase)
	intentID, _, err := store.Begin(t.Context(), owner, sessionstore.IntentPayload{Kind: sessionstore.PendingIntentSampling}, nil, storetest.AttemptPolicy())
	if err != nil {
		t.Fatal(err)
	}
	invalidStart := `{"type":"content_block_start","index":0,"content_block":{"type":"text"}}`
	stream := wiretest.SSEEventStream(
		`{"type":"message_start","message":{"id":"msg_invalid","role":"assistant","content":[],"usage":{"input_tokens":1}}}`,
		invalidStart,
	)
	response, err := anthropic.ReadStream(t.Context(), strings.NewReader(stream), &sessionstore.ResponseEvidence{Store: store, Owner: owner, IntentID: intentID, ProgressLease: storetest.AttemptPolicy().Lease}, false, protocol.ProviderHooks{})
	var failure *protocol.ProviderFailure
	if response != nil || !errors.As(err, &failure) || failure.Kind != protocol.ProviderFailureMalformedOutput {
		t.Fatalf("invalid block start outcome=%+v err=%v; want malformed output", response, err)
	}

	journal, err := store.Events(t.Context(), session.ID, 0, 4096)
	if err != nil {
		t.Fatal(err)
	}
	rawPersisted, observed := false, false
	for _, entry := range journal {
		event := entry.GetEvent()
		if boundary := event.GetBoundaryRecord(); boundary != nil {
			var payload struct {
				WireEvent string `json:"wire_event"`
			}
			if err := json.Unmarshal(boundary.GetPayload(), &payload); err != nil {
				t.Fatal(err)
			}
			rawPersisted = rawPersisted || payload.WireEvent == invalidStart
		}
		observed = observed || event.GetItemStarted() != nil || event.GetTextDelta() != nil || event.GetItemCompleted() != nil
	}
	if !rawPersisted || observed {
		t.Fatalf("invalid native event should remain raw evidence only: rawPersisted=%v observed=%v", rawPersisted, observed)
	}
}
