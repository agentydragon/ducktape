package sessions_test

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/action_service/internal/serviceexec"
	"github.com/agentydragon/ducktape/agentplane/github_observer/api/readspb"
	"github.com/agentydragon/ducktape/agentplane/subscriptions/api/notificationspb"

	"github.com/agentydragon/ducktape/agentplane/action_service/api/action_servicepb"
	"github.com/agentydragon/ducktape/agentplane/action_service/client/executionprofile"
	envcontract "github.com/agentydragon/ducktape/agentplane/action_service/environments/contract"
	"github.com/agentydragon/ducktape/agentplane/action_service/internal/store"
	"github.com/agentydragon/ducktape/agentplane/action_service/internal/worker"
	sessiondispatcher "github.com/agentydragon/ducktape/agentplane/action_service/session_dispatcher"
	"github.com/agentydragon/ducktape/agentplane/action_service/session_dispatcher/contract"
	"github.com/agentydragon/ducktape/agentplane/action_service/testing/executortest"
	serviceexectest "github.com/agentydragon/ducktape/agentplane/action_service/testing/serviceexec"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/api/environmentpb"
	dispatcherpb "github.com/agentydragon/ducktape/agentplane/controlplane/session_dispatcher/api/session_dispatcherpb"
	"github.com/agentydragon/ducktape/agentplane/policy/api/policypb"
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

func TestOpenForwardsRecordedCallerAndReturnsTypedSession(t *testing.T) {
	backend := &serviceexectest.RecordingBackend{T: t}
	executor := serviceexectest.NewDelegatedExecutor(t, backend, sessiondispatcher.NewExecutor, false)
	request := requestFor("create", map[string]any{
		"target":                  map[string]string{"name": serviceexectest.CallerName, "uid": "sandbox-uid-1"},
		"session_id":              serviceexectest.SessionID,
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
	if backend.GotOpen == nil || backend.GotOpen.GetSessionId() != serviceexectest.SessionID || backend.GotOpen.GetIdentity().GetName() != "test-identity" || backend.GotOpen.GetIdentity().GetUid() != "test-identity-uid" || backend.GotOpen.GetSpec().GetPlacement().GetEnvironmentHosted().GetEnvironment().GetUid() != "sandbox-uid-1" ||
		backend.GotOpen.GetSpec().GetInstructions() != "Investigate the child task." || backend.GotOpen.GetSpec().GetCwd() != "/workspace/"+serviceexectest.SessionID {
		t.Fatalf("CreateSession request = %v", backend.GotOpen)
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
	if result.Session.SessionID != serviceexectest.SessionID || result.Session.Placement.EnvironmentHosted.Environment.UID != "sandbox-uid-1" || result.Session.Status.Materialization != "MATERIALIZATION_WAITING" {
		t.Fatalf("opening result = %+v", result.Session)
	}
}

func TestAttachResolvesOnlyMissingNamesAndPreservesGeneration(t *testing.T) {
	const uid = "33333333-3333-4333-8333-333333333333"
	for _, named := range []bool{false, true} {
		backend := &serviceexectest.RecordingBackend{T: t}
		executor := serviceexectest.NewDelegatedExecutor(t, backend, sessiondispatcher.NewExecutor, false)
		args := map[string]any{"session_id": serviceexectest.SessionID, "expected_generation": 7, "environment_uid": uid}
		wantName := serviceexectest.CallerName
		if named {
			wantName = "original-destination"
			args["environment_name"] = wantName
		}
		outcome, err := executor.Attempt(t.Context(), requestFor("attach", args))
		if err != nil || outcome.State != store.ExecutionSucceeded {
			t.Fatalf("attach: outcome=%+v err=%v", outcome, err)
		}
		if named && backend.GotGet != nil || !named && backend.GotGet.GetEnvironmentUid() != uid {
			t.Fatalf("named=%v: lookup=%v", named, backend.GotGet)
		}
		got := backend.GotAttach
		if got.GetSessionId() != serviceexectest.SessionID || got.GetExpectedGeneration() != 7 || got.GetDestination().GetUid() != uid || got.GetDestination().GetName() != wantName {
			t.Fatalf("named=%v: attach request=%v", named, got)
		}
	}
}

func TestOpenUnknownOutcomeIsNotRetried(t *testing.T) {
	backend := &serviceexectest.RecordingBackend{T: t, OpenErr: status.Error(codes.Unavailable, "private backend detail")}
	executor := serviceexectest.NewDelegatedExecutor(t, backend, sessiondispatcher.NewExecutor, false)
	_, err := executor.Attempt(t.Context(), requestFor("create", map[string]any{
		"target":     map[string]string{"name": "sandbox-one", "uid": "sandbox-uid-1"},
		"session_id": serviceexectest.SessionID,
		"spec":       map[string]any{"harness": "HARNESS_CLAUDE", "model": "model", "cwd": "/workspace"},
	}))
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

func TestCancelRequiresTheDurableReceiptToMatchTheSuppliedSession(t *testing.T) {
	for _, test := range []struct {
		name          string
		sessionID     string
		wantCancels   int
		wantSucceeded bool
	}{
		{name: "matching receipt", sessionID: serviceexectest.SessionID, wantCancels: 1, wantSucceeded: true},
		{name: "different session", sessionID: "55555555-5555-4555-8555-555555555555", wantCancels: 0},
	} {
		t.Run(test.name, func(t *testing.T) {
			backend := &serviceexectest.RecordingBackend{T: t, Lookup: &dispatcherpb.Dispatch{
				CommandId: serviceexectest.CommandID, SessionId: serviceexectest.SessionID, Operation: commandpb.Operation_OPERATION_SUBMIT_INPUT,
				State: dispatcherpb.DeliveryState_DELIVERY_STATE_QUEUED_IN_DISPATCHER,
			}}
			executor := serviceexectest.NewDelegatedExecutor(t, backend, sessiondispatcher.NewExecutor, false)
			outcome, err := executor.Attempt(t.Context(), requestFor("cancel_input", map[string]string{
				"session_id": test.sessionID, "command_id": serviceexectest.CommandID,
			}))
			if err != nil {
				t.Fatal(err)
			}
			if backend.Cancels != test.wantCancels || (outcome.State == store.ExecutionSucceeded) != test.wantSucceeded {
				t.Fatalf("outcome=%+v cancel calls=%d, want success %v and %d cancel calls", outcome, backend.Cancels, test.wantSucceeded, test.wantCancels)
			}
		})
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
	dispatcherpb.UnimplementedSessionDispatcherServer
	command *dispatcherpb.ChangeModelRequest
}

func (b *serviceProfileBackend) ChangeModel(_ context.Context, request *dispatcherpb.ChangeModelRequest) (*dispatcherpb.ChangeModelResponse, error) {
	b.command = request
	return &dispatcherpb.ChangeModelResponse{Dispatch: &dispatcherpb.Dispatch{CommandId: request.CommandId}}, nil
}

func TestServiceProfileDispatchesBySessionWithoutEnvironment(t *testing.T) {
	backend := &serviceProfileBackend{}
	server := grpc.NewServer()
	dispatcherpb.RegisterSessionDispatcherServer(server, backend)
	conn := grpcserver.ConnectInMemory(t, server)
	executor, err := sessiondispatcher.NewExecutor(serviceexectest.Peers{}, serviceexectest.Peers{
		Dispatcher: dispatcherpb.NewSessionDispatcherClient(conn),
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
	target := envcontract.TargetRef{Name: serviceexectest.CallerName, UID: "sandbox-uid-1"}
	for _, test := range []struct {
		name     string
		identity *policypb.Identity
		dispatch bool
	}{
		{"live target Identity", &policypb.Identity{Identity: &policypb.PolicyResourceIdentity{Namespace: serviceexectest.CallerNamespace, Name: executionName, Uid: executionUID}}, true},
		{"deleting Identity", &policypb.Identity{Identity: &policypb.PolicyResourceIdentity{Namespace: serviceexectest.CallerNamespace, Name: executionName, Uid: executionUID}, DeletionTimestamp: timestamppb.Now()}, false},
		{"same-name successor", &policypb.Identity{Identity: &policypb.PolicyResourceIdentity{Namespace: serviceexectest.CallerNamespace, Name: executionName, Uid: "successor-uid"}}, false},
		{"absent Identity", nil, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			backend := &serviceexectest.RecordingBackend{T: t, Identity: &identitypb.Identity{Name: executionName, Uid: executionUID}}
			identities := &liveIdentityReader{response: test.identity}
			executor := serviceexectest.NewServiceProfileExecutor(t, backend, sessiondispatcher.NewExecutor, identities, false)
			request := requestFor(contract.ActionCreateSession, map[string]any{
				"target": target, "session_id": serviceexectest.SessionID, "spec": map[string]any{"harness": "HARNESS_CLAUDE", "model": "claude-sonnet", "cwd": "/workspace"},
			})
			request.ExecutionProfile = &executionprofile.Profile{Mode: executionprofile.ActionService}
			outcome, err := executor.Attempt(t.Context(), request)
			if err != nil || (outcome.State == store.ExecutionSucceeded) != test.dispatch || identities.lookup != executionName {
				t.Fatalf("outcome=%+v error=%v Identity lookup=%q", outcome, err, identities.lookup)
			}
			if !test.dispatch {
				if backend.OpenCalls != 0 {
					t.Fatalf("created a Session without a live target Identity: %v", backend.GotOpen)
				}
				return
			}
			if backend.OpenCalls != 1 || !proto.Equal(backend.GotOpen.GetIdentity(), &identitypb.Identity{Name: executionName, Uid: executionUID}) ||
				backend.GotOpen.GetSpec().GetPlacement().GetEnvironmentHosted().GetEnvironment().GetUid() != target.UID {
				t.Fatalf("CreateSession request = %v", backend.GotOpen)
			}
		})
	}
}

func TestServiceProfileCannotCancelAnotherSessionsInput(t *testing.T) {
	backend := &serviceexectest.RecordingBackend{T: t, Lookup: &dispatcherpb.Dispatch{
		CommandId: serviceexectest.CommandID, SessionId: "55555555-5555-4555-8555-555555555555",
		Operation: commandpb.Operation_OPERATION_SUBMIT_INPUT, State: dispatcherpb.DeliveryState_DELIVERY_STATE_QUEUED_IN_DISPATCHER,
	}}
	executor := serviceexectest.NewServiceProfileExecutor(t, backend, sessiondispatcher.NewExecutor, nil, false)
	request := requestFor(contract.ActionCancelInput, map[string]any{"session_id": serviceexectest.SessionID, "command_id": serviceexectest.CommandID})
	request.ExecutionProfile = &executionprofile.Profile{Mode: executionprofile.ActionService}
	outcome, err := executor.Attempt(t.Context(), request)
	if err != nil || outcome.State != store.ExecutionFailed || outcome.Error.GetKind() != action_servicepb.ExecutionErrorKind_EXECUTION_ERROR_KIND_INPUT_NOT_FOUND || backend.Cancels != 0 {
		t.Fatalf("outcome=%+v error=%v cancel calls=%d", outcome, err, backend.Cancels)
	}
}

// TestQueuedDispatchFactsSurviveTheDirectRead covers recovery from an uncertain submit: the Dispatcher
// receipt keeps the delivery blocker and wake assessment that explain why the command is still queued.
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
		Environment: environmentpb.NewEnvironmentServiceClient(nil),
		Dispatcher:  dispatcherpb.NewSessionDispatcherClient(nil),
		Identities:  policypb.NewPolicyServiceClient(nil),
	}, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	actions := executor.Actions()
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
	if want := []string{"attach", "cancel_input", "change_model", "change_reasoning_effort", "create", "get_dispatch", "get_github_watch", "get_session", "interrupt_turn", "list_sessions", "submit_input"}; !slices.Equal(got, want) {
		t.Fatalf("offered actions = %v, want %v", got, want)
	}
	for _, action := range got {
		for _, mode := range []executionprofile.Mode{executionprofile.CallerIdentity, executionprofile.ActionService} {
			want := action != contract.ActionGitHubWatch || mode == executionprofile.CallerIdentity
			if executor.SupportsExecutionProfile(action, mode) != want {
				t.Errorf("action %s support for %s: want %t", action, mode, want)
			}
		}
	}
}

type observationClient struct {
	readspb.GitHubObservationsClient
	calls int
}

func (c *observationClient) GetPullRequest(_ context.Context, w *readspb.GetPullRequestRequest, _ ...grpc.CallOption) (*readspb.GetPullRequestResponse, error) {
	c.calls++
	if w.SubscriptionId != serviceexectest.CommandID {
		return nil, status.Error(codes.NotFound, "unknown watch")
	}
	return &readspb.GetPullRequestResponse{PullRequest: &readspb.PullRequestSnapshot{Repository: "org/repo", Number: 7, HeadSha: "abc", Checks: []*readspb.Check{{Conclusion: "failure"}}, Reviews: []*readspb.Review{{State: "APPROVED"}}, ReviewList: &readspb.Freshness{CheckedAtUnixMillis: new(int64(123))}}}, nil
}

func (c *observationClient) GetBranch(_ context.Context, _ *readspb.GetBranchRequest, _ ...grpc.CallOption) (*readspb.GetBranchResponse, error) {
	c.calls++
	return &readspb.GetBranchResponse{Branch: &readspb.BranchSnapshot{Repository: "org/repo", Branch: "main", HeadSha: new("def")}}, nil
}

func TestGitHubWatchUsesDelegatedSubscription(t *testing.T) {
	for _, tc := range []struct {
		name      string
		branch    string
		wantCalls int
		want      string
	}{
		{"pull request", "", 1, "APPROVED"}, {"branch", "main", 1, "def"}, {"branch mismatch", "Main", 1, ""}, {"not owned", "", 0, ""}, {"cancelled", "", 0, ""}, {"expired", "", 0, ""}, {"pending", "", 0, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			subject := &notificationspb.GitHubSubject{Subject: &notificationspb.GitHubSubject_PullRequest{PullRequest: &notificationspb.PullRequestSubject{Number: 7}}}
			if tc.branch != "" {
				subject.Subject = &notificationspb.GitHubSubject_Branch{Branch: &notificationspb.BranchSubject{Name: tc.branch}}
			}
			sub := &dispatcherpb.MailboxSubscription{SessionId: serviceexectest.SessionID, SubscriptionId: serviceexectest.CommandID, Accepted: new(true), ExpiresAt: timestamppb.New(time.Now().Add(time.Hour)), Source: &notificationspb.Source{Provider: &notificationspb.Source_Github{Github: &notificationspb.GitHubSource{Repository: "Org/Repo", Subject: subject}}}}
			switch tc.name {
			case "not owned":
				sub = nil
			case "cancelled":
				sub.Cancelled = true
			case "expired":
				sub.ExpiresAt = timestamppb.New(time.Now().Add(-time.Hour))
			case "pending":
				sub.Accepted = nil
			}
			observer := new(observationClient)
			executor := serviceexectest.NewDelegatedExecutor(t, &serviceexectest.RecordingBackend{Subscription: sub}, func(caller, service serviceexec.Peers, budget time.Duration) (*serviceexec.Executor, error) {
				caller.Observations = observer
				return sessiondispatcher.NewExecutor(caller, service, budget)
			}, false)
			outcome, err := executor.Attempt(t.Context(), requestFor(contract.ActionGitHubWatch, map[string]string{"session_id": serviceexectest.SessionID, "subscription_id": serviceexectest.CommandID}))
			if err != nil || observer.calls != tc.wantCalls || (outcome.State == store.ExecutionSucceeded) != (tc.want != "") || !strings.Contains(string(outcome.Result), tc.want) {
				t.Fatalf("calls=%d outcome=%+v err=%v", observer.calls, outcome, err)
			}
			if tc.name == "pull request" && (!strings.Contains(string(outcome.Result), "failure") || !strings.Contains(string(outcome.Result), "checked_at_unix_millis")) {
				t.Fatalf("missing checks or freshness: %s", outcome.Result)
			}
		})
	}
}
