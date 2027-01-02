package sessionstore

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/code_mode/codemodepb"
	"github.com/agentydragon/ducktape/agentplane/env/api/executorpb"
	harnesshostpb "github.com/agentydragon/ducktape/agentplane/harness_host/harnesshostpb"
	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	commandpb "github.com/agentydragon/ducktape/agentplane/proto/command"
	eventpb "github.com/agentydragon/ducktape/agentplane/proto/event"
	identitypb "github.com/agentydragon/ducktape/agentplane/proto/identity"
	sessionpb "github.com/agentydragon/ducktape/agentplane/proto/session"
	samplerpb "github.com/agentydragon/ducktape/agentplane/sampler/api/samplerpb"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/codemode"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/executionstate"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/executorintent"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/intentrecord"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/jsonwire"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/outputbuffer"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/samplermetrics"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/sessionconfig"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/sqlcdb"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/testsupport"
	"github.com/agentydragon/ducktape/agentplane/sampler/migrations"
	"github.com/agentydragon/ducktape/agentplane/sampler/protocol"
	"github.com/agentydragon/ducktape/agentplane/sampler/providers/anthropic"
	"github.com/agentydragon/ducktape/agentplane/sampler/providers/responses"
	"github.com/agentydragon/ducktape/agentplane/sampler/testing/wiretest"
	"github.com/agentydragon/ducktape/agentplane/testing/metrics"
	"github.com/agentydragon/ducktape/agentplane/testing/postgres"
	"github.com/agentydragon/ducktape/agentplane/testing/wakeups"
	"github.com/google/uuid"
	"github.com/lib/pq"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
	"google.golang.org/protobuf/encoding/protowire"
	"google.golang.org/protobuf/proto"
)

func TestCommandAdmissionWakesOnlyItsConversation(t *testing.T) {
	store, dsn := newTestStoreWithDSN(t)
	target := openSessionForStore(t, store, "")
	other := openSessionForStore(t, store, "")
	observe := wakeups.ObserveKeys(t, store.DB(), dsn, TurnChannel, target.ConversationID, other.ConversationID)
	woken := observe(func() { admitInput(t, store, target.ID, "steering", "next input") })
	if !woken[target.ConversationID] || woken[other.ConversationID] {
		t.Fatalf("command admission: target woke = %v, unrelated conversation woke = %v", woken[target.ConversationID], woken[other.ConversationID])
	}
}

func TestStoreOperationsExpireBeforeTheirCallerWhenBlockedOnDatabaseLocks(t *testing.T) {
	for _, scenario := range []struct {
		name string
		lock string
		call func(context.Context, *Store, *Session) error
	}{
		{
			name: "transaction", lock: "SELECT id FROM sampler_conversation WHERE id=$1 FOR UPDATE",
			call: func(ctx context.Context, store *Store, session *Session) error {
				_, err := store.Claim(ctx, session.ConversationID, time.Minute)
				return err
			},
		},
		{
			name: "read", lock: "LOCK TABLE sampler_session IN ACCESS EXCLUSIVE MODE",
			call: func(ctx context.Context, store *Store, session *Session) error {
				_, err := store.GetSession(ctx, session.ID, "")
				return err
			},
		},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			store := newTestStore(t)
			session := openSessionForStore(t, store, "")
			tx, err := store.DB().BeginTx(t.Context(), nil)
			if err != nil {
				t.Fatal(err)
			}
			defer tx.Rollback()
			var args []any
			if scenario.name == "transaction" {
				args = []any{session.ConversationID}
			}
			if _, err := tx.ExecContext(t.Context(), scenario.lock, args...); err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			err = scenario.call(ctx, New(store.DB(), 100*time.Millisecond, testSettings()), session)
			var cancelled *pq.Error
			if !errors.Is(err, context.DeadlineExceeded) && !(errors.As(err, &cancelled) && cancelled.Code == "57014") {
				t.Fatalf("database operation error=%v, want deadline cancellation", err)
			}
			if ctx.Err() != nil {
				t.Fatalf("operation consumed its caller's longer budget: %v", ctx.Err())
			}
			if err := tx.Rollback(); err != nil {
				t.Fatal(err)
			}
			if err := scenario.call(ctx, store, session); err != nil {
				t.Fatalf("operation failed after releasing the database lock: %v", err)
			}
		})
	}
}

var fixtureProcessStart = &executorintent.Request{
	Operation: &executorintent.Request_StartProcess{StartProcess: &executorpb.StartProcessRequest{ProcessId: "fixture-process"}},
}

func TestFinishExecutorIntentFencesConversationKindAndDuplicate(t *testing.T) {
	store, _, owner := claimedSession(t)
	ctx := t.Context()
	intent, err := store.RecordExecutorIntent(ctx, owner, &executorintent.Request{
		Operation: &executorintent.Request_ReadProcess{ReadProcess: &executorpb.ReadProcessRequest{ProcessId: "fixture-target"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	other := claim(t, store, openSessionForStore(t, store, ""))
	result := &executorintent.Result{Outcome: executorintent.Outcome_OUTCOME_COMPLETED}
	var lost *LostOwnershipError
	if err := store.FinishExecutorIntent(ctx, other, intent, result); !errors.As(err, &lost) {
		t.Fatalf("foreign owner settled executor intent: %v", err)
	}
	if err := store.FinishExecutorIntent(ctx, owner, uuid.NewString(), result); !errors.Is(err, protocol.ErrMissing) {
		t.Fatalf("missing executor intent: %v", err)
	}
	if err := store.FinishProcessInterruptIntent(ctx, owner, intent, &intentrecord.ProcessInterruptResult{}); !errors.Is(err, protocol.ErrInvalid) {
		t.Fatalf("wrong operation settled executor intent: %v", err)
	}
	if err := store.FinishExecutorIntent(ctx, owner, intent, result); err != nil {
		t.Fatal(err)
	}
	if err := store.FinishExecutorIntent(ctx, owner, intent, result); !errors.Is(err, protocol.ErrPrecondition) {
		t.Fatalf("duplicate settlement: %v", err)
	}
}

func TestFinishNestedCancellationNamesTransactionAndAttemptedLock(t *testing.T) {
	store, dsn := newTestStoreWithDSN(t)
	session := openSessionForStore(t, store, "")
	owner := claim(t, store, session)
	intent, err := store.RecordExecutorIntent(t.Context(), owner, &executorintent.Request{
		Operation: &executorintent.Request_ReadProcess{ReadProcess: &executorpb.ReadProcessRequest{ProcessId: "fixture-process"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	tx, err := store.DB().BeginTx(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(t.Context(), "SELECT id FROM sampler_conversation WHERE id=$1 FOR UPDATE", session.ConversationID); err != nil {
		t.Fatal(err)
	}
	blocker := postgres.BackendPID(t, t.Context(), tx)
	blockedDB := postgres.Open(t, dsn)
	blockedDB.SetMaxOpenConns(1)
	blocked := postgres.BackendPID(t, t.Context(), blockedDB)
	finisher := New(blockedDB, store.operationTimeout, testSettings())
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	done := make(chan error, 1)
	go func() {
		done <- finisher.FinishExecutorIntent(ctx, owner, intent,
			&executorintent.Result{Outcome: executorintent.Outcome_OUTCOME_COMPLETED})
	}()

	// A cancellation before the transaction names its backend cannot diagnose the row lock.
	wait, stopWaiting := context.WithTimeout(t.Context(), 10*time.Second)
	defer stopWaiting()
	postgres.WaitForBlocker(t, wait, store.DB(), blocked, blocker)
	cancel()
	select {
	case err = <-done:
	case <-wait.Done():
		t.Fatalf("FinishExecutorIntent did not return after cancellation: %v", wait.Err())
	}
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("FinishExecutorIntent error = %v, want context canceled", err)
	}
	for _, detail := range []string{"sampler.finish_nested", fmt.Sprintf("backend PID %d,", blocked), "started", "elapsed", "sampler_conversation row FOR UPDATE"} {
		if !strings.Contains(err.Error(), detail) {
			t.Errorf("FinishExecutorIntent error %q missing %q", err, detail)
		}
	}
}

func TestRecoveryOperationTimeoutsAreCountedWithoutBlockingSession(t *testing.T) {
	store, session, owner := claimedSession(t)
	ctx := t.Context()
	blocked, err := store.DB().BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer blocked.Rollback()
	if _, err := blocked.ExecContext(ctx, `SELECT id FROM sampler_conversation WHERE id=$1 FOR UPDATE`, session.ConversationID); err != nil {
		t.Fatal(err)
	}
	readFailures := func() map[string]int64 {
		t.Helper()
		counts := make(map[string]int64)
		got := metrics.Collect(t, integrationMetrics)["sampler_recovery_operation_failures_total"]
		if sum, ok := got.Data.(metricdata.Sum[int64]); ok {
			for _, point := range sum.DataPoints {
				operation, _ := point.Attributes.Value("operation")
				reason, _ := point.Attributes.Value("reason")
				counts[operation.AsString()+"/"+reason.AsString()] = point.Value
			}
		}
		return counts
	}
	before := readFailures()
	timed := New(store.DB(), 100*time.Millisecond, testSettings())
	if err := timed.FailExecution(ctx, owner, session.ID, nil, errors.New("fixture execution failure")); !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("FailExecution error = %v, want deadline exceeded", err)
	}
	if changed, err := timed.ReconcileCodeHostLoss(ctx, owner, uuid.NewString(), protocol.ExecEncodingFreeform); changed || !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("ReconcileCodeHostLoss changed=%v error=%v, want deadline exceeded", changed, err)
	}
	after := readFailures()
	for _, key := range []string{"fail_execution/deadline_exceeded", "reconcile_code_host_loss/deadline_exceeded"} {
		if got := after[key] - before[key]; got != 1 {
			t.Errorf("%s count increased by %d, want 1", key, got)
		}
	}
	assertRecoveryStats(t, store, samplermetrics.RecoveryStats{})
}

func fixtureExecutionIdentity() *identitypb.Identity {
	return &identitypb.Identity{Uid: "fixture-session-identity-uid"}
}

func openStoreSession(t *testing.T, store *Store, request *sessionconfig.Configuration, ownerKey string, api protocol.APIStyle) (*Session, error) {
	t.Helper()
	testsupport.FillSessionConfigurationDefaults(request)
	platformInstructions := testsupport.PlatformInstructions
	return store.CreateSession(t.Context(), request, ownerKey, api, &platformInstructions)
}

func openSessionForStore(t *testing.T, store *Store, setup string) *Session {
	t.Helper()
	request := testsupport.SessionConfig(setup)
	session, err := openStoreSession(t, store, request, peertls.SessionsURI, protocol.APIStyleResponses)
	if err != nil {
		t.Fatal(err)
	}
	return session
}

// Build the same admission on opposite sides of the executor cutover.
func samplerAdmissions(t *testing.T) (historical, current *sessionconfig.Configuration) {
	t.Helper()
	original := testsupport.SessionConfig("")
	target := &identitypb.EnvironmentTarget{Namespace: "legacy", Name: "executor", Uid: uuid.NewString()}
	original.Executor = &identitypb.EnvironmentDestination{
		Target: target, Owner: &identitypb.ServiceAccount{Namespace: target.Namespace, Name: target.Name},
	}
	testsupport.FillSessionConfigurationDefaults(original)
	current, err := NewConfiguration(&harnesshostpb.CreateSessionRequest{
		SessionId: original.SessionId, Spec: original.Spec, SetupScript: original.SetupScript, ExecutionIdentity: original.ExecutionIdentity,
	})
	if err != nil {
		t.Fatal(err)
	}
	if !proto.Equal(current.Executor, &identitypb.EnvironmentDestination{Target: &identitypb.EnvironmentTarget{Uid: target.Uid}}) {
		t.Fatalf("fresh executor = %v, want UID only", current.Executor)
	}
	return original, current
}

func TestStoreRequiresDirectExecutorOnCreateAndRetry(t *testing.T) {
	store := newTestStore(t)
	historical, direct := samplerAdmissions(t)
	create := func(request *sessionconfig.Configuration) (*Session, error) {
		return store.CreateSession(t.Context(), request, peertls.SessionsURI, protocol.APIStyleResponses, nil)
	}
	if _, err := create(historical); !errors.Is(err, protocol.ErrInvalid) {
		t.Fatalf("accepted historical executor on creation: %v", err)
	}
	first, err := create(direct)
	if err != nil {
		t.Fatal(err)
	}
	direct.PerCommandEnvironment = true
	retry, err := create(direct)
	if err != nil || !bytes.Equal(retry.Configuration, first.Configuration) {
		t.Fatalf("direct retry changed durable admission: %v", err)
	}
	named := proto.CloneOf(direct)
	named.Executor.Target.Name = "executor"
	for _, invalid := range []*sessionconfig.Configuration{historical, named} {
		if _, err := create(invalid); !errors.Is(err, protocol.ErrInvalid) {
			t.Fatalf("accepted historical executor on retry: %v", err)
		}
	}
	direct.Executor.Target.Uid = uuid.NewString()
	if _, err := create(direct); !errors.Is(err, protocol.ErrInvalid) {
		t.Fatalf("mismatched placement: %v", err)
	}
	direct.Spec.Placement.GetCentralSamplerV1().ExecutorEnvironmentUid = proto.String(direct.Executor.Target.Uid)
	if _, err := create(direct); !errors.Is(err, ErrConflict) {
		t.Fatalf("changed executor: %v", err)
	}
}

func TestStoreSessionFreezesPlatformGuidanceAndRetainsRawBriefing(t *testing.T) {
	store := newTestStore(t)
	guideA, guideB := "Fixture platform guide A.", "Fixture platform guide B."
	briefing := "\n  Fixture caller briefing.\n"
	request := &sessionconfig.Configuration{
		SessionId: uuid.NewString(),
		Spec: &sessionpb.SessionSpec{
			Placement: &sessionpb.SessionPlacement{Kind: &sessionpb.SessionPlacement_CentralSamplerV1{CentralSamplerV1: &sessionpb.CentralSamplerV1Placement{ExecutorEnvironmentUid: proto.String("fixture-executor-uid")}}},
			Cwd:       "/fixture", Model: "fixture-model", Instructions: briefing,
		},
		Executor: &identitypb.EnvironmentDestination{
			Target: &identitypb.EnvironmentTarget{Uid: "fixture-executor-uid"},
		},
		ExecutionIdentity: fixtureExecutionIdentity(),
	}
	checkSessionID := func(prompt, sessionID string) {
		t.Helper()
		if !strings.Contains(prompt, "Your Session ID is: "+sessionID) {
			t.Fatalf("stored prompt lacks Session ID %q: %q", sessionID, prompt)
		}
		if strings.Contains(prompt, request.Executor.Target.Uid) {
			t.Fatalf("stored prompt contains Environment UID: %q", prompt)
		}
	}
	opened, err := store.CreateSession(t.Context(), request, peertls.SessionsURI, protocol.APIStyleResponses, &guideA)
	if err != nil {
		t.Fatal(err)
	}
	var storedRequest sessionconfig.Configuration
	if err := proto.Unmarshal(opened.Configuration, &storedRequest); err != nil {
		t.Fatal(err)
	}
	if !proto.Equal(&storedRequest, request) {
		t.Fatalf("stored opening rewrote the raw request: %v", &storedRequest)
	}
	owner := claim(t, store, opened)
	if err := store.AppendInput(t.Context(), owner, "Fixture existing conversation input."); err != nil {
		t.Fatal(err)
	}
	before, err := store.Read(t.Context(), owner)
	if err != nil {
		t.Fatal(err)
	}
	if before.Instructions == nil || !strings.Contains(*before.Instructions, guideA) ||
		!strings.Contains(*before.Instructions, strings.TrimSpace(briefing)) {
		t.Fatalf("stored prompt did not retain both guide and briefing: %v", before.Instructions)
	}
	checkSessionID(*before.Instructions, request.SessionId)
	beforeContext, err := json.Marshal(before.Context())
	if err != nil {
		t.Fatal(err)
	}
	reopened, err := store.CreateSession(t.Context(), proto.CloneOf(request), peertls.SessionsURI, protocol.APIStyleResponses, &guideB)
	if err != nil {
		t.Fatal(err)
	}
	if reopened.ConversationID != opened.ConversationID || !bytes.Equal(reopened.Configuration, opened.Configuration) {
		t.Fatal("duplicate open replaced the conversation or raw opening")
	}
	olderRetry := proto.CloneOf(request)
	olderRetry.ExecutionIdentity = nil
	if _, err := store.CreateSession(t.Context(), olderRetry, peertls.SessionsURI, protocol.APIStyleResponses, &guideB); !errors.Is(err, protocol.ErrInvalid) {
		t.Fatalf("retry without execution Identity error=%v, want invalid", err)
	}
	after, err := store.Read(t.Context(), owner)
	if err != nil {
		t.Fatal(err)
	}
	afterContext, err := json.Marshal(after.Context())
	if err != nil {
		t.Fatal(err)
	}
	if after.Instructions == nil || *after.Instructions != *before.Instructions || !bytes.Equal(beforeContext, afterContext) {
		t.Fatal("duplicate open changed the frozen prompt or conversation context")
	}
	changed := proto.CloneOf(request)
	changed.Spec.Instructions = "Fixture replacement briefing."
	if _, err := store.CreateSession(t.Context(), changed, peertls.SessionsURI, protocol.APIStyleResponses, &guideB); !errors.Is(err, ErrConflict) {
		t.Fatalf("changed caller briefing error=%v, want ErrConflict", err)
	}
	freshRequest := proto.CloneOf(request)
	freshRequest.SessionId = uuid.NewString()
	fresh, err := store.CreateSession(t.Context(), freshRequest, peertls.SessionsURI, protocol.APIStyleResponses, &guideB)
	if err != nil {
		t.Fatal(err)
	}
	freshOwner := claim(t, store, fresh)
	freshConversation, err := store.Read(t.Context(), freshOwner)
	if err != nil {
		t.Fatal(err)
	}
	if freshConversation.Instructions == nil || !strings.Contains(*freshConversation.Instructions, guideB) || strings.Contains(*freshConversation.Instructions, guideA) {
		t.Fatal("new Session did not receive the current guide")
	}
	checkSessionID(*freshConversation.Instructions, freshRequest.SessionId)
}

func TestStoreSessionWithoutPlatformGuidanceKeepsCallerPromptAcrossActivation(t *testing.T) {
	store := newTestStore(t)
	request := &sessionconfig.Configuration{
		SessionId: uuid.NewString(),
		Spec: &sessionpb.SessionSpec{
			Placement: &sessionpb.SessionPlacement{Kind: &sessionpb.SessionPlacement_CentralSamplerV1{CentralSamplerV1: &sessionpb.CentralSamplerV1Placement{ExecutorEnvironmentUid: proto.String("fixture-executor-uid")}}},
			Cwd:       "/fixture", Model: "fixture-model", Instructions: "\n  Fixture raw caller prompt.\n",
		},
		Executor: &identitypb.EnvironmentDestination{
			Target: &identitypb.EnvironmentTarget{Uid: "fixture-executor-uid"},
		},
		ExecutionIdentity: fixtureExecutionIdentity(),
	}
	opened, err := store.CreateSession(t.Context(), request, peertls.SessionsURI, protocol.APIStyleResponses, nil)
	if err != nil {
		t.Fatal(err)
	}
	owner := claim(t, store, opened)
	guide := "Fixture enabled platform guide."
	reopened, err := store.CreateSession(t.Context(), request, peertls.SessionsURI, protocol.APIStyleResponses, &guide)
	if err != nil {
		t.Fatal(err)
	}
	conversation, err := store.Read(t.Context(), owner)
	if err != nil {
		t.Fatal(err)
	}
	if reopened.ConversationID != opened.ConversationID || conversation.Instructions == nil || *conversation.Instructions != request.Spec.Instructions {
		t.Fatal("guide activation changed a previously opened caller-only conversation")
	}
}

func TestStoreFencesEveryWriteToTheLiveLeaseGeneration(t *testing.T) {
	store, session, owner := claimedSession(t)
	intentID, _, err := store.Begin(t.Context(), owner, IntentPayload{Kind: PendingIntentSampling}, nil, providerAttemptTestPolicyPointer())
	if err != nil {
		t.Fatal(err)
	}
	expireLease(t, store, session)
	if _, err := store.HasSteeringInput(t.Context(), owner, session.ID); !errors.As(err, new(*LostOwnershipError)) {
		t.Fatalf("expired owner checked steering input: %v", err)
	}
	if err := store.Renew(t.Context(), owner, time.Minute); !errors.As(err, new(*LostOwnershipError)) {
		t.Fatalf("expired owner renewed lease: %v", err)
	}
	newOwner := claim(t, store, session)
	if newOwner.Generation != owner.Generation+1 {
		t.Fatalf("generation=%d old=%d", newOwner.Generation, owner.Generation)
	}
	evidence := ResponseEvidence{Store: store, Owner: owner, IntentID: intentID, ProgressLease: time.Minute}
	frame := providerTestFrame{Delta: "late bytes"}
	if err := evidence.Record(t.Context(), frame, true); !errors.As(err, new(*LostOwnershipError)) {
		t.Fatalf("stale generation recorded provider evidence: %v", err)
	}
	evidence.Owner = newOwner
	if err := evidence.Record(t.Context(), frame, true); !errors.Is(err, protocol.ErrPrecondition) {
		t.Fatalf("new generation recorded progress for original generation's attempt: %v", err)
	}
	if err := store.AppendInput(t.Context(), owner, "stale input"); !errors.As(err, new(*LostOwnershipError)) {
		t.Fatalf("stale generation mutated conversation: %v", err)
	}
	if err := store.Release(t.Context(), newOwner); err != nil {
		t.Fatal(err)
	}
	if err := store.Renew(t.Context(), newOwner, time.Minute); !errors.As(err, new(*LostOwnershipError)) {
		t.Fatalf("released owner was not reported as stale: %v", err)
	}
}

func TestResponseEvidenceAcceptsOpenCompactionIntent(t *testing.T) {
	store, session, owner := claimedSession(t)
	conversation, err := store.Read(t.Context(), owner)
	if err != nil {
		t.Fatal(err)
	}
	intentID, _, err := store.BeginCompaction(t.Context(), owner, IntentPayload{Kind: PendingIntentCompaction}, conversation.Context(), nil, providerAttemptTestPolicy())
	if err != nil {
		t.Fatal(err)
	}
	current, err := store.GetSession(t.Context(), session.ID, "")
	if err != nil {
		t.Fatal(err)
	}
	if err := (&ResponseEvidence{Store: store, Owner: owner, IntentID: intentID, ProgressLease: time.Minute}).Record(t.Context(), protocol.HTTPResponseHead{
		ContentType: "text/event-stream", HTTPStatus: 200, ProviderRequestID: "compaction-response",
	}, true, &eventpb.Event{Observation: &eventpb.Event_TextDelta{TextDelta: &eventpb.TextDelta{ItemId: "compaction-output", Text: "summary"}}}); err != nil {
		t.Fatalf("open compaction evidence was rejected: %v", err)
	}

	entries, err := store.Events(t.Context(), session.ID, current.Cursor, 16)
	if err != nil {
		t.Fatal(err)
	}
	var boundarySequence, observationSource uint64
	for _, entry := range entries {
		event := entry.GetEvent()
		if boundary := event.GetBoundaryRecord(); boundary != nil && boundary.GetCorrelationId() == intentID {
			boundarySequence = entry.GetCursor()
		}
		if event.GetTextDelta().GetItemId() == "compaction-output" && len(event.GetSourceSequences()) == 1 {
			observationSource = event.GetSourceSequences()[0]
		}
	}
	if boundarySequence == 0 || observationSource != boundarySequence {
		t.Fatalf("compaction observation source=%d, boundary sequence=%d", observationSource, boundarySequence)
	}
}

func TestResponseEvidenceRejectsLateRecordsForClosedIntent(t *testing.T) {
	for _, scenario := range []string{"finished", "abandoned-with-successor"} {
		t.Run(scenario, func(t *testing.T) {
			store, session, owner := claimedSession(t)
			if scenario == "abandoned-with-successor" {
				if err := store.StampCodeHostInstance(t.Context(), owner, uuid.NewString()); err != nil {
					t.Fatal(err)
				}
			}
			intentID, _, err := store.Begin(t.Context(), owner, IntentPayload{Kind: PendingIntentSampling}, nil, providerAttemptTestPolicyPointer())
			if err != nil {
				t.Fatal(err)
			}
			switch scenario {
			case "finished":
				if err := store.Finish(t.Context(), owner, intentID, testsupport.ResponsesResult(), nil, nil); err != nil {
					t.Fatal(err)
				}
			case "abandoned-with-successor":
				changed, err := store.ReconcileCodeHostLoss(t.Context(), owner, uuid.NewString(), protocol.ExecEncodingFreeform)
				if err != nil || !changed {
					t.Fatalf("same-owner code host loss was not reconciled: changed=%v err=%v", changed, err)
				}
				if _, _, err := store.Begin(t.Context(), owner, IntentPayload{Kind: PendingIntentSampling}, nil, providerAttemptTestPolicyPointer()); err != nil {
					t.Fatalf("new sampling intent after abandonment: %v", err)
				}
			}

			before, err := store.GetSession(t.Context(), session.ID, "")
			if err != nil {
				t.Fatal(err)
			}
			err = (&ResponseEvidence{Store: store, Owner: owner, IntentID: intentID, ProgressLease: time.Minute}).Record(t.Context(), providerTestFrame{Delta: "late provider bytes"}, true,
				&eventpb.Event{Observation: &eventpb.Event_TextDelta{TextDelta: &eventpb.TextDelta{ItemId: "late-output", Text: "must not be committed"}}})
			if !errors.Is(err, protocol.ErrPrecondition) {
				t.Fatalf("late evidence for %s intent error=%v, want ErrPrecondition", scenario, err)
			}
			after, err := store.GetSession(t.Context(), session.ID, "")
			if err != nil {
				t.Fatal(err)
			}
			if after.Cursor != before.Cursor {
				t.Fatalf("late evidence changed event cursor from %d to %d", before.Cursor, after.Cursor)
			}
		})
	}
}

func TestStoreIntentJournalBlocksReplayAndPersistsKnownRejection(t *testing.T) {
	store, _, owner := claimedSession(t)
	first, _, err := store.Begin(t.Context(), owner, IntentPayload{Kind: PendingIntentSampling}, nil, providerAttemptTestPolicyPointer())
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := store.Begin(t.Context(), owner, IntentPayload{Kind: PendingIntentSampling}, nil, providerAttemptTestPolicyPointer()); !errors.As(err, new(*protocol.UnknownEffectError)) {
		t.Fatalf("pending intent was replayable: %v", err)
	}
	call := responses.Item{Type: responses.ItemCustomToolCall, CallID: "call-1", Name: "exec", Input: "{}", ID: "item-1"}
	if err := store.Finish(t.Context(), owner, first, testsupport.ResponsesResult(), testsupport.NativeResponsesRecords(t, call), nil); err != nil {
		t.Fatal(err)
	}
	second, _, err := store.Begin(t.Context(), owner, IntentPayload{Kind: PendingIntentSampling}, nil, providerAttemptTestPolicyPointer())
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Reject(t.Context(), owner, second, &protocol.KnownFailureError{Message: "fixture rejection", Evidence: &intentrecord.Failure{Reason: "invalid_request"}}); err != nil {
		t.Fatal(err)
	}
	conversation, err := store.Read(t.Context(), owner)
	if err != nil {
		t.Fatal(err)
	}
	if !conversation.Stopped || conversation.Pending != nil {
		t.Fatalf("rejection left conversation live or pending: stopped=%v pending=%v", conversation.Stopped, conversation.Pending)
	}
	items := testsupport.ResponsesItems(t, conversation.Transcript)
	if len(items) != 2 || items[1].Type != responses.ItemCustomToolOutput {
		t.Fatalf("unstarted call output was not durably settled: %#v", items)
	}
	if result := intentResultProtoForDB(t, store, second, &intentrecord.ProviderResult{}); result.GetRejected().GetFailure().GetReason() != "invalid_request" {
		t.Fatalf("known rejection result=%v", result)
	}
}

// Older samplers persisted a block instead of retiring uncertain handles.
func seedLegacyBlock(t *testing.T, store *Store, session *Session) {
	t.Helper()
	if _, err := store.DB().ExecContext(t.Context(), `UPDATE sampler_session SET blocked=true, blocked_reason='driver failed at boundary' WHERE id=$1`, session.ID); err != nil {
		t.Fatal(err)
	}
}

func TestStoreRecoverSessionAbandonsBlockedCellAndFencesOldOwner(t *testing.T) {
	store := newTestStore(t)
	executor := &identitypb.EnvironmentDestination{
		Target: &identitypb.EnvironmentTarget{Uid: "fixture-environment-uid"},
	}
	const previousIncarnationUID = "fixture-previous-incarnation"
	const replacementIncarnationUID = "fixture-replacement-incarnation"
	session, err := openStoreSession(t, store, &sessionconfig.Configuration{
		SessionId: uuid.NewString(),
		Spec: &sessionpb.SessionSpec{
			Cwd: "/fixture", Model: "fixture-model",
		},
		Executor: executor, ExpectedIncarnationUid: previousIncarnationUID,
	}, peertls.SessionsURI, protocol.APIStyleResponses)
	if err != nil {
		t.Fatal(err)
	}
	owner := claim(t, store, session)
	shell := "bash"
	if err := store.SetExecutorSession(t.Context(), owner, "fixture-old-executor-session", &shell); err != nil {
		t.Fatal(err)
	}
	if err := store.RegisterProcess(t.Context(), owner, "fixture-old-process", false); err != nil {
		t.Fatal(err)
	}
	sampling, _, err := store.Begin(t.Context(), owner, IntentPayload{Kind: PendingIntentSampling}, nil, providerAttemptTestPolicyPointer())
	if err != nil {
		t.Fatal(err)
	}
	call := responses.Item{Type: responses.ItemCustomToolCall, CallID: "recover-call", Name: "exec", Input: "text(1)", ID: "recover-item"}
	toolCall := protocol.ToolInvocation{Encoding: protocol.ExecEncodingFreeform, CallID: call.CallID, Name: call.Name, Input: call.Input}
	if err := store.Finish(t.Context(), owner, sampling, testsupport.ResponsesResult(), testsupport.NativeResponsesRecords(t, call), nil); err != nil {
		t.Fatal(err)
	}
	cellIntent, _, err := store.Begin(t.Context(), owner, IntentPayload{Kind: PendingIntentCell, Call: &toolCall}, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	cellID := "code-session:cell-1"
	toolIntent, err := store.RecordToolIntent(t.Context(), owner, &intentrecord.ToolRequest{CellId: cellID, ToolName: "exec"})
	if err != nil {
		t.Fatal(err)
	}
	executorIntent, err := store.RecordExecutorIntent(t.Context(), owner, fixtureProcessStart)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.CellResult(t.Context(), owner, cellID, "live"); err != nil {
		t.Fatal(err)
	}
	seedLegacyBlock(t, store, session)
	blocked, err := store.GetSession(t.Context(), session.ID, peertls.SessionsURI)
	if err != nil {
		t.Fatal(err)
	}
	if !blocked.Blocked {
		t.Fatal("unknown cell result did not block the session")
	}
	conversation, err := store.Read(t.Context(), owner)
	if err != nil {
		t.Fatal(err)
	}
	conversation.ActiveContext = conversation.Context()
	if err := store.transaction(t.Context(), "sampler.test_fixture", func(ctx context.Context, tx *sql.Tx) error { return store.updateConversation(ctx, tx, conversation) }); err != nil {
		t.Fatal(err)
	}

	cursor := blocked.Cursor
	if _, err := store.RecoverSession(t.Context(), session.ID, peertls.AppURI, cursor, "reviewed evidence", ""); !errors.Is(err, ErrForbidden) {
		t.Fatalf("wrong account recovered session: %v", err)
	}
	if _, err := store.RecoverSession(t.Context(), session.ID, peertls.SessionsURI, cursor-1, "reviewed evidence", ""); !errors.Is(err, protocol.ErrPrecondition) {
		t.Fatalf("stale cursor recovered session: %v", err)
	}
	if _, err := store.RecoverSession(t.Context(), session.ID, peertls.SessionsURI, cursor, "reviewed evidence", ""); !errors.Is(err, protocol.ErrPrecondition) {
		t.Fatalf("active owner lease was ignored: %v", err)
	}
	expireLease(t, store, session)

	recovered, err := store.RecoverSession(t.Context(), session.ID, peertls.SessionsURI, cursor, "reviewed evidence", replacementIncarnationUID)
	if err != nil {
		t.Fatal(err)
	}
	if recovered.Blocked || recovered.BlockedReason != nil || recovered.Cursor <= cursor {
		t.Fatalf("recovered session state=%+v", recovered)
	}
	persisted, err := store.GetSession(t.Context(), session.ID, peertls.SessionsURI)
	if err != nil {
		t.Fatal(err)
	}
	configuration := &sessionconfig.Configuration{}
	if err := proto.Unmarshal(persisted.Configuration, configuration); err != nil {
		t.Fatal(err)
	}
	if configuration.GetExpectedIncarnationUid() != replacementIncarnationUID || !proto.Equal(configuration.GetExecutor(), executor) {
		t.Fatalf("recovered configuration changed binding unexpectedly: %v", configuration)
	}
	described, err := Describe(recovered)
	if err != nil {
		t.Fatal(err)
	}
	if described.GetExpectedIncarnationUid() != replacementIncarnationUID || described.GetAttached().GetIncarnationUid() != replacementIncarnationUID ||
		!proto.Equal(described.GetExecutor(), executor) {
		t.Fatalf("recovered description lost replacement binding: %v", described)
	}
	if err := store.Finish(t.Context(), owner, cellIntent, testsupport.ResponsesResult(), nil, nil); !errors.As(err, new(*LostOwnershipError)) {
		t.Fatalf("old owner wrote after recovery: %v", err)
	}
	if _, err := store.RecoverSession(t.Context(), session.ID, peertls.SessionsURI, cursor, "reviewed evidence", replacementIncarnationUID); !errors.Is(err, protocol.ErrPrecondition) {
		t.Fatalf("stale retry recovered twice: %v", err)
	}

	assertRecoveredToolFailure(t, store, session.ID, call.CallID, "remote effects may have occurred")
	if result := intentResultProtoForDB(t, store, cellIntent, &intentrecord.CellResult{}); result.GetAbandoned() == nil {
		t.Fatalf("abandoned cell intent result=%v", result)
	}
	if toolResult := intentResultProtoForDB(t, store, toolIntent, &intentrecord.ToolResult{}); toolResult.GetAbandoned() == nil {
		t.Fatalf("abandoned tool intent result=%v", toolResult)
	}
	assertAbandonedExecutorIntent(t, store, executorIntent)
	var generation, epoch int
	var ownerToken sql.NullString
	var executorSession, executorShell sql.NullString
	if err := store.DB().QueryRowContext(t.Context(), `SELECT generation,code_session_epoch,owner::text,executor_session,executor_shell FROM sampler_conversation WHERE id=$1`,
		session.ConversationID).Scan(&generation, &epoch, &ownerToken, &executorSession, &executorShell); err != nil {
		t.Fatal(err)
	}
	if generation != owner.Generation+1 || epoch != 1 || ownerToken.Valid || executorSession.Valid || executorShell.Valid {
		t.Fatalf("recovery fence generation=%d epoch=%d owner=%v executor_session=%v executor_shell=%v",
			generation, epoch, ownerToken, executorSession, executorShell)
	}
	var cellStatus string
	if err := store.DB().QueryRowContext(t.Context(), `SELECT status FROM sampler_cell WHERE id=$1 AND conversation_id=$2`,
		cellID, session.ConversationID).Scan(&cellStatus); err != nil {
		t.Fatal(err)
	}
	if cellStatus != "abandoned" {
		t.Fatalf("cell status=%q", cellStatus)
	}
	var processStatus string
	if err := store.DB().QueryRowContext(t.Context(), `SELECT status FROM sampler_process WHERE id='fixture-old-process'`).Scan(&processStatus); err != nil {
		t.Fatal(err)
	}
	if processStatus != "abandoned" {
		t.Fatalf("process status=%q", processStatus)
	}
	events, err := store.Events(t.Context(), session.ID, cursor, 32)
	if err != nil {
		t.Fatal(err)
	}
	foundRecoveryEvidence := false
	for _, entry := range events {
		boundary := entry.GetEvent().GetBoundaryRecord()
		if boundary == nil || boundary.GetBoundary() != "recovery" || boundary.GetDirection() != "committed" {
			continue
		}
		var evidence map[string]any
		if err := json.Unmarshal(boundary.GetPayload(), &evidence); err != nil {
			t.Fatal(err)
		}
		if evidence["previous_incarnation_uid"] != previousIncarnationUID || evidence["replacement_incarnation_uid"] != replacementIncarnationUID {
			t.Fatalf("recovery incarnation evidence=%v", evidence)
		}
		foundRecoveryEvidence = true
	}
	if !foundRecoveryEvidence {
		t.Fatal("recovery emitted no incarnation evidence")
	}

	newOwner := claim(t, store, session)
	retained, err := store.Read(t.Context(), newOwner)
	if err != nil {
		t.Fatal(err)
	}
	transcript := testsupport.ResponsesItems(t, fullTranscript(t, store, retained))
	if len(transcript) != 3 || transcript[1].Type != responses.ItemCustomToolOutput || transcript[1].CallID != call.CallID || transcript[2].Role != "developer" {
		t.Fatalf("provider history was not completed with a matching aborted output: %#v", transcript)
	}
	active := testsupport.ResponsesItems(t, retained.Context())
	if len(active) != 3 || active[1].CallID != call.CallID || active[2].Role != "developer" {
		t.Fatalf("model context did not retain the aborted output: %#v", active)
	}
}

func assertRecoveredToolFailure(t *testing.T, store *Store, sessionID, callID, want string) {
	t.Helper()
	entries, err := store.Events(t.Context(), sessionID, 0, 256)
	if err != nil {
		t.Fatal(err)
	}
	count := 0
	for _, entry := range entries {
		event := entry.GetEvent()
		completed := event.GetItemCompleted()
		if completed.GetItemId() != callID || completed.GetTool() == nil {
			continue
		}
		count++
		tool := completed.GetTool()
		if tool.GetSucceeded() || !strings.Contains(tool.GetOutput(), want) || len(event.GetSourceSequences()) != 0 {
			t.Fatalf("unexpected recovered completion for %s: %v", callID, event)
		}
	}
	if count != 1 {
		t.Fatalf("got %d tool completions for %s, want one", count, callID)
	}
}

func TestAutomaticRecoveryPreservesKnownRejectedCellResult(t *testing.T) {
	store, session, owner := claimedSession(t)
	sampling, _, err := store.Begin(t.Context(), owner, IntentPayload{Kind: PendingIntentSampling}, nil, providerAttemptTestPolicyPointer())
	if err != nil {
		t.Fatal(err)
	}
	call := responses.Item{Type: responses.ItemFunctionCall, CallID: "invalid-cell", Name: "exec", Arguments: `{"cell_id":"native-session","terminate":true}`}
	toolCall := protocol.ToolInvocation{Encoding: protocol.ExecEncodingJSON, CallID: call.CallID, Name: call.Name, Input: call.Arguments}
	if err := store.Finish(t.Context(), owner, sampling, testsupport.ResponsesResult(), testsupport.NativeResponsesRecords(t, call), nil); err != nil {
		t.Fatal(err)
	}
	if err := store.RegisterProcess(t.Context(), owner, "other-process", false); err != nil {
		t.Fatal(err)
	}
	cellIntent, _, err := store.Begin(t.Context(), owner, IntentPayload{Kind: PendingIntentCell, Call: &toolCall}, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	const reason = "wait requires a known live cell_id"
	if err := store.Reject(t.Context(), owner, cellIntent, &protocol.KnownFailureError{Message: reason, Evidence: &intentrecord.Failure{Reason: reason, Dispatched: new(false)}}); err != nil {
		t.Fatal(err)
	}
	recovered, err := store.GetSession(t.Context(), session.ID, peertls.SessionsURI)
	if err != nil {
		t.Fatal(err)
	}
	if recovered.Blocked {
		t.Fatal("known rejected cell remained blocked")
	}
	if failure := intentResultProtoForDB(t, store, cellIntent, &intentrecord.CellResult{}).GetRejected().GetFailure(); failure.Dispatched == nil || *failure.Dispatched || failure.GetReason() != reason {
		t.Fatalf("known result changed: %v", failure)
	}
	newOwner := claim(t, store, session)
	conversation, err := store.Read(t.Context(), newOwner)
	if err != nil {
		t.Fatal(err)
	}
	items := testsupport.ResponsesItems(t, conversation.Transcript)
	if conversation.Pending != nil || len(items) != 3 || items[1].CallID != call.CallID {
		t.Fatalf("unsettled call: %+v", conversation)
	}
	output, err := json.Marshal(items[1].Output)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(output), reason) || !strings.Contains(string(output), "No runtime or executor operation was dispatched") {
		t.Fatalf("misleading output: %s", output)
	}
	assertRecoveredToolFailure(t, store, session.ID, call.CallID, reason)
	var status string
	if err := store.DB().QueryRowContext(t.Context(), `SELECT status FROM sampler_process WHERE id='other-process'`).Scan(&status); err != nil {
		t.Fatal(err)
	}
	if status != "abandoned" {
		t.Fatalf("other process status=%s", status)
	}
}

func TestAutomaticRecoverySupportsLostRuntimeWithoutPendingIntent(t *testing.T) {
	for _, kind := range []string{"cell", "process"} {
		t.Run(kind, func(t *testing.T) {
			store, session, owner := claimedSession(t)
			switch kind {
			case "cell":
				if err := store.CellResult(t.Context(), owner, "code-session:yielded-cell", "live"); err != nil {
					t.Fatal(err)
				}
			case "process":
				if err := store.RegisterProcess(t.Context(), owner, "unknown-process", false); err != nil {
					t.Fatal(err)
				}
			}
			if err := store.FailExecution(t.Context(), owner, session.ID, nil, errors.New("runtime lost")); err != nil {
				t.Fatal(err)
			}
			recovered, err := store.GetSession(t.Context(), session.ID, peertls.SessionsURI)
			if err != nil || recovered.Blocked {
				t.Fatalf("lost runtime: session=%v err=%v", recovered, err)
			}
			if kind == "process" {
				var status string
				if err := store.DB().QueryRowContext(t.Context(), `SELECT status FROM sampler_process WHERE id='unknown-process'`).Scan(&status); err != nil {
					t.Fatal(err)
				}
				if status != "abandoned" {
					t.Fatalf("remote process status=%q", status)
				}
			}
		})
	}
}

func TestStoreRecoverSessionAbandonsSoleUnresolvedSamplingIntent(t *testing.T) {
	store, session, owner := claimedSession(t)
	const commandID = "sample-then-recover"
	admitInput(t, store, session.ID, commandID, "Start")
	if _, err := store.NextCommand(t.Context(), owner, session.ID); err != nil {
		t.Fatal(err)
	}
	intentID, _, err := store.Begin(t.Context(), owner, IntentPayload{Kind: PendingIntentSampling}, nil, providerAttemptTestPolicyPointer())
	if err != nil {
		t.Fatal(err)
	}
	const partialItemID = "interrupted-sampling-item"
	if err := (&ResponseEvidence{Store: store, Owner: owner, IntentID: intentID, ProgressLease: time.Minute}).Record(t.Context(),
		providerTestFrame{Delta: "provider response prefix"}, true,
		&eventpb.Event{Observation: &eventpb.Event_ItemStarted{ItemStarted: &eventpb.ItemStarted{ItemId: partialItemID}}}); err != nil {
		t.Fatal(err)
	}
	var dispatchSequence int64
	if err := store.DB().QueryRowContext(t.Context(), `SELECT dispatch_sequence FROM sampler_intent WHERE id=$1`, intentID).Scan(&dispatchSequence); err != nil {
		t.Fatal(err)
	}
	activeCommand := commandID
	if err := store.FailExecution(t.Context(), owner, session.ID, &activeCommand, errors.New("provider stream interrupted")); err != nil {
		t.Fatal(err)
	}
	blocked, err := store.GetSession(t.Context(), session.ID, peertls.SessionsURI)
	if err != nil || !blocked.Blocked {
		t.Fatalf("sampling interruption blocked=%v err=%v", blocked.Blocked, err)
	}
	if _, err := store.RecoverSession(t.Context(), session.ID, peertls.SessionsURI, blocked.Cursor, "reviewed provider request", ""); !errors.Is(err, protocol.ErrPrecondition) {
		t.Fatalf("recovery ignored active owner: %v", err)
	}
	expireLease(t, store, session)
	if _, err := store.RecoverSession(t.Context(), session.ID, peertls.SessionsURI, blocked.Cursor-1, "reviewed provider request", ""); !errors.Is(err, protocol.ErrPrecondition) {
		t.Fatalf("stale cursor recovered sampling: %v", err)
	}
	competingOwner := claim(t, store, session)
	if _, err := store.RecoverSession(t.Context(), session.ID, peertls.SessionsURI, blocked.Cursor, "reviewed provider request", ""); !errors.Is(err, protocol.ErrPrecondition) {
		t.Fatalf("recovery raced through competing owner: %v", err)
	}
	if err := store.Release(t.Context(), competingOwner); err != nil {
		t.Fatal(err)
	}
	simulateReclaimedRows(t, store, session.ID, int(blocked.Cursor))
	recovered, err := store.RecoverSession(t.Context(), session.ID, peertls.SessionsURI, blocked.Cursor, "reviewed provider request", "")
	if err != nil {
		t.Fatal(err)
	}
	if recovered.Blocked || recovered.Cursor <= blocked.Cursor {
		t.Fatalf("recovery did not advance same Session: %+v", recovered)
	}
	if result := intentResultProtoForDB(t, store, intentID, &intentrecord.ProviderResult{}); result.GetAbandoned() == nil {
		t.Fatalf("sampling abandonment result=%v", result)
	}
	events, err := store.Events(t.Context(), session.ID, blocked.Cursor, 256)
	if err != nil {
		t.Fatal(err)
	}
	var reconciliation *eventpb.ConversationReconciled
	var reconciliationSources []uint64
	for _, entry := range events {
		if candidate := entry.GetEvent().GetConversationReconciled(); candidate != nil {
			reconciliation = candidate
			reconciliationSources = entry.GetEvent().GetSourceSequences()
		}
	}
	if reconciliation == nil || reconciliation.GetTurnId() != commandID || len(reconciliation.GetItems()) != 1 ||
		reconciliation.GetItems()[0].GetItemId() != partialItemID ||
		reconciliation.GetItems()[0].GetDisposition() != eventpb.RecoveryDisposition_RECOVERY_DISPOSITION_ABSENT ||
		!slices.Contains(reconciliationSources, uint64(dispatchSequence)) {
		t.Fatalf("interrupted sampling reconciliation=%+v, dispatch sequence=%d", reconciliation, dispatchSequence)
	}
	if got := postgres.Count(t, store.DB(), `SELECT count(*) FROM sampler_intent_source WHERE intent_id=$1`, intentID); got != 0 {
		t.Fatalf("interrupted sampling recovery retained source projection rows: %d", got)
	}
	if got := postgres.Count(t, store.DB(), `SELECT count(*) FROM sampler_intent_started_item WHERE intent_id=$1`, intentID); got != 0 {
		t.Fatalf("interrupted sampling recovery retained item projection rows: %d", got)
	}
	command, err := store.GetCommand(t.Context(), session.ID, commandID)
	if err != nil || command.Outcome != samplerpb.CommandOutcome_COMMAND_OUTCOME_UNKNOWN {
		t.Fatalf("original command outcome=%v err=%v", command.Outcome, err)
	}
	if err := store.Finish(t.Context(), owner, intentID, testsupport.ResponsesResult(), nil, nil); !errors.As(err, new(*LostOwnershipError)) {
		t.Fatalf("late provider completion wrote after recovery: %v", err)
	}
	newOwner := claim(t, store, session)
	conversation, err := store.Read(t.Context(), newOwner)
	if err != nil {
		t.Fatal(err)
	}
	if conversation.Pending != nil || conversation.Stopped {
		t.Fatalf("recovered conversation pending=%v stopped=%v", conversation.Pending, conversation.Stopped)
	}
	contextWire, err := json.Marshal(conversation.Context())
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(contextWire, []byte("provider may have completed or charged")) || !bytes.Contains(contextWire, []byte("stream prefix was not committed")) {
		t.Fatalf("provider loss notice missing from context: %s", contextWire)
	}
	if err := store.Release(t.Context(), newOwner); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Admit(t.Context(), session.ID, &commandpb.Command{
		CommandId: "continue-after-recovery",
		Operation: &commandpb.Command_SubmitInput{SubmitInput: &commandpb.SubmitInput{Text: "Continue"}},
	}, peertls.SessionsURI, nil); err != nil {
		t.Fatalf("same Session did not accept new input: %v", err)
	}
}

func TestStoreRecoverSessionRejectsSamplingWithOtherUnresolvedEffect(t *testing.T) {
	store, session, owner := claimedSession(t)
	if _, _, err := store.Begin(t.Context(), owner, IntentPayload{Kind: PendingIntentSampling}, nil, providerAttemptTestPolicyPointer()); err != nil {
		t.Fatal(err)
	}
	if _, err := store.RecordExecutorIntent(t.Context(), owner, fixtureProcessStart); err != nil {
		t.Fatal(err)
	}
	if err := store.FailExecution(t.Context(), owner, session.ID, nil, errors.New("unknown outcomes")); err != nil {
		t.Fatal(err)
	}
	blocked, err := store.GetSession(t.Context(), session.ID, peertls.SessionsURI)
	if err != nil {
		t.Fatal(err)
	}
	expireLease(t, store, session)
	if _, err := store.RecoverSession(t.Context(), session.ID, peertls.SessionsURI, blocked.Cursor, "provider and executor uncertain", ""); !errors.Is(err, protocol.ErrPrecondition) {
		t.Fatalf("mixed sampling and executor uncertainty recovered: %v", err)
	}
}

func TestStoreRecoverSessionRejectsSamplingPendingWithWrongIntentKind(t *testing.T) {
	store, session, owner := claimedSession(t)
	intentID, _, err := store.Begin(t.Context(), owner, IntentPayload{Kind: PendingIntentSampling}, nil, providerAttemptTestPolicyPointer())
	if err != nil {
		t.Fatal(err)
	}
	if err := store.FailExecution(t.Context(), owner, session.ID, nil, errors.New("unknown provider outcome")); err != nil {
		t.Fatal(err)
	}
	blocked, err := store.GetSession(t.Context(), session.ID, peertls.SessionsURI)
	if err != nil {
		t.Fatal(err)
	}
	// Keep the intent and step internally consistent, but leave the durable
	// pending marker pointing to an effect of the wrong kind.
	if _, err := store.DB().ExecContext(t.Context(), `WITH changed AS (
		UPDATE sampler_model_step SET kind='compaction' WHERE step_id=$1 RETURNING step_id
	) UPDATE sampler_intent SET effect_kind='compaction' FROM changed WHERE id=changed.step_id`, intentID); err != nil {
		t.Fatal(err)
	}
	expireLease(t, store, session)
	if _, err := store.RecoverSession(t.Context(), session.ID, peertls.SessionsURI, blocked.Cursor, "reviewed mismatched request", ""); !errors.Is(err, protocol.ErrPrecondition) {
		t.Fatalf("wrong sampling intent kind recovered: %v", err)
	}
}

func TestStoreRecoverSessionRejectsCompactionAndSetupBoundaries(t *testing.T) {
	for _, kind := range []string{"compaction", "setup"} {
		t.Run(kind, func(t *testing.T) {
			setup := ""
			if kind == "setup" {
				setup = "exit 1"
			}
			store := newTestStore(t)
			session := openSessionForStore(t, store, setup)
			owner := claim(t, store, session)
			if kind == "setup" {
				exitCode := 1
				if err := store.FinishSetup(t.Context(), owner, session.ID, &exitCode); err != nil {
					t.Fatal(err)
				}
			} else {
				conversation, err := store.Read(t.Context(), owner)
				if err != nil {
					t.Fatal(err)
				}
				if _, _, err := store.BeginCompaction(t.Context(), owner, IntentPayload{Kind: PendingIntentCompaction}, conversation.Context(), nil, providerAttemptTestPolicy()); err != nil {
					t.Fatal(err)
				}
				if err := store.FailExecution(t.Context(), owner, session.ID, nil, errors.New("unknown outcome")); err != nil {
					t.Fatal(err)
				}
			}
			blocked, err := store.GetSession(t.Context(), session.ID, peertls.SessionsURI)
			if err != nil {
				t.Fatal(err)
			}
			expireLease(t, store, session)
			if _, err := store.RecoverSession(t.Context(), session.ID, peertls.SessionsURI, blocked.Cursor, "not recoverable", ""); !errors.Is(err, protocol.ErrPrecondition) {
				t.Fatalf("unsupported %s boundary recovered: %v", kind, err)
			}
		})
	}
}

func TestHealthyCodeHostSkipsRetainedContext(t *testing.T) {
	for _, legacy := range []bool{false, true} {
		t.Run(fmt.Sprintf("legacy=%v", legacy), func(t *testing.T) {
			store, _, owner := claimedSession(t)
			ctx := t.Context()
			host := uuid.NewString()
			if err := store.StampCodeHostInstance(ctx, owner, host); err != nil {
				t.Fatal(err)
			}
			if err := store.AppendInput(ctx, owner, "retained input"); err != nil {
				t.Fatal(err)
			}
			if legacy {
				if _, err := store.DB().ExecContext(ctx, `UPDATE sampler_conversation SET transcript_control_proto='' WHERE id=$1`, owner.ConversationID); err != nil {
					t.Fatal(err)
				}
			}
			corruptTranscriptContent(t, store, owner)
			if changed, err := store.ReconcileCodeHostLoss(ctx, owner, host, protocol.ExecEncodingFreeform); err != nil || changed {
				t.Fatalf("healthy probe read transcript or changed state: changed=%v err=%v", changed, err)
			}
			changed, err := store.ReconcileCodeHostLoss(ctx, owner, uuid.NewString(), protocol.ExecEncodingFreeform)
			if legacy {
				if err == nil || changed {
					t.Fatalf("host loss accepted an unmarked unreadable transcript: changed=%v err=%v", changed, err)
				}
				return
			}
			if err != nil || !changed {
				t.Fatalf("host loss did not share the checkpointed prefix: changed=%v err=%v", changed, err)
			}
			if _, err := store.Read(ctx, owner); err == nil {
				t.Fatal("full read accepted damaged historical content after recovery")
			}
		})
	}
}

func TestRecoveryNoticesMatchAcrossSettledAndLegacyContexts(t *testing.T) {
	for _, api := range []protocol.APIStyle{protocol.APIStyleResponses, protocol.APIStyleChatCompletions, protocol.APIStyleAnthropicMessages} {
		for _, operation := range []string{"host loss", "execution failure"} {
			t.Run(string(api)+"/"+operation, func(t *testing.T) {
				store := newTestStore(t)
				legacy := recoverCompactedSession(t, store, api, operation, true)
				settled := recoverCompactedSession(t, store, api, operation, false)
				if !sameNativeContext(fullTranscript(t, store, legacy), fullTranscript(t, store, settled)) ||
					!sameNativeContext(legacy.Context(), settled.Context()) {
					t.Fatal("recovery changed the native notice or its placement")
				}
			})
		}
	}
}

func recoverCompactedSession(t *testing.T, store *Store, api protocol.APIStyle, operation string, legacy bool) *Conversation {
	t.Helper()
	ctx := t.Context()
	session, err := openStoreSession(t, store, &sessionconfig.Configuration{
		SessionId: uuid.NewString(), Spec: &sessionpb.SessionSpec{Cwd: "/fixture", Model: "fixture-model"},
	}, peertls.SessionsURI, api)
	if err != nil {
		t.Fatal(err)
	}
	owner := claim(t, store, session)
	if err := store.AppendInput(ctx, owner, "retained conversation"); err != nil {
		t.Fatal(err)
	}
	var baseline *Conversation
	err = store.transaction(ctx, "fixture.compacted_context", func(ctx context.Context, tx *sql.Tx) error {
		conversation, err := lockOwner(ctx, tx, owner)
		if err != nil {
			return err
		}
		active, err := newNativeContext(api)
		if err != nil {
			return err
		}
		if err := active.AppendUser([]protocol.ContentPart{{Type: "input_text", Text: "compacted conversation"}}, protocol.RecordOrigin{}); err != nil {
			return err
		}
		if messages, ok := active.(*anthropic.Context); ok {
			messages.PendingEffort = new("medium")
		}
		conversation.ActiveContext = active
		conversation.ContextTokens = new(42)
		objects := newContentDB(ctx, tx)
		if err := appendExecutionSnapshot(objects, conversation, active, &ExecutionState{}); err != nil {
			return err
		}
		if err := objects.Save(); err != nil {
			return err
		}
		if err := store.updateConversation(ctx, tx, conversation); err != nil {
			return err
		}
		baseline = conversation
		if !legacy {
			return nil
		}
		transcriptControl, err := marshalPresent(conversation.contextControl(conversation.Transcript))
		if err != nil {
			return err
		}
		activeControl, err := marshalPresent(conversation.contextControl(conversation.ActiveContext))
		if err != nil {
			return err
		}
		_, err = tx.ExecContext(ctx, `UPDATE sampler_conversation SET transcript_control_proto=$2,active_control_proto=$3 WHERE id=$1`,
			owner.ConversationID, transcriptControl, activeControl)
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := store.StampCodeHostInstance(ctx, owner, uuid.NewString()); err != nil {
		t.Fatal(err)
	}
	restoreCount := func() uint64 {
		var count uint64
		phaseMetric := metrics.Collect(t, integrationMetrics)["sampler_context_transaction_phase_seconds"]
		for _, point := range phaseMetric.Data.(metricdata.Histogram[float64]).DataPoints {
			phase, _ := point.Attributes.Value("phase")
			if phase.AsString() == "context_restore" {
				count += point.Count
			}
		}
		return count
	}
	before := restoreCount()
	if operation == "host loss" {
		if changed, err := store.ReconcileCodeHostLoss(ctx, owner, uuid.NewString(), protocol.ExecEncodingJSON); err != nil || !changed {
			t.Fatalf("host loss changed=%v err=%v", changed, err)
		}
	} else if err := store.FailExecution(ctx, owner, session.ID, nil, errors.New("fixture failure")); err != nil {
		t.Fatal(err)
	}
	if restored := restoreCount() > before; restored != legacy {
		t.Fatalf("restored retained contexts=%v with legacy controls=%v", restored, legacy)
	}
	if operation == "execution failure" {
		if _, err := store.CodeSessionEpoch(ctx, owner); !errors.As(err, new(*LostOwnershipError)) {
			t.Fatalf("failed execution left the previous owner live: %v", err)
		}
		owner = claim(t, store, session)
	}
	recovered, err := store.Read(ctx, owner)
	if err != nil {
		t.Fatal(err)
	}
	if recovered.ActiveContext == nil || recovered.ContextTokens == nil || *recovered.ContextTokens != 42 ||
		recovered.boundary.Count+recovered.Transcript.RecordCount() != baseline.Transcript.RecordCount()+1 ||
		recovered.Context().RecordCount() != baseline.Context().RecordCount()+1 {
		t.Fatalf("recovery did not append to both contexts or preserve token accounting: %+v", recovered)
	}
	if before, after := baseline.contextControl(baseline.Context()), recovered.contextControl(recovered.Context()); !proto.Equal(before, after) {
		t.Fatalf("active provider control changed from %v to %v", before, after)
	}
	return recovered
}

func corruptTranscriptContent(t *testing.T, store *Store, owner Owner) {
	t.Helper()
	if _, err := store.DB().ExecContext(t.Context(), `UPDATE sampler_content SET payload=$2 WHERE id=(
        SELECT c.content_id FROM sampler_context c JOIN sampler_conversation v ON v.transcript_context_id=c.id
        WHERE v.id=$1)`, owner.ConversationID, []byte("unreadable")); err != nil {
		t.Fatal(err)
	}
}

func TestStoreCodeHostLossNoticesOnceAndFencesPendingCalls(t *testing.T) {
	for _, api := range []protocol.APIStyle{protocol.APIStyleResponses, protocol.APIStyleAnthropicMessages} {
		t.Run(string(api), func(t *testing.T) {
			store := newTestStore(t)
			session, err := openStoreSession(t, store, &sessionconfig.Configuration{
				SessionId: uuid.NewString(), Spec: &sessionpb.SessionSpec{
					Cwd: "/fixture", Model: "fixture-model",
				},
			}, peertls.SessionsURI, api)
			if err != nil {
				t.Fatal(err)
			}
			owner := claim(t, store, session)
			previous, successor := uuid.NewString(), uuid.NewString()
			encoding := protocol.ExecEncodingFreeform
			if api == protocol.APIStyleAnthropicMessages {
				encoding = protocol.ExecEncodingJSON
			}
			if changed, err := store.ReconcileCodeHostLoss(t.Context(), owner, successor, encoding); err != nil || changed {
				t.Fatalf("first-ever host use emitted loss: changed=%v err=%v", changed, err)
			}
			if err := store.StampCodeHostInstance(t.Context(), owner, previous); err != nil {
				t.Fatal(err)
			}
			if changed, err := store.ReconcileCodeHostLoss(t.Context(), owner, previous, encoding); err != nil || changed {
				t.Fatalf("same-host use emitted loss: changed=%v err=%v", changed, err)
			}
			intentID, _, err := store.Begin(t.Context(), owner, IntentPayload{Kind: PendingIntentSampling}, nil, providerAttemptTestPolicyPointer())
			if err != nil {
				t.Fatal(err)
			}
			var records []json.RawMessage
			if api == protocol.APIStyleResponses {
				call := responses.Item{Type: responses.ItemCustomToolCall, CallID: "lost-host-call", Name: "exec", Input: "text(load('x'))", ID: "lost-host-item"}
				records = testsupport.NativeResponsesRecords(t, call)
			} else {
				records = []json.RawMessage{json.RawMessage(`{"id":"msg_lost_host","role":"assistant","content":[{"type":"tool_use","id":"lost-host-call","name":"exec","input":{"code":"text(load('x'))"}}],"stop_reason":"tool_use"}`)}
			}
			if err := store.Finish(t.Context(), owner, intentID, testsupport.ResponsesResult(), records, nil); err != nil {
				t.Fatal(err)
			}
			if err := store.Release(t.Context(), owner); err != nil {
				t.Fatal(err)
			}
			newOwner := claim(t, store, session)
			if err := store.StampCodeHostInstance(t.Context(), newOwner, successor); !errors.Is(err, codemode.ErrHostInstanceChanged) {
				t.Fatalf("new host overwrote unacknowledged state loss: %v", err)
			}
			changed, err := store.ReconcileCodeHostLoss(t.Context(), newOwner, successor, encoding)
			if err != nil || !changed {
				t.Fatalf("host loss not reconciled: changed=%v err=%v", changed, err)
			}
			conversation, err := store.Read(t.Context(), newOwner)
			if err != nil {
				t.Fatal(err)
			}
			if calls, err := conversation.Transcript.PendingCalls(); err != nil || len(calls) != 0 {
				t.Fatalf("unpaired pending tool call after loss: calls=%v err=%v", calls, err)
			}
			contextWire, err := json.Marshal(conversation.Context())
			if err != nil {
				t.Fatal(err)
			}
			if !bytes.Contains(contextWire, []byte("before this call was dispatched")) || !bytes.Contains(contextWire, []byte("store()/load() values has been lost")) {
				t.Fatalf("missing paired call failure or loss notice: %s", contextWire)
			}
			epoch, err := store.CodeSessionEpoch(t.Context(), newOwner)
			if err != nil || epoch != 1 {
				t.Fatalf("host loss epoch=%d err=%v", epoch, err)
			}
			if changed, err := store.ReconcileCodeHostLoss(t.Context(), newOwner, successor, encoding); err != nil || changed {
				t.Fatalf("host loss notice duplicated: changed=%v err=%v", changed, err)
			}
			assertRecoveredToolFailure(t, store, session.ID, "lost-host-call", "before this call was dispatched")
			if err := store.StampCodeHostInstance(t.Context(), newOwner, successor); err != nil {
				t.Fatal(err)
			}
		})
	}
}

// An uncertain native execution is recovered in the same transaction that fails the command.
func TestStoreFailedNativeExecutionAutomaticallyRecovers(t *testing.T) {
	store := newTestStore(t)
	session := openSessionForStore(t, store, "")
	owner := claim(t, store, session)
	for _, id := range []string{"uncertain-turn", "queued-after-recovery", "repeat-turn", "successful-turn", "ordinary-turn"} {
		admitInput(t, store, session.ID, id, id)
	}
	active, err := store.NextCommand(t.Context(), owner, session.ID)
	if err != nil || active == nil || active.ID != "uncertain-turn" {
		t.Fatalf("active command=%v err=%v", active, err)
	}
	sampling, _, err := store.Begin(t.Context(), owner, IntentPayload{Kind: PendingIntentSampling}, nil, providerAttemptTestPolicyPointer())
	if err != nil {
		t.Fatal(err)
	}
	call := responses.Item{Type: responses.ItemCustomToolCall, CallID: "uncertain-call", Name: "exec", Input: "text(1)", ID: "uncertain-item"}
	if err := store.Finish(t.Context(), owner, sampling, testsupport.ResponsesResult(), testsupport.NativeResponsesRecords(t, call), nil); err != nil {
		t.Fatal(err)
	}
	toolCall := protocol.ToolInvocation{Encoding: protocol.ExecEncodingFreeform, CallID: call.CallID, Name: call.Name, Input: call.Input}
	if _, _, err := store.Begin(t.Context(), owner, IntentPayload{Kind: PendingIntentCell, Call: &toolCall}, nil, nil); err != nil {
		t.Fatal(err)
	}
	actionID, err := store.RecordToolIntent(t.Context(), owner, &intentrecord.ToolRequest{ToolName: "send", ToolNamespace: new("fixture")})
	if err != nil {
		t.Fatal(err)
	}
	intentID, err := store.RecordExecutorIntent(t.Context(), owner, fixtureProcessStart)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.CellResult(t.Context(), owner, "fixture-cell", executionstate.CellLive); err != nil {
		t.Fatal(err)
	}
	if err := store.RegisterProcess(t.Context(), owner, "fixture-process", false); err != nil {
		t.Fatal(err)
	}
	commandID := active.ID
	failure := &protocol.UnknownEffectError{Reason: "native execution outcome is unknown"}
	rollback := errors.New("rollback fixture")
	err = store.transaction(t.Context(), "sampler.test_recovery_rollback", func(ctx context.Context, tx *sql.Tx) error {
		conversation, err := lockOwner(ctx, tx, owner)
		if err != nil {
			return err
		}
		active, err := lockSessionForConversation(ctx, tx, session.ID, conversation.ID)
		if err != nil {
			return err
		}
		if err := store.settleFailure(ctx, tx, conversation, active, &commandID, failure); err != nil {
			return err
		}
		return rollback
	})
	if !errors.Is(err, rollback) {
		t.Fatalf("recovery rollback: %v", err)
	}
	assertRecoveryStats(t, store, samplermetrics.RecoveryStats{})
	if err := store.FailExecution(t.Context(), owner, session.ID, &commandID, failure); err != nil {
		t.Fatal(err)
	}
	stats := samplermetrics.RecoveryStats{Recoveries: 1, AbandonedIntents: 3, AbandonedCells: 1, AbandonedProcesses: 1, WaitingSessions: 1}
	assertRecoveryStats(t, store, stats)
	waitSince := func() time.Time {
		t.Helper()
		var at time.Time
		if err := store.DB().QueryRowContext(t.Context(), `SELECT native_recovery_waiting_since FROM sampler_session WHERE id=$1`, session.ID).Scan(&at); err != nil {
			t.Fatal(err)
		}
		return at
	}
	firstRecovery := waitSince()
	assertRecoveredToolFailure(t, store, session.ID, call.CallID, "not replayed")
	assertAbandonedExecutorIntent(t, store, intentID)
	unblocked, err := store.GetSession(t.Context(), session.ID, peertls.SessionsURI)
	if err != nil || unblocked.Blocked || unblocked.BlockedReason != nil {
		t.Fatalf("automatic recovery left the Session blocked: %+v err=%v", unblocked, err)
	}
	newOwner := claim(t, store, session)
	epoch, err := store.CodeSessionEpoch(t.Context(), newOwner)
	if err != nil || epoch != 1 {
		t.Fatalf("fresh JavaScript epoch=%d err=%v", epoch, err)
	}
	work, err := store.LiveWork(t.Context(), newOwner)
	if err != nil || work != (LiveWork{}) {
		t.Fatalf("live work after settlement=%+v err=%v", work, err)
	}
	queued, err := store.GetCommand(t.Context(), session.ID, "queued-after-recovery")
	if err != nil || queued.Outcome != samplerpb.CommandOutcome_COMMAND_OUTCOME_ACCEPTED {
		t.Fatalf("queued command was not retained: command=%+v err=%v", queued, err)
	}
	command, err := store.NextCommand(t.Context(), newOwner, session.ID)
	if err != nil || command == nil || command.ID != "queued-after-recovery" {
		t.Fatalf("queued command after automatic recovery=%v err=%v", command, err)
	}
	conversation, err := store.Read(t.Context(), newOwner)
	if err != nil {
		t.Fatal(err)
	}
	contextWire, err := json.Marshal(conversation.Context())
	if err != nil {
		t.Fatal(err)
	}
	contextText := strings.ToLower(string(contextWire))
	if conversation.Pending != nil || !strings.Contains(contextText, actionID) || !strings.Contains(contextText, "idempotency key") || !bytes.Contains(contextWire, []byte("process/start")) ||
		!strings.Contains(contextText, "automatic recovery") || !strings.Contains(contextText, "not replayed") {
		t.Fatalf("continuation lacks the automatic recovery notice: pending=%v context=%s", conversation.Pending, contextWire)
	}
	if _, err := store.RecordExecutorIntent(t.Context(), owner, fixtureProcessStart); !errors.As(err, new(*LostOwnershipError)) {
		t.Fatalf("old owner was not fenced after automatic recovery: %v", err)
	}
	if err := store.FinishCommand(t.Context(), newOwner, session.ID, command.ID, TurnInterrupted); err != nil {
		t.Fatal(err)
	}
	assertRecoveryStats(t, store, stats)
	next, err := store.NextCommand(t.Context(), newOwner, session.ID)
	if err != nil || next == nil || next.ID != "repeat-turn" {
		t.Fatalf("next command=%v err=%v, want repeat-turn", next, err)
	}
	if _, err := store.RecordExecutorIntent(t.Context(), newOwner, fixtureProcessStart); err != nil {
		t.Fatal(err)
	}
	if err := store.FailExecution(t.Context(), newOwner, session.ID, &next.ID, failure); err != nil {
		t.Fatal(err)
	}
	stats.Recoveries++
	stats.AbandonedIntents++
	stats.RepeatedRecoveries++
	assertRecoveryStats(t, store, stats)
	if got := waitSince(); !got.Equal(firstRecovery) {
		t.Fatalf("a repeated recovery reset the wait started at %v to %v", firstRecovery, got)
	}
	newOwner = claim(t, store, session)
	for _, id := range []string{"successful-turn", "ordinary-turn"} {
		next, err := store.NextCommand(t.Context(), newOwner, session.ID)
		if err != nil || next == nil || next.ID != id {
			t.Fatalf("next command=%v err=%v, want %q", next, err, id)
		}
		for range 2 {
			if err := store.FinishCommand(t.Context(), newOwner, session.ID, id, TurnDone); err != nil {
				t.Fatal(err)
			}
		}
		stats.SuccessfulTurns = 1
		stats.WaitingSessions = 0
		assertRecoveryStats(t, store, stats)
	}
}

func assertRecoveryStats(t *testing.T, store *Store, want samplermetrics.RecoveryStats) {
	t.Helper()
	got, err := store.RecoveryStats(t.Context())
	age := got.OldestWaitingAgeSeconds
	got.OldestWaitingAgeSeconds = nil
	if err != nil || got != want {
		t.Fatalf("recovery stats=%+v err=%v, want %+v", got, err, want)
	}
	if (age != nil) != (want.WaitingSessions > want.WaitingUnknownAgeSessions) {
		t.Fatalf("oldest wait age is present = %v for %+v", age != nil, want)
	}
}

func TestRecoveryStatsReportOldestKnownWaitAndLegacyCount(t *testing.T) {
	store := newTestStore(t)
	legacy := openSessionForStore(t, store, "")
	newer := openSessionForStore(t, store, "")
	older := openSessionForStore(t, store, "")
	postgres.Exec(t, store.DB(), `UPDATE sampler_session SET awaiting_native_recovery_turn=true`)
	postgres.Exec(t, store.DB(), `UPDATE sampler_session SET native_recovery_waiting_since=NULL WHERE id=$1`, legacy.ID)
	assertRecoveryStats(t, store, samplermetrics.RecoveryStats{WaitingSessions: 3, WaitingUnknownAgeSessions: 1})
	postgres.Exec(t, store.DB(), `UPDATE sampler_session SET native_recovery_waiting_since=statement_timestamp() - interval '2 hours' WHERE id=$1`, older.ID)
	stats, err := store.RecoveryStats(t.Context())
	if err != nil || stats.OldestWaitingAgeSeconds == nil || *stats.OldestWaitingAgeSeconds < 7200 {
		t.Fatalf("oldest known wait = %v, want at least two hours: %v", stats.OldestWaitingAgeSeconds, err)
	}
	postgres.Exec(t, store.DB(), `UPDATE sampler_session SET awaiting_native_recovery_turn=false WHERE id IN ($1,$2)`, older.ID, newer.ID)
	assertRecoveryStats(t, store, samplermetrics.RecoveryStats{WaitingSessions: 1, WaitingUnknownAgeSessions: 1})
}

func TestExecutorSessionToResumeRequiresLiveProcess(t *testing.T) {
	store, _, owner := claimedSession(t)
	ctx := t.Context()
	if err := store.RegisterProcess(ctx, owner, "process", false); err != nil {
		t.Fatal(err)
	}
	if _, err := store.ExecutorSessionToResume(ctx, owner); !errors.As(err, new(*protocol.UnknownEffectError)) {
		t.Fatalf("live process without a binding: got %v, want unknown effect", err)
	}
	if err := store.SetExecutorSession(ctx, owner, "retained", nil); err != nil {
		t.Fatal(err)
	}
	if id, err := store.ExecutorSessionToResume(ctx, owner); err != nil || id != "retained" {
		t.Fatalf("starting process: session=%q err=%v", id, err)
	}
	if err := store.SetExecutorSession(ctx, owner, "replacement", nil); !errors.As(err, new(*protocol.UnknownEffectError)) {
		t.Fatalf("replacement with live process: got %v, want unknown effect", err)
	}
	if err := store.RetainProcessOutput(ctx, owner, "process", 1, []byte("output"), true, new(0)); err != nil {
		t.Fatal(err)
	}
	if id, err := store.ExecutorSessionToResume(ctx, owner); err != nil || id != "" {
		t.Fatalf("exited process with unread output: session=%q err=%v", id, err)
	}
}

func TestHostSetupRejectsExpiredLease(t *testing.T) {
	store, session, owner := claimedSession(t)
	ctx := t.Context()
	if err := store.SetExecutorSession(ctx, owner, "fixture-retained", nil); err != nil {
		t.Fatal(err)
	}
	expireLease(t, store, session)
	if id, found, err := store.ExecutorSession(ctx, owner); id != "" || found || !errors.As(err, new(*LostOwnershipError)) {
		t.Errorf("read executor session = %q, %v, %v, want lost ownership without a session", id, found, err)
	}
	if err := store.SetExecutorSession(ctx, owner, "fixture-replacement", nil); !errors.As(err, new(*LostOwnershipError)) {
		t.Errorf("set executor session: got %v, want lost ownership", err)
	}
	if err := store.BindInitialExecutorSession(ctx, owner, "fixture-environment", "fixture-incarnation", "fixture-retained", nil); !errors.As(err, new(*LostOwnershipError)) {
		t.Errorf("bind executor session: got %v, want lost ownership", err)
	}
	if _, err := store.ExecutorSessionToResume(ctx, owner); !errors.As(err, new(*LostOwnershipError)) {
		t.Errorf("executor session: got %v, want lost ownership", err)
	}
	if _, err := store.CodeSessionEpoch(ctx, owner); !errors.As(err, new(*LostOwnershipError)) {
		t.Errorf("code session epoch: got %v, want lost ownership", err)
	}
	if err := store.StampCodeHostInstance(ctx, owner, uuid.NewString()); !errors.As(err, new(*LostOwnershipError)) {
		t.Errorf("host stamp: got %v, want lost ownership", err)
	}
	if err := store.PreparedWorkspace(ctx, owner, session.ID); !errors.As(err, new(*LostOwnershipError)) {
		t.Errorf("prepared workspace: got %v, want lost ownership", err)
	}
}

func TestHostSetupUsesOnlyTheOwnedSession(t *testing.T) {
	store := newTestStore(t)
	ctx := t.Context()
	session := openSessionForStore(t, store, "exit 1")
	owner := claim(t, store, session)
	other := openSessionForStore(t, store, "exit 1")
	if err := store.PreparedWorkspace(ctx, owner, other.ID); !errors.Is(err, protocol.ErrMissing) {
		t.Fatalf("foreign Session workspace preparation: %v", err)
	}
	if started, err := store.StartSetup(ctx, owner, other.ID); started || !errors.Is(err, protocol.ErrMissing) {
		t.Fatalf("foreign Session setup started=%v err=%v", started, err)
	}
	if err := store.AppendInput(ctx, owner, "retained input"); err != nil {
		t.Fatal(err)
	}
	corruptTranscriptContent(t, store, owner)
	if err := store.PreparedWorkspace(ctx, owner, session.ID); err != nil {
		t.Fatal(err)
	}
	if started, err := store.StartSetup(ctx, owner, session.ID); err != nil || !started {
		t.Fatalf("own Session setup started=%v err=%v", started, err)
	}
	if err := store.SetupOutput(ctx, owner, session.ID, "stdout", []byte("setup output")); err != nil {
		t.Fatal(err)
	}
	if err := store.FinishSetup(ctx, owner, session.ID, new(1)); err != nil {
		t.Fatal(err)
	}
	got, err := store.GetSession(ctx, session.ID, "")
	if err != nil || !got.WorkspacePrepared || !got.Blocked || got.SetupState != sessionpb.SetupState_SETUP_STATE_FAILED {
		t.Fatalf("own Session after setup failure: %+v err=%v", got, err)
	}
	got, err = store.GetSession(ctx, other.ID, "")
	if err != nil || got.WorkspacePrepared || got.SetupStarted || got.Cursor != other.Cursor {
		t.Fatalf("foreign Session changed during setup: %+v err=%v", got, err)
	}
	events, err := store.Events(ctx, session.ID, session.Cursor, 8)
	if err != nil || len(events) != 4 ||
		events[0].GetEvent().GetExecutionProgress().GetPhase() != eventpb.ExecutionProgress_PHASE_PREPARED ||
		events[1].GetEvent().GetSetupStarted() == nil ||
		string(events[2].GetEvent().GetSetupOutput().GetStdout()) != "setup output" ||
		events[3].GetEvent().GetSetupFinished().GetExitCode() != 1 {
		t.Fatalf("unexpected setup events: %v err=%v", events, err)
	}
}

func TestExecutorRebindQueuesNoticeDuringFrozenCompaction(t *testing.T) {
	store, session, owner := claimedSession(t)
	ctx := t.Context()
	if err := store.BindInitialExecutorSession(ctx, owner, "fixture-environment-uid", "fixture-original", "fixture-retained", nil); err != nil {
		t.Fatal(err)
	}
	if err := store.PreparedWorkspace(ctx, owner, session.ID); err != nil {
		t.Fatal(err)
	}
	if err := store.AppendInput(ctx, owner, "first input"); err != nil {
		t.Fatal(err)
	}
	original, err := store.Read(ctx, owner)
	if err != nil {
		t.Fatal(err)
	}
	request := IntentPayload{Kind: PendingIntentCompaction}
	policy := providerAttemptTestPolicy()
	intentID, _, err := store.BeginCompaction(ctx, owner, request, original.Context(), nil, policy)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.FinishCompaction(ctx, owner, intentID, testsupport.ResponsesResult(), original.Context(), original.Context(), nil); err != nil {
		t.Fatal(err)
	}
	compacted, err := store.Read(ctx, owner)
	if err != nil {
		t.Fatal(err)
	}
	intentID, _, err = store.BeginCompaction(ctx, owner, request, compacted.Context(), nil, policy)
	if err != nil {
		t.Fatal(err)
	}
	// The active context no longer loads, so the rebind must queue its notice without reading it.
	if _, err := store.DB().ExecContext(ctx, `UPDATE sampler_content SET payload=$2 WHERE id=(
        SELECT c.content_id FROM sampler_context c JOIN sampler_conversation v ON v.active_context_id=c.id
        WHERE v.id=$1)`, owner.ConversationID, []byte("unreadable")); err != nil {
		t.Fatal(err)
	}
	if err := store.RebindExecutorIncarnationWithSession(ctx, owner, "fixture-environment-uid", "fixture-original", "fixture-replacement", "fixture-opened", nil); err != nil {
		t.Fatal(err)
	}
	var callID, notice, activeID, pendingID string
	err = store.DB().QueryRowContext(ctx, `SELECT n.call_id, n.text, c.active_context_id, c.pending_intent_id
		FROM sampler_conversation c JOIN sampler_notification n ON n.conversation_id=c.id WHERE c.id=$1`,
		owner.ConversationID).Scan(&callID, &notice, &activeID, &pendingID)
	if err != nil || callID != "" || !strings.Contains(notice, "fixture-replacement") || activeID != compacted.activeContextID || pendingID != intentID {
		t.Fatalf("rebind queue: call=%q notice=%q active context=%q pending=%q err=%v", callID, notice, activeID, pendingID, err)
	}
	if id, found, err := store.ExecutorSession(ctx, owner); err != nil || !found || id != "fixture-opened" {
		t.Fatalf("replacement executor session=%q found=%v err=%v", id, found, err)
	}
	rebound, err := store.GetSession(ctx, session.ID, "")
	if err != nil || rebound.WorkspacePrepared {
		t.Fatalf("workspace state after executor rebind=%+v err=%v", rebound, err)
	}
}

func TestStoreRecoveryPreservesLinkedCodeModeCall(t *testing.T) {
	for _, scenario := range []string{"handoff", "failed turn", "handoff with lost legacy host"} {
		t.Run(scenario, func(t *testing.T) {
			store, session, owner := claimedSession(t)
			ctx := t.Context()
			const cellID = "fixture-pool-recovery"
			if err := store.ScheduleCodeModeCell(ctx, owner, cellID, fixtureCodeModeOrigin(t, store, owner), codeModeFixtureStart(), []byte("[]")); err != nil {
				t.Fatal(err)
			}
			call := &codemodepb.CellEvent{Payload: &codemodepb.CellEvent_Call{Call: &codemodepb.Call{
				Request: &codemodepb.Call_InvokeTool{InvokeTool: &codemodepb.InvokeTool{
					Name: "fixture_pool_call", ArgumentsJson: []byte(`{}`),
				}},
			}}}
			payload, err := proto.Marshal(call)
			if err != nil {
				t.Fatal(err)
			}
			// Record the state that the worker and supervisor commit while the cell awaits a tool reply.
			postgres.Exec(t, store.DB(), `UPDATE code_mode_cell SET claimed_at=clock_timestamp(),
				supervisor_incarnation=gen_random_uuid(), lease_holder=gen_random_uuid(),
				lease_until=clock_timestamp()+interval '1 minute', last_event_seq=1 WHERE session_id=$1 AND cell_id=$2`, session.ID, cellID)
			postgres.Exec(t, store.DB(), `INSERT INTO code_mode_cell_event(session_id,cell_id,seq,kind,event_proto)
				VALUES ($1,$2,1,'call',$3)`, session.ID, cellID, payload)
			postgres.Exec(t, store.DB(), `INSERT INTO code_mode_value(session_id,key,value)
				VALUES ($1,'fixture-key','"fixture saved value"')`, session.ID)
			dispatch, err := store.PrepareCodeModeToolCall(ctx, owner, cellID, 1)
			if err != nil || !dispatch.Dispatch || dispatch.IntentID == "" {
				t.Fatalf("first dispatch = %+v, %v", dispatch, err)
			}
			var legacyIntent string
			if scenario == "handoff with lost legacy host" {
				if err := store.StampCodeHostInstance(ctx, owner, uuid.NewString()); err != nil {
					t.Fatal(err)
				}
				legacyIntent, err = store.RecordToolIntent(ctx, owner, &intentrecord.ToolRequest{ToolName: "fixture_legacy_call"})
				if err != nil {
					t.Fatal(err)
				}
			}
			if scenario == "failed turn" {
				if err := store.FailExecution(ctx, owner, session.ID, nil, errors.New("fixture turn failed")); err != nil {
					t.Fatal(err)
				}
			} else if err := store.Release(ctx, owner); err != nil {
				t.Fatal(err)
			}

			successor := claim(t, store, session)
			changed, err := store.ReconcileCodeHostLoss(ctx, successor, uuid.NewString(), protocol.ExecEncodingFreeform)
			if err != nil || changed != (legacyIntent != "") {
				t.Fatalf("host loss reconciliation = %v, %v; legacy intent = %q", changed, err, legacyIntent)
			}
			if err := store.CheckRecovery(ctx, successor); err != nil {
				t.Fatalf("linked call prevented successor from continuing: %v", err)
			}
			if n := postgres.Count(t, store.DB(), `SELECT count(*) FROM sampler_intent WHERE id=$1 AND result_proto IS NULL`, dispatch.IntentID); n != 1 {
				t.Fatalf("linked intent %s was settled by legacy recovery", dispatch.IntentID)
			}
			recovered, err := store.PrepareCodeModeToolCall(ctx, successor, cellID, 1)
			if err != nil || recovered.Dispatch || recovered.IntentID != dispatch.IntentID {
				t.Fatalf("successor recovered %+v, %v; want original intent %s without dispatch", recovered, err, dispatch.IntentID)
			}
			cell, err := store.ReadCodeModeCell(ctx, successor, cellID, 2)
			if err != nil || cell.Finished || cell.Collected || cell.Expired || len(cell.Events) != 1 || !proto.Equal(cell.Events[0].Event, call) {
				t.Fatalf("durable cell after recovery = %+v, %v", cell, err)
			}
			var saved string
			if err := store.DB().QueryRowContext(ctx, `SELECT value #>> '{}' FROM code_mode_value WHERE session_id=$1 AND key='fixture-key'`, session.ID).Scan(&saved); err != nil || saved != "fixture saved value" {
				t.Fatalf("saved value after recovery = %q, %v", saved, err)
			}
			conversation, err := store.Read(ctx, successor)
			if err != nil {
				t.Fatal(err)
			}
			wire, err := json.Marshal(conversation.Context())
			if err != nil {
				t.Fatal(err)
			}
			if got := bytes.Contains(wire, []byte("live-cell handles are unavailable")); got != (legacyIntent != "") {
				t.Fatalf("unexpected host loss notice: %s", wire)
			}
			if bytes.Contains(wire, []byte(dispatch.IntentID)) || bytes.Contains(wire, []byte("fixture_pool_call")) {
				t.Fatalf("pool call reported lost: %s", wire)
			}
			if legacyIntent != "" && !bytes.Contains(wire, []byte(legacyIntent)) {
				t.Fatalf("lost legacy intent was not reported: %s", wire)
			}
			if scenario == "handoff" {
				if epoch, err := store.CodeSessionEpoch(ctx, successor); err != nil || epoch != 0 {
					t.Fatalf("pool-only handoff reset the legacy epoch: %d, %v", epoch, err)
				}
			}
		})
	}
}

func TestStoreCodeHostLossAbandonsLiveProcessHandleWithRetainedEvidence(t *testing.T) {
	store, session, owner := claimedSession(t)
	if err := store.StampCodeHostInstance(t.Context(), owner, uuid.NewString()); err != nil {
		t.Fatal(err)
	}
	if err := store.RegisterModelProcess(t.Context(), owner, "lost-process", 77, false); err != nil {
		t.Fatal(err)
	}
	if err := store.ProcessResult(t.Context(), owner, "lost-process", nil, executionstate.ProcessRunning, nil, false); err != nil {
		t.Fatal(err)
	}
	if err := store.RetainProcessOutput(t.Context(), owner, "lost-process", 5, []byte("partial output"), false, nil); err != nil {
		t.Fatal(err)
	}
	if err := store.Release(t.Context(), owner); err != nil {
		t.Fatal(err)
	}
	successor := claim(t, store, session)
	if changed, err := store.ReconcileCodeHostLoss(t.Context(), successor, uuid.NewString(), protocol.ExecEncodingFreeform); err != nil || !changed {
		t.Fatalf("host loss with a live handle did not settle: changed=%v err=%v", changed, err)
	}
	process, err := store.Process(t.Context(), successor, "lost-process")
	if err != nil || process.Status != executionstate.ProcessAbandoned || process.AfterSequence == nil || *process.AfterSequence != 5 || string(process.BufferedOutput) != "partial output" {
		t.Fatalf("abandoned handle lost its evidence: %+v err=%v", process, err)
	}
	work, err := store.LiveWork(t.Context(), successor)
	if err != nil || work != (LiveWork{}) {
		t.Fatalf("live work after settlement=%+v err=%v", work, err)
	}
}

// A sampling request cut by the drain deadline leaves its intent pending under the old
// generation; the successor abandons the partial stream without committing output and samples
// again, which is not an external effect.
func TestStoreStaleGenerationSamplingIntentIsAbandonedForResampling(t *testing.T) {
	// "blocked": a failure around the request, such as a database stall, failed the turn on the
	// pending intent and blocked the Session; the host marker is NULL because no cell ever ran.
	for _, blocked := range []bool{false, true} {
		t.Run(fmt.Sprintf("blocked=%v", blocked), func(t *testing.T) {
			store, session, owner := claimedSession(t)
			admitInput(t, store, session.ID, "cut", "Start")
			if _, err := store.NextCommand(t.Context(), owner, session.ID); err != nil {
				t.Fatal(err)
			}
			intentID, _, err := store.Begin(t.Context(), owner, IntentPayload{Kind: PendingIntentSampling}, nil, providerAttemptTestPolicyPointer())
			if err != nil {
				t.Fatal(err)
			}
			if blocked {
				activeCommand := "cut"
				if err := store.FailExecution(t.Context(), owner, session.ID, &activeCommand, errors.New("provider stream interrupted")); err != nil {
					t.Fatal(err)
				}
			}
			if err := store.Release(t.Context(), owner); err != nil {
				t.Fatal(err)
			}
			instance := uuid.NewString()
			recoverable, err := store.RecoverableSessions(t.Context(), nil, 10, instance)
			if err != nil || !slices.Equal(recoverable, []string{session.ID}) {
				t.Fatalf("work scan selection: blocked=%v recoverable=%v err=%v", blocked, recoverable, err)
			}
			successor := claim(t, store, session)
			changed, err := store.ReconcileCodeHostLoss(t.Context(), successor, instance, protocol.ExecEncodingFreeform)
			if err != nil || !changed {
				t.Fatalf("stale pending sampling settlement: blocked=%v changed=%v err=%v", blocked, changed, err)
			}
			if got := postgres.Count(t, store.DB(), `SELECT count(*) FROM sampler_intent WHERE id=$1 AND request_proto IS NOT NULL`, intentID); got != 1 {
				t.Fatal("abandoned attempt lost its request")
			}
			if result := intentResultProtoForDB(t, store, intentID, &intentrecord.ProviderResult{}); result.GetAbandoned() == nil {
				t.Fatalf("abandoned sampling result=%v", result)
			}
			conversation, err := store.Read(t.Context(), successor)
			if err != nil {
				t.Fatal(err)
			}
			if conversation.Pending != nil {
				t.Fatalf("pending pointer survived settlement: %+v", conversation.Pending)
			}
			settled, err := store.GetSession(t.Context(), session.ID, peertls.SessionsURI)
			if err != nil || settled.Blocked {
				t.Fatalf("Session still blocked after settlement: blocked=%v err=%v", settled.Blocked, err)
			}
			// The failure settled the cut command as unknown; the unblocked Session takes new input.
			next := "cut"
			if blocked {
				next = "after-block"
				admitInput(t, store, session.ID, next, "Continue")
			}
			command, err := store.NextCommand(t.Context(), successor, session.ID)
			if err != nil {
				t.Fatal(err)
			}
			if command == nil || command.ID != next {
				t.Fatalf("successor cannot continue the Session: command=%+v, want %s", command, next)
			}
		})
	}
}

// A block that nothing outside the Sampler can still change settles at the next claim, even with
// no work left to select the Session; one that executor work or a failed setup keeps waits for its
// host to be lost or for operator recovery.
func TestStoreBlockSettlesAtNextClaimOnlyWithoutOutsideEffects(t *testing.T) {
	for _, tc := range []struct {
		name    string
		seed    func(*testing.T, *Store, *Session, Owner)
		settles bool
	}{
		{name: "no unresolved work", settles: true, seed: func(*testing.T, *Store, *Session, Owner) {}},
		{name: "live process", seed: func(t *testing.T, store *Store, _ *Session, owner Owner) {
			if err := store.RegisterProcess(t.Context(), owner, "fixture-live-process", false); err != nil {
				t.Fatal(err)
			}
		}},
		{name: "unresolved tool intent", seed: func(t *testing.T, store *Store, _ *Session, owner Owner) {
			if _, err := store.RecordToolIntent(t.Context(), owner, &intentrecord.ToolRequest{ToolName: "exec"}); err != nil {
				t.Fatal(err)
			}
		}},
		{name: "failed setup", seed: func(t *testing.T, store *Store, session *Session, _ Owner) {
			postgres.Exec(t, store.DB(), `UPDATE sampler_session SET setup_state=$2 WHERE id=$1`, session.ID, int32(sessionpb.SetupState_SETUP_STATE_FAILED))
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			store, session, owner := claimedSession(t)
			tc.seed(t, store, session, owner)
			seedLegacyBlock(t, store, session)
			if err := store.Release(t.Context(), owner); err != nil {
				t.Fatal(err)
			}
			instance := uuid.NewString()
			recoverable, err := store.RecoverableSessions(t.Context(), nil, 10, instance)
			if err != nil || slices.Contains(recoverable, session.ID) != tc.settles {
				t.Fatalf("work scan selected=%v, want %v (err=%v)", recoverable, tc.settles, err)
			}
			successor := claim(t, store, session)
			changed, err := store.ReconcileCodeHostLoss(t.Context(), successor, instance, protocol.ExecEncodingFreeform)
			if err != nil || changed != tc.settles {
				t.Fatalf("reconcile changed=%v err=%v, want changed=%v", changed, err, tc.settles)
			}
			got, err := store.GetSession(t.Context(), session.ID, peertls.SessionsURI)
			if err != nil || got.Blocked == tc.settles {
				t.Fatalf("blocked=%v err=%v, want blocked=%v", got.Blocked, err, !tc.settles)
			}
		})
	}
}

func TestStoreCodeHostLossAfterSettledCellWithoutLiveHandles(t *testing.T) {
	store, session, owner := claimedSession(t)
	if err := store.StampCodeHostInstance(t.Context(), owner, uuid.NewString()); err != nil {
		t.Fatal(err)
	}
	if err := store.CellResult(t.Context(), owner, "settled-cell", "completed"); err != nil {
		t.Fatal(err)
	}
	if err := store.Release(t.Context(), owner); err != nil {
		t.Fatal(err)
	}
	successor := claim(t, store, session)
	changed, err := store.ReconcileCodeHostLoss(t.Context(), successor, uuid.NewString(), protocol.ExecEncodingFreeform)
	if err != nil || !changed {
		t.Fatalf("settled-cell host loss lacked notice: changed=%v err=%v", changed, err)
	}
	conversation, err := store.Read(t.Context(), successor)
	if err != nil {
		t.Fatal(err)
	}
	wire, err := json.Marshal(conversation.Context())
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Contains(wire, []byte("store()/load() values has been lost")) {
		t.Fatalf("settled-cell host loss was silent: %s", wire)
	}
}

func TestStoreCodeHostLossLeavesUnrelatedPendingCallForDispatcher(t *testing.T) {
	store, session, owner := claimedSession(t)
	if err := store.transaction(t.Context(), "fixture.compacted_context", func(ctx context.Context, tx *sql.Tx) error {
		conversation, err := lockOwner(ctx, tx, owner)
		if err != nil {
			return err
		}
		conversation.ActiveContext = conversation.Transcript.Clone()
		if err := conversation.ActiveContext.AppendUser([]protocol.ContentPart{{Type: "input_text", Text: "compacted context"}}, protocol.RecordOrigin{}); err != nil {
			return err
		}
		return store.updateConversation(ctx, tx, conversation)
	}); err != nil {
		t.Fatal(err)
	}
	if err := store.StampCodeHostInstance(t.Context(), owner, uuid.NewString()); err != nil {
		t.Fatal(err)
	}
	intentID, _, err := store.Begin(t.Context(), owner, IntentPayload{Kind: PendingIntentSampling}, nil, providerAttemptTestPolicyPointer())
	if err != nil {
		t.Fatal(err)
	}
	call := responses.Item{Type: responses.ItemCustomToolCall, CallID: "unrelated-call", Name: "pure", Input: "{}", ID: "unrelated-item"}
	if err := store.Finish(t.Context(), owner, intentID, testsupport.ResponsesResult(), testsupport.NativeResponsesRecords(t, call), nil); err != nil {
		t.Fatal(err)
	}
	before, err := store.Read(t.Context(), owner)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Release(t.Context(), owner); err != nil {
		t.Fatal(err)
	}
	successor := claim(t, store, session)
	instance := uuid.NewString()
	if changed, err := store.ReconcileCodeHostLoss(t.Context(), successor, instance, protocol.ExecEncodingFreeform); err != nil || changed {
		t.Fatalf("unrelated pending call was auto-settled: changed=%v err=%v", changed, err)
	}
	if _, err := store.DB().ExecContext(t.Context(), `UPDATE sampler_session SET blocked=TRUE,blocked_reason='fixture block' WHERE id=$1`, session.ID); err != nil {
		t.Fatal(err)
	}
	if changed, err := store.ReconcileCodeHostLoss(t.Context(), successor, instance, protocol.ExecEncodingFreeform); err != nil || !changed {
		t.Fatalf("host loss did not clear the block while deferring the notice: changed=%v err=%v", changed, err)
	}
	conversation, err := store.Read(t.Context(), successor)
	if err != nil {
		t.Fatal(err)
	}
	if conversation.ActiveContext == nil || conversation.activeContextID != before.activeContextID {
		t.Fatal("unblocking with a deferred notice changed the compacted context")
	}
	calls, err := conversation.Transcript.PendingCalls()
	if err != nil || len(calls) != 1 || calls[0].CallID != call.CallID {
		t.Fatalf("unrelated call changed: calls=%v err=%v", calls, err)
	}
	// The normal dispatcher can settle this call independently. The notice follows
	// after pairing, before any subsequent sampling step.
	notDispatched := false
	toolIntent, _, err := store.Begin(t.Context(), successor, IntentPayload{Kind: PendingIntentCell, Call: &calls[0], Dispatched: &notDispatched}, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	toolResult := ToolResult{Success: new(false), Output: []protocol.ContentPart{{Type: "input_text", Text: "unsupported"}}}
	if err := store.FinishTool(t.Context(), successor, toolIntent, calls[0], toolResult); err != nil {
		t.Fatal(err)
	}
	if changed, err := store.ReconcileCodeHostLoss(t.Context(), successor, instance, protocol.ExecEncodingFreeform); err != nil || !changed {
		t.Fatalf("loss notice did not follow unrelated call: changed=%v err=%v", changed, err)
	}
}

func TestStoreLargeEvidenceIsFragmentedAndReconstructed(t *testing.T) {
	store, session, owner := claimedSession(t)
	before, err := store.GetSession(t.Context(), session.ID, "")
	if err != nil {
		t.Fatal(err)
	}
	payload := map[string]any{"type": "diagnostic", "body": strings.Repeat("界", BoundaryBytes/3+1)}
	if err := store.ProtocolEvent(t.Context(), owner, "operation-large", eventpb.ExecutionProgress_KIND_EXECUTOR,
		eventpb.ExecutionProgress_PHASE_NOTIFICATION, payload); err != nil {
		t.Fatal(err)
	}
	entries, err := store.Events(t.Context(), session.ID, before.Cursor, 8)
	if err != nil {
		t.Fatal(err)
	}
	var fragments []*eventpb.BoundaryRecord
	for _, entry := range entries {
		if boundary := entry.GetEvent().GetBoundaryRecord(); boundary != nil {
			fragments = append(fragments, boundary)
		}
	}
	if len(fragments) < 2 {
		t.Fatalf("large payload was not fragmented: %d records", len(fragments))
	}
	for index, fragment := range fragments {
		if fragment.GetRecordId() != fragments[0].GetRecordId() || int(fragment.GetFragmentIndex()) != index || int(fragment.GetFragmentCount()) != len(fragments) {
			t.Fatalf("fragment %d metadata=%v", index, fragment)
		}
	}
	reconstructed := bytes.Join(func() [][]byte {
		parts := make([][]byte, len(fragments))
		for i, fragment := range fragments {
			parts[i] = fragment.GetPayload()
		}
		return parts
	}(), nil)
	want, err := json.Marshal(payload)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(reconstructed, want) {
		t.Fatalf("reconstructed boundary has %d bytes, expected %d", len(reconstructed), len(want))
	}
}

func TestStoreEmptyProcessOutputRemainsNonNull(t *testing.T) {
	store, _, owner := claimedSession(t)
	if err := store.RegisterProcess(t.Context(), owner, "empty-output", false); err != nil {
		t.Fatal(err)
	}
	if err := store.RetainProcessOutput(t.Context(), owner, "empty-output", 1, nil, false, nil); err != nil {
		t.Fatal(err)
	}
	if err := store.ProcessResult(t.Context(), owner, "empty-output", nil, executionstate.ProcessRunning, nil, false); err != nil {
		t.Fatal(err)
	}
	if err := store.AbandonProcess(t.Context(), owner, "empty-output", nil, outputbuffer.New(outputbuffer.MaxBytes), executorintent.Outcome_OUTCOME_UNKNOWN, ""); err != nil {
		t.Fatal(err)
	}
	var length int
	if err := store.DB().QueryRowContext(t.Context(), `SELECT octet_length(buffered_output) FROM sampler_process WHERE id=$1`, "empty-output").Scan(&length); err != nil {
		t.Fatal(err)
	}
	if length != 0 {
		t.Fatalf("empty output has %d bytes", length)
	}
}

func TestExecutionStateReadsOnlyProcessMetadataAndKeepsUnreadExitHandles(t *testing.T) {
	store, _, owner := claimedSession(t)
	for _, process := range []struct {
		id        string
		sessionID int
		exited    bool
		exitCode  *int
	}{
		{id: "metadata-running", sessionID: 41},
		{id: "metadata-exited-unread", sessionID: 42, exited: true, exitCode: new(7)},
	} {
		if err := store.RegisterModelProcess(t.Context(), owner, process.id, process.sessionID, true); err != nil {
			t.Fatal(err)
		}
		if err := store.ProcessResult(t.Context(), owner, process.id, nil, executionstate.ProcessRunning, nil, false); err != nil {
			t.Fatal(err)
		}
		if err := store.RetainProcessOutput(t.Context(), owner, process.id, 9, bytes.Repeat([]byte("retained-output"), 256), process.exited, process.exitCode); err != nil {
			t.Fatal(err)
		}
	}

	state, err := store.ExecutionState(t.Context(), owner)
	if err != nil {
		t.Fatal(err)
	}
	if len(state.Processes) != 2 {
		t.Fatalf("execution state processes=%+v, want running and exited-unread handles", state.Processes)
	}
	byID := make(map[string]ExecutionProcess, len(state.Processes))
	for _, process := range state.Processes {
		byID[process.ID] = process
	}
	running := byID["metadata-running"]
	if running.Status != executionstate.ProcessRunning || running.ModelSessionID == nil || *running.ModelSessionID != 41 || !running.TTY {
		t.Fatalf("running process metadata=%+v", running)
	}
	exited := byID["metadata-exited-unread"]
	if exited.Status != executionstate.ProcessExitedUnread || exited.ModelSessionID == nil || *exited.ModelSessionID != 42 ||
		exited.ExitCode == nil || *exited.ExitCode != 7 || !exited.TTY {
		t.Fatalf("exited-unread process metadata=%+v", exited)
	}
	var outputBytes int
	if err := store.DB().QueryRowContext(t.Context(), `SELECT octet_length(buffered_output) FROM sampler_process WHERE id='metadata-exited-unread'`).Scan(&outputBytes); err != nil {
		t.Fatal(err)
	}
	if outputBytes == 0 {
		t.Fatal("test fixture did not retain unread process output")
	}
}

func TestStoreUnreadProcessOutputKeepsHeadAndTail(t *testing.T) {
	store, _, owner := claimedSession(t)
	if err := store.RegisterProcess(t.Context(), owner, "process-output", false); err != nil {
		t.Fatal(err)
	}
	head := bytes.Repeat([]byte("h"), outputbuffer.MaxBytes)
	if err := store.RetainProcessOutput(t.Context(), owner, "process-output", 7, head, false, nil); err != nil {
		t.Fatal(err)
	}
	if err := store.RetainProcessOutput(t.Context(), owner, "process-output", 8, []byte("tail"), false, nil); err != nil {
		t.Fatal(err)
	}
	process, err := store.Process(t.Context(), owner, "process-output")
	if err != nil {
		t.Fatal(err)
	}
	if process.AfterSequence == nil || *process.AfterSequence != 8 || len(process.BufferedOutput) != outputbuffer.MaxBytes ||
		process.OmittedBytes != 4 || !bytes.HasSuffix(process.BufferedOutput, []byte("tail")) || process.BufferedOutput[0] != 'h' {
		t.Fatalf("unread output: cursor=%v bytes=%d omitted=%d", process.AfterSequence, len(process.BufferedOutput), process.OmittedBytes)
	}
}

func TestStoreAbandonedProcessPreservesEvidenceAndLeavesScheduler(t *testing.T) {
	store, _, owner := claimedSession(t)
	if err := store.RegisterModelProcess(t.Context(), owner, "1234-unknown", 1234, false); err != nil {
		t.Fatal(err)
	}
	if err := store.RetainProcessOutput(t.Context(), owner, "1234-unknown", 9, []byte("observed output"), true, new(17)); err != nil {
		t.Fatal(err)
	}
	if err := store.AbandonProcess(t.Context(), owner, "1234-unknown", nil, nil, executorintent.Outcome_OUTCOME_UNKNOWN, "retained-executor"); err != nil {
		t.Fatal(err)
	}
	process, err := store.ProcessByModelSession(t.Context(), owner, 1234)
	if err != nil {
		t.Fatal(err)
	}
	if process.Status != "abandoned" || process.AfterSequence == nil || *process.AfterSequence != 9 ||
		process.ExitCode == nil || *process.ExitCode != 17 || string(process.BufferedOutput) != "observed output" {
		t.Fatalf("abandoned evidence: %+v", process)
	}
	state, err := store.ExecutionState(t.Context(), owner)
	if err != nil {
		t.Fatal(err)
	}
	if len(state.Processes) != 0 {
		t.Fatalf("abandoned process remains in scheduler: %+v", state.Processes)
	}
}

func TestStoreReleasesModelSessionNumberOnExit(t *testing.T) {
	store, _, owner := claimedSession(t)
	if err := store.RegisterModelProcess(t.Context(), owner, "1234-first", 1234, false); err != nil {
		t.Fatal(err)
	}
	if err := store.RegisterModelProcess(t.Context(), owner, "1234-second", 1234, false); !errors.Is(err, ErrConflict) {
		t.Fatalf("a live session number was reissued: %v", err)
	}
	process, err := store.ProcessByModelSession(t.Context(), owner, 1234)
	if err != nil || process.ID != "1234-first" {
		t.Fatalf("session 1234 resolved to %+v err=%v", process, err)
	}
	if err := store.ProcessResult(t.Context(), owner, "1234-first", nil, "exited", new(0), true); err != nil {
		t.Fatal(err)
	}
	if _, err := store.ProcessByModelSession(t.Context(), owner, 1234); !errors.Is(err, protocol.ErrMissing) {
		t.Fatalf("exited session still resolves: %v", err)
	}
	if err := store.RegisterModelProcess(t.Context(), owner, "1234-second", 1234, false); err != nil {
		t.Fatalf("released session number was not reusable: %v", err)
	}
}

func TestCompletedCompactionReleasesCommandBeforeNextInput(t *testing.T) {
	store, session, owner := claimedSession(t)
	if _, err := store.Admit(t.Context(), session.ID, &commandpb.Command{CommandId: "compact", Operation: &commandpb.Command_Compact{Compact: &commandpb.Compact{}}}, peertls.SessionsURI, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := store.NextCommand(t.Context(), owner, session.ID); err != nil {
		t.Fatal(err)
	}
	conversation, err := store.Read(t.Context(), owner)
	if err != nil {
		t.Fatal(err)
	}
	intent, _, err := store.BeginCompaction(t.Context(), owner, IntentPayload{Kind: PendingIntentCompaction}, conversation.Context(), nil, providerAttemptTestPolicy())
	if err != nil {
		t.Fatal(err)
	}
	replacement := responseContextForTest(t, []responses.Item{{Type: responses.ItemCompaction, EncryptedContent: "test-opaque"}})
	if err := store.FinishCompaction(t.Context(), owner, intent, testsupport.ResponsesResult(), conversation.Context(), replacement, nil); err != nil {
		t.Fatal(err)
	}
	// No FinishCommand call: the context and command outcome must commit together.
	if err := store.Release(t.Context(), owner); err != nil {
		t.Fatal(err)
	}
	owner = claim(t, store, session)
	admitInput(t, store, session.ID, "after", "Continue")
	command, err := store.NextCommand(t.Context(), owner, session.ID)
	if err != nil || command == nil || command.ID != "after" {
		t.Fatalf("next command=%+v err=%v", command, err)
	}
	// A late completion for the compact command must leave the new input active.
	if err := store.FinishCommand(t.Context(), owner, session.ID, "compact", TurnCompact); err != nil {
		t.Fatal(err)
	}
	if err := store.FinishCommand(t.Context(), owner, session.ID, "missing", TurnCompact); !errors.Is(err, protocol.ErrMissing) {
		t.Fatalf("unknown command completion: %v", err)
	}
	active, err := store.GetSession(t.Context(), session.ID, "")
	if err != nil || active.ActiveCommand == nil || *active.ActiveCommand != "after" {
		t.Fatalf("late completion displaced the active input: session=%+v err=%v", active, err)
	}
}

func TestStoreInterruptIsFencedToItsTurnAndSettledAtomically(t *testing.T) {
	store, session, owner := claimedSession(t)
	admitInput(t, store, session.ID, "turn-1", "hello")
	command, err := store.NextCommand(t.Context(), owner, session.ID)
	if err != nil || command.ID != "turn-1" {
		t.Fatalf("turn command=%v err=%v", command, err)
	}
	interrupt := &commandpb.Command{CommandId: "interrupt-1", Operation: &commandpb.Command_InterruptTurn{InterruptTurn: &commandpb.InterruptTurn{TurnId: "turn-1"}}}
	if _, err := store.Admit(t.Context(), session.ID, interrupt, peertls.SessionsURI, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := store.NextCommand(t.Context(), owner, session.ID); err != nil {
		t.Fatal(err)
	}
	requests, err := store.PendingInterrupts(t.Context(), owner)
	if err != nil || len(requests) != 1 {
		t.Fatalf("pending interrupts=%v err=%v", requests, err)
	}
	if err := store.FinishCommand(t.Context(), owner, session.ID, "turn-1", "done"); err != nil {
		t.Fatal(err)
	}
	var wire []byte
	if err := store.DB().QueryRowContext(t.Context(), `SELECT result_proto FROM sampler_interrupt WHERE id=$1`, requests[0]).Scan(&wire); err != nil {
		t.Fatal(err)
	}
	result := &intentrecord.TurnInterruptResult{}
	if err := proto.Unmarshal(wire, result); err != nil || result.GetTargetTurnEnded() != intentrecord.TurnResult_TURN_RESULT_DONE {
		t.Fatalf("unexpected stored late interrupt: %v err=%v", result, err)
	}
	response, err := store.GetCommand(t.Context(), session.ID, "interrupt-1")
	if err != nil {
		t.Fatal(err)
	}
	if response.Outcome != samplerpb.CommandOutcome_COMMAND_OUTCOME_APPLIED {
		t.Fatalf("interrupt outcome=%v", response.Outcome)
	}
	if pending, err := store.PendingInterrupts(t.Context(), owner); err != nil || len(pending) != 0 {
		t.Fatalf("turn completion left interrupt pending: %v err=%v", pending, err)
	}
	entries, err := store.Events(t.Context(), session.ID, 0, 32)
	if err != nil {
		t.Fatal(err)
	}
	var completed bool
	for _, entry := range entries {
		if turn := entry.GetEvent().GetTurnCompleted(); turn != nil && turn.GetTurnId() == "turn-1" && turn.GetStatus() == eventpb.TurnStatus_TURN_STATUS_COMPLETED {
			completed = true
		}
	}
	if !completed {
		t.Fatal("turn completion event was not committed with interrupt settlement")
	}
}

func TestAcknowledgeCompletedInterruptDoesNotLeaveStalePendingIntent(t *testing.T) {
	store, _, owner := claimedSession(t)
	requestID, err := store.RequestInterrupt(t.Context(), owner.ConversationID, owner.Generation)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.AcknowledgeInterrupt(t.Context(), owner, []string{requestID}, &intentrecord.InterruptResult{CleanupComplete: true}); err != nil {
		t.Fatal(err)
	}
	conversation, err := store.Read(t.Context(), owner)
	if err != nil {
		t.Fatal(err)
	}
	if conversation.Pending != nil {
		t.Fatalf("completed interrupt left a stale pending intent: %v", conversation.Pending)
	}
	if pending, err := store.PendingInterrupts(t.Context(), owner); err != nil || len(pending) != 0 {
		t.Fatalf("completed interrupt remained pending: %v err=%v", pending, err)
	}
}

func TestAcknowledgeIncompleteInterruptPersistsBlockingIntent(t *testing.T) {
	store, _, owner := claimedSession(t)
	requestID, err := store.RequestInterrupt(t.Context(), owner.ConversationID, owner.Generation)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.AcknowledgeInterrupt(t.Context(), owner, []string{requestID}, &intentrecord.InterruptResult{}); err != nil {
		t.Fatal(err)
	}
	conversation, err := store.Read(t.Context(), owner)
	if err != nil {
		t.Fatal(err)
	}
	if conversation.Pending == nil || conversation.Pending.Kind != PendingIntentInterrupt {
		t.Fatalf("incomplete interrupt did not persist a blocking intent: %v", conversation.Pending)
	}
	var wire []byte
	if err := store.DB().QueryRowContext(t.Context(), `SELECT request_proto FROM sampler_intent WHERE id=$1`, conversation.Pending.ID).Scan(&wire); err != nil {
		t.Fatal(err)
	}
	request := &intentrecord.InterruptRequest{}
	if err := proto.Unmarshal(wire, request); err != nil || !slices.Equal(request.InterruptIds, []string{requestID}) {
		t.Fatalf("interrupt intent request = %v err=%v, want %s", request, err, requestID)
	}
	if _, _, err := store.Begin(t.Context(), owner, IntentPayload{Kind: PendingIntentSampling}, nil, providerAttemptTestPolicyPointer()); !errors.As(err, new(*protocol.UnknownEffectError)) {
		t.Fatalf("incomplete interrupt allowed a new effect: %v", err)
	}
}

func TestLateInterruptIsSettledWithItsTurn(t *testing.T) {
	for _, takeover := range []bool{false, true} {
		for _, failure := range []bool{false, true} {
			t.Run(fmt.Sprintf("takeover_%t/failure_%t", takeover, failure), func(t *testing.T) {
				store, session, owner := claimedSession(t)
				for _, commandID := range []string{"first", "second"} {
					admitInput(t, store, session.ID, commandID, commandID)
				}
				command, err := store.NextCommand(t.Context(), owner, session.ID)
				if err != nil || command == nil || command.ID != "first" {
					t.Fatalf("first command=%v err=%v", command, err)
				}
				for _, commandID := range []string{"interrupt-one", "interrupt-two"} {
					_, err := store.Admit(t.Context(), session.ID, &commandpb.Command{
						CommandId: commandID,
						Operation: &commandpb.Command_InterruptTurn{InterruptTurn: &commandpb.InterruptTurn{TurnId: "first"}},
					}, peertls.SessionsURI, nil)
					if err != nil {
						t.Fatal(err)
					}
				}
				if takeover {
					if _, err := store.DB().ExecContext(t.Context(), `UPDATE sampler_conversation SET lease_until=clock_timestamp()-interval '5 minutes' WHERE id=$1`, session.ConversationID); err != nil {
						t.Fatal(err)
					}
					owner = claim(t, store, session)
					command, err = store.NextCommand(t.Context(), owner, session.ID)
					if err != nil || command == nil || command.ID != "first" {
						t.Fatalf("recovered command=%v err=%v", command, err)
					}
				}
				pending, err := store.PendingInterrupts(t.Context(), owner)
				if err != nil || len(pending) == 0 {
					t.Fatalf("active turn lost its interrupt request: %v err=%v", pending, err)
				}
				if failure {
					commandID := "first"
					err = store.FailExecution(t.Context(), owner, session.ID, &commandID, &protocol.KnownFailureError{Message: "rejected before dispatch", Evidence: &intentrecord.Failure{Reason: "rejected before dispatch"}})
				} else {
					err = store.FinishCommand(t.Context(), owner, session.ID, "first", "done")
				}
				if err != nil {
					t.Fatal(err)
				}
				command, err = store.NextCommand(t.Context(), owner, session.ID)
				if err != nil || command == nil || command.ID != "second" {
					t.Fatalf("queued command after turn settlement=%v err=%v", command, err)
				}
				if pending, err := store.PendingInterrupts(t.Context(), owner); err != nil || len(pending) != 0 {
					t.Fatalf("turn settlement left current-generation interrupts pending: %v err=%v", pending, err)
				}
				var unresolved int
				if err := store.DB().QueryRowContext(t.Context(), `SELECT count(*) FROM sampler_interrupt WHERE conversation_id=$1 AND result_proto IS NULL`, session.ConversationID).Scan(&unresolved); err != nil || unresolved != 0 {
					t.Fatalf("turn settlement left interrupt rows unresolved: count=%d err=%v", unresolved, err)
				}
				for _, commandID := range []string{"interrupt-one", "interrupt-two"} {
					response, err := store.GetCommand(t.Context(), session.ID, commandID)
					if err != nil || response.Outcome != samplerpb.CommandOutcome_COMMAND_OUTCOME_APPLIED {
						t.Fatalf("interrupt command %q outcome=%v err=%v", commandID, response.Outcome, err)
					}
				}
				_, err = store.Admit(t.Context(), session.ID, &commandpb.Command{
					CommandId: "too-late",
					Operation: &commandpb.Command_InterruptTurn{InterruptTurn: &commandpb.InterruptTurn{TurnId: "first"}},
				}, peertls.SessionsURI, nil)
				if !errors.Is(err, protocol.ErrPrecondition) {
					t.Fatalf("ended turn accepted an interrupt: %v", err)
				}
			})
		}
	}
}

func TestKnownRejectionPreservesOtherEffectUncertainty(t *testing.T) {
	for _, uncertainty := range []string{"nested", "cell", "process"} {
		t.Run(uncertainty, func(t *testing.T) {
			store, session, owner := claimedSession(t)
			admitInput(t, store, session.ID, "first", "Start")
			if _, err := store.NextCommand(t.Context(), owner, session.ID); err != nil {
				t.Fatal(err)
			}
			switch uncertainty {
			case "nested":
				if _, err := store.RecordToolIntent(t.Context(), owner, &intentrecord.ToolRequest{ToolName: "exec_command"}); err != nil {
					t.Fatal(err)
				}
			case "cell":
				if err := store.CellResult(t.Context(), owner, "live-cell", "live"); err != nil {
					t.Fatal(err)
				}
			case "process":
				if err := store.RegisterProcess(t.Context(), owner, "live-process", false); err != nil {
					t.Fatal(err)
				}
			}
			intentID, _, err := store.Begin(t.Context(), owner, IntentPayload{Kind: PendingIntentSampling}, nil, providerAttemptTestPolicyPointer())
			if err != nil {
				t.Fatal(err)
			}
			if err := store.Reject(t.Context(), owner, intentID, &protocol.KnownFailureError{Message: "fixture HTTP 429", Evidence: &intentrecord.Failure{Reason: "fixture HTTP 429"}}); err != nil {
				t.Fatal(err)
			}
			observed, err := store.GetSession(t.Context(), session.ID, "")
			if err != nil || observed.Blocked {
				t.Fatalf("other effect uncertainty blocked continuation: session=%v err=%v", observed, err)
			}
			command, err := store.GetCommand(t.Context(), session.ID, "first")
			if err != nil || command.Outcome != samplerpb.CommandOutcome_COMMAND_OUTCOME_UNKNOWN {
				t.Fatalf("in-flight command outcome=%v err=%v", command.Outcome, err)
			}
			_, err = store.Admit(t.Context(), session.ID, &commandpb.Command{
				CommandId: "second",
				Operation: &commandpb.Command_SubmitInput{SubmitInput: &commandpb.SubmitInput{Text: "Continue"}},
			}, peertls.SessionsURI, nil)
			if err != nil {
				t.Fatalf("recovered session refused new input: %v", err)
			}
		})
	}
}

func TestWorkScansRetainAcceptedInputAfterKnownRejection(t *testing.T) {
	for _, ownership := range []string{"owned", "released", "expired"} {
		t.Run(ownership, func(t *testing.T) {
			store, session, owner := claimedSession(t)
			admitInput(t, store, session.ID, "first", "first")
			if _, err := store.NextCommand(t.Context(), owner, session.ID); err != nil {
				t.Fatal(err)
			}
			intent, _, err := store.Begin(t.Context(), owner, IntentPayload{Kind: PendingIntentSampling}, nil, providerAttemptTestPolicyPointer())
			if err != nil {
				t.Fatal(err)
			}
			if err := store.Reject(t.Context(), owner, intent, &protocol.KnownFailureError{Message: "fixture HTTP 429", Evidence: &intentrecord.Failure{Reason: "fixture HTTP 429"}}); err != nil {
				t.Fatal(err)
			}
			if ids, err := store.OwnedWork(t.Context(), []string{owner.Token}); err != nil || len(ids) != 0 {
				t.Fatalf("settled rejection has pending work: %v err=%v", ids, err)
			}
			admitInput(t, store, session.ID, "second", "second")
			conversation, err := store.Read(t.Context(), owner)
			if err != nil || !conversation.Stopped {
				t.Fatalf("admission changed previous turn's stopped state: %+v err=%v", conversation, err)
			}
			switch ownership {
			case "released":
				if err := store.Release(t.Context(), owner); err != nil {
					t.Fatal(err)
				}
			case "expired":
				expireLease(t, store, session)
			}
			owned, err := store.OwnedWork(t.Context(), []string{owner.Token})
			if err != nil {
				t.Fatal(err)
			}
			recoverable, err := store.RecoverableSessions(t.Context(), nil, 1, uuid.NewString())
			if err != nil {
				t.Fatal(err)
			}
			if ownership == "owned" {
				if len(owned) != 1 || owned[0] != session.ID || len(recoverable) != 0 {
					t.Fatalf("live owner's queued input: owned=%v recoverable=%v", owned, recoverable)
				}
			} else if len(owned) != 0 || len(recoverable) != 1 || recoverable[0] != session.ID {
				t.Fatalf("unowned queued input: owned=%v recoverable=%v", owned, recoverable)
			}
		})
	}
}

func TestRecoverableSessionsUsesBoundedRotatingPages(t *testing.T) {
	store := newTestStore(t)
	var sessions []*Session
	for range 3 {
		sessions = append(sessions, openSessionForStore(t, store, "prepare workspace"))
	}
	excluded := []string{sessions[0].ID}
	instance := uuid.NewString()
	first, err := store.RecoverableSessions(t.Context(), excluded, 1, instance)
	if err != nil || len(first) != 1 || first[0] == sessions[0].ID {
		t.Fatalf("bounded recovery page=%v err=%v", first, err)
	}
	second, err := store.RecoverableSessions(t.Context(), append(excluded, first[0]), 1, instance)
	if err != nil || len(second) != 1 || second[0] == first[0] || second[0] == sessions[0].ID {
		t.Fatalf("recovery did not advance within bound: %v err=%v", second, err)
	}
	wrapped, err := store.RecoverableSessions(t.Context(), nil, 1, instance)
	if err != nil || len(wrapped) != 1 {
		t.Fatalf("recovery did not yield bounded wraparound page: %v err=%v", wrapped, err)
	}
}

func TestGooseInitializationPreservesRetainedState(t *testing.T) {
	store := newTestStore(t)
	session := openSessionForStore(t, store, "")
	admitInput(t, store, session.ID, "stored-command", "stored input")
	owner := claim(t, store, session)
	if err := store.transaction(t.Context(), "sampler.test_fixture", func(ctx context.Context, tx *sql.Tx) error {
		conversation, err := lockOwner(ctx, tx, owner)
		if err != nil {
			return err
		}
		if err := conversation.Transcript.AppendRecords([]json.RawMessage{json.RawMessage(`{"type":"reasoning","provider_id":9007199254740993}`)}); err != nil {
			return err
		}
		return store.updateConversation(ctx, tx, conversation)
	}); err != nil {
		t.Fatal(err)
	}
	toolRequest := &intentrecord.ToolRequest{ToolName: "fixture-tool", Input: []byte(`{"opaque_id":9007199254740993}`)}
	intentID, err := store.RecordToolIntent(t.Context(), owner, toolRequest)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.RegisterProcess(t.Context(), owner, "stored-process", true); err != nil {
		t.Fatal(err)
	}
	if err := store.RetainProcessOutput(t.Context(), owner, "stored-process", 4, []byte("unread"), true, new(2)); err != nil {
		t.Fatal(err)
	}
	beforeEvents, err := store.Events(t.Context(), session.ID, 0, 16)
	if err != nil {
		t.Fatal(err)
	}
	if err := migrations.Up(t.Context(), store.DB()); err != nil {
		t.Fatal(err)
	}
	afterSession, err := store.GetSession(t.Context(), session.ID, "")
	if err != nil || afterSession.ID != session.ID || afterSession.ConversationID != session.ConversationID {
		t.Fatalf("session identity lost: %+v err=%v", afterSession, err)
	}
	afterConversation, err := store.Read(t.Context(), owner)
	if err != nil {
		t.Fatal(err)
	}
	afterItems := testsupport.ResponsesItems(t, afterConversation.Transcript)
	retainedItem, err := jsonwire.DecodeJSONValue(afterItems[0].Raw)
	if err != nil {
		t.Fatal(err)
	}
	retainedObject, ok := retainedItem.(map[string]any)
	if !ok {
		t.Fatalf("provider continuation is not an object: %T", retainedItem)
	}
	providerID, ok := retainedObject["provider_id"].(json.Number)
	if !ok || providerID.String() != "9007199254740993" {
		t.Fatalf("provider continuation number changed: %#v (%T)", retainedObject["provider_id"], retainedObject["provider_id"])
	}
	afterEvents, err := store.Events(t.Context(), session.ID, 0, 16)
	if err != nil {
		t.Fatal(err)
	}
	if len(afterEvents) != len(beforeEvents) {
		t.Fatalf("event history changed: before=%d after=%d", len(beforeEvents), len(afterEvents))
	}
	for i := range beforeEvents {
		if !proto.Equal(beforeEvents[i], afterEvents[i]) {
			t.Fatalf("event %d changed during migration", i)
		}
	}
	intent, err := sqlcdb.New(store.DB()).GetIntent(t.Context(), intentID)
	if err != nil {
		t.Fatal(err)
	}
	storedRequest := &intentrecord.ToolRequest{}
	if err := proto.Unmarshal(intent.RequestProto, storedRequest); err != nil || !proto.Equal(storedRequest, toolRequest) {
		t.Fatalf("tool intent request = %v, want %v; err=%v", storedRequest, toolRequest, err)
	}
	process, err := store.Process(t.Context(), owner, "stored-process")
	if err != nil || !bytes.Equal(process.BufferedOutput, []byte("unread")) || process.AfterSequence == nil || *process.AfterSequence != 4 {
		t.Fatalf("process state lost: %+v err=%v", process, err)
	}
	command, err := store.GetCommand(t.Context(), session.ID, "stored-command")
	if err != nil || command.Admission.GetEvent().GetCommandAdmitted().GetCommand().GetCommandId() != "stored-command" {
		t.Fatalf("command identity lost: %v err=%v", command, err)
	}
}

// intentResultProtoForDB decodes intent id's binary result into result.
func intentResultProtoForDB[M proto.Message](t *testing.T, store *Store, id string, result M) M {
	t.Helper()
	var wire []byte
	if err := store.DB().QueryRowContext(t.Context(), `SELECT result_proto FROM sampler_intent WHERE id=$1`, id).Scan(&wire); err != nil {
		t.Fatal(err)
	}
	if err := proto.Unmarshal(wire, result); err != nil {
		t.Fatal(err)
	}
	return result
}

func assertAbandonedExecutorIntent(t *testing.T, store *Store, id string) {
	t.Helper()
	result := intentResultProtoForDB(t, store, id, &executorintent.Result{})
	if result.GetOutcome() != executorintent.Outcome_OUTCOME_UNKNOWN || result.GetAbandoned() == nil {
		t.Fatalf("abandoned executor intent %s result=%v", id, result)
	}
}

func TestDescribeRejectsMissingStoredSpec(t *testing.T) {
	wire, err := proto.Marshal(&sessionconfig.Configuration{ExecutionIdentity: fixtureExecutionIdentity()})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Describe(&Session{Configuration: wire}); !errors.Is(err, protocol.ErrInvalid) {
		t.Fatalf("description without stored spec: %v", err)
	}
}

func TestDescribePreservesSessionConfigurationAndUpdatesModel(t *testing.T) {
	store := newTestStore(t)
	spec := &sessionpb.SessionSpec{
		Cwd: "/fixture", Model: "fixture-model",
		ReasoningEffort: "high", Instructions: "stored instructions",
	}
	executor := &identitypb.EnvironmentDestination{
		Target: &identitypb.EnvironmentTarget{Uid: "fixture-environment-uid"},
	}
	session, err := openStoreSession(t, store, &sessionconfig.Configuration{
		SessionId: uuid.NewString(), Spec: spec, Executor: executor, ExpectedIncarnationUid: "fixture-incarnation-uid",
	}, peertls.SessionsURI, protocol.APIStyleResponses)
	if err != nil {
		t.Fatal(err)
	}
	session.Model = "updated-model"
	response, err := Describe(session)
	if err != nil {
		t.Fatal(err)
	}
	wantSpec := proto.CloneOf(spec)
	wantSpec.Model = "updated-model"
	if !proto.Equal(response.GetAttached().GetSpec(), wantSpec) ||
		!proto.Equal(response.GetExecutor(), executor) ||
		response.GetExpectedIncarnationUid() != "fixture-incarnation-uid" {
		t.Fatalf("description lost persisted config: %v", response)
	}
}

func TestSessionEventAppendNotifiesTransactionally(t *testing.T) {
	store := newTestStore(t)
	session := openSessionForStore(t, store, "")
	before := session.Cursor
	if _, err := store.DB().ExecContext(t.Context(), `UPDATE sampler_session SET cursor=cursor WHERE id=$1`, session.ID); err != nil {
		t.Fatal(err)
	}
	entries, err := store.Events(t.Context(), session.ID, before, 1)
	if err != nil || len(entries) != 0 {
		t.Fatalf("no-op update created event: %v err=%v", entries, err)
	}
	_, err = store.Admit(t.Context(), session.ID, &commandpb.Command{CommandId: fmt.Sprintf("event-%d", before), Operation: &commandpb.Command_SubmitInput{SubmitInput: &commandpb.SubmitInput{Text: "wake"}}}, peertls.SessionsURI, nil)
	if err != nil {
		t.Fatal(err)
	}
	entries, err = store.Events(t.Context(), session.ID, before, 1)
	if err != nil || len(entries) != 1 || entries[0].GetCursor() != before+1 {
		t.Fatalf("admission event not committed: %v err=%v", entries, err)
	}
	var count int
	if err := store.DB().QueryRowContext(t.Context(), `SELECT count(*) FROM sampler_event WHERE session_id=$1 AND sequence=$2`, session.ID, entries[0].GetCursor()).Scan(&count); err != nil || count != 1 {
		t.Fatalf("event and cursor disagree: count=%d err=%v", count, err)
	}
}

func TestFailedActiveInputFoldsAsConfirmedInputAndFailedTurn(t *testing.T) {
	for _, test := range []struct {
		name                 string
		failure              error
		failWithNilCommandID bool
		wantActive           samplerpb.CommandOutcome
		wantQueued           samplerpb.CommandOutcome
		wantReasonContains   string
	}{
		{
			name:       "known failure",
			failure:    &protocol.KnownFailureError{Message: "provider rejected request"},
			wantActive: samplerpb.CommandOutcome_COMMAND_OUTCOME_FAILED,
			wantQueued: samplerpb.CommandOutcome_COMMAND_OUTCOME_ACCEPTED,
		},
		{
			name:       "unknown loss",
			wantActive: samplerpb.CommandOutcome_COMMAND_OUTCOME_UNKNOWN,
			wantQueued: samplerpb.CommandOutcome_COMMAND_OUTCOME_ACCEPTED,
		},
		{
			name:               "ordinary execution error",
			failure:            errors.New("unexpected EOF while reading provider stream"),
			wantActive:         samplerpb.CommandOutcome_COMMAND_OUTCOME_UNKNOWN,
			wantQueued:         samplerpb.CommandOutcome_COMMAND_OUTCOME_ACCEPTED,
			wantReasonContains: "unexpected EOF while reading provider stream",
		},
		{
			name:                 "successor fails before loading durable active command",
			failure:              errors.New("code host reconciliation failed"),
			failWithNilCommandID: true,
			wantActive:           samplerpb.CommandOutcome_COMMAND_OUTCOME_UNKNOWN,
			wantQueued:           samplerpb.CommandOutcome_COMMAND_OUTCOME_ACCEPTED,
			wantReasonContains:   "code host reconciliation failed",
		},
	} {
		t.Run(test.name, func(t *testing.T) {
			store, session, owner := claimedSession(t)
			for _, commandID := range []string{"active-input", "queued-input"} {
				admitInput(t, store, session.ID, commandID, commandID)
			}
			active, err := store.NextCommand(t.Context(), owner, session.ID)
			if err != nil || active == nil || active.ID != "active-input" {
				t.Fatalf("active command=%v err=%v", active, err)
			}
			var localCommandID *string
			if !test.failWithNilCommandID {
				localCommandID = &active.ID
			}
			if err := store.FailExecution(t.Context(), owner, session.ID, localCommandID, test.failure); err != nil {
				t.Fatal(err)
			}

			for commandID, want := range map[string]samplerpb.CommandOutcome{
				"active-input": test.wantActive,
				"queued-input": test.wantQueued,
			} {
				response, err := store.GetCommand(t.Context(), session.ID, commandID)
				if err != nil {
					t.Fatal(err)
				}
				if response.Outcome != want {
					t.Fatalf("GetCommand(%q) outcome=%v, want %v", commandID, response.Outcome, want)
				}
				if commandID == "active-input" && test.wantReasonContains != "" && !strings.Contains(response.FailureReason, test.wantReasonContains) {
					t.Fatalf("GetCommand(%q) failure_reason=%q, want it to contain %q", commandID, response.FailureReason, test.wantReasonContains)
				}
			}
			persisted, err := store.GetSession(t.Context(), session.ID, "")
			if err != nil {
				t.Fatal(err)
			}
			if persisted.Blocked || persisted.BlockedReason != nil {
				t.Fatalf("automatic recovery left Session blocked: %+v", persisted)
			}
		})
	}
}

func TestFinishCommandWithUnknownNativeEffectsAutomaticallyRecovers(t *testing.T) {
	store, session, owner := claimedSession(t)
	for _, id := range []string{"unknown-effects-turn", "queued-after-unknown-effects"} {
		admitInput(t, store, session.ID, id, id)
	}
	active, err := store.NextCommand(t.Context(), owner, session.ID)
	if err != nil || active == nil || active.ID != "unknown-effects-turn" {
		t.Fatalf("active command=%v err=%v", active, err)
	}
	intentID, err := store.RecordExecutorIntent(t.Context(), owner, fixtureProcessStart)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.FinishCommand(t.Context(), owner, session.ID, active.ID, TurnEffectsUnknown); err != nil {
		t.Fatal(err)
	}
	assertRecoveryStats(t, store, samplermetrics.RecoveryStats{Recoveries: 1, AbandonedIntents: 1, WaitingSessions: 1})
	settled, err := store.GetCommand(t.Context(), session.ID, active.ID)
	if err != nil || settled.Outcome != samplerpb.CommandOutcome_COMMAND_OUTCOME_UNKNOWN {
		t.Fatalf("unknown execution command outcome=%+v err=%v", settled, err)
	}
	persisted, err := store.GetSession(t.Context(), session.ID, peertls.SessionsURI)
	if err != nil || persisted.Blocked || persisted.BlockedReason != nil {
		t.Fatalf("unknown native effects left Session blocked: %+v err=%v", persisted, err)
	}
	if _, err := store.CodeSessionEpoch(t.Context(), owner); !errors.As(err, new(*LostOwnershipError)) {
		t.Fatalf("automatic recovery did not fence old owner: %v", err)
	}
	newOwner := claim(t, store, session)
	epoch, err := store.CodeSessionEpoch(t.Context(), newOwner)
	if err != nil || epoch != 1 {
		t.Fatalf("fresh JavaScript epoch=%d err=%v", epoch, err)
	}
	queued, err := store.GetCommand(t.Context(), session.ID, "queued-after-unknown-effects")
	if err != nil || queued.Outcome != samplerpb.CommandOutcome_COMMAND_OUTCOME_ACCEPTED {
		t.Fatalf("queued command was not retained: command=%+v err=%v", queued, err)
	}
	command, err := store.NextCommand(t.Context(), newOwner, session.ID)
	if err != nil || command == nil || command.ID != "queued-after-unknown-effects" {
		t.Fatalf("queued command after automatic recovery=%v err=%v", command, err)
	}
	assertAbandonedExecutorIntent(t, store, intentID)
	conversation, err := store.Read(t.Context(), newOwner)
	if err != nil {
		t.Fatal(err)
	}
	contextWire, err := json.Marshal(conversation.Context())
	if err != nil {
		t.Fatal(err)
	}
	contextText := strings.ToLower(string(contextWire))
	if conversation.Pending != nil || !strings.Contains(contextText, "automatic recovery") || !strings.Contains(contextText, "not replayed") {
		t.Fatalf("continuation lacks the automatic recovery notice: pending=%v context=%s", conversation.Pending, contextWire)
	}
}

func admitInput(t *testing.T, store *Store, sessionID, commandID, text string) {
	t.Helper()
	if _, err := store.Admit(t.Context(), sessionID, &commandpb.Command{CommandId: commandID, Operation: &commandpb.Command_SubmitInput{SubmitInput: &commandpb.SubmitInput{Text: text}}}, peertls.SessionsURI, nil); err != nil {
		t.Fatal(err)
	}
}

// Make a transcript load observable without relying on query plans or timing.
func TestCommandPollingAndCompletionSkipRetainedContext(t *testing.T) {
	ctx := t.Context()
	store, session, owner := claimedSession(t)
	admitInput(t, store, session.ID, "turn", "start")
	if _, err := store.NextCommand(ctx, owner, session.ID); err != nil {
		t.Fatal(err)
	}
	postgres.Exec(t, store.DB(), `UPDATE sampler_content SET payload=$2 WHERE id=(
		SELECT c.content_id FROM sampler_context c JOIN sampler_conversation v ON v.transcript_context_id=c.id
		WHERE v.id=$1)`, owner.ConversationID, []byte("unreadable"))
	if _, err := store.Read(ctx, owner); err == nil {
		t.Fatal("expected an unreadable transcript")
	}
	if err := store.CheckRecovery(ctx, owner); err != nil {
		t.Fatal(err)
	}
	if cmd, err := store.NextCommand(ctx, owner, session.ID); err != nil || cmd == nil || cmd.ID != "turn" {
		t.Fatalf("active command=%v err=%v", cmd, err)
	}
	if err := store.FinishCommand(ctx, owner, session.ID, "turn", TurnDone); err != nil {
		t.Fatal(err)
	}
	if cmd, err := store.NextCommand(ctx, owner, session.ID); err != nil || cmd != nil {
		t.Fatalf("empty queue returned command=%v err=%v", cmd, err)
	}
	admitInput(t, store, session.ID, "new-turn", "continue")
	if _, err := store.NextCommand(ctx, owner, session.ID); err == nil {
		t.Fatal("new input must load the retained transcript")
	}
	if cmd, err := store.GetCommand(ctx, session.ID, "new-turn"); err != nil || cmd.Outcome != samplerpb.CommandOutcome_COMMAND_OUTCOME_ACCEPTED {
		t.Fatalf("failed context load consumed input: command=%v err=%v", cmd, err)
	}
}

func TestFinishCommandPersistsPendingExecutorNotice(t *testing.T) {
	ctx := t.Context()
	store, session, owner := claimedSession(t)
	admitInput(t, store, session.ID, "turn", "start")
	if _, err := store.NextCommand(ctx, owner, session.ID); err != nil {
		t.Fatal(err)
	}
	before, err := store.Read(ctx, owner)
	if err != nil {
		t.Fatal(err)
	}
	// Executor recovery can queue a notice without a model call.
	postgres.Exec(t, store.DB(), `INSERT INTO sampler_notification(conversation_id,call_id,cell_id,text)
		VALUES($1,'','','executor replaced')`, owner.ConversationID)
	if err := store.FinishCommand(ctx, owner, session.ID, "turn", TurnDone); err != nil {
		t.Fatal(err)
	}
	after, err := store.Read(ctx, owner)
	if err != nil {
		t.Fatal(err)
	}
	if got, want := after.Transcript.RecordCount(), before.Transcript.RecordCount()+1; got != want {
		t.Fatalf("retained %d records after finishing with a notice, want %d", got, want)
	}
}

func TestCommandTransactionsRequireTheOwnersSession(t *testing.T) {
	ctx := t.Context()
	store, _, owner := claimedSession(t)
	other := openSessionForStore(t, store, "")
	admitInput(t, store, other.ID, "turn", "start")
	if _, err := store.NextCommand(ctx, owner, other.ID); !errors.Is(err, protocol.ErrMissing) {
		t.Fatalf("NextCommand with another Session: %v", err)
	}
	if err := store.FinishCommand(ctx, owner, other.ID, "turn", TurnDone); !errors.Is(err, protocol.ErrMissing) {
		t.Fatalf("FinishCommand with another Session: %v", err)
	}
	if err := store.FailExecution(ctx, owner, other.ID, nil, errors.New("test")); !errors.Is(err, protocol.ErrMissing) {
		t.Fatalf("FailExecution with another Session: %v", err)
	}
}

func admitEffortChange(t *testing.T, store *Store, sessionID, commandID, effort string) {
	t.Helper()
	if _, err := store.Admit(t.Context(), sessionID, &commandpb.Command{CommandId: commandID, Operation: &commandpb.Command_ChangeReasoningEffort{ChangeReasoningEffort: &commandpb.ChangeReasoningEffort{Effort: effort}}}, peertls.SessionsURI, nil); err != nil {
		t.Fatal(err)
	}
}

func admitModelChange(t *testing.T, store *Store, sessionID, commandID, model string) {
	t.Helper()
	if _, err := store.Admit(t.Context(), sessionID, &commandpb.Command{CommandId: commandID, Operation: &commandpb.Command_ChangeModel{ChangeModel: &commandpb.ChangeModel{Model: model}}}, peertls.SessionsURI, nil); err != nil {
		t.Fatal(err)
	}
}

func TestSteeringJoinsTheActiveTurnOnceInAdmissionOrder(t *testing.T) {
	store, session, owner := claimedSession(t)
	admitInput(t, store, session.ID, "turn-1", "start")
	if command, err := store.NextCommand(t.Context(), owner, session.ID); err != nil || command.ID != "turn-1" {
		t.Fatalf("turn command=%v err=%v", command, err)
	}
	sampling, _, err := store.Begin(t.Context(), owner, IntentPayload{Kind: PendingIntentSampling}, nil, providerAttemptTestPolicyPointer())
	if err != nil {
		t.Fatal(err)
	}
	item := responses.Item{Type: responses.ItemCustomToolCall, CallID: "steering-call", Name: "exec", Input: "text(1)", ID: "steering-item"}
	if err := store.Finish(t.Context(), owner, sampling, testsupport.ResponsesResult(), testsupport.NativeResponsesRecords(t, item), nil); err != nil {
		t.Fatal(err)
	}
	call := protocol.ToolInvocation{Encoding: protocol.ExecEncodingFreeform, CallID: item.CallID, Name: item.Name, Input: item.Input}
	// A running cell's unresolved intent still reports the input, so its observation can yield, but
	// the commands only join once the intent has an outcome.
	intent, _, err := store.Begin(t.Context(), owner, IntentPayload{Kind: PendingIntentCell, Call: &call}, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	admitModelChange(t, store, session.ID, "model", "fixture-model-2")
	// A model change alone gives the model nothing new to read.
	if found, err := store.HasSteeringInput(t.Context(), owner, session.ID); err != nil || found {
		t.Fatalf("model change alone found=%v err=%v", found, err)
	}
	steering := []userInput{{"steer-a", "steering text"}, {"steer-b", "another message"}}
	admitInput(t, store, session.ID, steering[0].commandID, steering[0].text)
	admitEffortChange(t, store, session.ID, "effort", "high")
	admitInput(t, store, session.ID, steering[1].commandID, steering[1].text)
	if found, err := store.HasSteeringInput(t.Context(), owner, session.ID); err != nil || !found {
		t.Fatalf("input behind a model change during a running cell found=%v err=%v", found, err)
	}
	if _, err := store.Admit(t.Context(), session.ID, &commandpb.Command{CommandId: "compact", Operation: &commandpb.Command_Compact{Compact: &commandpb.Compact{}}}, peertls.SessionsURI, nil); err != nil {
		t.Fatal(err)
	}
	admitInput(t, store, session.ID, "after-compact", "next turn text")
	if drained, err := store.DrainSteeringCommands(t.Context(), owner, session.ID); err != nil || drained {
		t.Fatalf("drain during a running cell=%v err=%v", drained, err)
	}
	if err := store.FinishTool(t.Context(), owner, intent, call, ToolResult{Output: []protocol.ContentPart{{Type: "input_text", Text: "1"}}}); err != nil {
		t.Fatal(err)
	}
	if drained, err := store.DrainSteeringCommands(t.Context(), owner, session.ID); err != nil || !drained {
		t.Fatalf("first drain=%v err=%v", drained, err)
	}
	// Input admitted behind another kind of command waits for a later turn, and nothing drains twice.
	if found, err := store.HasSteeringInput(t.Context(), owner, session.ID); err != nil || found {
		t.Fatalf("input behind a compaction found=%v err=%v", found, err)
	}
	if drained, err := store.DrainSteeringCommands(t.Context(), owner, session.ID); err != nil || drained {
		t.Fatalf("second drain=%v err=%v", drained, err)
	}
	if changed, err := store.GetSession(t.Context(), session.ID, ""); err != nil || changed.Model != "fixture-model-2" ||
		changed.Effort != "high" || changed.ActiveTurn == nil || *changed.ActiveTurn != "turn-1" {
		t.Fatalf("session after steering=%+v err=%v", changed, err)
	}
	conversation, err := store.Read(t.Context(), owner)
	if err != nil {
		t.Fatal(err)
	}
	items := testsupport.ResponsesItems(t, conversation.Transcript)
	if len(items) < len(steering) {
		t.Fatalf("missing steering inputs in transcript: %v", items)
	}
	for i, input := range steering {
		index := len(items) - len(steering) + i
		expected, err := responses.Message("user", input.text)
		if err != nil {
			t.Fatal(err)
		}
		if got, want := wiretest.MustMarshalJSON(t, items[index]), wiretest.MustMarshalJSON(t, expected); !sameJSONValue(got, want) {
			t.Fatalf("conversation item %d=%s, want %s", index, got, want)
		}
		if origin := conversation.Transcript.OriginAt(index); origin != (protocol.RecordOrigin{Kind: protocol.RecordOriginUserInput, SourceID: input.commandID}) {
			t.Fatalf("steering input %s origin=%+v", input.commandID, origin)
		}
	}
	for id, want := range map[string]samplerpb.CommandOutcome{
		"model":         samplerpb.CommandOutcome_COMMAND_OUTCOME_APPLIED,
		"steer-a":       samplerpb.CommandOutcome_COMMAND_OUTCOME_APPLIED,
		"effort":        samplerpb.CommandOutcome_COMMAND_OUTCOME_APPLIED,
		"steer-b":       samplerpb.CommandOutcome_COMMAND_OUTCOME_APPLIED,
		"compact":       samplerpb.CommandOutcome_COMMAND_OUTCOME_ACCEPTED,
		"after-compact": samplerpb.CommandOutcome_COMMAND_OUTCOME_ACCEPTED,
	} {
		response, err := store.GetCommand(t.Context(), session.ID, id)
		if err != nil || response.Outcome != want {
			t.Fatalf("%s outcome=%v err=%v, want %v", id, response.Outcome, err, want)
		}
	}
	entries, err := store.Events(t.Context(), session.ID, 0, 64)
	if err != nil {
		t.Fatal(err)
	}
	var applied []string
	for _, entry := range entries {
		if message := entry.GetEvent().GetHarnessUserMessageConfirmed(); message != nil {
			if message.GetTurnId() != "turn-1" || !slices.Equal(message.GetOriginCommandIds(), []string{message.GetHarnessMessageId()}) {
				t.Fatalf("wrong turn or command for confirmed input: %v", message)
			}
			applied = append(applied, message.GetHarnessMessageId())
		}
		if changed := entry.GetEvent().GetModelChanged(); changed != nil {
			if changed.GetPreviousModel() != session.Model || changed.GetModel() != "fixture-model-2" {
				t.Fatalf("model change event=%v", changed)
			}
			applied = append(applied, changed.GetCommandId())
		}
		if changed := entry.GetEvent().GetReasoningEffortChanged(); changed != nil {
			if changed.GetPreviousEffort() != session.Effort || changed.GetEffort() != "high" {
				t.Fatalf("effort change event=%v", changed)
			}
			applied = append(applied, changed.GetCommandId())
		}
		if turn := entry.GetEvent().GetTurnStarted(); turn != nil && turn.GetTurnId() != "turn-1" {
			t.Fatalf("steering started its own turn: %v", turn)
		}
	}
	if want := []string{"turn-1", "model", "steer-a", "effort", "steer-b"}; !slices.Equal(applied, want) {
		t.Fatalf("applied commands=%v, want %v", applied, want)
	}
	if err := store.FinishCommand(t.Context(), owner, session.ID, "turn-1", "done"); err != nil {
		t.Fatal(err)
	}
	if command, err := store.NextCommand(t.Context(), owner, session.ID); err != nil || command.ID != "compact" {
		t.Fatalf("next command=%v err=%v, want compact", command, err)
	}
	if err := store.FinishCommand(t.Context(), owner, session.ID, "compact", TurnDone); err != nil {
		t.Fatal(err)
	}
	if command, err := store.NextCommand(t.Context(), owner, session.ID); err != nil || command.ID != "after-compact" {
		t.Fatalf("next command=%v err=%v, want after-compact as a new turn", command, err)
	}
}

// A turn that ends at this step has no next request for an effort change to join: it applies after the turn,
// and holds the input behind it for a later turn.
func TestEffortChangeWaitsForTheTurnToEndWhenNoStepFollows(t *testing.T) {
	ctx := t.Context()
	store, session, owner := claimedSession(t)
	admitInput(t, store, session.ID, "turn", "start")
	if command, err := store.NextCommand(ctx, owner, session.ID); err != nil || command.ID != "turn" {
		t.Fatalf("turn command=%v err=%v", command, err)
	}
	sampling, _, err := store.Begin(ctx, owner, IntentPayload{Kind: PendingIntentSampling}, nil, providerAttemptTestPolicyPointer())
	if err != nil {
		t.Fatal(err)
	}
	answer, err := responses.Message("assistant", "done")
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Finish(ctx, owner, sampling, testsupport.ResponsesResult(), testsupport.NativeResponsesRecords(t, answer), nil); err != nil {
		t.Fatal(err)
	}
	admitEffortChange(t, store, session.ID, "effort", "high")
	admitInput(t, store, session.ID, "after", "next turn text")
	if drained, err := store.DrainSteeringCommands(ctx, owner, session.ID); err != nil || drained {
		t.Fatalf("drain at the end of a turn=%v err=%v", drained, err)
	}
	if err := store.FinishCommand(ctx, owner, session.ID, "turn", TurnDone); err != nil {
		t.Fatal(err)
	}
	if command, err := store.NextCommand(ctx, owner, session.ID); err != nil || command.ID != "effort" || command.Outcome != samplerpb.CommandOutcome_COMMAND_OUTCOME_APPLIED {
		t.Fatalf("next command=%v err=%v, want the applied effort change", command, err)
	}
	if command, err := store.NextCommand(ctx, owner, session.ID); err != nil || command.ID != "after" {
		t.Fatalf("next command=%v err=%v, want after as a new turn", command, err)
	}
}

// The replacement model must see every tool call answered: a model change waits through a step whose
// call has no result, and fails if the call is still unanswered when the queue reaches it.
func TestModelChangeAppliesOnlyToSettledToolCalls(t *testing.T) {
	ctx := t.Context()
	store, session, owner := claimedSession(t)
	admitInput(t, store, session.ID, "turn", "start")
	if command, err := store.NextCommand(ctx, owner, session.ID); err != nil || command.ID != "turn" {
		t.Fatalf("turn command=%v err=%v", command, err)
	}
	sampling, _, err := store.Begin(ctx, owner, IntentPayload{Kind: PendingIntentSampling}, nil, providerAttemptTestPolicyPointer())
	if err != nil {
		t.Fatal(err)
	}
	call := responses.Item{Type: responses.ItemCustomToolCall, CallID: "unanswered-call", Name: "exec", Input: "text(1)", ID: "unanswered-item"}
	if err := store.Finish(ctx, owner, sampling, testsupport.ResponsesResult(), testsupport.NativeResponsesRecords(t, call), nil); err != nil {
		t.Fatal(err)
	}
	admitModelChange(t, store, session.ID, "model", "fixture-model-2")
	if drained, err := store.DrainSteeringCommands(ctx, owner, session.ID); err != nil || drained {
		t.Fatalf("drain over an unanswered call=%v err=%v", drained, err)
	}
	if err := store.FinishCommand(ctx, owner, session.ID, "turn", TurnDone); err != nil {
		t.Fatal(err)
	}
	if command, err := store.NextCommand(ctx, owner, session.ID); err != nil || command.ID != "model" || command.Outcome != samplerpb.CommandOutcome_COMMAND_OUTCOME_FAILED {
		t.Fatalf("model change over an unanswered call=%+v err=%v", command, err)
	}
	if unchanged, err := store.GetSession(ctx, session.ID, ""); err != nil || unchanged.Model != session.Model {
		t.Fatalf("session after a refused model change=%+v err=%v", unchanged, err)
	}
}

func TestPendingInterruptTakesPrecedenceOverSteering(t *testing.T) {
	store, session, owner := claimedSession(t)
	admitInput(t, store, session.ID, "turn-1", "start")
	if _, err := store.NextCommand(t.Context(), owner, session.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Admit(t.Context(), session.ID, &commandpb.Command{CommandId: "interrupt-1", Operation: &commandpb.Command_InterruptTurn{InterruptTurn: &commandpb.InterruptTurn{TurnId: "turn-1"}}}, peertls.SessionsURI, nil); err != nil {
		t.Fatal(err)
	}
	admitInput(t, store, session.ID, "steer", "too late")
	if found, err := store.HasSteeringInput(t.Context(), owner, session.ID); err != nil || found {
		t.Fatalf("steering input during pending interrupt found=%v err=%v", found, err)
	}
	if drained, err := store.DrainSteeringCommands(t.Context(), owner, session.ID); err != nil || drained {
		t.Fatalf("drain during pending interrupt=%v err=%v", drained, err)
	}
}

func TestStoreRequiresIdentityForEveryCreateAndDoesNotRewriteSession(t *testing.T) {
	store := newTestStore(t)
	target := &identitypb.EnvironmentTarget{Namespace: "fixture", Name: "identity-contract-environment", Uid: "identity-contract-environment-uid"}
	request := &sessionconfig.Configuration{
		SessionId: uuid.NewString(),
		Spec: &sessionpb.SessionSpec{
			Placement: &sessionpb.SessionPlacement{Kind: &sessionpb.SessionPlacement_CentralSamplerV1{CentralSamplerV1: &sessionpb.CentralSamplerV1Placement{
				ExecutorEnvironmentUid: proto.String(target.GetUid()),
			}}},
			Cwd: "/fixture", Model: "fixture-model",
		},
		Executor: &identitypb.EnvironmentDestination{
			Target: &identitypb.EnvironmentTarget{Uid: target.Uid},
		},
	}
	if _, err := store.CreateSession(t.Context(), request, peertls.SessionsURI, protocol.APIStyleResponses, nil); !errors.Is(err, protocol.ErrInvalid) {
		t.Fatalf("new Session without execution Identity error=%v, want invalid", err)
	}
	var count int
	if err := store.DB().QueryRowContext(t.Context(), "SELECT count(*) FROM sampler_session WHERE id=$1", request.GetSessionId()).Scan(&count); err != nil || count != 0 {
		t.Fatalf("missing-Identity creation left a row: count=%d err=%v", count, err)
	}

	request.ExecutionIdentity = fixtureExecutionIdentity()
	opened, err := store.CreateSession(t.Context(), request, peertls.SessionsURI, protocol.APIStyleResponses, nil)
	if err != nil {
		t.Fatal(err)
	}
	missingIdentityRetry := proto.CloneOf(request)
	missingIdentityRetry.ExecutionIdentity = nil
	if _, err := store.CreateSession(t.Context(), missingIdentityRetry, peertls.SessionsURI, protocol.APIStyleResponses, nil); !errors.Is(err, protocol.ErrInvalid) {
		t.Fatalf("retry without execution Identity error=%v, want invalid", err)
	}
	var retained []byte
	if err := store.DB().QueryRowContext(t.Context(), "SELECT configuration FROM sampler_session WHERE id=$1", opened.ID).Scan(&retained); err != nil || !bytes.Equal(retained, opened.Configuration) {
		t.Fatalf("configuration changed after invalid retry: equal=%t err=%v", bytes.Equal(retained, opened.Configuration), err)
	}
}

// A request may name the Identity beside its UID; the Session stores and matches the UID alone.
func TestStoreRecordsExecutionIdentityByUID(t *testing.T) {
	store := newTestStore(t)
	named := testsupport.SessionConfig("")
	named.ExecutionIdentity = &identitypb.Identity{Name: "named-identity", Uid: "named-identity-uid"}
	testsupport.FillSessionConfigurationDefaults(named)
	unnamed := proto.CloneOf(named)
	unnamed.ExecutionIdentity.Name = ""
	opened, err := openStoreSession(t, store, proto.CloneOf(named), peertls.SessionsURI, protocol.APIStyleResponses)
	if err != nil {
		t.Fatal(err)
	}
	stored := &sessionconfig.Configuration{}
	if err := proto.Unmarshal(opened.Configuration, stored); err != nil {
		t.Fatal(err)
	}
	if !proto.Equal(stored.GetExecutionIdentity(), unnamed.GetExecutionIdentity()) {
		t.Fatalf("stored execution Identity = %v, want its UID alone", stored.GetExecutionIdentity())
	}

	for _, retry := range []*sessionconfig.Configuration{named, unnamed} {
		if _, err := openStoreSession(t, store, proto.CloneOf(retry), peertls.SessionsURI, protocol.APIStyleResponses); err != nil {
			t.Fatalf("retry naming %q: %v", retry.GetExecutionIdentity().GetName(), err)
		}
	}
	otherUID := proto.CloneOf(named)
	otherUID.ExecutionIdentity.Uid = "other-identity-uid"
	if _, err := openStoreSession(t, store, otherUID, peertls.SessionsURI, protocol.APIStyleResponses); !errors.Is(err, ErrConflict) {
		t.Fatalf("retry with another Identity UID error=%v, want conflict", err)
	}
}

func TestStoreRetryConflictsOnRetiredExecutionPrincipal(t *testing.T) {
	store := newTestStore(t)
	target := &identitypb.EnvironmentTarget{Uid: "retired-principal-environment-uid"}
	request := &sessionconfig.Configuration{
		SessionId: uuid.NewString(),
		Spec: &sessionpb.SessionSpec{
			Placement: &sessionpb.SessionPlacement{Kind: &sessionpb.SessionPlacement_CentralSamplerV1{CentralSamplerV1: &sessionpb.CentralSamplerV1Placement{
				ExecutorEnvironmentUid: proto.String(target.GetUid()),
			}}},
			Cwd: "/fixture", Model: "fixture-model",
		},
		Executor: &identitypb.EnvironmentDestination{
			Target: target,
		},
		ExecutionIdentity: fixtureExecutionIdentity(),
	}
	opened, err := store.CreateSession(t.Context(), request, peertls.SessionsURI, protocol.APIStyleResponses, nil)
	if err != nil {
		t.Fatal(err)
	}

	legacyRetry := proto.CloneOf(request)
	legacyRetry.ProtoReflect().SetUnknown(retiredExecutionPrincipalWire())
	if _, err := store.CreateSession(t.Context(), legacyRetry, peertls.SessionsURI, protocol.APIStyleResponses, nil); !errors.Is(err, ErrConflict) {
		t.Fatalf("retired execution_principal retry error=%v, want conflict", err)
	}
	var retained []byte
	if err := store.DB().QueryRowContext(t.Context(), "SELECT configuration FROM sampler_session WHERE id=$1", opened.ID).Scan(&retained); err != nil || !bytes.Equal(retained, opened.Configuration) {
		t.Fatalf("conflicting retry rewrote configuration: equal=%t err=%v", bytes.Equal(retained, opened.Configuration), err)
	}
}

func retiredExecutionPrincipalWire() []byte {
	account := protowire.AppendTag(nil, 1, protowire.BytesType)
	account = protowire.AppendString(account, "legacy-namespace")
	account = protowire.AppendTag(account, 2, protowire.BytesType)
	account = protowire.AppendString(account, "legacy-executor")
	principal := protowire.AppendTag(nil, 1, protowire.BytesType)
	principal = protowire.AppendBytes(principal, account)
	principal = protowire.AppendTag(principal, 2, protowire.BytesType)
	principal = protowire.AppendString(principal, "legacy-service-account-uid")
	field := protowire.AppendTag(nil, 6, protowire.BytesType)
	return protowire.AppendBytes(field, principal)
}

func TestStoreRetryConflictsOnRetiredSessionRouting(t *testing.T) {
	store := newTestStore(t)
	request := &sessionconfig.Configuration{SessionId: uuid.NewString(), Spec: &sessionpb.SessionSpec{Cwd: "/fixture", Model: "fixture-model"}}
	opened, err := openStoreSession(t, store, request, peertls.SessionsURI, protocol.APIStyleResponses)
	if err != nil {
		t.Fatal(err)
	}
	retiredRouting := proto.CloneOf(request)
	retiredRouting.Spec.ProtoReflect().SetUnknown([]byte{0x32, 0x00})
	if _, err := openStoreSession(t, store, retiredRouting, peertls.SessionsURI, protocol.APIStyleResponses); !errors.Is(err, ErrConflict) {
		t.Fatalf("retry with retired routing metadata error=%v, want conflict", err)
	}
	request.Spec.Model = "different"
	if _, err := openStoreSession(t, store, request, peertls.SessionsURI, protocol.APIStyleResponses); !errors.Is(err, ErrConflict) {
		t.Fatalf("changed session spec accepted: %v", err)
	}
	if _, err := store.GetSession(t.Context(), opened.ID, peertls.SessionsURI); err != nil {
		t.Fatalf("conflicting retries damaged the retained Session: %v", err)
	}
}

func TestServiceSessionOwnership(t *testing.T) {
	store := newTestStore(t)
	other := openSessionForStore(t, store, "")
	service := peertls.AppURI
	request := &sessionconfig.Configuration{SessionId: uuid.NewString(), Spec: &sessionpb.SessionSpec{Cwd: "/fixture", Model: "fixture-model"}}
	if _, err := openStoreSession(t, store, request, "account-uid", protocol.APIStyleResponses); !errors.Is(err, protocol.ErrInvalid) {
		t.Fatalf("account owner accepted: %v", err)
	}
	opened, err := openStoreSession(t, store, request, service, protocol.APIStyleResponses)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := store.GetSession(t.Context(), opened.ID, service); err != nil {
		t.Fatal(err)
	}
	if _, err := store.GetSession(t.Context(), opened.ID, other.OwnerKey); !errors.Is(err, ErrForbidden) {
		t.Fatalf("other service accessed session: %v", err)
	}
	if _, err := store.GetSession(t.Context(), other.ID, service); !errors.Is(err, ErrForbidden) {
		t.Fatalf("service inherited another session: %v", err)
	}
	listed, err := store.HostSessions(t.Context(), service)
	if err != nil || len(listed) != 1 || listed[0].GetSessionId() != opened.ID {
		t.Fatalf("service inventory=%v,%v", listed, err)
	}
	if _, err := openStoreSession(t, store, request, other.OwnerKey, protocol.APIStyleResponses); !errors.Is(err, ErrForbidden) {
		t.Fatalf("other service reopened session: %v", err)
	}
}

func TestInitialExecutorBindingRetainsHistoryAndCreationIdempotency(t *testing.T) {
	store := newTestStore(t)
	request := &sessionconfig.Configuration{SessionId: uuid.NewString(), Spec: &sessionpb.SessionSpec{Cwd: "/fixture", Model: "fixture-model"}}
	session, err := openStoreSession(t, store, request, peertls.SessionsURI, protocol.APIStyleResponses)
	if err != nil {
		t.Fatal(err)
	}
	owner := claim(t, store, session)
	defer func() { _ = store.Release(t.Context(), owner) }()
	environmentUID := request.GetExecutor().GetTarget().GetUid()
	if err := store.BindInitialExecutorSession(t.Context(), owner, "other-environment", "verified-incarnation", "native-session", nil); !errors.Is(err, protocol.ErrPrecondition) {
		t.Fatalf("foreign Environment binding=%v", err)
	}
	if err := store.BindInitialExecutorSession(t.Context(), owner, environmentUID, "verified-incarnation", "native-session", nil); err != nil {
		t.Fatal(err)
	}
	retained, err := store.GetSession(t.Context(), session.ID, peertls.SessionsURI)
	if err != nil {
		t.Fatal(err)
	}
	description, err := Describe(retained)
	if err != nil {
		t.Fatal(err)
	}
	if description.GetExpectedIncarnationUid() != "verified-incarnation" || description.GetAttached().GetIncarnationUid() != "verified-incarnation" || !proto.Equal(description.GetExecutor(), request.GetExecutor()) || retained.Cursor <= session.Cursor || retained.SourceID != session.SourceID {
		t.Fatalf("binding lost metadata: %v", description)
	}
	conversation, err := store.Read(t.Context(), owner)
	if err != nil || conversation.ExecutorSession == nil || *conversation.ExecutorSession != "native-session" {
		t.Fatalf("native binding=%v err=%v", conversation, err)
	}
	// An old Dispatcher can still supply its creation-time UID; omission is also idempotent.
	for _, expected := range []string{"", "dispatcher-incarnation"} {
		retry := proto.CloneOf(request)
		retry.ExpectedIncarnationUid = expected
		duplicate, err := store.CreateSession(t.Context(), retry, peertls.SessionsURI, protocol.APIStyleResponses, nil)
		if err != nil || !bytes.Equal(duplicate.Configuration, retained.Configuration) {
			t.Fatalf("duplicate rewrote binding: %v", err)
		}
	}
	if err := store.BindInitialExecutorSession(t.Context(), owner, environmentUID, "other-incarnation", "other-native", nil); !errors.Is(err, protocol.ErrPrecondition) {
		t.Fatalf("initial binding replaced established fence: %v", err)
	}
}

func TestExecutorBindingWithUnreadableTranscript(t *testing.T) {
	ctx := t.Context()
	store := newTestStore(t)
	request := testsupport.SessionConfig("")
	session, err := openStoreSession(t, store, request, peertls.SessionsURI, protocol.APIStyleResponses)
	if err != nil {
		t.Fatal(err)
	}
	owner := claim(t, store, session)
	if err := store.AppendInput(ctx, owner, "retained fixture input"); err != nil {
		t.Fatal(err)
	}
	before, err := store.Read(ctx, owner)
	if err != nil {
		t.Fatal(err)
	}
	originalContext, err := json.Marshal(before.Transcript)
	if err != nil {
		t.Fatal(err)
	}
	var contentID string
	var payload []byte
	if err := store.DB().QueryRowContext(ctx, `SELECT b.id,b.payload FROM sampler_content b
		JOIN sampler_context c ON c.content_id=b.id WHERE c.id=$1`, before.transcriptContextID).Scan(&contentID, &payload); err != nil {
		t.Fatal(err)
	}
	writePayload := func(payload []byte) {
		t.Helper()
		if _, err := store.DB().ExecContext(ctx, `UPDATE sampler_content SET payload=$2 WHERE id=$1`, contentID, payload); err != nil {
			t.Fatal(err)
		}
	}
	writePayload([]byte("unreadable"))
	if _, err := store.Read(ctx, owner); err == nil {
		t.Fatal("transcript read accepted the damaged payload")
	}

	if id, found, err := store.ExecutorSession(ctx, owner); found || id != "" || err != nil {
		t.Fatalf("unbound executor = %q, %v, %v", id, found, err)
	}
	const executorSession = "fixture-native-session"
	const reportedShell = "fixture-shell"
	if err := store.BindInitialExecutorSession(ctx, owner, request.GetExecutor().GetTarget().GetUid(), "fixture-incarnation", executorSession, new(reportedShell)); err != nil {
		t.Fatal(err)
	}
	if id, found, err := store.ExecutorSession(ctx, owner); !found || id != executorSession || err != nil {
		t.Fatalf("bound executor = %q, %v, %v", id, found, err)
	}
	var retainedShell string
	if err := store.DB().QueryRowContext(ctx, `SELECT executor_shell FROM sampler_conversation WHERE id=$1`, owner.ConversationID).Scan(&retainedShell); err != nil || retainedShell != reportedShell {
		t.Fatalf("shell after binding = %q, %v", retainedShell, err)
	}
	if err := store.SetExecutorSession(ctx, owner, "", nil); err != nil {
		t.Fatal(err)
	}
	if id, found, err := store.ExecutorSession(ctx, owner); !found || id != "" || err != nil {
		t.Fatalf("empty executor binding = %q, %v, %v", id, found, err)
	}
	entries, err := store.Events(ctx, session.ID, session.Cursor, 2)
	if err != nil || len(entries) != 1 {
		t.Fatalf("events after executor binding = %v, %v", entries, err)
	}
	progress := entries[0].GetEvent().GetExecutionProgress()
	if progress.GetOperationId() != executorSession || progress.GetKind() != eventpb.ExecutionProgress_KIND_EXECUTOR ||
		progress.GetPhase() != eventpb.ExecutionProgress_PHASE_OPENED {
		t.Fatalf("executor opened event = %v", progress)
	}

	writePayload(payload)
	after, err := store.Read(ctx, owner)
	if err != nil {
		t.Fatal(err)
	}
	if after.ExecutorShell != nil {
		t.Fatalf("executor shell was not cleared: %q", *after.ExecutorShell)
	}
	transcript, err := json.Marshal(after.Transcript)
	if err != nil || !bytes.Equal(transcript, originalContext) {
		t.Fatalf("executor binding changed the transcript: %s, %v", transcript, err)
	}
}

func TestInitialExecutorBindingRollsBackWithJournal(t *testing.T) {
	ctx := t.Context()
	store, session, owner := claimedSession(t)
	description, err := Describe(session)
	if err != nil {
		t.Fatal(err)
	}
	// Refuse publication after the binding metadata has been written.
	if _, err := store.DB().ExecContext(ctx, fmt.Sprintf(`ALTER TABLE sampler_session
		ADD CONSTRAINT reject_executor_progress CHECK (cursor <= %d)`, session.Cursor)); err != nil {
		t.Fatal(err)
	}
	err = store.BindInitialExecutorSession(ctx, owner, description.GetExecutor().GetTarget().GetUid(), "fixture-incarnation", "fixture-native-session", nil)
	var check *pq.Error
	if !errors.As(err, &check) || check.Constraint != "reject_executor_progress" {
		t.Fatalf("binding error = %v, want rejected journal cursor", err)
	}
	if id, found, err := store.ExecutorSession(ctx, owner); found || id != "" || err != nil {
		t.Fatalf("binding survived rollback: %q, %v, %v", id, found, err)
	}
	retained, err := store.GetSession(ctx, session.ID, "")
	if err != nil || retained.Cursor != session.Cursor || !bytes.Equal(retained.Configuration, session.Configuration) {
		t.Fatalf("journal rollback changed Session state: %v, %v", retained, err)
	}
}

func TestDescribeLegacyCreateSessionConfiguration(t *testing.T) {
	id := uuid.NewString()
	identity := fixtureExecutionIdentity()
	spec := &sessionpb.SessionSpec{Cwd: "/legacy", Model: "test-model"}
	destination := &identitypb.EnvironmentDestination{
		Target: &identitypb.EnvironmentTarget{Namespace: "legacy", Name: "executor", Uid: "environment-uid"},
		Owner:  &identitypb.ServiceAccount{Namespace: "legacy", Name: "executor"},
	}
	// Encode the former Sampler CreateSessionRequest field numbers independently
	// of today's Configuration and HarnessHost request. An explicit empty setup
	// script must remain distinguishable from an omitted one on retry.
	wire := protowire.AppendString(protowire.AppendTag(nil, 1, protowire.BytesType), id)
	appendMessage := func(number protowire.Number, message proto.Message) {
		t.Helper()
		data, err := proto.Marshal(message)
		if err != nil {
			t.Fatal(err)
		}
		wire = protowire.AppendBytes(protowire.AppendTag(wire, number, protowire.BytesType), data)
	}
	appendMessage(2, spec)
	appendMessage(3, destination)
	wire = protowire.AppendString(protowire.AppendTag(wire, 4, protowire.BytesType), "legacy-incarnation")
	wire = protowire.AppendString(protowire.AppendTag(wire, 5, protowire.BytesType), "")
	appendMessage(7, identity)
	var retained sessionconfig.Configuration
	if err := proto.Unmarshal(wire, &retained); err != nil {
		t.Fatal(err)
	}
	if retained.GetSessionId() != id || retained.SetupScript == nil || retained.GetSetupScript() != "" {
		t.Fatalf("legacy launch fields lost: %v", &retained)
	}
	described, err := Describe(&Session{ID: id, Configuration: wire, Model: "test-model"})
	if err != nil {
		t.Fatal(err)
	}
	if !proto.Equal(described.GetExecutor(), destination) || described.GetExpectedIncarnationUid() != "legacy-incarnation" || described.GetAttached().GetIncarnationUid() != "legacy-incarnation" || !proto.Equal(described.GetAttached().GetExecutionIdentity(), identity) || !proto.Equal(described.GetAttached().GetSpec(), spec) {
		t.Fatalf("legacy binding lost: %v", described)
	}
}

func TestRecoverBlockedSessionWithoutRemainingHandles(t *testing.T) {
	store, session, _ := claimedSession(t)
	seedLegacyBlock(t, store, session)
	assertRecoveryStats(t, store, samplermetrics.RecoveryStats{BlockedSessions: 1})
	blocked, err := store.GetSession(t.Context(), session.ID, peertls.SessionsURI)
	if err != nil || !blocked.Blocked {
		t.Fatalf("blocked=%+v err=%v", blocked, err)
	}
	expireLease(t, store, session)
	recovered, err := store.RecoverSession(t.Context(), session.ID, peertls.SessionsURI, blocked.Cursor, "Reviewed retained boundary evidence", "")
	if err != nil || recovered.Blocked {
		t.Fatalf("recovered=%+v err=%v", recovered, err)
	}
	assertRecoveryStats(t, store, samplermetrics.RecoveryStats{})
}

func TestExecutorRetirementIsScopedToEnvironment(t *testing.T) {
	for _, change := range []string{"lost session", "incarnation change"} {
		t.Run(change, func(t *testing.T) {
			store, _, owner := claimedSession(t)
			ctx := t.Context()
			start := func(uid string, modelID int) Owner {
				t.Helper()
				target, err := owner.ForEnvironment(uid)
				if err != nil {
					t.Fatal(err)
				}
				if err := store.BindInitialExecutorSession(ctx, target, uid, "inc-"+uid, "native-"+uid, new("shell-"+uid)); err != nil {
					t.Fatal(err)
				}
				if err := store.RegisterModelProcess(ctx, target, "process-"+uid, modelID, false); err != nil {
					t.Fatal(err)
				}
				return target
			}
			a := start("test-a", 11)
			b := start("test-b", 12)
			if _, err := store.ProcessByModelSession(ctx, a, 12); !errors.Is(err, protocol.ErrMissing) {
				t.Fatalf("cross-target lookup: %v", err)
			}
			if err := store.RetainProcessOutput(ctx, a, "process-test-b", 1, []byte("wrong"), false, nil); !errors.Is(err, protocol.ErrMissing) {
				t.Fatalf("cross-target write: %v", err)
			}
			if id, err := store.ExecutorSessionToResume(ctx, owner); err != nil || id != "" {
				t.Fatalf("fixed target: id=%q err=%v", id, err)
			}
			fence := "inc-test-a"
			if change == "lost session" {
				if err := store.RetireLostExecutorSession(ctx, a, "native-test-a", ""); err != nil {
					t.Fatal(err)
				}
			} else {
				fence = "replacement"
				if err := store.RebindExecutorIncarnation(ctx, a, "test-a", "inc-test-a", fence, ""); err != nil {
					t.Fatal(err)
				}
			}
			if got, err := store.ExecutorIncarnation(ctx, a); err != nil || got != fence {
				t.Fatalf("fence=%q err=%v", got, err)
			}
			if _, found, err := store.ExecutorSession(ctx, a); err != nil || found {
				t.Fatalf("retired session: found=%t err=%v", found, err)
			}
			if p, err := store.Process(ctx, a, "process-test-a"); err != nil || p.Status != executionstate.ProcessAbandoned {
				t.Fatalf("retired process=%+v err=%v", p, err)
			}
			if id, err := store.ExecutorSessionToResume(ctx, b); err != nil || id != "native-test-b" {
				t.Fatalf("other binding: id=%q err=%v", id, err)
			}
			if err := store.RetainProcessOutput(ctx, b, "process-test-b", 1, []byte("still live"), false, nil); err != nil {
				t.Fatal(err)
			}
			if p, err := store.ProcessByModelSession(ctx, b, 12); err != nil || string(p.BufferedOutput) != "still live" || deref(p.EnvironmentUID) != "test-b" {
				t.Fatalf("other process=%+v err=%v", p, err)
			}
		})
	}
}

func TestTargetedHandlesSurviveOwnerChange(t *testing.T) {
	store, session, owner := claimedSession(t)
	ctx := t.Context()
	targets := []string{"test-a", "test-b"}
	for _, uid := range targets {
		scoped, err := owner.ForEnvironment(uid)
		if err != nil {
			t.Fatal(err)
		}
		if err := store.BindInitialExecutorSession(ctx, scoped, uid, "inc-"+uid, "native-"+uid, nil); err != nil {
			t.Fatal(err)
		}
		if err := store.RegisterProcess(ctx, scoped, uid, false); err != nil {
			t.Fatal(err)
		}
	}
	expireLease(t, store, session)
	next := claim(t, store, session)
	for _, uid := range targets {
		old, err := owner.ForEnvironment(uid)
		if err != nil {
			t.Fatal(err)
		}
		scoped, err := next.ForEnvironment(uid)
		if err != nil {
			t.Fatal(err)
		}
		if p, err := store.Process(ctx, scoped, uid); err != nil || p.Generation != owner.Generation {
			t.Fatalf("handle adopted before its binding: %+v, %v", p, err)
		}
		if id, err := store.ExecutorSessionToResume(ctx, scoped); err != nil || id != "native-"+uid {
			t.Fatalf("resume %s: id=%q err=%v", uid, id, err)
		}
		if err := store.RetainProcessOutput(ctx, old, uid, 1, []byte("late"), false, nil); !errors.As(err, new(*LostOwnershipError)) {
			t.Fatalf("expired owner: %v", err)
		}
		if err := store.RetainProcessOutput(ctx, scoped, uid, 1, []byte("recovered"), false, nil); err != nil {
			t.Fatal(err)
		}
	}
}
