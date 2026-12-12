package serviceexec_test

import (
	"context"
	"encoding/json"
	"errors"
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/action_service/api/contracts/action_servicepb"
	envcontract "github.com/agentydragon/ducktape/agentplane/action_service/environments/contract"
	"github.com/agentydragon/ducktape/agentplane/action_service/internal/executionprofile"
	"github.com/agentydragon/ducktape/agentplane/action_service/internal/serviceexec"
	"github.com/agentydragon/ducktape/agentplane/action_service/internal/store"
	"github.com/agentydragon/ducktape/agentplane/action_service/internal/worker"
	"github.com/agentydragon/ducktape/agentplane/action_service/session_dispatcher/contract"
	environmentpb "github.com/agentydragon/ducktape/agentplane/environments/v1"
	policypb "github.com/agentydragon/ducktape/agentplane/policy/v1"
	commandpb "github.com/agentydragon/ducktape/agentplane/proto/command"
	"github.com/agentydragon/ducktape/agentplane/proto/environmentlifecyclepb"
	identitypb "github.com/agentydragon/ducktape/agentplane/proto/identity"
	dispatcherpb "github.com/agentydragon/ducktape/agentplane/session_dispatcher/dispatcher/api/session/session_dispatcherpb"
	"github.com/agentydragon/ducktape/agentplane/testing/grpcserver"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"
)

func TestOpenForwardsRecordedCallerAndReturnsTypedSession(t *testing.T) {
	backend := &delegatedBackend{testing: t}
	executor := newDelegatedExecutor(t, backend)
	request := requestFor("create", map[string]any{
		"target":                  map[string]string{"namespace": testCallerNamespace, "name": testCallerName, "uid": "sandbox-uid-1"},
		"session_id":              testSessionID,
		"spec":                    map[string]any{"harness": "HARNESS_CLAUDE", "model": "claude-sonnet", "cwd": "/workspace/{session_id}"},
		"additional_instructions": "Investigate the child task.",
	})
	outcome, err := executor.Attempt(t.Context(), request)
	if err != nil {
		t.Fatal(err)
	}
	if outcome.State != store.ExecutionSucceeded {
		t.Fatalf("outcome state = %s, want succeeded (%s)", outcome.State, outcome.Error)
	}
	if backend.gotOpen == nil || backend.gotOpen.GetSessionId() != testSessionID || backend.gotOpen.GetIdentity().GetName() != "test-identity" || backend.gotOpen.GetIdentity().GetUid() != "test-identity-uid" || backend.gotOpen.GetSpec().GetPlacement().GetEnvironmentHosted().GetEnvironment().GetUid() != "sandbox-uid-1" ||
		backend.gotOpen.GetSpec().GetInstructions() != "Investigate the child task." || backend.gotOpen.GetSpec().GetCwd() != "/workspace/"+testSessionID {
		t.Fatalf("CreateSession request = %v", backend.gotOpen)
	}
	var result struct {
		Session struct {
			SessionID string `json:"session_id"`
			Placement struct {
				EnvironmentHosted struct {
					Environment struct {
						UID string `json:"uid"`
					} `json:"environment"`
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
	if result.Session.SessionID != testSessionID || result.Session.Placement.EnvironmentHosted.Environment.UID != "sandbox-uid-1" || result.Session.Status.Materialization != "SESSION_MATERIALIZATION_WAITING" {
		t.Fatalf("opening result = %+v", result.Session)
	}
}

func TestOpenUnknownOutcomeIsNotRetried(t *testing.T) {
	backend := &delegatedBackend{testing: t, openErr: status.Error(codes.Unavailable, "private backend detail")}
	executor := newDelegatedExecutor(t, backend)
	_, err := executor.Attempt(t.Context(), requestFor("create", map[string]any{
		"target":     map[string]string{"namespace": testCallerNamespace, "name": "sandbox-one", "uid": "sandbox-uid-1"},
		"session_id": testSessionID,
		"spec":       map[string]any{"harness": "HARNESS_CLAUDE", "model": "model", "cwd": "/workspace"},
	}))
	if !errors.Is(err, worker.ErrOutcomeUnknown) || backend.openCalls != 1 {
		t.Fatalf("open error=%v, calls=%d; want one unknown-outcome attempt", err, backend.openCalls)
	}
}

func TestSubmitInputForwardsTheCallerAndDurableCommandIdentity(t *testing.T) {
	backend := &delegatedBackend{testing: t}
	executor := newDelegatedExecutor(t, backend)
	outcome, err := executor.Attempt(t.Context(), requestFor("submit_input", map[string]any{
		"target":     map[string]string{"namespace": testCallerNamespace, "name": "sandbox-one", "uid": "sandbox-uid-1"},
		"session_id": testSessionID, "command_id": testCommandID, "text": "Do the requested work.",
	}))
	if err != nil || outcome.State != store.ExecutionSucceeded {
		t.Fatalf("outcome=%+v error=%v", outcome, err)
	}
	if backend.gotSubmit == nil || backend.gotSubmit.GetSessionId() != testSessionID || backend.gotSubmit.GetCommandId() != testCommandID ||
		backend.gotSubmit.GetExpectedSandboxUid() != "sandbox-uid-1" || backend.gotSubmit.GetText() != "Do the requested work." {
		t.Fatalf("SubmitInput request = %v", backend.gotSubmit)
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
	if result.Dispatch.CommandID != testCommandID || result.Dispatch.State != "DELIVERY_STATE_QUEUED_IN_DISPATCHER" {
		t.Fatalf("dispatch result = %+v", result.Dispatch)
	}
}

func TestCancelRequiresTheDurableReceiptToMatchTheSuppliedSession(t *testing.T) {
	for _, test := range []struct {
		name          string
		sessionID     string
		wantCancels   int
		wantSucceeded bool
	}{
		{name: "matching receipt", sessionID: testSessionID, wantCancels: 1, wantSucceeded: true},
		{name: "different session", sessionID: "55555555-5555-4555-8555-555555555555", wantCancels: 0},
	} {
		t.Run(test.name, func(t *testing.T) {
			backend := &delegatedBackend{testing: t, lookup: &dispatcherpb.Dispatch{
				CommandId: testCommandID, SessionId: testSessionID, Operation: commandpb.Operation_OPERATION_SUBMIT_INPUT,
				State: dispatcherpb.DeliveryState_DELIVERY_STATE_QUEUED_IN_DISPATCHER,
			}}
			executor := newDelegatedExecutor(t, backend)
			outcome, err := executor.Attempt(t.Context(), requestFor("cancel_input", map[string]string{
				"session_id": test.sessionID, "command_id": testCommandID,
			}))
			if err != nil {
				t.Fatal(err)
			}
			if backend.cancels != test.wantCancels || (outcome.State == store.ExecutionSucceeded) != test.wantSucceeded {
				t.Fatalf("outcome=%+v cancel calls=%d, want success %v and %d cancel calls", outcome, backend.cancels, test.wantSucceeded, test.wantCancels)
			}
		})
	}
}

func TestRetainedServiceAccountActionDoesNotReattributeOrReachBackend(t *testing.T) {
	backend := &delegatedBackend{testing: t}
	executor := newDelegatedExecutor(t, backend)
	uid := testCallerUID
	request := requestFor("submit_input", map[string]any{
		"target": map[string]string{"namespace": testCallerNamespace, "name": testCallerName, "uid": "sandbox-uid-1"},
	})
	request.Caller = store.ServiceAccountCaller{
		Account: store.ServiceAccount{Namespace: testCallerNamespace, Name: testCallerName}, UID: &uid,
	}
	outcome, err := executor.Attempt(t.Context(), request)
	if err != nil || outcome.State != store.ExecutionFailed ||
		outcome.Error.GetKind() != action_servicepb.ExecutionErrorKind_EXECUTION_ERROR_KIND_CALLER_IDENTITY_UNAVAILABLE ||
		backend.submitCalls != 0 || backend.gotSubmit != nil {
		t.Fatalf("retained ServiceAccount outcome=%+v error=%v backend calls=%d; want failure without re-attribution", outcome, err, backend.submitCalls)
	}
}

// An Identity's request is forwarded as that Identity incarnation: the backend, not a caller
// namespace, scopes it to what is recorded with the Identity.
func TestAnIdentityCallersRequestIsDelegatedAsItsIdentity(t *testing.T) {
	identity := &identitypb.Identity{Name: "test-identity", Uid: "test-identity-uid"}
	backend := &delegatedBackend{testing: t, identity: identity}
	executor := newDelegatedExecutor(t, backend)
	request := requestFor("submit_input", map[string]any{
		"target":     map[string]string{"namespace": "test-any-namespace", "name": "sandbox-one", "uid": "sandbox-uid-1"},
		"session_id": testSessionID, "command_id": testCommandID, "text": "Do the requested work.",
	})
	request.Caller = store.IdentityCaller{Identity: store.Identity{Name: identity.GetName(), UID: identity.GetUid()}}
	outcome, err := executor.Attempt(t.Context(), request)
	if err != nil || outcome.State != store.ExecutionSucceeded {
		t.Fatalf("outcome=%+v error=%v", outcome, err)
	}
	if backend.gotSubmit.GetSessionId() != testSessionID || backend.gotSubmit.GetCommandId() != testCommandID {
		t.Fatalf("SubmitInput request = %v", backend.gotSubmit)
	}

	request.Caller = store.UnknownCaller{}
	outcome, err = executor.Attempt(t.Context(), request)
	if err != nil || outcome.State != store.ExecutionFailed || backend.submitCalls != 1 {
		t.Fatalf("a caller of unknown kind: outcome=%+v error=%v submits=%d; want failure before any call", outcome, err, backend.submitCalls)
	}
}

type serviceProfileBackend struct {
	environmentpb.UnimplementedEnvironmentServiceServer
	dispatcherpb.UnimplementedSessionDispatcherServer
	target    *identitypb.EnvironmentTarget
	confirmed *identitypb.EnvironmentTarget
	command   *dispatcherpb.ChangeModelRequest
}

func (b *serviceProfileBackend) GetEnvironment(_ context.Context, request *environmentpb.GetEnvironmentRequest) (*environmentpb.EnvironmentDescriptor, error) {
	b.target = request.GetTarget()
	return &environmentpb.EnvironmentDescriptor{Target: b.confirmed}, nil
}

func (b *serviceProfileBackend) ChangeModel(_ context.Context, request *dispatcherpb.ChangeModelRequest) (*dispatcherpb.ChangeModelResponse, error) {
	b.command = request
	return &dispatcherpb.ChangeModelResponse{Dispatch: &dispatcherpb.Dispatch{CommandId: request.CommandId}}, nil
}

func TestServiceProfileConfirmsTargetBeforeDispatch(t *testing.T) {
	target := &identitypb.EnvironmentTarget{Namespace: testCallerNamespace, Name: testCallerName, Uid: "original-uid"}
	for _, confirmedUID := range []string{"original-uid", "replacement-uid"} {
		t.Run(confirmedUID, func(t *testing.T) {
			backend := &serviceProfileBackend{confirmed: proto.CloneOf(target)}
			backend.confirmed.Uid = confirmedUID
			server := grpc.NewServer()
			environmentpb.RegisterEnvironmentServiceServer(server, backend)
			dispatcherpb.RegisterSessionDispatcherServer(server, backend)
			conn := grpcserver.ConnectInMemory(t, server)
			executor, err := newExecutor(contract.GroupSessions, serviceexec.Peers{}, serviceexec.Peers{
				Environment: environmentpb.NewEnvironmentServiceClient(conn), Dispatcher: dispatcherpb.NewSessionDispatcherClient(conn),
			}, time.Second)
			if err != nil {
				t.Fatal(err)
			}
			request := requestFor(contract.ActionChangeModel, map[string]any{
				"target":     envcontract.TargetRef{Namespace: target.Namespace, Name: target.Name, UID: target.Uid},
				"session_id": testSessionID, "command_id": testCommandID, "model": "test-model",
			})
			request.ExecutionProfile = &executionprofile.Profile{Mode: executionprofile.ActionService}
			outcome, err := executor.Attempt(t.Context(), request)
			if err != nil || !proto.Equal(backend.target, target) {
				t.Fatalf("environment read = %v, outcome = %v, err = %v", backend.target, outcome, err)
			}
			if confirmedUID != target.Uid {
				if backend.command != nil || outcome.State != store.ExecutionFailed {
					t.Fatalf("replaced target: command %v, outcome %v", backend.command, outcome)
				}
				return
			}
			want := &dispatcherpb.ChangeModelRequest{ExpectedSandboxUid: target.Uid, SessionId: testSessionID, CommandId: testCommandID, Model: "test-model"}
			if outcome.State != store.ExecutionSucceeded || !proto.Equal(backend.command, want) {
				t.Fatalf("command = %v, outcome = %v", backend.command, outcome)
			}
		})
	}
}

type liveIdentityReader struct {
	response *policypb.Identity
	lookup   string
}

func (p *liveIdentityReader) GetIdentity(_ context.Context, request *policypb.GetIdentityRequest, _ ...grpc.CallOption) (*policypb.GetIdentityResponse, error) {
	p.lookup = request.GetName()
	return &policypb.GetIdentityResponse{Identity: p.response}, nil
}

func TestServiceProfileCreateUsesTheLiveTargetIdentity(t *testing.T) {
	const executionName, executionUID = "target-identity", "target-identity-uid"
	target := envcontract.TargetRef{Namespace: testCallerNamespace, Name: testCallerName, UID: "sandbox-uid-1"}
	for _, test := range []struct {
		name     string
		identity *policypb.Identity
		dispatch bool
	}{
		{"live target Identity", &policypb.Identity{Identity: &policypb.PolicyResourceIdentity{Namespace: testCallerNamespace, Name: executionName, Uid: executionUID}}, true},
		{"deleting Identity", &policypb.Identity{Identity: &policypb.PolicyResourceIdentity{Namespace: testCallerNamespace, Name: executionName, Uid: executionUID}, DeletionTimestamp: timestamppb.Now()}, false},
		{"different namespace", &policypb.Identity{Identity: &policypb.PolicyResourceIdentity{Namespace: "other", Name: executionName, Uid: executionUID}}, false},
		{"absent Identity", nil, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			backend := &delegatedBackend{testing: t, identity: &identitypb.Identity{Name: executionName}}
			identities := &liveIdentityReader{response: test.identity}
			executor := newServiceProfileExecutor(t, contract.GroupSessions, backend, identities)
			request := requestFor(contract.ActionCreateSession, map[string]any{
				"target": target, "session_id": testSessionID, "spec": map[string]any{"harness": "HARNESS_CLAUDE", "model": "claude-sonnet", "cwd": "/workspace"},
			})
			request.ExecutionProfile = &executionprofile.Profile{Mode: executionprofile.ActionService}
			outcome, err := executor.Attempt(t.Context(), request)
			if err != nil || (outcome.State == store.ExecutionSucceeded) != test.dispatch || identities.lookup != executionName {
				t.Fatalf("outcome=%+v error=%v Identity lookup=%q", outcome, err, identities.lookup)
			}
			if !test.dispatch {
				if backend.openCalls != 0 {
					t.Fatalf("created a Session without a live target Identity: %v", backend.gotOpen)
				}
				return
			}
			if backend.openCalls != 1 || !proto.Equal(backend.gotOpen.GetIdentity(), &identitypb.Identity{Name: executionName, Uid: executionUID}) ||
				backend.gotOpen.GetSpec().GetPlacement().GetEnvironmentHosted().GetEnvironment().GetUid() != target.UID {
				t.Fatalf("CreateSession request = %v", backend.gotOpen)
			}
		})
	}
}

func TestServiceProfileCannotCancelAnotherSessionsInput(t *testing.T) {
	backend := &delegatedBackend{testing: t, lookup: &dispatcherpb.Dispatch{
		CommandId: testCommandID, SessionId: "55555555-5555-4555-8555-555555555555",
		Operation: commandpb.Operation_OPERATION_SUBMIT_INPUT, State: dispatcherpb.DeliveryState_DELIVERY_STATE_QUEUED_IN_DISPATCHER,
	}}
	executor := newServiceProfileExecutor(t, contract.GroupSessions, backend, nil)
	request := requestFor(contract.ActionCancelInput, map[string]any{"session_id": testSessionID, "command_id": testCommandID})
	request.ExecutionProfile = &executionprofile.Profile{Mode: executionprofile.ActionService}
	outcome, err := executor.Attempt(t.Context(), request)
	if err != nil || outcome.State != store.ExecutionFailed || outcome.Error.GetKind() != action_servicepb.ExecutionErrorKind_EXECUTION_ERROR_KIND_INPUT_NOT_FOUND || backend.cancels != 0 {
		t.Fatalf("outcome=%+v error=%v cancel calls=%d", outcome, err, backend.cancels)
	}
}

// TestQueuedDispatchFactsSurviveTheDirectRead covers recovery from an uncertain submit: the Dispatcher
// receipt keeps the delivery blocker and wake assessment that explain why the command is still queued.
func TestQueuedDispatchFactsSurviveTheDirectRead(t *testing.T) {
	backend := &delegatedBackend{testing: t, lookup: &dispatcherpb.Dispatch{
		CommandId: testCommandID, SessionId: testSessionID, Operation: commandpb.Operation_OPERATION_SUBMIT_INPUT,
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
	executor := newDelegatedExecutor(t, backend)
	outcome, err := executor.Attempt(t.Context(), requestFor(contract.ActionGetDispatch, map[string]any{"command_id": testCommandID}))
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
