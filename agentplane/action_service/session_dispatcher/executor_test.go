package sessions_test

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"slices"
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/action_service/api/action_servicepb"
	"github.com/agentydragon/ducktape/agentplane/action_service/client/executionprofile"
	"github.com/agentydragon/ducktape/agentplane/action_service/internal/store"
	"github.com/agentydragon/ducktape/agentplane/action_service/internal/worker"
	sessiondispatcher "github.com/agentydragon/ducktape/agentplane/action_service/session_dispatcher"
	"github.com/agentydragon/ducktape/agentplane/action_service/session_dispatcher/contract"
	"github.com/agentydragon/ducktape/agentplane/action_service/testing/executortest"
	serviceexectest "github.com/agentydragon/ducktape/agentplane/action_service/testing/serviceexec"
	dispatcherpb "github.com/agentydragon/ducktape/agentplane/controlplane/session_dispatcher/api/session_dispatcherpb"
	commandpb "github.com/agentydragon/ducktape/agentplane/proto/command"
	"github.com/agentydragon/ducktape/agentplane/proto/environmentlifecyclepb"
	identitypb "github.com/agentydragon/ducktape/agentplane/proto/identity"
	"github.com/agentydragon/ducktape/agentplane/testing/grpcserver"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"
)

func createRequest() store.ExecutionRequest {
	return requestFor("create", map[string]any{
		"session_id": serviceexectest.SessionID, "identity": map[string]string{"uid": "test-identity-uid"},
		"spec": map[string]any{"cwd": "/workspace", "instructions": "Investigate the child task.", "placement": map[string]any{"environment_hosted": map[string]any{"harness": "HARNESS_CLAUDE", "environment_uid": "sandbox-uid-1"}}},
	})
}

func TestOpenForwardsRecordedCallerAndReturnsTypedSession(t *testing.T) {
	backend := &serviceexectest.RecordingBackend{T: t}
	executor := serviceexectest.NewDelegatedExecutor(t, backend, sessiondispatcher.NewExecutor, false)
	request := createRequest()
	outcome, err := executor.Attempt(t.Context(), request)
	if err != nil {
		t.Fatal(err)
	}
	if outcome.State != store.ExecutionSucceeded {
		t.Fatalf("outcome state = %s, want succeeded (%s)", outcome.State, outcome.Error)
	}
	if backend.GotOpen == nil || backend.GotOpen.GetSessionId() != serviceexectest.SessionID || backend.GotOpen.GetIdentity().GetName() != "" || backend.GotOpen.GetIdentity().GetUid() != "test-identity-uid" || backend.GotOpen.GetSpec().GetPlacement().GetEnvironmentHosted().GetEnvironmentUid() != "sandbox-uid-1" ||
		backend.GotOpen.GetSpec().GetInstructions() != "Investigate the child task." || backend.GotOpen.GetSpec().GetCwd() != "/workspace" {
		t.Fatalf("CreateSession request = %v", backend.GotOpen)
	}
	var result struct {
		Session struct {
			SessionID string `json:"session_id"`
			Placement struct {
				EnvironmentHosted struct {
					EnvironmentUID string `json:"environment_uid"`
				} `json:"environment_hosted"`
			} `json:"placement"`
			Status struct {
				Materialization string `json:"materialization"`
			} `json:"status"`
		} `json:"session"`
	}
	if err := json.Unmarshal(outcome.Result, &result); err != nil {
		t.Fatal(err)
	}
	if result.Session.SessionID != serviceexectest.SessionID || result.Session.Placement.EnvironmentHosted.EnvironmentUID != "sandbox-uid-1" || result.Session.Status.Materialization != "MATERIALIZATION_WAITING" {
		t.Fatalf("opening result = %+v", result.Session)
	}
}

func TestAttachForwardsOnlyUIDAndGeneration(t *testing.T) {
	const uid = "33333333-3333-4333-8333-333333333333"
	backend := &serviceexectest.RecordingBackend{T: t}
	executor := serviceexectest.NewDelegatedExecutor(t, backend, sessiondispatcher.NewExecutor, false)
	outcome, err := executor.Attempt(t.Context(), requestFor("attach", map[string]any{"session_id": serviceexectest.SessionID, "expected_generation": "7", "environment_uid": uid}))
	got := backend.GotAttach
	if err != nil || outcome.State != store.ExecutionSucceeded || backend.GotGet != nil || got.GetEnvironmentUid() != uid || got.GetExpectedGeneration() != 7 || got.GetSessionId() != serviceexectest.SessionID {
		t.Fatalf("attach=%v lookup=%v outcome=%+v err=%v", got, backend.GotGet, outcome, err)
	}
}

func TestOpenUnknownOutcomeIsNotRetried(t *testing.T) {
	backend := &serviceexectest.RecordingBackend{T: t, OpenErr: status.Error(codes.Unavailable, "private backend detail")}
	executor := serviceexectest.NewDelegatedExecutor(t, backend, sessiondispatcher.NewExecutor, false)
	_, err := executor.Attempt(t.Context(), createRequest())
	if !errors.Is(err, worker.ErrOutcomeUnknown) || backend.OpenCalls != 1 {
		t.Fatalf("open error=%v, calls=%d; want one unknown-outcome attempt", err, backend.OpenCalls)
	}
}

func TestSubmitInputForwardsTheCallerAndDurableCommandIdentity(t *testing.T) {
	backend := &serviceexectest.RecordingBackend{T: t}
	executor := serviceexectest.NewDelegatedExecutor(t, backend, sessiondispatcher.NewExecutor, false)
	outcome, err := executor.Attempt(t.Context(), requestFor("submit_input", map[string]any{
		"session_id": serviceexectest.SessionID, "command_id": serviceexectest.CommandID, "text": "Do the requested work.",
	}))
	if err != nil || outcome.State != store.ExecutionSucceeded {
		t.Fatalf("outcome=%+v error=%v", outcome, err)
	}
	if backend.GotSubmit == nil || backend.GotSubmit.GetSessionId() != serviceexectest.SessionID || backend.GotSubmit.GetCommandId() != serviceexectest.CommandID ||
		backend.GotSubmit.GetText() != "Do the requested work." {
		t.Fatalf("SubmitInput request = %v", backend.GotSubmit)
	}
	var result struct {
		Dispatch struct {
			CommandID string `json:"command_id"`
			State     string `json:"state"`
		} `json:"dispatch"`
	}
	if err := json.Unmarshal(outcome.Result, &result); err != nil {
		t.Fatal(err)
	}
	if result.Dispatch.CommandID != serviceexectest.CommandID || result.Dispatch.State != "DELIVERY_STATE_QUEUED_IN_DISPATCHER" {
		t.Fatalf("dispatch result = %+v", result.Dispatch)
	}
}

func TestRetainedServiceAccountActionDoesNotReattributeOrReachBackend(t *testing.T) {
	backend := &serviceexectest.RecordingBackend{T: t}
	executor := serviceexectest.NewDelegatedExecutor(t, backend, sessiondispatcher.NewExecutor, false)
	uid := serviceexectest.CallerUID
	request := requestFor("submit_input", map[string]any{})
	request.Caller = store.ServiceAccountCaller{
		Account: store.ServiceAccount{Namespace: serviceexectest.CallerNamespace, Name: serviceexectest.CallerName}, UID: &uid,
	}
	outcome, err := executor.Attempt(t.Context(), request)
	if err != nil || outcome.State != store.ExecutionFailed ||
		outcome.Error.GetKind() != action_servicepb.ExecutionErrorKind_EXECUTION_ERROR_KIND_CALLER_IDENTITY_UNAVAILABLE ||
		backend.SubmitCalls != 0 || backend.GotSubmit != nil {
		t.Fatalf("retained ServiceAccount outcome=%+v error=%v backend calls=%d; want failure without re-attribution", outcome, err, backend.SubmitCalls)
	}
}

// An Identity's request is forwarded as that Identity incarnation: the backend, not a caller
// namespace, scopes it to what is recorded with the Identity.
func TestAnIdentityCallersRequestIsDelegatedAsItsIdentity(t *testing.T) {
	identity := &identitypb.Identity{Name: "test-identity", Uid: "test-identity-uid"}
	backend := &serviceexectest.RecordingBackend{T: t, Identity: identity}
	executor := serviceexectest.NewDelegatedExecutor(t, backend, sessiondispatcher.NewExecutor, false)
	request := requestFor("submit_input", map[string]any{
		"session_id": serviceexectest.SessionID, "command_id": serviceexectest.CommandID, "text": "Do the requested work.",
	})
	request.Caller = store.IdentityCaller{Identity: store.Identity{Name: identity.GetName(), UID: identity.GetUid()}}
	outcome, err := executor.Attempt(t.Context(), request)
	if err != nil || outcome.State != store.ExecutionSucceeded {
		t.Fatalf("outcome=%+v error=%v", outcome, err)
	}
	if backend.GotSubmit.GetSessionId() != serviceexectest.SessionID || backend.GotSubmit.GetCommandId() != serviceexectest.CommandID {
		t.Fatalf("SubmitInput request = %v", backend.GotSubmit)
	}

	request.Caller = store.UnknownCaller{}
	outcome, err = executor.Attempt(t.Context(), request)
	if err != nil || outcome.State != store.ExecutionFailed || backend.SubmitCalls != 1 {
		t.Fatalf("a caller of unknown kind: outcome=%+v error=%v submits=%d; want failure before any call", outcome, err, backend.SubmitCalls)
	}
}

type serviceProfileBackend struct {
	dispatcherpb.UnimplementedSessionDispatcherServiceServer
	command *dispatcherpb.ChangeModelRequest
}

func (b *serviceProfileBackend) ChangeModel(_ context.Context, request *dispatcherpb.ChangeModelRequest) (*dispatcherpb.ChangeModelResponse, error) {
	b.command = request
	return &dispatcherpb.ChangeModelResponse{Dispatch: &dispatcherpb.Dispatch{CommandId: request.CommandId}}, nil
}

func TestServiceProfileDispatchesBySessionWithoutEnvironment(t *testing.T) {
	backend := &serviceProfileBackend{}
	server := grpc.NewServer()
	dispatcherpb.RegisterSessionDispatcherServiceServer(server, backend)
	conn := grpcserver.ConnectInMemory(t, server)
	executor, err := sessiondispatcher.NewExecutor(serviceexectest.Peers{}, serviceexectest.Peers{
		Dispatcher: conn,
	}, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	request := requestFor(contract.ActionChangeModel, map[string]any{
		"session_id": serviceexectest.SessionID, "command_id": serviceexectest.CommandID, "model": "test-model",
	})
	request.ExecutionProfile = &executionprofile.Profile{Mode: executionprofile.ActionService}
	outcome, err := executor.Attempt(t.Context(), request)
	want := &dispatcherpb.ChangeModelRequest{SessionId: serviceexectest.SessionID, CommandId: serviceexectest.CommandID, Model: "test-model"}
	if err != nil {
		t.Fatal(err)
	}
	if outcome.State != store.ExecutionSucceeded || !proto.Equal(backend.command, want) {
		t.Fatalf("command = %v, outcome = %v", backend.command, outcome)
	}
}

func TestQueuedDispatchFactsSurviveTheDirectRead(t *testing.T) {
	backend := &serviceexectest.RecordingBackend{T: t, Lookup: &dispatcherpb.Dispatch{
		CommandId: serviceexectest.CommandID, SessionId: serviceexectest.SessionID, Operation: commandpb.Operation_OPERATION_SUBMIT_INPUT,
		State: dispatcherpb.DeliveryState_DELIVERY_STATE_QUEUED_IN_DISPATCHER,
		DeliveryBlocker: &environmentlifecyclepb.DeliveryBlocker{
			Kind: environmentlifecyclepb.DeliveryBlockerKind_DELIVERY_BLOCKER_KIND_ENVIRONMENT_SUSPENDED,
		},
		WakeAssessment: &environmentlifecyclepb.WakeAssessment{
			State:      environmentlifecyclepb.WakeState_WAKE_STATE_DENIED,
			Reason:     environmentlifecyclepb.WakeReason_WAKE_REASON_CALLER_NOT_AUTHORIZED,
			ObservedAt: timestamppb.Now(),
		},
	}}
	executor := serviceexectest.NewDelegatedExecutor(t, backend, sessiondispatcher.NewExecutor, false)
	outcome, err := executor.Attempt(t.Context(), requestFor(contract.ActionGetDispatch, map[string]any{"command_id": serviceexectest.CommandID}))
	if err != nil || outcome.State != store.ExecutionSucceeded {
		t.Fatalf("outcome=%+v error=%v", outcome, err)
	}
	var result struct {
		Dispatch struct {
			State           string `json:"state"`
			DeliveryBlocker struct {
				Kind string `json:"kind"`
			} `json:"delivery_blocker"`
			WakeAssessment struct {
				State  string `json:"state"`
				Reason string `json:"reason"`
			} `json:"wake_assessment"`
		} `json:"dispatch"`
	}
	if err := json.Unmarshal(outcome.Result, &result); err != nil {
		t.Fatal(err)
	}
	if result.Dispatch.State != dispatcherpb.DeliveryState_DELIVERY_STATE_QUEUED_IN_DISPATCHER.String() ||
		result.Dispatch.DeliveryBlocker.Kind != environmentlifecyclepb.DeliveryBlockerKind_DELIVERY_BLOCKER_KIND_ENVIRONMENT_SUSPENDED.String() ||
		result.Dispatch.WakeAssessment.State != environmentlifecyclepb.WakeState_WAKE_STATE_DENIED.String() ||
		result.Dispatch.WakeAssessment.Reason != environmentlifecyclepb.WakeReason_WAKE_REASON_CALLER_NOT_AUTHORIZED.String() {
		t.Fatalf("the Dispatcher read lost queued wake facts: %+v", result.Dispatch)
	}
}

func requestFor(action string, args any) store.ExecutionRequest {
	return serviceexectest.RequestForGroup(contract.GroupSessions, action, args)
}

func TestExecutorOffersOnlySessionActions(t *testing.T) {
	executor, err := sessiondispatcher.NewExecutor(serviceexectest.Peers{}, serviceexectest.Peers{
		Dispatcher: new(grpc.ClientConn),
	}, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	actions := executor.Actions()
	executortest.AssertProperties(t, actions[contract.ActionCreateSession].InputSchema, []string{"identity", "session_id", "setup_script", "spec"}, []string{"identity", "session_id", "spec"})
	executortest.AssertProperties(t, actions[contract.ActionAttachSession].InputSchema, []string{"environment_uid", "expected_generation", "session_id"}, []string{"environment_uid", "expected_generation", "session_id"})
	executortest.AssertProperties(t, actions[contract.ActionCancelDispatch].InputSchema, []string{"command_id"}, []string{"command_id"})
	executortest.AssertProperties(t, actions[contract.ActionSubmitInput].InputSchema,
		[]string{"command_id", "session_id", "text"}, []string{"command_id", "session_id", "text"})
	executortest.AssertProperties(t, actions[contract.ActionDispatcherSession].InputSchema, []string{"session_id"}, []string{"session_id"})
	executortest.AssertProperties(t, actions[contract.ActionListSessions].InputSchema, []string{"limit", "page_token"}, nil)
	executortest.AssertProperties(t, actions[contract.ActionGetDispatch].InputSchema, []string{"command_id"}, []string{"command_id"})
	executortest.AssertProperties(t, actions[contract.ActionInterruptTurn].InputSchema,
		[]string{"command_id", "session_id", "turn_id"}, []string{"command_id", "session_id", "turn_id"})
	executortest.AssertProperties(t, actions[contract.ActionChangeModel].InputSchema,
		[]string{"command_id", "model", "session_id"}, []string{"command_id", "model", "session_id"})
	executortest.AssertProperties(t, actions[contract.ActionChangeEffort].InputSchema,
		[]string{"command_id", "effort", "session_id"}, []string{"command_id", "effort", "session_id"})
	got := slices.Sorted(maps.Keys(actions))
	if want := []string{"attach", "cancel_dispatch", "change_model", "change_reasoning_effort", "create", "get_dispatch", "get_session", "interrupt_turn", "list_sessions", "submit_input"}; !slices.Equal(got, want) {
		t.Fatalf("offered actions = %v, want %v", got, want)
	}
	for _, action := range got {
		for _, mode := range []executionprofile.Mode{executionprofile.CallerIdentity, executionprofile.ActionService} {
			if !executor.SupportsExecutionProfile(action, mode) {
				t.Errorf("action %s does not support %s", action, mode)
			}
		}
	}
}
