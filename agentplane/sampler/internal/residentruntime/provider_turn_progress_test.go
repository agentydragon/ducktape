package residentruntime

import (
	"encoding/json"
	"fmt"
	"net/http"
	"sync"
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/sampler/internal/sessionstore"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/storetest"
	"github.com/agentydragon/ducktape/agentplane/testing/channeltest"
	"github.com/agentydragon/ducktape/agentplane/testing/eventually"

	samplerpb "github.com/agentydragon/ducktape/agentplane/sampler/api/samplerpb"
	samplersettings "github.com/agentydragon/ducktape/agentplane/sampler/internal/settings"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/testsupport"
	"github.com/agentydragon/ducktape/agentplane/sampler/providers/responses"
	"github.com/agentydragon/ducktape/agentplane/sampler/samplerconfig"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/durationpb"
)

func writeProviderTurnEvent(w http.ResponseWriter, flusher http.Flusher, event any) error {
	wire, err := json.Marshal(event)
	if err != nil {
		return err
	}
	if _, err := fmt.Fprintf(w, "data: %s\n\n", wire); err != nil {
		return err
	}
	flusher.Flush()
	return nil
}

// providerTurnProgressResponse emits semantic progress and leaves the response
// open until the test permits completion or the turn cancels the request.
func providerTurnProgressResponse(w http.ResponseWriter, r *http.Request, complete <-chan struct{}) error {
	flusher, ok := w.(http.Flusher)
	if !ok {
		return fmt.Errorf("test HTTP writer %T does not support streaming flush", w)
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.WriteHeader(http.StatusOK)
	flusher.Flush()

	itemID := "long-progress-message"
	item := responses.Item{Type: responses.ItemMessage, ID: itemID, Role: "assistant"}
	if err := writeProviderTurnEvent(w, flusher, map[string]any{"type": responses.EventOutputItemAdded, "item": item}); err != nil {
		return err
	}
	for range 8 {
		if err := writeProviderTurnEvent(w, flusher, map[string]any{
			"type": "response.output_text.delta", "item_id": itemID, "delta": "progress ",
		}); err != nil {
			return err
		}
	}
	select {
	case <-complete:
	case <-r.Context().Done():
		return r.Context().Err()
	}
	item.Content = json.RawMessage(`[{"type":"output_text","text":"progress progress progress progress progress progress progress progress "}]`)
	if err := writeProviderTurnEvent(w, flusher, map[string]any{"type": responses.EventOutputItemDone, "item": item}); err != nil {
		return err
	}
	if err := writeProviderTurnEvent(w, flusher, map[string]any{
		"type":     responses.EventCompleted,
		"response": map[string]any{"id": "long-progress-response", "status": "completed"},
	}); err != nil {
		return err
	}
	return nil
}

func TestRuntimeRenewsOnProviderProgressAndPublishesOnCompletion(t *testing.T) {
	t.Run("unlimited", func(t *testing.T) { checkRuntimeTurnProgress(t, nil) })
	t.Run("configured limit", func(t *testing.T) {
		checkRuntimeTurnProgress(t, durationpb.New(3*time.Second))
	})
}

func checkRuntimeTurnProgress(t *testing.T, turnTimeout *durationpb.Duration) {
	t.Helper()
	store := storetest.New(t, integrationDatabase)
	session := storetest.OpenSession(t, store)
	initialLease := make(chan time.Time, 1)
	complete := make(chan struct{})
	var release sync.Once
	finish := func() { release.Do(func() { close(complete) }) }
	streamStopped := make(chan struct{})
	// The fixture controls progress and completion; the provider silence
	// deadline is not part of this test.
	const idleTimeout = time.Minute
	provider := newMockProviderServer(t, 1, func(w http.ResponseWriter, r *http.Request, request recordedProviderRequest) {
		if request.Number != 1 {
			t.Errorf("runtime dispatched more than one provider request")
			return
		}
		defer close(streamStopped)
		var lease time.Time
		// Give the attempt a live deadline below the progress budget without
		// waiting for time to pass during the response.
		if err := store.DB().QueryRowContext(r.Context(), `UPDATE sampler_provider_attempt a
			SET lease_until=clock_timestamp()+interval '30 seconds'
			FROM sampler_model_step s, sampler_intent i
			WHERE a.step_id=s.step_id AND a.intent_id=i.id
				AND s.command_id=$1 AND s.kind='sampling' AND i.result_proto IS NULL
			RETURNING a.lease_until`, "long-provider-turn").Scan(&lease); err != nil {
			t.Errorf("set initial provider attempt lease: %v", err)
			return
		}
		initialLease <- lease
		if err := providerTurnProgressResponse(w, r, complete); err != nil && r.Context().Err() == nil {
			t.Errorf("write provider stream: %v", err)
		}
	})

	settings := samplersettings.Settings{Settings: testsupport.WithRequiredLimits(&samplerconfig.Settings{
		MaxLiveSessions: proto.Int32(1), RpcTimeout: durationpb.New(5 * time.Second), Lease: durationpb.New(60 * time.Second),
		TurnTimeout:                   turnTimeout,
		ProviderResponseHeaderTimeout: durationpb.New(15 * time.Second),
		ProviderBatchEvents:           new(int32(1)),
		ProviderIdleTimeout:           durationpb.New(idleTimeout),
		Connections: map[string]*samplerconfig.Connection{
			"provider": {BaseUrl: proto.String(provider.URL), Auth: testsupport.BearerAuth("fixture-credential")},
		},
		Models: map[string]*samplerconfig.Model{
			"fixture-model": {
				Connection: proto.String("provider"), ProviderModel: proto.String("fixture-model"), Api: proto.String("responses"),
				Responses: &samplerconfig.Responses{ApiDialect: samplerconfig.ResponsesDialect_RESPONSES_DIALECT_LITE.Enum()}, ExecToolEncoding: samplerconfig.ExecEncoding_EXEC_ENCODING_FREEFORM.Enum(),
				ReasoningEfforts: []string{"", "high"},
			},
		},
	})}
	runtime := New(store, settings, fakeCodeHost(t))
	storetest.AdmitInput(t, store, session.ID, "long-provider-turn", "keep making semantic progress")
	cancel, done := startRuntimeForTest(t, runtime)
	defer func() { finish(); cancel(); waitRuntimeDone(t, done) }()
	runtime.Wake(session.ID)

	initial := channeltest.ReceiveWithin(t, 10*time.Second, initialLease, "initial provider attempt lease")
	if turnTimeout != nil {
		waitProviderCommandOutcome(t, store, session.ID, "long-provider-turn", samplerpb.CommandOutcome_COMMAND_OUTCOME_FAILED)
		channeltest.ClosedWithin(t, 5*time.Second, streamStopped, "stream shutdown on turn expiry")
		var status, failureClass string
		if err := store.DB().QueryRowContext(t.Context(), `SELECT a.result_status,a.failure_class FROM sampler_provider_attempt a JOIN sampler_model_step s USING (step_id)
			WHERE s.command_id=$1`, "long-provider-turn").Scan(&status, &failureClass); err != nil {
			t.Fatal(err)
		}
		if status != string(sessionstore.IntentResultAbandoned) || failureClass != string(sessionstore.ProviderAttemptPermanent) {
			t.Fatalf("expired attempt: status=%s failure_class=%s", status, failureClass)
		}
		state, err := store.GetSession(t.Context(), session.ID, "")
		if err != nil || state.Blocked || provider.RequestCount() != 1 {
			t.Fatalf("expired provider turn: state=%+v requests=%d err=%v", state, provider.RequestCount(), err)
		}
		return
	}

	var renewed, checkedAt time.Time
	eventually.Within(t, 10*time.Second, func() (bool, string) {
		if err := store.DB().QueryRowContext(t.Context(), `SELECT a.lease_until,clock_timestamp()
			FROM sampler_provider_attempt a JOIN sampler_model_step s USING (step_id) JOIN sampler_intent i ON i.id=a.intent_id
			WHERE s.command_id=$1 AND s.kind='sampling' AND i.result_proto IS NULL`, "long-provider-turn").Scan(&renewed, &checkedAt); err != nil {
			t.Fatal(err)
		}
		return renewed.After(initial), fmt.Sprintf("provider lease did not renew: initial=%s current=%s", initial, renewed)
	})
	durableDeltas := func() int {
		events, err := store.Events(t.Context(), session.ID, 0, 4096)
		if err != nil {
			t.Fatal(err)
		}
		deltas := 0
		for _, entry := range events {
			if delta := entry.GetEvent().GetTextDelta(); delta != nil && delta.GetItemId() == "long-progress-message" && delta.GetText() != "" {
				deltas++
			}
		}
		return deltas
	}
	if deltas := durableDeltas(); deltas != 0 {
		t.Fatalf("cuttable response published %d partial deltas", deltas)
	}
	// The shorter initial lease makes renewal observable before completion. This assertion has no
	// non-semantic control, so it cannot distinguish progress-triggered from unconditional renewal.
	// The sessionstore's TestResponseEvidenceRenewsLeaseOnlyOnSemanticProgress covers that distinction.
	bucket := storetest.Settings().ProviderProgressLeaseCoalescing()
	latest := checkedAt.Add(settings.ProviderProgressLease() + bucket)
	if !renewed.Equal(renewed.Truncate(bucket)) || !renewed.After(initial) || !renewed.After(checkedAt) || !renewed.Before(latest) {
		t.Fatalf("progress lease=%s, want a live %s boundary later than %s and before %s", renewed, bucket, initial, latest)
	}
	finish()
	waitProviderCommandOutcome(t, store, session.ID, "long-provider-turn", samplerpb.CommandOutcome_COMMAND_OUTCOME_APPLIED)
	if deltas := durableDeltas(); deltas != 8 {
		t.Fatalf("completed response published %d deltas, want 8", deltas)
	}
	if got := provider.RequestCount(); got != 1 {
		t.Fatalf("provider requests=%d, want one", got)
	}
	sessionState, err := store.GetSession(t.Context(), session.ID, "")
	if err != nil || sessionState.Blocked {
		t.Fatalf("long-progress turn left Session blocked: state=%+v err=%v", sessionState, err)
	}
}

func TestRuntimeTurnLimitIncludesProviderBackoffAndAllowsNextInput(t *testing.T) {
	store := storetest.New(t, integrationDatabase)
	session := storetest.OpenSession(t, store)
	provider := newMockProviderServer(t, 2, func(w http.ResponseWriter, _ *http.Request, request recordedProviderRequest) {
		if request.Number == 1 {
			w.Header().Set("Retry-After", "30")
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		flusher := w.(http.Flusher)
		item := responses.Item{Type: responses.ItemMessage, ID: "after-turn-limit", Role: "assistant", Content: json.RawMessage(`[{"type":"output_text","text":"continued"}]`)}
		if err := writeProviderTurnEvent(w, flusher, map[string]any{"type": responses.EventOutputItemDone, "item": item}); err != nil {
			t.Error(err)
			return
		}
		if err := writeProviderTurnEvent(w, flusher, map[string]any{
			"type":     responses.EventCompleted,
			"response": map[string]any{"id": "after-limit-response", "status": "completed"},
		}); err != nil {
			t.Error(err)
		}
	})
	settings := providerSamplingSettings(provider.URL, 1)
	// The limit applies to both commands on one runtime, which is what proves the next input gets
	// a fresh deadline. It must stay below the 30 s Retry-After so the first turn expires during
	// backoff, and leave the follow-up turn room for its durable writes on a loaded executor.
	seconds := 5
	settings.Settings.TurnTimeout = durationpb.New(time.Duration(seconds) * time.Second)
	runtime, stop := startProviderSamplingRuntime(t, store, settings)
	defer stop()
	storetest.AdmitInput(t, store, session.ID, "limited-backoff", "start")
	runtime.Wake(session.ID)
	waitProviderCommandOutcome(t, store, session.ID, "limited-backoff", samplerpb.CommandOutcome_COMMAND_OUTCOME_FAILED)
	var attempts, due int
	if err := store.DB().QueryRowContext(t.Context(), `SELECT COUNT(*),COUNT(a.retry_not_before) FROM sampler_provider_attempt a JOIN sampler_model_step s USING (step_id)
		WHERE s.command_id=$1`, "limited-backoff").Scan(&attempts, &due); err != nil {
		t.Fatal(err)
	}
	if attempts != 1 || due != 0 || provider.RequestCount() != 1 {
		t.Fatalf("turn limit retried during backoff: attempts=%d due=%d requests=%d", attempts, due, provider.RequestCount())
	}
	storetest.AdmitInput(t, store, session.ID, "after-limited-backoff", "continue")
	runtime.Wake(session.ID)
	waitProviderCommandOutcome(t, store, session.ID, "after-limited-backoff", samplerpb.CommandOutcome_COMMAND_OUTCOME_APPLIED)
	state, err := store.GetSession(t.Context(), session.ID, "")
	if err != nil || state.Blocked || provider.RequestCount() != 2 {
		t.Fatalf("next input after turn expiry: state=%+v requests=%d err=%v", state, provider.RequestCount(), err)
	}
}

func TestRuntimeUsesSelectedModelHeaderBudget(t *testing.T) {
	store := storetest.New(t, integrationDatabase)
	session := storetest.OpenSession(t, store)
	provider := newMockProviderServer(t, 1, func(w http.ResponseWriter, r *http.Request, _ recordedProviderRequest) {
		// Delay longer than the shared one-second header budget, but within the route's budget.
		timer := time.NewTimer(1500 * time.Millisecond)
		defer timer.Stop()
		select {
		case <-timer.C:
		case <-r.Context().Done():
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		flusher := w.(http.Flusher)
		item := responses.Item{Type: responses.ItemMessage, ID: "fixture-item", Role: "assistant", Content: json.RawMessage(`[{"type":"output_text","text":"done"}]`)}
		_ = writeProviderTurnEvent(w, flusher, map[string]any{"type": responses.EventOutputItemDone, "item": item})
		_ = writeProviderTurnEvent(w, flusher, map[string]any{"type": responses.EventCompleted, "response": map[string]any{"id": "fixture-response", "status": "completed"}})
	})
	global, extended := 1, 5
	settings := samplersettings.Settings{Settings: testsupport.WithRequiredLimits(&samplerconfig.Settings{
		MaxLiveSessions: proto.Int32(1), RpcTimeout: durationpb.New(5 * time.Second), Lease: durationpb.New(60 * time.Second), ProviderResponseHeaderTimeout: durationpb.New(time.Duration(global) * time.Second),
		Connections: map[string]*samplerconfig.Connection{"provider": {BaseUrl: proto.String(provider.URL), Auth: testsupport.BearerAuth("fixture-credential")}},
		Models:      map[string]*samplerconfig.Model{"fixture-model": {Connection: proto.String("provider"), ProviderModel: proto.String("fixture-model"), Api: proto.String("responses"), Responses: &samplerconfig.Responses{ApiDialect: samplerconfig.ResponsesDialect_RESPONSES_DIALECT_LITE.Enum()}, ExecToolEncoding: samplerconfig.ExecEncoding_EXEC_ENCODING_FREEFORM.Enum(), ReasoningEfforts: []string{"", "high"}, ResponseHeaderTimeout: durationpb.New(time.Duration(extended) * time.Second)}},
	})}
	runtime := New(store, settings, fakeCodeHost(t))
	storetest.AdmitInput(t, store, session.ID, "route-header-budget", "fixture")
	cancel, done := startRuntimeForTest(t, runtime)
	defer func() { cancel(); waitRuntimeDone(t, done) }()
	runtime.Wake(session.ID)
	waitProviderCommandOutcome(t, store, session.ID, "route-header-budget", samplerpb.CommandOutcome_COMMAND_OUTCOME_APPLIED)
	if got := provider.RequestCount(); got != 1 {
		t.Fatalf("provider requests=%d, want one", got)
	}
}
