package residentruntime

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/providerrequest"

	"github.com/agentydragon/ducktape/agentplane/sampler/internal/sessionstore"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/storetest"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/testsupport"

	commandpb "github.com/agentydragon/ducktape/agentplane/proto/command"
	samplerpb "github.com/agentydragon/ducktape/agentplane/sampler/api/samplerpb"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/intentrecord"
	samplersettings "github.com/agentydragon/ducktape/agentplane/sampler/internal/settings"
	"github.com/agentydragon/ducktape/agentplane/sampler/protocol"
	"github.com/agentydragon/ducktape/agentplane/sampler/providers/responses"
	"github.com/agentydragon/ducktape/agentplane/sampler/samplerconfig"
	"github.com/agentydragon/ducktape/agentplane/testing/channeltest"
	"github.com/agentydragon/ducktape/agentplane/testing/eventually"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/durationpb"
)

func providerSamplingSettings(baseURL string, maxLiveSessions int) samplersettings.Settings {
	return samplersettings.Settings{Settings: testsupport.WithRequiredLimits(&samplerconfig.Settings{
		MaxLiveSessions: proto.Int32(int32(maxLiveSessions)), RpcTimeout: durationpb.New(5 * time.Second), Lease: durationpb.New(60 * time.Second),
		Connections: map[string]*samplerconfig.Connection{
			"provider": {BaseUrl: proto.String(baseURL), Auth: testsupport.BearerAuth("fixture-credential")},
		},
		Models: map[string]*samplerconfig.Model{
			"fixture-model": {
				Connection: proto.String("provider"), ProviderModel: proto.String("fixture-model"), Api: proto.String("responses"),
				Responses: &samplerconfig.Responses{ApiDialect: samplerconfig.ResponsesDialect_RESPONSES_DIALECT_LITE.Enum()}, ExecToolEncoding: samplerconfig.ExecEncoding_EXEC_ENCODING_FREEFORM.Enum(),
			},
		},
	})}
}

func setProviderRetryDueNow(t *testing.T, store *sessionstore.Store, intentID string) {
	t.Helper()
	if _, err := store.DB().ExecContext(t.Context(), `UPDATE sampler_provider_attempt SET retry_not_before=clock_timestamp()-interval '1 millisecond' WHERE intent_id=$1`, intentID); err != nil {
		t.Fatal(err)
	}
}

func startProviderSamplingRuntime(t *testing.T, store *sessionstore.Store, settings samplersettings.Settings) (*Runtime, func()) {
	t.Helper()
	return startProviderSamplingRuntimeWithOptions(t, store, settings, nil)
}

func startProviderSamplingRuntimeWithOptions(t *testing.T, store *sessionstore.Store, settings samplersettings.Settings,
	cutOnInput func(context.Context, string) bool,
) (*Runtime, func()) {
	t.Helper()
	manager, _ := newFakeCodeModeManager(t)
	runtime := New(store, settings, manager)
	runtime.cutOnInput = cutOnInput
	cancel, done := startRuntimeForTest(t, runtime)
	var once sync.Once
	stop := func() {
		once.Do(func() {
			cancel()
			waitRuntimeDone(t, done)
		})
	}
	t.Cleanup(stop)
	return runtime, stop
}

func waitProviderAttemptStatus(t *testing.T, store *sessionstore.Store, kind sessionstore.IntentKind, commandID string, attemptNo int, want string) string {
	t.Helper()
	var id string
	eventually.Within(t, 10*time.Second, func() (bool, string) {
		var status string
		err := store.DB().QueryRowContext(t.Context(), `SELECT a.intent_id,COALESCE(a.result_status,'') FROM sampler_provider_attempt a JOIN sampler_model_step s USING (step_id)
			WHERE s.command_id=$1 AND a.attempt_no=$2 AND s.kind=$3`, commandID, attemptNo, string(kind)).Scan(&id, &status)
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			t.Fatal(err)
		}
		return err == nil && status == want, fmt.Sprintf("%s attempt %d for command %q did not reach status %q (last status %q, err %v)", kind, attemptNo, commandID, want, status, err)
	})
	return id
}

func waitProviderCommandOutcome(t *testing.T, store *sessionstore.Store, sessionID, commandID string, want samplerpb.CommandOutcome) *sessionstore.CommandStatus {
	t.Helper()
	var command *sessionstore.CommandStatus
	eventually.Within(t, 10*time.Second, func() (bool, string) {
		var err error
		if command, err = store.GetCommand(t.Context(), sessionID, commandID); err != nil {
			t.Fatal(err)
		}
		return command.Outcome == want, fmt.Sprintf("command %q outcome=%v, want %v", commandID, command.Outcome, want)
	})
	return command
}

func receiveProviderRequest(t *testing.T, provider *mockProviderServer) []byte {
	t.Helper()
	return receiveRecordedProviderRequestWithin(t, provider, 10*time.Second).Body
}

func writeSamplingEvent(w http.ResponseWriter, event any) error {
	wire, err := json.Marshal(event)
	if err != nil {
		return err
	}
	_, err = fmt.Fprintf(w, "data: %s\n\n", wire)
	return err
}

func writeSamplingSuccess(w http.ResponseWriter, responseID, text string) error {
	w.Header().Set("Content-Type", "text/event-stream")
	item := responses.Item{
		Type: responses.ItemMessage, ID: responseID + "-item", Role: "assistant",
		Content: json.RawMessage(fmt.Sprintf(`[{"type":"output_text","text":%q}]`, text)),
	}
	if err := writeSamplingEvent(w, map[string]any{"type": responses.EventOutputItemDone, "item": item}); err != nil {
		return err
	}
	return writeSamplingEvent(w, map[string]any{"type": responses.EventCompleted, "response": map[string]any{"id": responseID, "status": "completed"}})
}

func countUserMessage(t *testing.T, state protocol.Context, text string) int {
	t.Helper()
	count := 0
	for _, item := range testsupport.ResponsesItems(t, state) {
		if item.Type != responses.ItemMessage || item.Role != "user" {
			continue
		}
		var got string
		if err := json.Unmarshal(item.Content, &got); err != nil {
			t.Fatal(err)
		}
		if got == text {
			count++
		}
	}
	return count
}

func waitProviderTaskReleased(t *testing.T, runtime *Runtime, sessionID string) {
	t.Helper()
	eventually.Within(t, 10*time.Second, func() (bool, string) {
		runtime.mu.Lock()
		task := runtime.tasks[sessionID]
		waiting, busy := task != nil && task.waitingProvider, task != nil && task.busy
		runtime.mu.Unlock()
		permits := len(runtime.executing)
		return waiting && !busy && permits == 0, fmt.Sprintf("provider wait did not release execution: waiting=%v busy=%v permits=%d", waiting, busy, permits)
	})
}

func TestRuntimeSamplingRetriesFrozenBodyAfter429AndPartialStream(t *testing.T) {
	store := storetest.New(t, integrationDatabase)
	session := storetest.OpenSession(t, store)
	const commandID = "sampling-retry-after-partial-stream"
	const input = "original sampling input must appear once"
	storetest.AdmitInput(t, store, session.ID, commandID, input)

	provider := newMockProviderServer(t, 3, func(w http.ResponseWriter, _ *http.Request, request recordedProviderRequest) {
		switch request.Number {
		case 1:
			w.Header().Set("Retry-After", "30")
			http.Error(w, "temporarily rate limited", http.StatusTooManyRequests)
		case 2:
			w.Header().Set("Content-Type", "text/event-stream")
			partialCall := responses.Item{
				Type: responses.ItemFunctionCall, ID: "partial-call-item", CallID: "partial-provider-call",
				Name: "exec", Arguments: `{"cmd":"must not be dispatched"}`,
			}
			if err := writeSamplingEvent(w, map[string]any{"type": responses.EventOutputItemDone, "item": partialCall}); err != nil {
				t.Errorf("write partial provider item: %v", err)
				return
			}
			if err := writeSamplingEvent(w, map[string]any{"type": "error", "code": "request_timeout", "message": "stream disconnected before completion"}); err != nil {
				t.Errorf("write timeout event: %v", err)
				return
			}
			w.(http.Flusher).Flush()
		default:
			if err := writeSamplingSuccess(w, "sampling-retry-response", "sampling recovered"); err != nil {
				t.Errorf("write provider success: %v", err)
			}
		}
	})
	settings := providerSamplingSettings(provider.URL, 1)
	const attemptBudget = 5
	settings.ProviderAttemptBudget = proto.Int32(int32(attemptBudget))
	runtime, stop := startProviderSamplingRuntime(t, store, settings)
	runtime.Wake(session.ID)

	firstBody := receiveProviderRequest(t, provider)
	firstID := waitProviderAttemptStatus(t, store, sessionstore.IntentSampling, commandID, 1, string(sessionstore.IntentResultAbandoned))
	setProviderRetryDueNow(t, store, firstID)
	runtime.Wake(session.ID)
	secondBody := receiveProviderRequest(t, provider)
	if !bytes.Equal(firstBody, secondBody) {
		t.Fatalf("retry after 429 changed frozen sampling request\nfirst:  %s\nsecond: %s", firstBody, secondBody)
	}

	secondID := waitProviderAttemptStatus(t, store, sessionstore.IntentSampling, commandID, 2, string(sessionstore.IntentResultAbandoned))
	setProviderRetryDueNow(t, store, secondID)
	runtime.Wake(session.ID)
	thirdBody := receiveProviderRequest(t, provider)
	if !bytes.Equal(firstBody, thirdBody) {
		t.Fatalf("retry after partial stream changed frozen sampling request\nfirst:  %s\nthird: %s", firstBody, thirdBody)
	}
	waitProviderCommandOutcome(t, store, session.ID, commandID, samplerpb.CommandOutcome_COMMAND_OUTCOME_APPLIED)

	var attempts, abandoned, committed, configuredBudget int
	if err := store.DB().QueryRowContext(t.Context(), `SELECT count(*),count(*) FILTER (WHERE a.result_status='abandoned'),
		count(*) FILTER (WHERE result_proto IS NOT NULL AND NOT a.has_result_status),
		count(*) FILTER (WHERE COALESCE(a.budget_at_retry,s.budget)=$2) FROM sampler_provider_attempt a JOIN sampler_model_step s USING (step_id) JOIN sampler_intent i ON i.id=a.intent_id
		WHERE s.command_id=$1 AND s.kind='sampling'`, commandID, attemptBudget).Scan(&attempts, &abandoned, &committed, &configuredBudget); err != nil {
		t.Fatal(err)
	}
	if attempts != 3 || abandoned != 2 || committed != 1 || configuredBudget != 3 || provider.RequestCount() != 3 {
		t.Fatalf("provider attempts=%d abandoned=%d committed=%d with budget %d=%d requests=%d, want 3/2/1/3/3", attempts, abandoned, committed, attemptBudget, configuredBudget, provider.RequestCount())
	}
	owner := runtimeOwner(t, runtime, session.ID)
	conversation, err := store.Read(t.Context(), owner)
	if err != nil {
		t.Fatal(err)
	}
	if got := countUserMessage(t, conversation.Context(), input); got != 1 {
		t.Fatalf("original accepted input appears %d times after retries, want once", got)
	}
	for _, item := range testsupport.ResponsesItems(t, conversation.Context()) {
		if item.CallID == "partial-provider-call" {
			t.Fatal("tool call from the incomplete provider stream entered committed context")
		}
	}
	var cells, processes int
	if err := store.DB().QueryRowContext(t.Context(), `SELECT count(*) FROM sampler_cell WHERE conversation_id=$1`, session.ConversationID).Scan(&cells); err != nil {
		t.Fatal(err)
	}
	if err := store.DB().QueryRowContext(t.Context(), `SELECT count(*) FROM sampler_process WHERE conversation_id=$1`, session.ConversationID).Scan(&processes); err != nil {
		t.Fatal(err)
	}
	if cells != 0 || processes != 0 {
		t.Fatalf("incomplete provider call dispatched executor work: cells=%d processes=%d", cells, processes)
	}
	stop()
}

func TestRuntimeTerminalSamplingFailureLeavesNextInputUsable(t *testing.T) {
	for _, tc := range []struct {
		name             string
		status, attempts int
	}{
		{name: "permanent", status: http.StatusBadRequest, attempts: 1},
		{name: "exhausted", status: http.StatusServiceUnavailable, attempts: 3},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store := storetest.New(t, integrationDatabase)
			session := storetest.OpenSession(t, store)
			const failedCommandID = "permanent-sampling-failure"
			const failedInput = "input whose provider route is rejected"
			storetest.AdmitInput(t, store, session.ID, failedCommandID, failedInput)

			provider := newMockProviderServer(t, tc.attempts+1, func(w http.ResponseWriter, _ *http.Request, request recordedProviderRequest) {
				if request.Number <= int32(tc.attempts) {
					w.Header().Set("Retry-After", "30")
					http.Error(w, "provider unavailable", tc.status)
					return
				}
				if err := writeSamplingSuccess(w, "next-input-response", "next input succeeded"); err != nil {
					t.Errorf("write provider success: %v", err)
				}
			})
			runtime, stop := startProviderSamplingRuntime(t, store, providerSamplingSettings(provider.URL, 1))
			runtime.Wake(session.ID)
			for attempt := 1; attempt <= tc.attempts; attempt++ {
				_ = receiveProviderRequest(t, provider)
				intentID := waitProviderAttemptStatus(t, store, sessionstore.IntentSampling, failedCommandID, attempt, string(sessionstore.IntentResultAbandoned))
				if attempt < tc.attempts {
					if attempt == tc.attempts-1 {
						if _, err := store.DB().ExecContext(t.Context(), `UPDATE sampler_provider_attempt SET capacity_retry_until=clock_timestamp()-interval '1 second' FROM sampler_model_step s WHERE sampler_provider_attempt.step_id=s.step_id AND s.command_id=$1 AND attempt_no=1`, failedCommandID); err != nil {
							t.Fatal(err)
						}
					}
					setProviderRetryDueNow(t, store, intentID)
					runtime.Wake(session.ID)
				}
			}
			failed := waitProviderCommandOutcome(t, store, session.ID, failedCommandID, samplerpb.CommandOutcome_COMMAND_OUTCOME_FAILED)
			var lastAttemptWire []byte
			if err := store.DB().QueryRowContext(t.Context(), `SELECT result_proto FROM sampler_provider_attempt a JOIN sampler_model_step s USING (step_id) JOIN sampler_intent i ON i.id=a.intent_id
				WHERE s.command_id=$1 AND a.attempt_no=$2`, failedCommandID, tc.attempts).Scan(&lastAttemptWire); err != nil {
				t.Fatal(err)
			}
			lastAttempt := &intentrecord.ProviderResult{}
			if err := proto.Unmarshal(lastAttemptWire, lastAttempt); err != nil {
				t.Fatal(err)
			}
			lastAttemptReason := lastAttempt.GetAbandoned().GetFailureReason()
			if lastAttemptReason == "" || !strings.Contains(failed.FailureReason, lastAttemptReason) {
				t.Fatalf("command failure reason %q does not report the last attempt's reason %q", failed.FailureReason, lastAttemptReason)
			}
			sessionState, err := store.GetSession(t.Context(), session.ID, "")
			if err != nil || sessionState.Blocked {
				t.Fatalf("terminal provider failure blocked the Session: state=%+v err=%v", sessionState, err)
			}

			const nextCommandID = "input-after-permanent-sampling-failure"
			const nextInput = "next accepted input remains usable"
			storetest.AdmitInput(t, store, session.ID, nextCommandID, nextInput)
			runtime.Wake(session.ID)
			nextBody := receiveProviderRequest(t, provider)
			if !strings.Contains(string(nextBody), nextInput) {
				t.Fatalf("next provider request omitted newly accepted input: %s", nextBody)
			}
			waitProviderCommandOutcome(t, store, session.ID, nextCommandID, samplerpb.CommandOutcome_COMMAND_OUTCOME_APPLIED)
			if got := provider.RequestCount(); got != int32(tc.attempts+1) {
				t.Fatalf("provider requests=%d, want %d failed attempts and one next-input request", got, tc.attempts)
			}
			owner := runtimeOwner(t, runtime, session.ID)
			conversation, err := store.Read(t.Context(), owner)
			if err != nil {
				t.Fatal(err)
			}
			if got := countUserMessage(t, conversation.Context(), failedInput); got != 1 {
				t.Fatalf("failed command input appears %d times, want once", got)
			}
			if got := countUserMessage(t, conversation.Context(), nextInput); got != 1 {
				t.Fatalf("next command input appears %d times, want once", got)
			}
			stop()
		})
	}
}

func TestRuntimeProviderBackoffReleasesPermitAndIgnoresRepeatedWake(t *testing.T) {
	store := storetest.New(t, integrationDatabase)
	waitingSession := storetest.OpenSession(t, store)
	const waitingCommandID = "provider-waiting-command"
	const waitingInput = "provider attempt waiting for backoff"
	storetest.AdmitInput(t, store, waitingSession.ID, waitingCommandID, waitingInput)

	firstRequest := make(chan []byte, 1)
	secondStarted := make(chan []byte, 1)
	allowSecondResponse := make(chan struct{})
	var releaseOnce sync.Once
	releaseSecond := func() { releaseOnce.Do(func() { close(allowSecondResponse) }) }
	provider := newMockProviderServer(t, 2, func(w http.ResponseWriter, r *http.Request, request recordedProviderRequest) {
		body := request.Body
		requestNumber := request.Number
		if requestNumber == 1 {
			firstRequest <- body
			w.Header().Set("Retry-After", "30")
			http.Error(w, "temporarily rate limited", http.StatusTooManyRequests)
			return
		}
		if strings.Contains(string(body), "separate ready Session input") {
			select {
			case secondStarted <- body:
			default:
			}
			select {
			case <-allowSecondResponse:
			case <-r.Context().Done():
				return
			}
			if err := writeSamplingSuccess(w, "ready-session-response", "ready session completed"); err != nil {
				t.Errorf("write provider success: %v", err)
			}
			return
		}
		http.Error(w, "unexpected retry while backoff is pending", http.StatusServiceUnavailable)
	})
	runtime, stop := startProviderSamplingRuntime(t, store, providerSamplingSettings(provider.URL, 1))
	runtime.Wake(waitingSession.ID)
	_ = channeltest.ReceiveWithin(t, 10*time.Second, firstRequest, "provider request during backoff test")
	intentID := waitProviderAttemptStatus(t, store, sessionstore.IntentSampling, waitingCommandID, 1, string(sessionstore.IntentResultAbandoned))
	if _, err := store.DB().ExecContext(t.Context(), `UPDATE sampler_provider_attempt SET retry_not_before=clock_timestamp()+interval '1 hour' WHERE intent_id=$1`, intentID); err != nil {
		t.Fatal(err)
	}
	waitProviderTaskReleased(t, runtime, waitingSession.ID)
	for range 20 {
		runtime.Wake(waitingSession.ID)
	}
	runtime.mu.Lock()
	waitingTask := runtime.tasks[waitingSession.ID]
	waitingStillIdle := waitingTask != nil && waitingTask.waitingProvider && !waitingTask.busy && runtime.busyLocked() == 0
	runtime.mu.Unlock()
	if !waitingStillIdle || len(runtime.executing) != 0 {
		t.Fatalf("repeated work wakes reserved provider backoff capacity: idle=%v permits=%d", waitingStillIdle, len(runtime.executing))
	}

	readySession := storetest.OpenSession(t, store)
	const readyCommandID = "ready-session-command"
	storetest.AdmitInput(t, store, readySession.ID, readyCommandID, "separate ready Session input")
	runtime.Wake(readySession.ID)
	readyBody := channeltest.ReceiveWithin(t, 10*time.Second, secondStarted, "ready Session request during backoff")
	if !strings.Contains(string(readyBody), "separate ready Session input") || strings.Contains(string(readyBody), waitingInput) {
		t.Fatalf("backoff freed no usable provider capacity; ready request body=%s", readyBody)
	}
	runtime.mu.Lock()
	waitingTask = runtime.tasks[waitingSession.ID]
	readyTask := runtime.tasks[readySession.ID]
	busyCount, permits := runtime.busyLocked(), len(runtime.executing)
	waitingStillIdle = waitingTask != nil && waitingTask.waitingProvider && !waitingTask.busy
	readyRunning := readyTask != nil && readyTask.busy
	runtime.mu.Unlock()
	if !waitingStillIdle || !readyRunning || busyCount != 1 || permits != 1 {
		t.Fatalf("execution capacity while ready provider is held: waitingIdle=%v readyBusy=%v busy=%d permits=%d", waitingStillIdle, readyRunning, busyCount, permits)
	}
	for range 20 {
		runtime.Wake(waitingSession.ID)
	}
	runtime.mu.Lock()
	waitingStillIdle = runtime.tasks[waitingSession.ID] != nil && runtime.tasks[waitingSession.ID].waitingProvider && !runtime.tasks[waitingSession.ID].busy
	busyCount = runtime.busyLocked()
	runtime.mu.Unlock()
	if !waitingStillIdle || busyCount != 1 {
		t.Fatalf("repeated wakes for backoff Session displaced ready work: waitingIdle=%v busy=%d", waitingStillIdle, busyCount)
	}
	releaseSecond()
	waitProviderCommandOutcome(t, store, readySession.ID, readyCommandID, samplerpb.CommandOutcome_COMMAND_OUTCOME_APPLIED)
	if got := provider.RequestCount(); got != 2 {
		t.Fatalf("provider requests=%d, want only initial backoff attempt plus ready Session request", got)
	}
	stop()
}

func TestInterruptWakesInFlightProviderRequest(t *testing.T) {
	store := storetest.New(t, integrationDatabase)
	session := storetest.OpenSession(t, store)
	storetest.AdmitInput(t, store, session.ID, "turn", "begin sampling")
	requested := make(chan struct{}, 1)
	provider := newMockProviderServer(t, 1, func(w http.ResponseWriter, r *http.Request, _ recordedProviderRequest) {
		w.Header().Set("Content-Type", "text/event-stream")
		w.(http.Flusher).Flush()
		select {
		case requested <- struct{}{}:
		default:
		}
		select {
		case <-r.Context().Done():
		case <-t.Context().Done():
		}
	})
	runtime, _ := startProviderSamplingRuntime(t, store, providerSamplingSettings(provider.URL, 1))
	channeltest.ReceiveWithin(t, 10*time.Second, requested, "provider request start")
	owner := runtimeOwner(t, runtime, session.ID)
	id, err := store.RequestInterrupt(t.Context(), owner.ConversationID, owner.Generation)
	if err != nil {
		t.Fatal(err)
	}
	eventually.Within(t, 10*time.Second, func() (bool, string) {
		var wire []byte
		if err := store.DB().QueryRowContext(t.Context(), `SELECT result_proto FROM sampler_interrupt WHERE id=$1`, id).Scan(&wire); err != nil {
			t.Fatal(err)
		}
		result := &intentrecord.TurnInterruptResult{}
		if err := proto.Unmarshal(wire, result); err != nil {
			t.Fatal(err)
		}
		return result.GetApplied().GetProviderCancelled(), "waiting for the active turn to acknowledge the interrupt"
	})
}

func TestRuntimeInterruptDuringProviderBackoffPreventsRetry(t *testing.T) {
	store := storetest.New(t, integrationDatabase)
	session := storetest.OpenSession(t, store)
	const commandID = "interrupted-provider-turn"
	storetest.AdmitInput(t, store, session.ID, commandID, "provider request canceled by user")
	provider := newMockProviderServer(t, 1, func(w http.ResponseWriter, _ *http.Request, _ recordedProviderRequest) {
		w.Header().Set("Retry-After", "30")
		http.Error(w, "temporarily rate limited", http.StatusTooManyRequests)
	})
	runtime, stop := startProviderSamplingRuntime(t, store, providerSamplingSettings(provider.URL, 1))
	runtime.Wake(session.ID)
	// The durable attempt state is the synchronization point; the response is already settled.
	intentID := waitProviderAttemptStatus(t, store, sessionstore.IntentSampling, commandID, 1, string(sessionstore.IntentResultAbandoned))
	if _, err := store.DB().ExecContext(t.Context(), `UPDATE sampler_provider_attempt SET retry_not_before=clock_timestamp()+interval '1 hour' WHERE intent_id=$1`, intentID); err != nil {
		t.Fatal(err)
	}
	waitProviderTaskReleased(t, runtime, session.ID)
	const interruptID = "interrupt-provider-turn"
	if _, err := store.Admit(t.Context(), session.ID, &commandpb.Command{
		CommandId: interruptID, Operation: &commandpb.Command_InterruptTurn{InterruptTurn: &commandpb.InterruptTurn{TurnId: commandID}},
	}, peertls.SessionsURI, nil); err != nil {
		t.Fatal(err)
	}
	runtime.Wake(session.ID)
	waitProviderCommandOutcome(t, store, session.ID, commandID, samplerpb.CommandOutcome_COMMAND_OUTCOME_APPLIED)
	waitProviderCommandOutcome(t, store, session.ID, interruptID, samplerpb.CommandOutcome_COMMAND_OUTCOME_APPLIED)
	if got := provider.RequestCount(); got != 1 {
		t.Fatalf("provider requests=%d after explicit interrupt, want no retry", got)
	}
	var retryDue sql.NullTime
	var suppressed string
	if err := store.DB().QueryRowContext(t.Context(), `SELECT a.retry_not_before,a.retry_suppression FROM sampler_provider_attempt a WHERE a.intent_id=$1`, intentID).Scan(&retryDue, &suppressed); err != nil {
		t.Fatal(err)
	}
	if retryDue.Valid || suppressed != string(sessionstore.ProviderRetrySuppressionInterrupted) {
		t.Fatalf("interrupted attempt retry due=%v suppression=%q", retryDue, suppressed)
	}
	state, err := store.Read(t.Context(), runtimeOwner(t, runtime, session.ID))
	if err != nil || !state.Stopped {
		t.Fatalf("explicit interrupt did not stop the Session: state=%+v err=%v", state, err)
	}
	stop()
}

func cutSamplingInput(context.Context, string) bool { return true }

func TestSteeringCutsHTTPAndLetsTheReplacementFinish(t *testing.T) {
	store := storetest.New(t, integrationDatabase)
	session := storetest.OpenSession(t, store)
	const turn, firstInput, nextInput, partial = "fixture-steering-turn", "fixture first steer", "fixture second steer", "fixture discarded output"
	storetest.AdmitInput(t, store, session.ID, turn, "fixture initial input")
	firstStreaming := make(chan struct{})
	firstCancelled := make(chan struct{})
	releaseReplacement := make(chan struct{})
	var releaseOnce sync.Once
	release := func() { releaseOnce.Do(func() { close(releaseReplacement) }) }
	provider := newMockProviderServer(t, 3, func(w http.ResponseWriter, req *http.Request, request recordedProviderRequest) {
		switch request.Number {
		case 1:
			w.Header().Set("Content-Type", "text/event-stream")
			item := responses.Item{
				Type: responses.ItemMessage, ID: "fixture-discarded-item", Role: "assistant",
				Content: json.RawMessage(`[{"type":"output_text","text":"` + partial + `"}]`),
			}
			if err := writeSamplingEvent(w, map[string]any{"type": responses.EventOutputItemDone, "item": item}); err != nil {
				t.Error(err)
			}
			w.(http.Flusher).Flush()
			close(firstStreaming)
			<-req.Context().Done()
			close(firstCancelled)
		case 2:
			select {
			case <-req.Context().Done():
				t.Error("steering cut the replacement request")
				return
			case <-releaseReplacement:
			}
			if err := writeSamplingSuccess(w, "fixture-replacement", "fixture replacement kept"); err != nil {
				t.Error(err)
			}
		case 3:
			if err := writeSamplingSuccess(w, "fixture-followup", "fixture turn done"); err != nil {
				t.Error(err)
			}
		}
	})
	settings := providerSamplingSettings(provider.URL, 1)
	settings.ProviderAttemptBudget = proto.Int32(2)
	runtime, stop := startProviderSamplingRuntimeWithOptions(t, store, settings, cutSamplingInput)
	t.Cleanup(release)
	channeltest.ClosedWithin(t, 10*time.Second, firstStreaming, "partial provider response")
	_ = receiveProviderRequest(t, provider)
	storetest.AdmitInput(t, store, session.ID, "fixture-steer-first", firstInput)
	runtime.Wake(session.ID)
	channeltest.ClosedWithin(t, 10*time.Second, firstCancelled, "steering cancellation")
	replacement := string(receiveProviderRequest(t, provider))
	if !strings.Contains(replacement, firstInput) || strings.Contains(replacement, partial) {
		t.Fatalf("replacement used the wrong context: %s", replacement)
	}
	state, err := store.GetSession(t.Context(), session.ID, "")
	if err != nil || state.ActiveTurn == nil || *state.ActiveTurn != turn {
		t.Fatalf("steering ended the active turn: %v, %v", state, err)
	}
	storetest.AdmitInput(t, store, session.ID, "fixture-steer-second", nextInput)
	runtime.Wake(session.ID)
	release()
	followup := string(receiveProviderRequest(t, provider))
	if !strings.Contains(followup, nextInput) || !strings.Contains(followup, "fixture replacement kept") || strings.Contains(followup, partial) {
		t.Fatalf("follow-up did not retain the replacement response: %s", followup)
	}
	waitProviderCommandOutcome(t, store, session.ID, turn, samplerpb.CommandOutcome_COMMAND_OUTCOME_APPLIED)
	entries, err := store.Events(t.Context(), session.ID, 0, 1000)
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		if strings.Contains(entry.String(), "fixture-discarded-item") || strings.Contains(entry.String(), partial) {
			t.Fatalf("discarded assistant item reached the History journal: %v", entry)
		}
	}
	rows, err := store.DB().QueryContext(t.Context(), `SELECT a.attempt_no, s.budget, COALESCE(a.result_status,''), i.result_proto
		FROM sampler_provider_attempt a JOIN sampler_model_step s USING (step_id) JOIN sampler_intent i ON i.id=a.intent_id
		WHERE s.command_id=$1 ORDER BY a.request_position`, turn)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	for n := 0; n < 3; n++ {
		var attempt, budget int
		var status string
		var wire []byte
		if !rows.Next() {
			t.Fatalf("missing provider result %d: %v", n, rows.Err())
		}
		if err := rows.Scan(&attempt, &budget, &status, &wire); err != nil {
			t.Fatal(err)
		}
		want := ""
		if n == 0 {
			want = string(sessionstore.IntentResultSteered)
			var result intentrecord.ProviderResult
			if err := proto.Unmarshal(wire, &result); err != nil || result.GetSteered() == nil || result.GetSteered().GetDuringRetryWait() {
				t.Fatalf("invalid steering receipt: %v, %v", &result, err)
			}
		}
		if attempt != 1 || budget != 2 || status != want {
			t.Fatalf("sampling result %d: attempt=%d budget=%d status=%q, want attempt=1 budget=2 status=%q", n, attempt, budget, status, want)
		}
	}
	if rows.Next() || rows.Err() != nil {
		t.Fatalf("extra provider result or read failure: %v", rows.Err())
	}
	stop()
}

func TestSamplingOptionsChangeAtTheNextRequest(t *testing.T) {
	store := storetest.New(t, integrationDatabase)
	session := storetest.OpenSession(t, store)
	const turn = "fixture-option-boundary"
	storetest.AdmitInput(t, store, session.ID, turn, "fixture initial input")
	completeFirst := make(chan struct{})
	secondCanceled := make(chan struct{})
	var release sync.Once
	finishFirst := func() { release.Do(func() { close(completeFirst) }) }
	var cut atomic.Bool // Start with explicit WAIT.
	provider := newMockProviderServer(t, 3, func(w http.ResponseWriter, req *http.Request, request recordedProviderRequest) {
		switch request.Number {
		case 1:
			if err := providerTurnProgressResponse(w, req, completeFirst); err != nil {
				t.Errorf("WAIT request did not complete: %v", err)
			}
		case 2:
			defer close(secondCanceled)
			w.Header().Set("Content-Type", "text/event-stream")
			w.WriteHeader(http.StatusOK)
			w.(http.Flusher).Flush()
			<-req.Context().Done()
		case 3:
			if err := writeSamplingSuccess(w, "fixture-option-replacement", "fixture option turn done"); err != nil {
				t.Error(err)
			}
		}
	})
	settings := providerSamplingSettings(provider.URL, 1)
	settings.ProviderBatchEvents = proto.Int32(1)
	runtime, _ := startProviderSamplingRuntimeWithOptions(t, store, settings, func(context.Context, string) bool { return cut.Load() })
	t.Cleanup(finishFirst)
	_ = receiveProviderRequest(t, provider)
	eventually.Within(t, 10*time.Second, func() (bool, string) {
		entries, err := store.Events(t.Context(), session.ID, 0, 4096)
		if err != nil {
			t.Fatal(err)
		}
		for _, entry := range entries {
			if entry.GetEvent().GetTextDelta() != nil {
				return true, ""
			}
		}
		return false, "WAIT has not published streaming progress"
	})
	cut.Store(true)
	storetest.AdmitInput(t, store, session.ID, "fixture-input-during-wait", "fixture input during WAIT")
	runtime.Wake(session.ID)
	finishFirst()
	if body := string(receiveProviderRequest(t, provider)); !strings.Contains(body, "progress progress") || !strings.Contains(body, "fixture input during WAIT") {
		t.Fatalf("request following WAIT did not use both the completed response and the queued input: %s", body)
	}
	storetest.AdmitInput(t, store, session.ID, "fixture-input-during-cut", "fixture input during CUT")
	runtime.Wake(session.ID)
	channeltest.ClosedWithin(t, 10*time.Second, secondCanceled, "second request cut after options update")
	if body := string(receiveProviderRequest(t, provider)); !strings.Contains(body, "fixture input during CUT") {
		t.Fatalf("replacement did not see the input: %s", body)
	}
	waitProviderCommandOutcome(t, store, session.ID, turn, samplerpb.CommandOutcome_COMMAND_OUTCOME_APPLIED)
}

func TestSteeringEndsProviderBackoff(t *testing.T) {
	store := storetest.New(t, integrationDatabase)
	session := storetest.OpenSession(t, store)
	const turn = "fixture-steering-backoff"
	storetest.AdmitInput(t, store, session.ID, turn, "fixture original input")
	provider := newMockProviderServer(t, 2, func(w http.ResponseWriter, _ *http.Request, request recordedProviderRequest) {
		if request.Number == 1 {
			w.Header().Set("Retry-After", "30")
			http.Error(w, "fixture backoff", http.StatusTooManyRequests)
			return
		}
		if err := writeSamplingSuccess(w, "fixture-backoff-replacement", "fixture turn done"); err != nil {
			t.Error(err)
		}
	})
	runtime, _ := startProviderSamplingRuntimeWithOptions(t, store, providerSamplingSettings(provider.URL, 1), cutSamplingInput)
	_ = receiveProviderRequest(t, provider)
	id := waitProviderAttemptStatus(t, store, sessionstore.IntentSampling, turn, 1, string(sessionstore.IntentResultAbandoned))
	if _, err := store.DB().ExecContext(t.Context(), `UPDATE sampler_provider_attempt SET retry_not_before=clock_timestamp()+interval '1 hour' WHERE intent_id=$1`, id); err != nil {
		t.Fatal(err)
	}
	waitProviderTaskReleased(t, runtime, session.ID)
	storetest.AdmitInput(t, store, session.ID, "fixture-steer-during-backoff", "fixture input during backoff")
	runtime.Wake(session.ID)
	if body := string(receiveProviderRequest(t, provider)); !strings.Contains(body, "fixture input during backoff") {
		t.Fatalf("provider retried the old body: %s", body)
	}
	waitProviderCommandOutcome(t, store, session.ID, turn, samplerpb.CommandOutcome_COMMAND_OUTCOME_APPLIED)
	var wire []byte
	if err := store.DB().QueryRowContext(t.Context(), `SELECT result_proto FROM sampler_intent WHERE id=$1`, id).Scan(&wire); err != nil {
		t.Fatal(err)
	}
	var result intentrecord.ProviderResult
	if err := proto.Unmarshal(wire, &result); err != nil || !result.GetSteered().GetDuringRetryWait() {
		t.Fatalf("backoff did not end by steering: %v, %v", &result, err)
	}
}

func TestModelAndEffortChangesAloneLeaveSamplingInFlight(t *testing.T) {
	store := storetest.New(t, integrationDatabase)
	session := storetest.OpenSession(t, store)
	const turn = "fixture-non-input-steering"
	storetest.AdmitInput(t, store, session.ID, turn, "fixture original input")
	release := make(chan struct{})
	provider := newMockProviderServer(t, 1, func(w http.ResponseWriter, req *http.Request, _ recordedProviderRequest) {
		select {
		case <-req.Context().Done():
			t.Error("model or effort change cut the sampling request")
		case <-release:
			if err := writeSamplingSuccess(w, "fixture-non-input-completion", "fixture output kept"); err != nil {
				t.Error(err)
			}
		}
	})
	runtime, _ := startProviderSamplingRuntime(t, store, providerSamplingSettings(provider.URL, 1))
	_ = receiveProviderRequest(t, provider)
	for _, command := range []*commandpb.Command{
		{CommandId: "fixture-model-change", Operation: &commandpb.Command_ChangeModel{ChangeModel: &commandpb.ChangeModel{Model: "fixture-model"}}},
		{CommandId: "fixture-effort-change", Operation: &commandpb.Command_ChangeReasoningEffort{ChangeReasoningEffort: &commandpb.ChangeReasoningEffort{Effort: "high"}}},
	} {
		if _, err := store.Admit(t.Context(), session.ID, command, peertls.SessionsURI, nil); err != nil {
			t.Fatal(err)
		}
	}
	owner := runtimeOwner(t, runtime, session.ID)
	if found, err := store.HasSteeringInput(t.Context(), owner, session.ID); err != nil || found {
		t.Fatalf("model/effort-only queue counted as input: %v, %v", found, err)
	}
	close(release)
	waitProviderCommandOutcome(t, store, session.ID, turn, samplerpb.CommandOutcome_COMMAND_OUTCOME_APPLIED)
	if requests := provider.RequestCount(); requests != 1 {
		t.Fatalf("provider received %d requests, want one", requests)
	}
}

func TestRuntimeReconcilesLostProviderOwnerWithFreshSamplingContext(t *testing.T) {
	store := storetest.New(t, integrationDatabase)
	session := storetest.OpenSession(t, store)
	const commandID = "sampling-after-owner-loss"
	const input = "continue after provider owner loss"
	storetest.AdmitInput(t, store, session.ID, commandID, input)
	manager, _ := newFakeCodeModeManager(t)
	priorHostID := "00000000-0000-4000-8000-000000000001"
	if manager.InstanceID() == priorHostID {
		priorHostID = "00000000-0000-4000-8000-000000000002"
	}
	provider := newMockProviderServer(t, 1, func(w http.ResponseWriter, _ *http.Request, _ recordedProviderRequest) {
		if err := writeSamplingSuccess(w, "host-loss-recovery-response", "fresh context sampled"); err != nil {
			t.Errorf("write provider success: %v", err)
		}
	})
	oldOwner, err := store.Claim(t.Context(), session.ConversationID, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	command, err := store.NextCommand(t.Context(), oldOwner, session.ID)
	if err != nil || command == nil || command.ID != commandID {
		t.Fatalf("active command=%v err=%v", command, err)
	}
	if err := store.StampCodeHostInstance(t.Context(), oldOwner, priorHostID); err != nil {
		t.Fatal(err)
	}
	if _, err := store.PrepareSamplingContext(t.Context(), oldOwner); err != nil {
		t.Fatal(err)
	}
	settings := providerSamplingSettings(provider.URL, 1)
	config := settings.Models[session.Model]
	connection, err := settings.Connection(session.Model)
	if err != nil {
		t.Fatal(err)
	}
	metadata, err := store.ProviderMetadata(t.Context(), oldOwner)
	if err != nil {
		t.Fatal(err)
	}
	intentID, frozenWire, err := store.Begin(t.Context(), oldOwner, sessionstore.ProviderRequestIntent(sessionstore.PendingIntentSampling, connection, config),
		&providerrequest.Preparation{Model: config, SessionEffort: session.Effort, SessionConfiguration: append([]byte(nil), session.Configuration...), Attribution: metadata}, func() *sessionstore.ProviderAttemptPolicy {
			policy := sessionstore.ProviderAttemptPolicy{Budget: 3, Lease: settings.ProviderAttemptLease(config)}
			return &policy
		}())
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Release(t.Context(), oldOwner); err != nil {
		t.Fatal(err)
	}

	// A new deployment may configure a different budget. Recovery keeps the step's durable budget.
	settings.ProviderAttemptBudget = proto.Int32(5)
	runtime := New(store, settings, manager)
	cancel, done := startRuntimeForTest(t, runtime)
	var stopOnce sync.Once
	stop := func() {
		stopOnce.Do(func() {
			cancel()
			waitRuntimeDone(t, done)
		})
	}
	t.Cleanup(stop)
	runtime.Wake(session.ID)
	freshWire := receiveProviderRequest(t, provider)
	if bytes.Equal(frozenWire, freshWire) {
		t.Fatal("restarted owner resent the pre-loss frozen request body")
	}
	if !strings.Contains(string(freshWire), "The JavaScript host that held this Session's store()/load() values has been lost") {
		t.Fatalf("fresh provider request omitted the host-loss notice: %s", freshWire)
	}
	if bytes.Contains(freshWire, []byte("Active execution handles: ")) {
		t.Fatalf("host loss added an inventory alongside the reset notice: %s", freshWire)
	}
	retained, err := store.LoadProviderRequest(t.Context(), session.ID, peertls.SessionsURI, intentID)
	if err != nil || !bytes.Equal(retained.Body, frozenWire) {
		t.Fatalf("host loss changed the frozen historical request: err=%v", err)
	}
	waitProviderAttemptStatus(t, store, sessionstore.IntentSampling, commandID, 1, string(sessionstore.IntentResultAbandoned))
	waitProviderCommandOutcome(t, store, session.ID, commandID, samplerpb.CommandOutcome_COMMAND_OUTCOME_APPLIED)
	if got := provider.RequestCount(); got != 1 {
		t.Fatalf("fresh owner provider requests=%d, want one new-context request", got)
	}
	var attempts int
	var secondID, previousID, stepID string
	var number, budget int
	var firstSuppression string
	if err := store.DB().QueryRowContext(t.Context(), `SELECT count(*),
		max(a.intent_id::text) FILTER (WHERE a.attempt_no=2),max(a.predecessor_id::text) FILTER (WHERE a.attempt_no=2),
		max(a.step_id::text) FILTER (WHERE a.attempt_no=2),max(a.attempt_no) FILTER (WHERE a.attempt_no=2),
		max(COALESCE(a.budget_at_retry,s.budget)) FILTER (WHERE a.attempt_no=2),
		max(a.retry_suppression) FILTER (WHERE a.attempt_no=1)
		FROM sampler_provider_attempt a JOIN sampler_model_step s USING (step_id) WHERE s.command_id=$1 AND s.kind='sampling'`, commandID).Scan(&attempts, &secondID, &previousID, &stepID, &number, &budget, &firstSuppression); err != nil {
		t.Fatal(err)
	}
	if attempts != 2 || previousID != intentID || stepID != intentID || number != 2 || budget != 3 || firstSuppression != string(sessionstore.ProviderRetrySuppressionHostLoss) || secondID == "" {
		t.Fatalf("host-loss attempt lineage: attempts=%d second=%q previous=%q step=%q number=%d budget=%d suppression=%q", attempts, secondID, previousID, stepID, number, budget, firstSuppression)
	}
	owner := runtimeOwner(t, runtime, session.ID)
	conversation, err := store.Read(t.Context(), owner)
	if err != nil {
		t.Fatal(err)
	}
	if got := countUserMessage(t, conversation.Context(), input); got != 1 {
		t.Fatalf("accepted input appears %d times after owner recovery, want once", got)
	}
	var cells, processes int
	if err := store.DB().QueryRowContext(t.Context(), `SELECT count(*) FROM sampler_cell WHERE conversation_id=$1`, session.ConversationID).Scan(&cells); err != nil {
		t.Fatal(err)
	}
	if err := store.DB().QueryRowContext(t.Context(), `SELECT count(*) FROM sampler_process WHERE conversation_id=$1`, session.ConversationID).Scan(&processes); err != nil {
		t.Fatal(err)
	}
	if cells != 0 || processes != 0 {
		t.Fatalf("provider recovery dispatched executor work: cells=%d processes=%d", cells, processes)
	}
	stop()
}

func TestRuntimeDrainDeadlineDuringProviderAttemptDoesNotSpendBudget(t *testing.T) {
	store := storetest.New(t, integrationDatabase)
	session := storetest.OpenSession(t, store)
	const commandID = "sampling-across-drain"
	storetest.AdmitInput(t, store, session.ID, commandID, "continue across a sampler rollout")
	firstRequest := make(chan struct{})
	provider := newMockProviderServer(t, 2, func(w http.ResponseWriter, r *http.Request, request recordedProviderRequest) {
		if request.Number == 1 {
			// Outlive the drain deadline, as a long generation does.
			close(firstRequest)
			<-r.Context().Done()
			return
		}
		if err := writeSamplingSuccess(w, "after-drain-response", "sampled by the successor"); err != nil {
			t.Errorf("write provider success: %v", err)
		}
	})
	settings := providerSamplingSettings(provider.URL, 1)
	settings.ProviderAttemptBudget = proto.Int32(1)
	drainSeconds := 1
	settings.Settings.ShutdownDrainTimeout = durationpb.New(time.Duration(drainSeconds) * time.Second)

	draining, stopDraining := startProviderSamplingRuntime(t, store, settings)
	draining.Wake(session.ID)
	channeltest.ClosedWithin(t, 10*time.Second, firstRequest, "first provider request")
	stopDraining()
	var class string
	var budget int
	if err := store.DB().QueryRowContext(t.Context(), `SELECT COALESCE(a.failure_class,''),COALESCE(a.budget_at_retry,s.budget) FROM sampler_provider_attempt a JOIN sampler_model_step s USING (step_id)
		WHERE s.command_id=$1 AND a.attempt_no=1`, commandID).Scan(&class, &budget); err != nil {
		t.Fatal(err)
	}
	if class != string(sessionstore.ProviderAttemptDraining) || budget != 2 {
		t.Fatalf("drained attempt class=%q budget=%d, want draining/2", class, budget)
	}

	successor, _ := startProviderSamplingRuntime(t, store, settings)
	successor.Wake(session.ID)
	waitProviderCommandOutcome(t, store, session.ID, commandID, samplerpb.CommandOutcome_COMMAND_OUTCOME_APPLIED)
	if got := provider.RequestCount(); got != 2 {
		t.Fatalf("provider requests=%d, want the drained attempt and one successor attempt", got)
	}
}

// Configured extra headers reach the provider and persist with the request. A retry replays the stored
// headers after a deployment changes them; the next new request carries the new ones.
func TestRuntimeSendsExtraHeadersAndRetriesWithTheStoredOnes(t *testing.T) {
	store := storetest.New(t, integrationDatabase)
	session := storetest.OpenSession(t, store)
	const commandID, nextCommandID = "extra-headers", "after-header-change"
	storetest.AdmitInput(t, store, session.ID, commandID, "reply briefly")
	provider := newMockProviderServer(t, 3, func(w http.ResponseWriter, _ *http.Request, request recordedProviderRequest) {
		if request.Number == 1 {
			http.Error(w, "retry with the stored headers", http.StatusServiceUnavailable)
			return
		}
		if err := writeSamplingSuccess(w, fmt.Sprintf("headers-response-%d", request.Number), "done"); err != nil {
			t.Errorf("write provider success: %v", err)
		}
	})
	withHeaders := func(headers map[string]string) samplersettings.Settings {
		settings := providerSamplingSettings(provider.URL, 1)
		settings.Models["fixture-model"].ExtraHeaders = headers
		return settings
	}
	original := map[string]string{"x-fixture-exclude": "tools,usage.attribution", "x-fixture-option": "a b"}
	runtime, stop := startProviderSamplingRuntime(t, store, withHeaders(original))
	runtime.Wake(session.ID)
	first := receiveRecordedProviderRequestWithin(t, provider, 10*time.Second)
	intentID := waitProviderAttemptStatus(t, store, sessionstore.IntentSampling, commandID, 1, string(sessionstore.IntentResultAbandoned))
	stop()

	changed := map[string]string{"x-fixture-option": "changed"}
	setProviderRetryDueNow(t, store, intentID)
	runtime, _ = startProviderSamplingRuntime(t, store, withHeaders(changed))
	runtime.Wake(session.ID)
	retry := receiveRecordedProviderRequestWithin(t, provider, 10*time.Second)
	waitProviderCommandOutcome(t, store, session.ID, commandID, samplerpb.CommandOutcome_COMMAND_OUTCOME_APPLIED)
	storetest.AdmitInput(t, store, session.ID, nextCommandID, "reply again")
	runtime.Wake(session.ID)
	next := receiveRecordedProviderRequestWithin(t, provider, 10*time.Second)
	waitProviderCommandOutcome(t, store, session.ID, nextCommandID, samplerpb.CommandOutcome_COMMAND_OUTCOME_APPLIED)

	const lite = "x-openai-internal-codex-responses-lite"
	for _, request := range []struct {
		name    string
		headers http.Header
		want    map[string]string
	}{{"first attempt", first.Header, original}, {"retry", retry.Header, original}, {"next request", next.Header, changed}} {
		for name, value := range request.want {
			if got := request.headers.Get(name); got != value {
				t.Errorf("%s header %s=%q, want %q", request.name, name, got, value)
			}
		}
		if request.headers.Get(lite) != "true" {
			t.Errorf("%s lost the %s header: %v", request.name, lite, request.headers)
		}
	}
	if next.Header.Get("x-fixture-exclude") != "" {
		t.Errorf("next request kept a header the new settings dropped: %v", next.Header)
	}
	stored, err := store.LoadProviderRequest(t.Context(), session.ID, peertls.SessionsURI, intentID)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(stored.Body, first.Body) || stored.Headers[lite] != "true" || stored.Headers["authorization"] != "" {
		t.Fatalf("stored request headers=%v body equal=%t", stored.Headers, bytes.Equal(stored.Body, first.Body))
	}
	for name, value := range original {
		if stored.Headers[name] != value {
			t.Errorf("stored header %s=%q, want %q", name, stored.Headers[name], value)
		}
	}
}
