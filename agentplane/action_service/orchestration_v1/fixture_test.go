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

	"github.com/agentydragon/ducktape/agentplane/action_service/internal/admission/catalog"
	"github.com/agentydragon/ducktape/agentplane/action_service/internal/store"
	"github.com/agentydragon/ducktape/agentplane/action_service/orchestration_v1/contract"
	"github.com/agentydragon/ducktape/agentplane/action_service/testing/executortest"
	"github.com/agentydragon/ducktape/agentplane/environments/testing/servicetest"
	environmentpb "github.com/agentydragon/ducktape/agentplane/environments/v1"

	"github.com/agentydragon/ducktape/agentplane/identity/auth"
	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	policyapi "github.com/agentydragon/ducktape/agentplane/policy/api/v1alpha1"
	policypb "github.com/agentydragon/ducktape/agentplane/policy/v1"
	"github.com/agentydragon/ducktape/agentplane/policy_controller/testing/policyservice"
	identitypb "github.com/agentydragon/ducktape/agentplane/proto/identity"
	dispatcherpb "github.com/agentydragon/ducktape/agentplane/session_dispatcher/dispatcher/api/session/session_dispatcherpb"
	"github.com/agentydragon/ducktape/agentplane/testing/grpcserver"
	"github.com/google/uuid"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/connectivity"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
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

var namespaces atomic.Int32

// TestMain runs PostgreSQL for PolicyService and the Sandbox records; each test works in a namespace of its own. No
// controller runs, so a launched Sandbox never starts.
func TestMain(m *testing.M) {
	os.Exit(servicetest.RunTests(func() int { return policyservice.RunTests(m.Run) }))
}

// fixture is a namespace holding the default and an extra PolicySet, an Executor launching there, and the
// PolicyService and Session Dispatcher it calls.
type fixture struct {
	namespace  string
	caller     store.IdentityCaller
	dispatcher *recordingDispatcher
	executor   *Executor
	// records are the Sandboxes EnvironmentService launched.
	records servicetest.Records
	// identities is PolicyService over namespace; Identities exist only through it, and tests read them with
	// getIdentity.
	identities *policyservice.Fixture
	policy     policypb.PolicyServiceClient
}

func newFixture(t *testing.T) fixture {
	t.Helper()
	namespace := fmt.Sprintf("orchestration-test-%d", namespaces.Add(1))
	dispatcher := &recordingDispatcher{openings: map[string]*dispatcherpb.Session{}}
	scheme := runtime.NewScheme()
	if err := corev1.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	// Launches read Sandbox records and their Identities only; no Pod or ServiceAccount exists here.
	objects := fake.NewClientBuilder().WithScheme(scheme).Build()
	identities := policyservice.New(t, namespace, peertls.ActionsURI)
	for _, name := range []string{testDefaultPolicy, testExtraPolicy} {
		identities.SeedDatabasePolicySet(t, name, policyapi.PolicySetSpec{Rules: []policyapi.Rule{{
			Type: "egress", Hosts: []string{"test.invalid"},
		}}})
	}
	policy := identities.Policy()
	records := servicetest.NewRecords(t)
	records.SeedTemplate(t, "test-template")
	environment := servicetest.Launcher(t, namespace, objects, identities, records)
	executor, err := NewExecutor(testGroup, catalog.OrchestrationBinding{
		Description: "test orchestration", Namespace: namespace,
		Presets: json.RawMessage(testPresets),
	}, policy, environment,
		dispatcherpb.NewSessionDispatcherClient(serve(t, func(s *grpc.Server) { dispatcherpb.RegisterSessionDispatcherServer(s, dispatcher) })),
		30*time.Second, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	caller := identities.CreateIdentityAndWait(t, "test-caller")
	return fixture{
		namespace: namespace, caller: store.IdentityCaller{Identity: store.Identity{Name: caller.Name, UID: caller.UID}},
		dispatcher: dispatcher, executor: executor, records: records,
		identities: identities, policy: policy,
	}
}

// sandbox reads the Environment from the same service the executor uses.
func (f fixture) sandbox(t *testing.T, name string) *environmentpb.EnvironmentDescriptor {
	t.Helper()
	sandbox := f.findSandbox(t, name)
	if sandbox == nil {
		t.Fatalf("Sandbox %s has no record", name)
	}
	return sandbox
}

func (f fixture) findSandbox(t *testing.T, name string) *environmentpb.EnvironmentDescriptor {
	t.Helper()
	response, err := f.executor.environment.ListEnvironments(t.Context(), &environmentpb.ListEnvironmentsRequest{Limit: 100})
	if err != nil {
		t.Fatal(err)
	}
	for _, sandbox := range response.GetItems() {
		if sandbox.GetTarget().GetName() == name {
			return sandbox
		}
	}
	return nil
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

// attempt runs one attempt at action as caller. Execute is attempt under worker.Hold, whose lease only the worker
// makes.
func (f fixture) attempt(t *testing.T, caller store.Caller, action, arguments string) executortest.Attempt {
	t.Helper()
	outcome, err := f.executor.attempt(t.Context(), store.ExecutionRequest{
		RequestID: uuid.New(), Action: store.ActionIdentity{Group: f.executor.group, Name: action},
		Arguments: json.RawMessage(arguments), Caller: caller,
	})
	return executortest.Attempt{T: t, Outcome: outcome, Err: err}
}

// launch launches a Sandbox of name as the fixture's caller, granting it grants.
func (f fixture) launch(t *testing.T, name string, grants ...string) contract.SandboxRef {
	t.Helper()
	arguments, err := json.Marshal(contract.LaunchArgs{Name: name, Template: "test-template", LauncherGrants: grants})
	if err != nil {
		t.Fatal(err)
	}
	return executortest.Result[Launched](f.attempt(t, f.caller, contract.ActionLaunchSandbox, string(arguments))).Sandbox
}

// sandboxIdentity is the exact Identity incarnation a launched Sandbox acts as: the Identity named after it.
func (f fixture) sandboxIdentity(t *testing.T, launched contract.SandboxRef) *identitypb.Identity {
	t.Helper()
	identity := f.getIdentity(t, launched.Name)
	return &identitypb.Identity{Name: identity.Name, Uid: string(identity.UID)}
}

// lookupIdentity reads the Identity name through PolicyService.
func (f fixture) lookupIdentity(t *testing.T, name string) (auth.Identity, bool) {
	t.Helper()
	response, err := f.policy.GetIdentity(t.Context(), &policypb.GetIdentityRequest{Name: name})
	if status.Code(err) == codes.NotFound {
		return auth.Identity{}, false
	}
	if err != nil {
		t.Fatalf("get Identity %q: %v", name, err)
	}
	named := response.GetIdentity().GetIdentity()
	return auth.Identity{Name: named.GetName(), UID: named.GetUid()}, true
}

// getIdentity is lookupIdentity for an Identity that must exist.
func (f fixture) getIdentity(t *testing.T, name string) auth.Identity {
	t.Helper()
	identity, found := f.lookupIdentity(t, name)
	if !found {
		t.Fatalf("Identity %q does not exist", name)
	}
	return identity
}

// createIdentity creates the Identity name through PolicyService.
func (f fixture) createIdentity(t *testing.T, name string) auth.Identity {
	t.Helper()
	created := f.identities.CreateIdentityAndWait(t, name)
	return created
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
func (f fixture) identityGrant(t *testing.T, identity auth.Identity) policyapi.PolicyBinding {
	t.Helper()
	owned := slices.DeleteFunc(f.identities.DatabasePolicyBindings(t), func(binding policyapi.PolicyBinding) bool {
		return !binding.OwnedByIdentity(types.UID(identity.UID))
	})
	if len(owned) != 1 {
		t.Fatalf("Identity %s owns %d PolicyBindings, want one", identity.Name, len(owned))
	}
	return owned[0]
}

// recordingDispatcher is a Session Dispatcher that records each command and answers with a Dispatch of it, or with
// refusal while that is set. Its reads answer from the openings and Dispatches a test has it hold.
type recordingDispatcher struct {
	dispatcherpb.UnimplementedSessionDispatcherServer
	mu       sync.Mutex
	requests []proto.Message
	refusal  error
	openings map[string]*dispatcherpb.Session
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

func (d *recordingDispatcher) SubmitInput(_ context.Context, request *dispatcherpb.SubmitInputRequest) (*dispatcherpb.SubmitInputResponse, error) {
	if err := d.record(request); err != nil {
		return nil, err
	}
	return &dispatcherpb.SubmitInputResponse{Dispatch: &dispatcherpb.Dispatch{
		CommandId: request.GetCommandId(), SessionId: request.GetSessionId(),
		State: dispatcherpb.DeliveryState_DELIVERY_STATE_QUEUED_IN_DISPATCHER,
	}}, nil
}

func (d *recordingDispatcher) hold(opening *dispatcherpb.Session) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if opening != nil {
		d.openings[opening.GetSessionId()] = opening
	}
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
