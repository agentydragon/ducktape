package orchestrationv1

import (
	"encoding/json"
	"fmt"
	"os"
	"slices"
	"sync/atomic"
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/action_service/internal/admission/catalog"
	"github.com/agentydragon/ducktape/agentplane/action_service/internal/store"
	"github.com/agentydragon/ducktape/agentplane/action_service/orchestration_v1/contract"
	"github.com/agentydragon/ducktape/agentplane/action_service/testing/executortest"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/api/environmentpb"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/testing/servicetest"
	resourcepb "github.com/agentydragon/ducktape/agentplane/policy/api/resourcev1"

	"github.com/agentydragon/ducktape/agentplane/identity/auth"
	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	"github.com/agentydragon/ducktape/agentplane/policy/api/policypb"
	"github.com/agentydragon/ducktape/agentplane/policy/client/resolution"
	"github.com/agentydragon/ducktape/agentplane/policy/testing/policyservice"
	identitypb "github.com/agentydragon/ducktape/agentplane/proto/identity"
	"github.com/google/uuid"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/runtime"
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
	namespace string
	caller    store.IdentityCaller
	executor  *Executor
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
	scheme := runtime.NewScheme()
	if err := corev1.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	// Launches read Sandbox records and their Identities only; no Pod or ServiceAccount exists here.
	objects := fake.NewClientBuilder().WithScheme(scheme).Build()
	identities := policyservice.New(t, namespace, peertls.ActionsURI)
	for _, name := range []string{testDefaultPolicy, testExtraPolicy} {
		identities.SeedDatabasePolicySet(t, name, &resourcepb.PolicySetSpec{Grants: []*resourcepb.Grant{{Permission: &resourcepb.Grant_Http{Http: &resourcepb.HttpAccess{Hosts: []string{"test.invalid"}}}}}})
	}
	policy := identities.Policy()
	records := servicetest.NewRecords(t)
	records.SeedTemplate(t, "test-template")
	environment := servicetest.Launcher(t, namespace, objects, identities, records)
	executor, err := NewExecutor(testGroup, catalog.OrchestrationBinding{
		Description: "test orchestration", Namespace: namespace,
		Presets: json.RawMessage(testPresets),
	}, policy, environment,
		30*time.Second, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	caller := identities.CreateIdentityAndWait(t, "test-caller")
	return fixture{
		namespace: namespace, caller: store.IdentityCaller{Identity: store.Identity{Name: caller.Name, UID: caller.UID}},
		executor: executor, records: records,
		identities: identities, policy: policy,
	}
}

// environment reads the Environment from the same service the executor uses.
func (f fixture) environment(t *testing.T, name string) *environmentpb.EnvironmentDescriptor {
	t.Helper()
	environment := f.findEnvironment(t, name)
	if environment == nil {
		t.Fatalf("Sandbox %s has no record", name)
	}
	return environment
}

func (f fixture) findEnvironment(t *testing.T, name string) *environmentpb.EnvironmentDescriptor {
	t.Helper()
	response, err := f.executor.environment.ListEnvironments(t.Context(), &environmentpb.ListEnvironmentsRequest{Limit: 100})
	if err != nil {
		t.Fatal(err)
	}
	for _, environment := range response.GetItems() {
		if environment.GetName() == name {
			return environment
		}
	}
	return nil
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
func (f fixture) launch(t *testing.T, name string, grants ...string) contract.EnvironmentRef {
	t.Helper()
	arguments, err := json.Marshal(contract.LaunchArgs{Name: name, Template: "test-template", LauncherGrants: grants})
	if err != nil {
		t.Fatal(err)
	}
	return executortest.Result[Launched](f.attempt(t, f.caller, contract.ActionLaunchSandbox, string(arguments))).Environment
}

// environmentIdentity is the exact Identity incarnation a launched Sandbox acts as: the Identity named after it.
func (f fixture) environmentIdentity(t *testing.T, launched contract.EnvironmentRef) *identitypb.Identity {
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

func (f fixture) policySet(t *testing.T, name string) policyservice.StoredPolicySet {
	t.Helper()
	for _, set := range f.identities.DatabasePolicySets(t) {
		if set.Name == name {
			return set
		}
	}
	t.Fatalf("PolicySet %q is missing", name)
	return policyservice.StoredPolicySet{}
}

func (f fixture) policyBinding(t *testing.T, name string) *policypb.PolicyBinding {
	t.Helper()
	for _, binding := range f.identities.DatabasePolicyBindings(t) {
		if binding.GetIdentity().GetName() == name {
			return binding
		}
	}
	t.Fatalf("PolicyBinding %q is missing", name)
	return nil
}

// identityGrant is the one PolicyBinding identity owns: the grant of a launch's PolicySets.
func (f fixture) identityGrant(t *testing.T, identity auth.Identity) *policypb.PolicyBinding {
	t.Helper()
	owned := slices.DeleteFunc(f.identities.DatabasePolicyBindings(t), func(binding *policypb.PolicyBinding) bool {
		return binding.GetLabels()[resolution.IdentityUIDLabel] != identity.UID
	})
	if len(owned) != 1 {
		t.Fatalf("Identity %s owns %d PolicyBindings, want one", identity.Name, len(owned))
	}
	return owned[0]
}
