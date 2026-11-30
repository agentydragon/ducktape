package informer

import (
	"errors"
	"fmt"
	"net/http"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/testing/eventually"
	"github.com/agentydragon/ducktape/agentplane/testing/httptransport"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	"k8s.io/client-go/rest"
	"sigs.k8s.io/controller-runtime/pkg/client"

	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	policyapi "github.com/agentydragon/ducktape/agentplane/policy/api/v1alpha1"
	"github.com/agentydragon/ducktape/agentplane/policy/reader"
	policyservicetesting "github.com/agentydragon/ducktape/agentplane/policy_controller/testing/policyservice"
	"github.com/agentydragon/ducktape/agentplane/testing/kubeapiserver"
)

var (
	fixtures atomic.Int32

	server    *kubeapiserver.Server
	apiClient client.WithWatch
	apiScheme = runtime.NewScheme()
)

// TestMain runs one API server for every test; each test works in namespaces of its own.
func TestMain(m *testing.M) {
	os.Exit(policyservicetesting.RunTests(func() int {
		return kubeapiserver.Run(m, func(started *kubeapiserver.Server) (err error) {
			server = started
			for _, add := range []func(*runtime.Scheme) error{clientgoscheme.AddToScheme, policyapi.AddToScheme} {
				if err := add(apiScheme); err != nil {
					return err
				}
			}
			apiClient, err = client.NewWithWatch(server.Config, client.Options{Scheme: apiScheme})
			return err
		})
	}))
}

// fixture is one test's namespaces, its Index, and an Informer against the shared API server.
type fixture struct {
	kubeapiserver.TestClient
	t      *testing.T
	index  *Index
	faults *failingPaths
	// policy holds the PolicySets and PolicyBindings, callers the accounts they name, and elsewhere is a namespace
	// the Informer does not read.
	policy, callers, elsewhere string
	// identities is PolicyService over the policy namespace; the Informer's Identity view and f.identity use it.
	identities *policyservicetesting.Fixture
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	prefix := fmt.Sprintf("test-%d", fixtures.Add(1))
	f := &fixture{
		t: t, TestClient: kubeapiserver.NewTestClient(t, apiClient), faults: &failingPaths{failing: map[string]bool{}},
		policy: prefix + "-policy", callers: prefix + "-callers", elsewhere: prefix + "-elsewhere",
	}
	for _, namespace := range []string{f.policy, f.callers, f.elsewhere} {
		f.Create(&corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: namespace}})
	}
	f.identities = policyservicetesting.New(t, apiClient, f.policy, peertls.ActionsURI)
	return f
}

// identity creates the Identity name through PolicyService and describes it.
func (f *fixture) identity(name string) *policyapi.Identity {
	f.t.Helper()
	created := f.identities.CreateIdentityAndWait(f.t, name)
	return &policyapi.Identity{ObjectMeta: metav1.ObjectMeta{Namespace: f.policy, Name: created.Name, UID: types.UID(created.UID)}}
}

// start runs an Informer over the fixture's policy namespace until the test ends.
func (f *fixture) start() {
	f.t.Helper()
	f.index = NewIndex(time.Second)
	base := rest.CopyConfig(server.Config)
	base.Wrap(f.faults.wrap)
	informer, err := New(base, f.index, f.policy, f.identities.View())
	if err != nil {
		f.t.Fatal(err)
	}
	kubeapiserver.RunUntilCleanup(f.t, informer.Run)
}

// eventually waits for the condition; on giving up, it reports what each of lastSeen says.
func (f *fixture) eventually(what string, condition func() bool, lastSeen ...func() string) {
	f.t.Helper()
	eventually.Eventually(f.t, what, condition, lastSeen...)
}

func (f *fixture) available() bool { return f.index.Health.Available() }

func (f *fixture) policySet(name string, rules ...policyapi.Rule) *policyapi.PolicySet {
	return &policyapi.PolicySet{
		ObjectMeta: metav1.ObjectMeta{Namespace: f.policy, Name: name},
		Spec:       policyapi.PolicySetSpec{Rules: rules},
	}
}

func (f *fixture) policyBinding(namespace, name string, subject reader.ServiceAccount, sets ...string) *policyapi.PolicyBinding {
	return &policyapi.PolicyBinding{
		ObjectMeta: metav1.ObjectMeta{Namespace: namespace, Name: name},
		Spec:       policyapi.PolicyBindingSpec{Subject: policyapi.Subject{Namespace: subject.Namespace, Name: subject.Name}, PolicySets: sets},
	}
}

func (f *fixture) set(name string) *policyapi.PolicySet {
	f.t.Helper()
	set := &policyapi.PolicySet{}
	f.Get(f.policy, name, set)
	return set
}

func (f *fixture) binding(namespace, name string) *policyapi.PolicyBinding {
	f.t.Helper()
	binding := &policyapi.PolicyBinding{}
	f.Get(namespace, name, binding)
	return binding
}

// eventuallyActionsReady waits for the policy namespace's binding to carry an ActionsReady that satisfies accept, and
// returns it.
func (f *fixture) eventuallyActionsReady(name string, accept func(*metav1.Condition) bool) *metav1.Condition {
	f.t.Helper()
	var condition *metav1.Condition
	f.eventually(ActionsReady.Type+" of "+name, func() bool {
		condition = meta.FindStatusCondition(f.binding(f.policy, name).Status.Conditions, ActionsReady.Type)
		return condition != nil && accept(condition)
	})
	return condition
}

// failingPaths is a transport under the Informer's own, where a test can make the requests under a path fail, as an
// unreachable API server does.
type failingPaths struct {
	mu      sync.Mutex
	failing map[string]bool
	open    httptransport.WatchStreams[string]
}

func (p *failingPaths) wrap(next http.RoundTripper) http.RoundTripper {
	return httptransport.RoundTripperFunc(func(request *http.Request) (*http.Response, error) {
		p.mu.Lock()
		failing := false
		for prefix := range p.failing {
			failing = failing || strings.HasPrefix(request.URL.Path, prefix)
		}
		p.mu.Unlock()
		if failing {
			return nil, errors.New("test fault: the API server is unreachable")
		}
		response, err := next.RoundTrip(request)
		if err == nil && request.URL.Query().Get("watch") == "true" {
			p.open.Add(request.URL.Path, response.Body)
		}
		return response, err
	})
}

// fail makes every request under the path fail, and cuts the watches open under it, until the returned restore is
// called.
func (p *failingPaths) fail(prefix string) (restore func()) {
	p.mu.Lock()
	p.failing[prefix] = true
	p.mu.Unlock()
	p.open.CloseMatching(func(path string) bool { return strings.HasPrefix(path, prefix) })
	return func() {
		p.mu.Lock()
		delete(p.failing, prefix)
		p.mu.Unlock()
	}
}
