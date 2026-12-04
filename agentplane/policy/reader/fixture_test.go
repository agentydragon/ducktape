package reader

import (
	"context"
	"errors"
	"os"
	"sync"
	"testing"

	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	policyapi "github.com/agentydragon/ducktape/agentplane/policy/api/v1alpha1"
	"github.com/agentydragon/ducktape/agentplane/policy/identitycache"
	policypb "github.com/agentydragon/ducktape/agentplane/policy/v1"
	policyservicetesting "github.com/agentydragon/ducktape/agentplane/policy_controller/testing/policyservice"
	"github.com/agentydragon/ducktape/agentplane/testing/eventually"
	"github.com/agentydragon/ducktape/agentplane/testing/kubeapiserver"
	"github.com/agentydragon/ducktape/agentplane/watchhealth"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"sigs.k8s.io/controller-runtime/pkg/client/fake"
)

// testRuleType is a real rule type, so the API server admits the sets these tests create. What its
// reader makes of the rules is not under test here.
const testRuleType = "egress"

// testCondition is the condition the reader under test keeps on each binding.
var testCondition = Condition{Type: "SessionMailboxAccessReady", Rules: "test rules", Reason: "TestEnforced"}

var (
	subject        = ServiceAccount{Namespace: "test-subject", Name: "test-workload"}
	bindingSubject = policyapi.Subject{Namespace: subject.Namespace, Name: subject.Name}
)

func TestMain(m *testing.M) { os.Exit(policyservicetesting.RunTests(m.Run)) }

// faults can break or hold the PolicySet stream without interrupting the binding and Identity streams.
type faults struct {
	policypb.PolicyServiceClient

	mu      sync.Mutex
	held    chan struct{}
	failing bool
	sever   context.CancelFunc
	// reports counts the condition RPCs for each binding.
	reports map[string][]string
}

func (f *faults) WatchPolicySets(ctx context.Context, request *policypb.WatchPolicySetsRequest, options ...grpc.CallOption) (grpc.ServerStreamingClient[policypb.WatchPolicySetsResponse], error) {
	f.mu.Lock()
	failing, gate := f.failing, f.held
	f.mu.Unlock()
	if failing {
		return nil, status.Error(codes.Unavailable, "test fault: PolicySet stream unavailable")
	}
	if gate != nil {
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-gate:
		}
	}
	ctx, stop := context.WithCancel(ctx)
	f.mu.Lock()
	f.sever = stop
	f.mu.Unlock()
	return f.PolicyServiceClient.WatchPolicySets(ctx, request, options...)
}

func (f *faults) ReportPolicyBindingCondition(ctx context.Context, request *policypb.ReportPolicyBindingConditionRequest, options ...grpc.CallOption) (*policypb.ReportPolicyBindingConditionResponse, error) {
	f.mu.Lock()
	f.reports[request.GetName()] = append(f.reports[request.GetName()], request.GetCondition().GetStatus())
	f.mu.Unlock()
	return f.PolicyServiceClient.ReportPolicyBindingCondition(ctx, request, options...)
}

func (f *faults) holdSets() (release func()) {
	gate := make(chan struct{})
	f.mu.Lock()
	f.held = gate
	f.mu.Unlock()
	return func() {
		f.mu.Lock()
		defer f.mu.Unlock()
		f.held = nil
		close(gate)
	}
}

func (f *faults) failSets() (restore func()) {
	f.mu.Lock()
	f.failing = true
	f.mu.Unlock()
	return func() {
		f.mu.Lock()
		defer f.mu.Unlock()
		f.failing = false
	}
}

func (f *faults) severSets() {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.sever()
}

func (f *faults) reportCount(binding string) int {
	f.mu.Lock()
	defer f.mu.Unlock()
	return len(f.reports[binding])
}

// fixture is one test's namespace, and a reader of it against the shared API server.
type fixture struct {
	t         *testing.T
	faults    *faults
	health    *watchhealth.Health
	index     *Index[[]string]
	namespace string
	// policy is the PolicyService start reads Identities through; nil before start.
	policy *policyservicetesting.Fixture
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	scheme := runtime.NewScheme()
	if err := policyapi.AddToScheme(scheme); err != nil {
		t.Fatal(err)
	}
	const namespace = "test-policy"
	return &fixture{
		t: t, faults: &faults{reports: map[string][]string{}}, namespace: namespace,
		policy: policyservicetesting.New(t, fake.NewClientBuilder().WithScheme(scheme).Build(), namespace, peertls.SessionsURI),
	}
}

func (f *fixture) create(object any) {
	f.t.Helper()
	switch resource := object.(type) {
	case *policyapi.PolicySet:
		f.policy.SeedDatabasePolicySet(f.t, resource.Name, resource.Spec)
	case *policyapi.PolicyBinding:
		f.policy.SeedDatabasePolicyBinding(f.t, resource.Name, resource.Spec)
	default:
		f.t.Fatalf("unsupported policy fixture resource %T", object)
	}
}

// start runs a reader of the fixture's namespace, its Identities from a real PolicyService over the
// namespace, until the test ends.
func (f *fixture) start() {
	f.t.Helper()
	f.startWith(f.policy.View())
}

// startWith runs a reader of the fixture's namespace, its Identities from identities, until the test
// ends.
func (f *fixture) startWith(identities *identitycache.Cache) {
	f.t.Helper()
	f.health = watchhealth.New()
	f.index = NewIndex(testRuleType, parseHosts)
	f.faults.PolicyServiceClient = f.policy.Policy()
	watches := NewWatches(f.health)
	policy, err := WatchPolicy(watches, f.faults, f.namespace, identities)
	if err != nil {
		f.t.Fatal(err)
	}
	WatchRulesAndReport(policy, f.index, testCondition)
	kubeapiserver.RunUntilCleanup(f.t, watches.Run)
}

func (f *fixture) eventually(what string, condition func() bool) {
	f.t.Helper()
	eventually.Eventually(f.t, what, condition)
}

func (f *fixture) binding(name string) *policyapi.PolicyBinding {
	f.t.Helper()
	return f.policy.DatabasePolicyBinding(f.t, name)
}

// eventuallyCondition waits for the binding's condition to satisfy accept, and returns it.
func (f *fixture) eventuallyCondition(name string, accept func(*metav1.Condition) bool) *metav1.Condition {
	f.t.Helper()
	var condition *metav1.Condition
	f.eventually(testCondition.Type+" of "+name, func() bool {
		condition = meta.FindStatusCondition(f.binding(name).Status.Conditions, testCondition.Type)
		return condition != nil && accept(condition)
	})
	return condition
}

func (f *fixture) policySet(name string, rules ...policyapi.Rule) *policyapi.PolicySet {
	return &policyapi.PolicySet{
		ObjectMeta: metav1.ObjectMeta{Namespace: f.namespace, Name: name},
		Spec:       policyapi.PolicySetSpec{Rules: rules},
	}
}

func (f *fixture) policyBinding(name string, sets ...string) *policyapi.PolicyBinding {
	return &policyapi.PolicyBinding{
		ObjectMeta: metav1.ObjectMeta{Namespace: f.namespace, Name: name},
		Spec:       policyapi.PolicyBindingSpec{Subject: bindingSubject, PolicySets: sets},
	}
}

// testRule is a rule of the test type, which the API server admits and parseHosts reads.
func testRule() policyapi.Rule {
	return policyapi.Rule{Type: testRuleType, Hosts: []string{"reader-test.invalid"}}
}

// parseHosts reads a rule as its hosts, refusing one with none.
func parseHosts(rule policyapi.Rule) ([]string, error) {
	if len(rule.Hosts) == 0 {
		return nil, errors.New("names no host")
	}
	return rule.Hosts, nil
}
