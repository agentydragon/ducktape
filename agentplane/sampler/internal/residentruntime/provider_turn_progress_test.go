package residentruntime

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"sync/atomic"
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/sampler/internal/sessionstore"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/storetest"

	samplerpb "github.com/agentydragon/ducktape/agentplane/sampler/api/samplerpb"
	samplersettings "github.com/agentydragon/ducktape/agentplane/sampler/internal/settings"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/testsupport"
	"github.com/agentydragon/ducktape/agentplane/sampler/providers/responses"
	"github.com/agentydragon/ducktape/agentplane/sampler/samplerconfig"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/durationpb"
)

type providerTurnRequest struct {
	initialLease time.Time
}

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

// providerTurnProgressResponse streams semantic deltas every interval. A positive deltaCount ends
// the response after that many; zero keeps streaming until the runtime cancels the request.
func providerTurnProgressResponse(w http.ResponseWriter, r *http.Request, interval time.Duration, deltaCount int, lastDeltaSent chan<- time.Time, streamDuration chan<- time.Duration) error {
	flusher, ok := w.(http.Flusher)
	if !ok {
		return fmt.Errorf("test HTTP writer %T does not support streaming flush", w)
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.WriteHeader(http.StatusOK)
	flusher.Flush()

	itemID := "long-progress-message"
	item := responses.Item{Type: responses.ItemMessage, ID: itemID, Role: "assistant"}
	startedAt := time.Now()
	if err := writeProviderTurnEvent(w, flusher, map[string]any{"type": responses.EventOutputItemAdded, "item": item}); err != nil {
		return err
	}
	for index := 0; deltaCount == 0 || index < deltaCount; index++ {
		if index > 0 {
			timer := time.NewTimer(interval)
			select {
			case <-timer.C:
			case <-r.Context().Done():
				timer.Stop()
				return r.Context().Err()
			}
		}
		if err := writeProviderTurnEvent(w, flusher, map[string]any{
			"type": "response.output_text.delta", "item_id": itemID, "delta": "progress ",
		}); err != nil {
			return err
		}
	}
	lastDeltaSent <- time.Now()
	streamDuration <- time.Since(startedAt)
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

func TestRuntimeRenewsProviderAttemptAcrossLongSemanticProgress(t *testing.T) {
	t.Run("unlimited", func(t *testing.T) { checkRuntimeTurnProgress(t, nil) })
	t.Run("configured limit", func(t *testing.T) {
		checkRuntimeTurnProgress(t, durationpb.New(3*time.Second))
	})
}

func checkRuntimeTurnProgress(t *testing.T, turnTimeout *durationpb.Duration) {
	t.Helper()
	store := storetest.New(t, integrationDatabase)
	session := storetest.OpenSession(t, store)
	requestObserved := make(chan providerTurnRequest, 1)
	lastDeltaSent := make(chan time.Time, 1)
	streamDuration := make(chan time.Duration, 1)
	streamStopped := make(chan struct{})
	// The idle budget measures provider silence and excludes evidence writes, so it only has to
	// exceed the delta interval, however slow Postgres is under the race detector. With a turn limit,
	// the stream runs until turn expiry cancels it, and the idle budget outlasts the turn limit
	// so expiry, not idleness, ends the attempt however long dispatch took.
	idleSeconds, deltaInterval, deltaCount := 2, 700*time.Millisecond, 8
	// The handler reads the attempt lease before sending headers; keep that read inside the
	// header budget, which also bounds the attempt lease the final-lease check is relative to.
	headerSeconds := 3
	if turnTimeout != nil {
		idleSeconds, deltaCount = 10*int(turnTimeout.AsDuration()/time.Second), 0
	}
	var requestCount atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if requestCount.Add(1) != 1 {
			t.Errorf("runtime dispatched more than one provider request")
			return
		}
		defer close(streamStopped)
		if _, err := io.Copy(io.Discard, r.Body); err != nil {
			t.Errorf("read provider request body: %v", err)
			return
		}
		var initialLease time.Time
		if err := store.DB().QueryRowContext(r.Context(), `SELECT a.lease_until FROM sampler_provider_attempt a JOIN sampler_model_step s USING (step_id) JOIN sampler_intent i ON i.id=a.intent_id
			WHERE s.command_id=$1 AND s.kind='sampling' AND result_json IS NULL`, "long-provider-turn").Scan(&initialLease); err != nil {
			t.Errorf("read initial provider attempt lease: %v", err)
			return
		}
		requestObserved <- providerTurnRequest{initialLease: initialLease}
		if err := providerTurnProgressResponse(w, r, deltaInterval, deltaCount, lastDeltaSent, streamDuration); err != nil && r.Context().Err() == nil {
			t.Errorf("write provider stream: %v", err)
		}
	}))
	defer server.Close()

	settings := samplersettings.Settings{Settings: &samplerconfig.Settings{
		MaxLiveSessions: proto.Int32(1), RpcTimeout: durationpb.New(5 * time.Second), Lease: durationpb.New(60 * time.Second),
		TurnTimeout:                   turnTimeout,
		ProviderResponseHeaderTimeout: durationpb.New(time.Duration(headerSeconds) * time.Second),
		ProviderIdleTimeout:           durationpb.New(time.Duration(idleSeconds) * time.Second),
		Connections: map[string]*samplerconfig.Connection{
			"provider": {BaseUrl: proto.String(server.URL), Auth: testsupport.BearerAuth("fixture-credential")},
		},
		Models: map[string]*samplerconfig.Model{
			"fixture-model": {
				Connection: proto.String("provider"), ProviderModel: proto.String("fixture-model"), Api: proto.String("responses"),
				Responses: &samplerconfig.Responses{ApiDialect: samplerconfig.ResponsesDialect_RESPONSES_DIALECT_LITE.Enum()}, ExecToolEncoding: samplerconfig.ExecEncoding_EXEC_ENCODING_FREEFORM.Enum(),
				ReasoningEfforts: []string{"", "high"},
			},
		},
	}}
	runtime := New(store, settings, fakeCodeHost(t))
	storetest.AdmitInput(t, store, session.ID, "long-provider-turn", "keep making semantic progress")
	cancel, done := startRuntimeForTest(t, runtime)
	defer func() { cancel(); waitRuntimeDone(t, done) }()
	runtime.Wake(session.ID)

	var initial providerTurnRequest
	select {
	case initial = <-requestObserved:
	case <-time.After(10 * time.Second):
		t.Fatal("runtime did not start its provider request")
	}
	want := samplerpb.CommandOutcome_COMMAND_OUTCOME_APPLIED
	if turnTimeout != nil {
		want = samplerpb.CommandOutcome_COMMAND_OUTCOME_FAILED
	}
	waitProviderCommandOutcome(t, store, session.ID, "long-provider-turn", want)
	if turnTimeout != nil {
		select {
		case <-streamStopped:
		case <-time.After(5 * time.Second):
			t.Fatal("turn expiry did not cancel the progressing provider stream")
		}
		var status, failureClass string
		if err := store.DB().QueryRowContext(t.Context(), `SELECT a.result_status,a.failure_class FROM sampler_provider_attempt a JOIN sampler_model_step s USING (step_id)
			WHERE s.command_id=$1`, "long-provider-turn").Scan(&status, &failureClass); err != nil {
			t.Fatal(err)
		}
		if status != string(sessionstore.IntentResultAbandoned) || failureClass != string(sessionstore.ProviderAttemptPermanent) {
			t.Fatalf("expired attempt: status=%s failure_class=%s", status, failureClass)
		}
		state, err := store.GetSession(t.Context(), session.ID, "")
		if err != nil || state.Blocked || requestCount.Load() != 1 {
			t.Fatalf("expired provider turn: state=%+v requests=%d err=%v", state, requestCount.Load(), err)
		}
		return
	}

	var last time.Time
	select {
	case last = <-lastDeltaSent:
	case <-time.After(10 * time.Second):
		t.Fatal("provider stream did not complete its semantic deltas")
	}
	var streamed time.Duration
	select {
	case streamed = <-streamDuration:
	case <-time.After(10 * time.Second):
		t.Fatal("provider server did not report its stream duration")
	}
	if idle := time.Duration(idleSeconds) * time.Second; streamed <= 2*idle {
		t.Fatalf("semantic stream duration=%s, want more than two %s idle windows", streamed, idle)
	}
	if got := requestCount.Load(); got != 1 {
		t.Fatalf("provider requests=%d, want one", got)
	}
	var finalLease, checkedAt time.Time
	if err := store.DB().QueryRowContext(t.Context(), `SELECT a.lease_until,clock_timestamp()
		FROM sampler_provider_attempt a JOIN sampler_model_step s USING (step_id) WHERE s.command_id=$1 AND s.kind='sampling'`, "long-provider-turn").Scan(&finalLease, &checkedAt); err != nil {
		t.Fatal(err)
	}
	// The final progress event follows the entire buffered stream. Its lease covers
	// the idle and RPC budgets, with less than one extra deadline bucket.
	initialStart := initial.initialLease.Add(-settings.ProviderAttemptLease(settings.Models["fixture-model"]))
	earliest := initialStart.Add(streamed + settings.ProviderProgressLease())
	latest := checkedAt.Add(settings.ProviderProgressLease() + 30*time.Second)
	if !finalLease.Equal(finalLease.Truncate(30*time.Second)) || finalLease.Before(earliest) || !finalLease.Before(latest) || !finalLease.After(checkedAt) {
		t.Fatalf("final lease=%s, want a live 30s boundary between %s and %s (last delta %s)", finalLease, earliest, latest, last)
	}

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
	if deltas < 8 {
		t.Fatalf("durable semantic deltas=%d, want all 8", deltas)
	}
	sessionState, err := store.GetSession(t.Context(), session.ID, "")
	if err != nil || sessionState.Blocked {
		t.Fatalf("long-progress turn left Session blocked: state=%+v err=%v", sessionState, err)
	}
}

func TestRuntimeTurnLimitIncludesProviderBackoffAndAllowsNextInput(t *testing.T) {
	store := storetest.New(t, integrationDatabase)
	session := storetest.OpenSession(t, store)
	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if _, err := io.Copy(io.Discard, r.Body); err != nil {
			t.Error(err)
			return
		}
		if requests.Add(1) == 1 {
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
	}))
	defer server.Close()
	settings := providerSamplingSettings(server.URL, 1)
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
	if attempts != 1 || due != 0 || requests.Load() != 1 {
		t.Fatalf("turn limit retried during backoff: attempts=%d due=%d requests=%d", attempts, due, requests.Load())
	}
	storetest.AdmitInput(t, store, session.ID, "after-limited-backoff", "continue")
	runtime.Wake(session.ID)
	waitProviderCommandOutcome(t, store, session.ID, "after-limited-backoff", samplerpb.CommandOutcome_COMMAND_OUTCOME_APPLIED)
	state, err := store.GetSession(t.Context(), session.ID, "")
	if err != nil || state.Blocked || requests.Load() != 2 {
		t.Fatalf("next input after turn expiry: state=%+v requests=%d err=%v", state, requests.Load(), err)
	}
}

func TestRuntimeUsesSelectedModelHeaderBudget(t *testing.T) {
	store := storetest.New(t, integrationDatabase)
	session := storetest.OpenSession(t, store)
	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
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
	}))
	defer server.Close()
	global, extended := 1, 5
	settings := samplersettings.Settings{Settings: &samplerconfig.Settings{
		MaxLiveSessions: proto.Int32(1), RpcTimeout: durationpb.New(5 * time.Second), Lease: durationpb.New(60 * time.Second), ProviderResponseHeaderTimeout: durationpb.New(time.Duration(global) * time.Second),
		Connections: map[string]*samplerconfig.Connection{"provider": {BaseUrl: proto.String(server.URL), Auth: testsupport.BearerAuth("fixture-credential")}},
		Models:      map[string]*samplerconfig.Model{"fixture-model": {Connection: proto.String("provider"), ProviderModel: proto.String("fixture-model"), Api: proto.String("responses"), Responses: &samplerconfig.Responses{ApiDialect: samplerconfig.ResponsesDialect_RESPONSES_DIALECT_LITE.Enum()}, ExecToolEncoding: samplerconfig.ExecEncoding_EXEC_ENCODING_FREEFORM.Enum(), ReasoningEfforts: []string{"", "high"}, ResponseHeaderTimeout: durationpb.New(time.Duration(extended) * time.Second)}},
	}}
	runtime := New(store, settings, fakeCodeHost(t))
	storetest.AdmitInput(t, store, session.ID, "route-header-budget", "fixture")
	cancel, done := startRuntimeForTest(t, runtime)
	defer func() { cancel(); waitRuntimeDone(t, done) }()
	runtime.Wake(session.ID)
	waitProviderCommandOutcome(t, store, session.ID, "route-header-budget", samplerpb.CommandOutcome_COMMAND_OUTCOME_APPLIED)
	if got := requests.Load(); got != 1 {
		t.Fatalf("provider requests=%d, want one", got)
	}
}
