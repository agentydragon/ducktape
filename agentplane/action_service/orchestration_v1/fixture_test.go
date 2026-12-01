package orchestrationv1

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"slices"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/action_service/api/contracts/action_servicepb"
	"github.com/agentydragon/ducktape/agentplane/action_service/internal/admission/catalog"
	"github.com/agentydragon/ducktape/agentplane/action_service/internal/store"
	"github.com/agentydragon/ducktape/agentplane/action_service/orchestration_v1/contract"
	"github.com/agentydragon/ducktape/agentplane/environments/testing/servicetest"
	historypb "github.com/agentydragon/ducktape/agentplane/history_service/api/history/history_servicepb"
	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	policyapi "github.com/agentydragon/ducktape/agentplane/policy/api/v1alpha1"
	policypb "github.com/agentydragon/ducktape/agentplane/policy/v1"
	"github.com/agentydragon/ducktape/agentplane/policy_controller/testing/policyservice"
	identitypb "github.com/agentydragon/ducktape/agentplane/proto/identity"
	sandboxapi "github.com/agentydragon/ducktape/agentplane/sandboxes/api"
	dispatcherpb "github.com/agentydragon/ducktape/agentplane/session_dispatcher/dispatcher/api/session/session_dispatcherpb"
	"github.com/agentydragon/ducktape/agentplane/testing/grpcserver"
	"github.com/agentydragon/ducktape/agentplane/testing/kubeapiserver"
	"github.com/google/uuid"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/connectivity"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

const (
	testGroup         = "orchestration_v1"
	testDefaultPolicy = "test-default-policy"
	testExtraPolicy   = "test-extra-policy"
	testPresets       = `{"test-preset": {
		"title": "Test preset",
		"launch": {"template": "test-template", "policy_sets": ["test-extra-policy"]},
		"create_session": {"spec": {"harness": "HARNESS_CODEX", "model": "test-model", "cwd": "/test/{session_id}"}}
	}}`
)

var (
	server     *kubeapiserver.Server
	kube       client.Client
	namespaces atomic.Int32
)

// TestMain runs one API server for every test; each test works in a namespace of its own. No controller runs, so a
// launched Sandbox never starts and nothing is garbage-collected.
func TestMain(m *testing.M) {
	os.Exit(policyservice.RunTests(func() int {
		return kubeapiserver.Run(m, func(started *kubeapiserver.Server) error {
			server = started
			scheme := runtime.NewScheme()
			for _, add := range []func(*runtime.Scheme) error{sandboxapi.AddToScheme, policyapi.AddToScheme, corev1.AddToScheme} {
				if err := add(scheme); err != nil {
					return err
				}
			}
			var err error
			kube, err = client.New(started.Config, client.Options{Scheme: scheme})
			return err
		})
	}))
}

// fixture is a namespace holding the default and an extra PolicySet, an Executor launching there, and the
// PolicyService, Session Dispatcher and History Service it calls.
type fixture struct {
	namespace  string
	caller     store.ServiceAccount
	dispatcher *recordingDispatcher
	history    *fakeHistory
	executor   *Executor
	// identities is PolicyService over namespace; Identities exist only through it, and tests read them with
	// getIdentity.
	identities *policyservice.Fixture
	policy     policypb.PolicyServiceClient
}

func newFixture(t *testing.T) fixture {
	t.Helper()
	namespace := fmt.Sprintf("orchestration-test-%d", namespaces.Add(1))
	ctx := t.Context()
	if _, err := server.Clientset.CoreV1().Namespaces().Create(ctx, &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: namespace}}, metav1.CreateOptions{}); err != nil {
		t.Fatal(err)
	}
	dispatcher := &recordingDispatcher{openings: map[string]*dispatcherpb.Session{}}
	history := &fakeHistory{summaries: map[string]*historypb.SessionSummary{}}
	objects, err := client.NewWithWatch(server.Config, client.Options{Scheme: kube.Scheme()})
	if err != nil {
		t.Fatal(err)
	}
	identities := policyservice.NewWithDatabasePolicies(t, objects, namespace, peertls.ActionsURI)
	for _, name := range []string{testDefaultPolicy, testExtraPolicy} {
		identities.SeedDatabasePolicySet(t, name, policyapi.PolicySetSpec{Rules: []policyapi.Rule{{
			Type: "egress", Hosts: []string{"test.invalid"},
		}}})
	}
	policy := identities.Policy()
	environment := servicetest.Launcher(t, namespace, objects, identities)
	executor, err := NewExecutor(testGroup, catalog.OrchestrationBinding{
		Description: "test orchestration", Namespace: namespace,
		Presets: json.RawMessage(testPresets),
	}, kube, policy, environment,
		dispatcherpb.NewSessionDispatcherClient(serve(t, func(s *grpc.Server) { dispatcherpb.RegisterSessionDispatcherServer(s, dispatcher) })),
		historypb.NewHistoryServiceClient(serve(t, func(s *grpc.Server) { historypb.RegisterHistoryServiceServer(s, history) })), 30*time.Second, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	return fixture{
		namespace: namespace, caller: store.ServiceAccount{Namespace: namespace, Name: "test-caller"},
		dispatcher: dispatcher, history: history, executor: executor,
		identities: identities, policy: policy,
	}
}

// serve starts the registered in-memory services and returns a ready connection.
func serve(t *testing.T, register func(*grpc.Server), serverOptions ...grpc.ServerOption) *grpc.ClientConn {
	t.Helper()
	grpcServer := grpc.NewServer(serverOptions...)
	register(grpcServer)
	connection := grpcserver.ConnectInMemory(t, grpcServer)
	connection.Connect()
	readyCtx, cancelReady := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancelReady()
	state := connection.GetState()
	for state != connectivity.Ready {
		if !connection.WaitForStateChange(readyCtx, state) {
			t.Fatalf("gRPC fixture connection did not become ready from %s: %v", state, readyCtx.Err())
		}
		state = connection.GetState()
	}
	return connection
}

// attempted is how one attempt ended.
type attempted struct {
	t       *testing.T
	outcome store.ExecutionOutcome
	err     error
}

// attempt runs one attempt at action as caller. Execute is attempt under worker.Hold, whose lease only the worker
// makes.
func (f fixture) attempt(t *testing.T, caller store.ServiceAccount, action, arguments string) attempted {
	t.Helper()
	outcome, err := f.executor.attempt(t.Context(), store.ExecutionRequest{
		RequestID: uuid.New(), Action: store.ActionIdentity{Group: f.executor.group, Name: action},
		Arguments: json.RawMessage(arguments), Caller: store.ServiceAccountCaller{Account: caller},
	})
	return attempted{t, outcome, err}
}

// launch launches a Sandbox of name as the fixture's caller, granting it grants.
func (f fixture) launch(t *testing.T, name string, grants ...string) contract.SandboxRef {
	t.Helper()
	arguments, err := json.Marshal(contract.LaunchArgs{Name: name, Template: "test-template", LauncherGrants: grants})
	if err != nil {
		t.Fatal(err)
	}
	return resultOf[Launched](f.attempt(t, f.caller, contract.ActionLaunchSandbox, string(arguments))).Sandbox
}

// sandboxIdentity is the exact Identity incarnation a launched Sandbox acts as: the Identity named after it.
func (f fixture) sandboxIdentity(t *testing.T, launched contract.SandboxRef) *identitypb.Identity {
	t.Helper()
	identity := f.getIdentity(t, launched.Name)
	return &identitypb.Identity{Name: identity.Name, Uid: string(identity.UID)}
}

// lookupIdentity reads the Identity name through PolicyService.
func (f fixture) lookupIdentity(t *testing.T, name string) (*policyapi.Identity, bool) {
	t.Helper()
	response, err := f.policy.GetIdentity(t.Context(), &policypb.GetIdentityRequest{Name: name})
	if status.Code(err) == codes.NotFound {
		return nil, false
	}
	if err != nil {
		t.Fatalf("get Identity %q: %v", name, err)
	}
	named := response.GetIdentity().GetIdentity()
	return &policyapi.Identity{ObjectMeta: metav1.ObjectMeta{Namespace: named.GetNamespace(), Name: named.GetName(), UID: types.UID(named.GetUid())}}, true
}

// getIdentity is lookupIdentity for an Identity that must exist.
func (f fixture) getIdentity(t *testing.T, name string) *policyapi.Identity {
	t.Helper()
	identity, found := f.lookupIdentity(t, name)
	if !found {
		t.Fatalf("Identity %q does not exist", name)
	}
	return identity
}

// createIdentity creates the Identity name through PolicyService.
func (f fixture) createIdentity(t *testing.T, name string) *policyapi.Identity {
	t.Helper()
	created := f.identities.CreateIdentityAndWait(t, name)
	return &policyapi.Identity{ObjectMeta: metav1.ObjectMeta{Namespace: f.namespace, Name: created.Name, UID: types.UID(created.UID)}}
}

func (f fixture) policySet(t *testing.T, name string) policyapi.PolicySet {
	t.Helper()
	for _, set := range f.identities.DatabasePolicySets(t) {
		if set.Name == name {
			return set
		}
	}
	t.Fatalf("PolicySet %q is missing", name)
	return policyapi.PolicySet{}
}

func (f fixture) policyBinding(t *testing.T, name string) policyapi.PolicyBinding {
	t.Helper()
	for _, binding := range f.identities.DatabasePolicyBindings(t) {
		if binding.Name == name {
			return binding
		}
	}
	t.Fatalf("PolicyBinding %q is missing", name)
	return policyapi.PolicyBinding{}
}

// identityGrant is the one PolicyBinding identity owns: the grant of a launch's PolicySets.
func (f fixture) identityGrant(t *testing.T, identity *policyapi.Identity) policyapi.PolicyBinding {
	t.Helper()
	owned := slices.DeleteFunc(f.identities.DatabasePolicyBindings(t), func(binding policyapi.PolicyBinding) bool {
		return !binding.OwnedByIdentity(identity.UID)
	})
	if len(owned) != 1 {
		t.Fatalf("Identity %s owns %d PolicyBindings, want one", identity.Name, len(owned))
	}
	return owned[0]
}

// resultOf is the result of an attempt that succeeded.
func resultOf[T any](a attempted) T {
	a.t.Helper()
	if a.err != nil || a.outcome.State != store.ExecutionSucceeded {
		a.t.Fatalf("attempt = %s %s, %v; want it to succeed", a.outcome.State, a.outcome.Error, a.err)
	}
	var result T
	if err := json.Unmarshal(a.outcome.Result, &result); err != nil {
		a.t.Fatal(err)
	}
	return result
}

// failure is the kind of an attempt that failed with a reason the caller can act on.
func (a attempted) failure() action_servicepb.ExecutionErrorKind {
	a.t.Helper()
	if a.err != nil || a.outcome.State != store.ExecutionFailed {
		a.t.Fatalf("attempt = %s %s, %v; want it to fail", a.outcome.State, a.outcome.Result, a.err)
	}
	return a.outcome.Error.GetKind()
}

// recordingDispatcher is a Session Dispatcher that records each command and answers with a Dispatch of it, or with
// refusal while that is set. Its reads answer from the openings and Dispatches a test has it hold.
type recordingDispatcher struct {
	dispatcherpb.UnimplementedSessionDispatcherServer
	mu         sync.Mutex
	requests   []proto.Message
	refusal    error
	openings   map[string]*dispatcherpb.Session
	dispatches []*dispatcherpb.Dispatch
}

func (d *recordingDispatcher) record(request proto.Message) error {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.requests = append(d.requests, request)
	return d.refusal
}

func (d *recordingDispatcher) refuse(err error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.refusal = err
}

// received are the requests the Dispatcher was sent, in order.
func (d *recordingDispatcher) received() []proto.Message {
	d.mu.Lock()
	defer d.mu.Unlock()
	return append([]proto.Message{}, d.requests...)
}

func (d *recordingDispatcher) CreateSession(_ context.Context, request *dispatcherpb.CreateSessionRequest) (*dispatcherpb.CreateSessionResponse, error) {
	if err := d.record(request); err != nil {
		return nil, err
	}
	opening := &dispatcherpb.Session{
		SessionId: request.GetSessionId(), Status: &dispatcherpb.SessionStatus{Materialization: dispatcherpb.SessionStatus_SESSION_MATERIALIZATION_WAITING},
	}
	opening.Placement = request.GetSpec().GetPlacement()
	return &dispatcherpb.CreateSessionResponse{Session: opening}, nil
}

func (d *recordingDispatcher) SubmitInput(_ context.Context, request *dispatcherpb.SubmitInputRequest) (*dispatcherpb.SubmitInputResponse, error) {
	if err := d.record(request); err != nil {
		return nil, err
	}
	return &dispatcherpb.SubmitInputResponse{Dispatch: &dispatcherpb.Dispatch{
		CommandId: request.GetCommandId(), SessionId: request.GetSessionId(),
		SandboxUid: request.GetExpectedSandboxUid(), State: dispatcherpb.DeliveryState_DELIVERY_STATE_QUEUED_IN_DISPATCHER,
	}}, nil
}

// hold has the Dispatcher hold opening, and dispatches after those it holds.
func (d *recordingDispatcher) hold(opening *dispatcherpb.Session, dispatches ...*dispatcherpb.Dispatch) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if opening != nil {
		d.openings[opening.GetSessionId()] = opening
	}
	d.dispatches = append(d.dispatches, dispatches...)
}

func (d *recordingDispatcher) GetSession(_ context.Context, request *dispatcherpb.GetSessionRequest) (*dispatcherpb.GetSessionResponse, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	opening, held := d.openings[request.GetSessionId()]
	if !held {
		return nil, status.Error(codes.NotFound, "dispatch not found")
	}
	return &dispatcherpb.GetSessionResponse{Session: opening}, nil
}

// ListDispatches answers a Session's Dispatches, oldest first.
func (d *recordingDispatcher) ListDispatches(_ context.Context, request *dispatcherpb.ListDispatchesRequest) (*dispatcherpb.ListDispatchesResponse, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	response := &dispatcherpb.ListDispatchesResponse{}
	for _, dispatch := range d.dispatches {
		if dispatch.GetSessionId() == request.GetFilter().GetSessionId() {
			response.Dispatches = append(response.Dispatches, dispatch)
		}
	}
	return response, nil
}

func (d *recordingDispatcher) InterruptTurn(_ context.Context, request *dispatcherpb.InterruptTurnRequest) (*dispatcherpb.InterruptTurnResponse, error) {
	if err := d.record(request); err != nil {
		return nil, err
	}
	return &dispatcherpb.InterruptTurnResponse{Dispatch: &dispatcherpb.Dispatch{CommandId: request.GetCommandId(), SessionId: request.GetSessionId(), State: dispatcherpb.DeliveryState_DELIVERY_STATE_QUEUED_IN_DISPATCHER}}, nil
}

// fakeHistory is a History Service holding the summaries a test gives it, or refusing every read while refusal is set.
type fakeHistory struct {
	historypb.UnimplementedHistoryServiceServer
	mu        sync.Mutex
	summaries map[string]*historypb.SessionSummary
	refusal   error
	follow    func(*historypb.FollowSessionRequest, grpc.ServerStreamingServer[historypb.FollowSessionResponse]) error
}

func (h *fakeHistory) hold(summaries ...*historypb.SessionSummary) {
	h.mu.Lock()
	defer h.mu.Unlock()
	for _, summary := range summaries {
		h.summaries[summary.GetSessionId()] = summary
	}
}

func (h *fakeHistory) refuse(err error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.refusal = err
}

func (h *fakeHistory) GetSessionSummary(_ context.Context, request *historypb.GetSessionSummaryRequest) (*historypb.SessionSummary, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.refusal != nil {
		return nil, h.refusal
	}
	summary, held := h.summaries[request.GetSessionId()]
	if !held {
		return nil, status.Error(codes.NotFound, "session history not found")
	}
	return summary, nil
}

// BatchGetSessionSummaries refuses more than 200 Sessions, as the History Service does.
func (h *fakeHistory) BatchGetSessionSummaries(_ context.Context, request *historypb.BatchGetSessionSummariesRequest) (*historypb.BatchGetSessionSummariesResponse, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.refusal != nil {
		return nil, h.refusal
	}
	if len(request.GetSessionIds()) > 200 {
		return nil, status.Error(codes.InvalidArgument, "too many Sessions in one summary read")
	}
	response := &historypb.BatchGetSessionSummariesResponse{}
	for _, id := range request.GetSessionIds() {
		if summary, held := h.summaries[id]; held {
			response.Summaries = append(response.Summaries, summary)
		}
	}
	return response, nil
}

// FindSessions finds by Sandbox UID only, the one match the executor uses.
func (h *fakeHistory) FindSessions(_ context.Context, request *historypb.FindSessionsRequest) (*historypb.FindSessionsResponse, error) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.refusal != nil {
		return nil, h.refusal
	}
	response := &historypb.FindSessionsResponse{}
	for id, summary := range h.summaries {
		if summary.GetSandbox().GetUid() == request.GetSandboxUid() {
			response.Sessions = append(response.Sessions, &historypb.SessionSandbox{SessionId: id, Sandbox: summary.GetSandbox()})
		}
	}
	return response, nil
}

func (h *fakeHistory) FollowSession(request *historypb.FollowSessionRequest, stream grpc.ServerStreamingServer[historypb.FollowSessionResponse]) error {
	h.mu.Lock()
	follow, refused := h.follow, h.refusal
	h.mu.Unlock()
	if refused != nil {
		return refused
	}
	if follow == nil {
		return status.Error(codes.Unimplemented, "no test follow")
	}
	return follow(request, stream)
}
