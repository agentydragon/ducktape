package informer

import (
	"fmt"
	"net/http"
	"os"
	"reflect"
	"sync/atomic"
	"testing"

	"github.com/agentydragon/ducktape/agentplane/egress/internal/policy"
	"github.com/agentydragon/ducktape/agentplane/egress/internal/presentation"
	"github.com/agentydragon/ducktape/agentplane/egress/resources"
	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	policyapi "github.com/agentydragon/ducktape/agentplane/policy/api/v1alpha1"
	"github.com/agentydragon/ducktape/agentplane/policy/reader"
	policypb "github.com/agentydragon/ducktape/agentplane/policy/v1"
	"github.com/agentydragon/ducktape/agentplane/policy_controller/testing/policyservice"
	"github.com/agentydragon/ducktape/agentplane/testing/eventually"
	"github.com/agentydragon/ducktape/agentplane/testing/kubeapiserver"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/types"
	clientgoscheme "k8s.io/client-go/kubernetes/scheme"
	"k8s.io/client-go/rest"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

const host = "api.informer-test.invalid"

var (
	fixtures atomic.Int32

	subject = policyapi.ServiceAccountRef{Namespace: "test-subject", Name: "test-workload"}

	apiConfig *rest.Config
	apiClient client.Client
	apiScheme = runtime.NewScheme()
)

// TestMain runs one API server for every test; each test works in namespaces of its own.
func TestMain(m *testing.M) {
	os.Exit(policyservice.RunTests(func() int {
		return kubeapiserver.Run(m, func(server *kubeapiserver.Server) (err error) {
			apiConfig = server.Config
			for _, add := range []func(*runtime.Scheme) error{clientgoscheme.AddToScheme, policyapi.AddToScheme} {
				if err := add(apiScheme); err != nil {
					return err
				}
			}
			apiClient, err = client.New(apiConfig, client.Options{Scheme: apiScheme})
			return err
		})
	}))
}

// fixture is one test's namespaces, its Index, and an Informer against the shared API server.
type fixture struct {
	kubeapiserver.TestClient
	t        *testing.T
	index    *policy.Index
	informer *Informer
	policy   *policyservice.Fixture

	rules, credentials, elsewhere string
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	prefix := fmt.Sprintf("test-%d", fixtures.Add(1))
	f := &fixture{
		t: t, TestClient: kubeapiserver.NewTestClient(t, apiClient), rules: prefix + "-rules", credentials: prefix + "-credentials", elsewhere: prefix + "-elsewhere",
	}
	for _, namespace := range []string{f.rules, f.credentials, f.elsewhere} {
		f.Create(&corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: namespace}})
	}
	f.policy = policyservice.New(t, f.rules, peertls.EgressProxyURI)
	return f
}

// start runs an Informer over the fixture's namespaces until the test ends.
func (f *fixture) start() {
	f.t.Helper()
	f.startThrough(apiConfig)
}

// startThrough runs an Informer that reaches the API server through base.
func (f *fixture) startThrough(base *rest.Config) {
	f.t.Helper()
	f.index = policy.NewIndex()
	var err error
	f.informer, err = New(base, Config{
		Index: f.index, RulesNamespace: f.rules, CredentialsNamespace: f.credentials,
		Identities: f.policy.View(), PolicyService: f.policy.Policy(),
	})
	if err != nil {
		f.t.Fatal(err)
	}
	kubeapiserver.RunUntilCleanup(f.t, f.informer.Run)
}

func (f *fixture) eventually(what string, condition func() bool) {
	f.t.Helper()
	eventually.Eventually(f.t, what, condition)
}

func (f *fixture) policySet(name string, rules ...policyapi.Rule) *policyapi.PolicySet {
	return &policyapi.PolicySet{
		ObjectMeta: metav1.ObjectMeta{Namespace: f.rules, Name: name, UID: types.UID(testPolicySetUID(name))},
		Spec:       policyapi.PolicySetSpec{Rules: rules},
	}
}

func (f *fixture) policyBinding(name string, sets ...string) *policyapi.PolicyBinding {
	refs := make([]policyapi.SetReference, len(sets))
	for i, set := range sets {
		refs[i] = policyapi.SetReference{Name: set, UID: string(f.policy.DatabasePolicySet(f.t, set).UID)}
	}
	return &policyapi.PolicyBinding{
		ObjectMeta: metav1.ObjectMeta{Namespace: f.rules, Name: name},
		Spec: policyapi.PolicyBindingSpec{
			Subject: policyapi.Subject{Namespace: subject.Namespace, Name: subject.Name}, PolicySetRefs: refs,
		},
	}
}

func (f *fixture) secret(namespace, name, value string) *corev1.Secret {
	return &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Namespace: namespace, Name: name},
		Data:       map[string][]byte{"token": []byte(value)},
	}
}

func credentialSpec(secret string) *policypb.EgressCredentialSpec {
	return &policypb.EgressCredentialSpec{
		Description: "test credential",
		Source: &policypb.EgressCredentialSpec_Source{Source: &policypb.EgressCredentialSpec_Source_SecretRef{
			SecretRef: &policypb.EgressCredentialSpec_Source_SecretKeyRef{Name: secret, Key: "token"},
		}},
		Targets: []*policypb.EgressCredentialSpec_Target{{Method: "schemeToken", Header: "Authorization", Scheme: "Bearer"}},
	}
}

func testPolicySetUID(name string) string { return "test-policy-set-" + name }

func egressRule(credential string) policyapi.Rule {
	rule := policyapi.Rule{Type: resources.EgressRuleType, Hosts: []string{host}}
	if credential != "" {
		rule.CredentialRef = &policyapi.CredentialRef{Name: credential}
	}
	return rule
}

// decide is what the index decides for the subject's GET to the test host presenting the credential's
// placeholder, or nothing when credential is empty.
func decide(index *policy.Index, credential string) policy.Decision {
	headers := http.Header{}
	if credential != "" {
		headers.Set("Authorization", "Bearer "+resources.Placeholder(credential))
	}
	return index.Evaluate(reader.ServiceAccount(subject), policy.Request{Method: http.MethodGet, Host: host, Path: "/", Headers: headers})
}

func substituted(value string) []presentation.HeaderRewrite {
	return []presentation.HeaderRewrite{{Header: "Authorization", Values: []string{"Bearer " + value}}}
}

func (f *fixture) eventuallyDecides(credential string, want policy.Decision) {
	f.t.Helper()
	f.eventually(fmt.Sprintf("the decision for %q to be %#v", credential, want), func() bool {
		return reflect.DeepEqual(decide(f.index, credential), want)
	})
}
