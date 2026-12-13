package policy

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"reflect"
	"strings"
	"testing"

	"github.com/agentydragon/ducktape/agentplane/egress/internal/decision"
	"github.com/agentydragon/ducktape/agentplane/egress/internal/presentation"
	"github.com/agentydragon/ducktape/agentplane/egress/resources"
	policyapi "github.com/agentydragon/ducktape/agentplane/policy/api/v1alpha1"
	"github.com/agentydragon/ducktape/agentplane/policy/reader"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
)

const (
	namespace      = "agentplane-test"
	secretValue    = "real-value"
	appSecretValue = "real-app-value"
	authorization  = "Authorization"
)

var (
	caller = reader.ServiceAccount{Namespace: namespace, Name: "sb"}
	bearer = resources.SchemeToken{Header: authorization, Scheme: "Bearer"}

	githubCredential = secretCredential("github-pat", "token", bearer, resources.BasicPassword{Header: authorization})
	appCredential    = secretCredential("app-token", "app", bearer)
	patSecret        = resources.NewSecret("pat", map[string]string{"token": secretValue, "app": appSecretValue})
)

func secretCredential(name, key string, targets ...resources.Target) resources.Credential {
	return resources.Credential{UID: testCredentialUID(name), Name: name, Source: resources.SecretKey{Name: "pat", Key: key}, Targets: targets}
}

func testCredentialUID(name string) string { return "test-credential-" + name }

func testPolicySetUID(name string) string { return "test-policy-set-" + name }

func credentialRef(name string) *policyapi.CredentialRef {
	return &policyapi.CredentialRef{Name: name, UID: testCredentialUID(name)}
}

func policySetRefs(names []string) []policyapi.SetReference {
	refs := make([]policyapi.SetReference, len(names))
	for i, name := range names {
		refs[i] = policyapi.SetReference{Name: name, UID: testPolicySetUID(name)}
	}
	return refs
}

func egress(hosts []string, methods []string, paths []string, credential string) policyapi.Rule {
	rule := policyapi.Rule{Type: resources.EgressRuleType, Hosts: hosts, Methods: methods, Paths: paths}
	if credential != "" {
		rule.CredentialRef = credentialRef(credential)
	}
	return rule
}

var (
	githubRule = egress([]string{"api.github.com"}, []string{"GET", "POST"}, []string{"/repos/**"}, githubCredential.Name)
	appRule    = egress([]string{"api.github.com"}, []string{"GET", "POST"}, []string{"/repos/**"}, appCredential.Name)
	publicRule = egress([]string{"*.example.com"}, nil, []string{"/public/*"}, "")
	openRule   = egress([]string{"*"}, nil, nil, "")
)

func policySet(name string, rules ...policyapi.Rule) *policyapi.PolicySet {
	return &policyapi.PolicySet{
		ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: namespace, Generation: 1, UID: types.UID(testPolicySetUID(name))},
		Spec:       policyapi.PolicySetSpec{Rules: rules},
	}
}

func binding(name string, sets ...string) *policyapi.PolicyBinding {
	return bindingFor(caller, name, sets...)
}

func bindingFor(subject reader.ServiceAccount, name string, sets ...string) *policyapi.PolicyBinding {
	return &policyapi.PolicyBinding{
		ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: namespace, Generation: 3},
		Spec: policyapi.PolicyBindingSpec{
			Subject: policyapi.Subject{Namespace: subject.Namespace, Name: subject.Name}, PolicySetRefs: policySetRefs(sets),
		},
	}
}

func newIndex(
	sets []*policyapi.PolicySet, bindings []*policyapi.PolicyBinding, credentials []resources.Credential,
	secrets ...resources.Secret,
) *Index {
	index := NewIndex()
	for _, set := range sets {
		index.Rules.PutPolicySet(set)
	}
	for _, binding := range bindings {
		index.Rules.PutBinding(binding)
	}
	for _, credential := range credentials {
		index.PutCredential(credential)
	}
	for _, secret := range secrets {
		index.PutSecret(secret)
	}
	return index
}

// standardIndex holds the GitHub and app credentials and the Secret behind both.
func standardIndex(sets []*policyapi.PolicySet, bindings ...*policyapi.PolicyBinding) *Index {
	return newIndex(sets, bindings, []resources.Credential{githubCredential, appCredential}, patSecret)
}

func outbound(options ...func(*Request)) Request {
	request := Request{Method: "GET", Host: "api.github.com", Path: "/repos/o/r", Headers: http.Header{}}
	for _, option := range options {
		option(&request)
	}
	return request
}

func method(method string) func(*Request) { return func(r *Request) { r.Method = method } }
func host(host string) func(*Request)     { return func(r *Request) { r.Host = host } }
func path(path string) func(*Request)     { return func(r *Request) { r.Path = path } }
func header(name string, values ...string) func(*Request) {
	return func(r *Request) { r.Headers[http.CanonicalHeaderKey(name)] = values }
}

func connect(host string) Request {
	return Request{Method: http.MethodConnect, Host: host, Headers: http.Header{}}
}

func basic(payload string) string {
	return "Basic " + base64.StdEncoding.EncodeToString([]byte(payload))
}

func swapped(value string) []presentation.HeaderRewrite {
	return []presentation.HeaderRewrite{{Header: authorization, Values: []string{"Bearer " + value}}}
}

func assertDecision(t *testing.T, got, want Decision) {
	t.Helper()
	if !reflect.DeepEqual(got, want) {
		t.Errorf("decision = %#v, want %#v", got, want)
	}
}

func TestEvaluate(t *testing.T) {
	base := standardIndex([]*policyapi.PolicySet{policySet("github", githubRule, publicRule)}, binding("b", "github"))
	twoCredentials := standardIndex([]*policyapi.PolicySet{policySet("tokens", githubRule, appRule)}, binding("b", "tokens"))
	broadAndCredentialed := func(bindings ...*policyapi.PolicyBinding) *Index {
		return standardIndex([]*policyapi.PolicySet{policySet("open", openRule), policySet("github", githubRule)}, bindings...)
	}
	placeholder := githubCredential.Placeholder()
	appPlaceholder := appCredential.Placeholder()
	withPlaceholder := header(authorization, "Bearer "+placeholder)

	for name, c := range map[string]struct {
		index   *Index
		request Request
		want    Decision
	}{
		"allow with substitution": {
			base, outbound(withPlaceholder), Allowed{Binding: "b", Policy: "github", Rule: 0, Credential: githubCredential.Name, CredentialUID: githubCredential.UID, Rewrites: swapped(secretValue)},
		},
		"allow without placeholder forwards as-is": {base, outbound(), Allowed{Binding: "b", Policy: "github"}},
		"allow second rule on wildcard host": {
			base, outbound(host("a.b.example.com"), path("/public/x")), Allowed{Binding: "b", Policy: "github", Rule: 1},
		},
		"connect decided on host alone": {base, connect("api.github.com"), Allowed{Binding: "b", Policy: "github"}},
		"deny by method":                {base, outbound(method("DELETE")), Denied{decision.NoRule}},
		"deny by path":                  {base, outbound(path("/user")), Denied{decision.NoRule}},
		"deny wildcard apex":            {base, outbound(host("example.com"), path("/public/x")), Denied{decision.NoRule}},
		"deny unknown host":             {base, outbound(host("evil.example.org")), Denied{decision.NoRule}},
		"deny connect unknown host":     {base, connect("evil.example.org"), Denied{decision.NoRule}},
		"deny placeholder the matched rule does not substitute": {
			base,
			outbound(host("www.example.com"), path("/public/x"), withPlaceholder),
			Denied{decision.PlaceholderUnresolved},
		},
		"deny placeholder inside basic payload unsubstituted": {
			base,
			outbound(host("www.example.com"), path("/public/x"), header(authorization, basic("git:"+placeholder))),
			Denied{decision.PlaceholderUnresolved},
		},
		"a placeholder that is only a substring of the component is not presented": {
			base, outbound(header(authorization, "Bearer prefix-"+placeholder+"-suffix")),
			Allowed{Binding: "b", Policy: "github"},
		},
		"a placeholder under a scheme no target declares is not presented": {
			base, outbound(header(authorization, "Token "+placeholder)), Allowed{Binding: "b", Policy: "github"},
		},
		"a placeholder in a header no target names is not presented": {
			base, outbound(header("x-other", placeholder)), Allowed{Binding: "b", Policy: "github"},
		},
		"a basic payload with no colon is not the basicPassword target's shape": {
			base, outbound(header(authorization, basic(placeholder))), Allowed{Binding: "b", Policy: "github"},
		},
		"no binding": {
			standardIndex([]*policyapi.PolicySet{policySet("github", githubRule)}), outbound(), Denied{decision.NoBinding},
		},
		"binding for another sandbox": {
			standardIndex(
				[]*policyapi.PolicySet{policySet("github", githubRule)},
				bindingFor(reader.ServiceAccount{Namespace: namespace, Name: "other"}, "b", "github"),
			),
			outbound(),
			Denied{decision.NoBinding},
		},
		"missing policy": {standardIndex(nil, binding("b", "github")), outbound(), Denied{decision.NoBinding}},
		"missing policy beside a resolved one still grants the resolved": {
			standardIndex([]*policyapi.PolicySet{policySet("github", githubRule)}, binding("b", "absent", "github")),
			outbound(),
			Allowed{Binding: "b", Policy: "github"},
		},
		"credential secret missing denies rather than forwarding": {
			newIndex(
				[]*policyapi.PolicySet{policySet("github", githubRule)}, []*policyapi.PolicyBinding{binding("b", "github")},
				[]resources.Credential{githubCredential, appCredential},
			),
			outbound(withPlaceholder),
			Denied{decision.CredentialUnavailable},
		},
		"the credentialed rule decides though the broad binding sorts first": {
			broadAndCredentialed(binding("a-open", "open"), binding("b-github", "github")),
			outbound(withPlaceholder),
			Allowed{Binding: "b-github", Policy: "github", Credential: githubCredential.Name, CredentialUID: githubCredential.UID, Rewrites: swapped(secretValue)},
		},
		"the credentialed rule decides though the broad binding sorts last": {
			broadAndCredentialed(binding("a-github", "github"), binding("b-open", "open")),
			outbound(withPlaceholder),
			Allowed{Binding: "a-github", Policy: "github", Credential: githubCredential.Name, CredentialUID: githubCredential.UID, Rewrites: swapped(secretValue)},
		},
		"the credentialed rule decides though its policy is listed second": {
			broadAndCredentialed(binding("b", "open", "github")),
			outbound(withPlaceholder),
			Allowed{Binding: "b", Policy: "github", Credential: githubCredential.Name, CredentialUID: githubCredential.UID, Rewrites: swapped(secretValue)},
		},
		"the credentialed rule decides though its policy is listed first": {
			broadAndCredentialed(binding("b", "github", "open")),
			outbound(withPlaceholder),
			Allowed{Binding: "b", Policy: "github", Credential: githubCredential.Name, CredentialUID: githubCredential.UID, Rewrites: swapped(secretValue)},
		},
		"a request carrying no placeholder is allowed by the broad rule": {
			broadAndCredentialed(binding("a-open", "open"), binding("b-github", "github")),
			outbound(method("DELETE"), path("/user")),
			Allowed{Binding: "a-open", Policy: "open"},
		},
		"a placeholder the subject is not bound to is denied": {
			standardIndex([]*policyapi.PolicySet{policySet("github", githubRule), policySet("app", appRule)}, binding("b", "github")),
			outbound(header(authorization, "Bearer "+appPlaceholder)),
			Denied{decision.PlaceholderUnresolved},
		},
		"the placeholder picks the first of two credentialed rules": {
			twoCredentials, outbound(withPlaceholder),
			Allowed{Binding: "b", Policy: "tokens", Rule: 0, Credential: githubCredential.Name, CredentialUID: githubCredential.UID, Rewrites: swapped(secretValue)},
		},
		"the placeholder picks the second of two credentialed rules": {
			twoCredentials, outbound(header(authorization, "Bearer "+appPlaceholder)),
			Allowed{Binding: "b", Policy: "tokens", Rule: 1, Credential: appCredential.Name, CredentialUID: appCredential.UID, Rewrites: swapped(appSecretValue)},
		},
		"a rule naming a missing credential refuses": {
			newIndex([]*policyapi.PolicySet{policySet("github", githubRule)}, []*policyapi.PolicyBinding{binding("b", "github")}, nil),
			outbound(withPlaceholder),
			Denied{decision.CredentialUnavailable},
		},
	} {
		t.Run(name, func(t *testing.T) {
			assertDecision(t, c.index.Evaluate(caller, c.request), c.want)
		})
	}
}

// A subject is a namespace and a name together: the proxy serves workloads from more than one
// namespace, so a binding that matched on the name alone would reach across them.
func TestTheSameNameInAnotherNamespaceIsADifferentSubject(t *testing.T) {
	bound := standardIndex([]*policyapi.PolicySet{policySet("github", githubRule)}, binding("b", "github"))
	elsewhere := reader.ServiceAccount{Namespace: "somewhere-else", Name: caller.Name}

	assertDecision(t, bound.Evaluate(caller, outbound()), Allowed{Binding: "b", Policy: "github"})
	assertDecision(t, bound.Evaluate(elsewhere, outbound()), Denied{decision.NoBinding})
}

func scopedIndex(credential resources.Credential) *Index {
	rule := egress([]string{"api.github.com"}, []string{"GET", "POST"}, []string{"/repos/**"}, credential.Name)
	return newIndex(
		[]*policyapi.PolicySet{policySet("scoped", rule)}, []*policyapi.PolicyBinding{binding("b", "scoped")},
		[]resources.Credential{credential},
	)
}

func TestABasicUsernameTargetTakesTheHalfBeforeTheFirstColon(t *testing.T) {
	// What `https://<token>@github.com` sends.
	credential := secretCredential("github-pat", "token", resources.BasicUsername{Header: authorization})
	request := outbound(header(authorization, basic(credential.Placeholder()+":")))

	got := scopedIndexWithSecret(credential).Evaluate(caller, request)

	assertDecision(t, got, Allowed{
		Binding: "b", Policy: "scoped", Credential: credential.Name, CredentialUID: credential.UID,
		Rewrites: []presentation.HeaderRewrite{{Header: authorization, Values: []string{basic(secretValue + ":")}}},
	})
}

func TestAWholeValueTargetTakesTheHeaderEntire(t *testing.T) {
	// The shape an API key travels in: `x-api-key: <key>`, no scheme to strip.
	credential := secretCredential("github-pat", "token", resources.WholeValue{Header: "X-Api-Key"})

	got := scopedIndexWithSecret(credential).Evaluate(caller, outbound(header("x-api-key", credential.Placeholder())))

	assertDecision(t, got, Allowed{
		Binding: "b", Policy: "scoped", Credential: credential.Name, CredentialUID: credential.UID, Rewrites: []presentation.HeaderRewrite{{Header: "X-Api-Key", Values: []string{secretValue}}},
	})
}

func scopedIndexWithSecret(credential resources.Credential) *Index {
	index := scopedIndex(credential)
	index.PutSecret(patSecret)
	return index
}

func TestSubstitutionCoversEveryValueOfTheHeader(t *testing.T) {
	base := standardIndex([]*policyapi.PolicySet{policySet("github", githubRule)}, binding("b", "github"))
	request := outbound(header(authorization, "Bearer "+githubCredential.Placeholder(), "Bearer other"))

	assertDecision(t, base.Evaluate(caller, request), Allowed{
		Binding: "b", Policy: "github", Credential: githubCredential.Name, CredentialUID: githubCredential.UID,
		Rewrites: []presentation.HeaderRewrite{{Header: authorization, Values: []string{"Bearer " + secretValue, "Bearer other"}}},
	})
}

func TestHostMatches(t *testing.T) {
	for _, c := range []struct {
		pattern, host string
		want          bool
	}{
		{"api.github.com", "API.GitHub.com", true},
		{"*.github.com", "api.github.com", true},
		{"*.github.com", "a.b.github.com", true},
		{"*.github.com", "github.com", false},
		{"*.github.com", ".github.com", false},
		{"*.github.com", "evilgithub.com", false},
		{"*", "example.com", true},
		{"*", "a.b.example.net", true},
		{"*", "140.82.121.4", true},
		{"*", "2606:50c0:8000::153", true},
		{"*", "", false},
	} {
		if got := hostMatches(c.pattern, c.host); got != c.want {
			t.Errorf("hostMatches(%q, %q) = %v, want %v", c.pattern, c.host, got, c.want)
		}
	}
}

func TestABlanketRequiresABindingAndRespectsMethodAndPath(t *testing.T) {
	limited := policySet("public", egress([]string{"*"}, []string{"GET"}, []string{"/public/*"}, ""))
	index := standardIndex([]*policyapi.PolicySet{limited})
	onRoute := outbound(host("arbitrary.example.org"), path("/public/file"))

	assertDecision(t, index.Evaluate(caller, onRoute), Denied{decision.NoBinding})

	index.Rules.PutBinding(binding("b", "public"))
	assertDecision(t, index.Evaluate(caller, onRoute), Allowed{Binding: "b", Policy: "public"})
	assertDecision(t, index.Evaluate(caller, outbound(host("arbitrary.example.org"), path("/private"))), Denied{decision.NoRule})
	assertDecision(t, index.Evaluate(caller, outbound(host("arbitrary.example.org"), path("/public/file"), method("POST"))),
		Denied{decision.NoRule})
}

func TestABlanketDoesNotSendAKnownCredentialToAnotherHostOrPath(t *testing.T) {
	index := standardIndex(
		[]*policyapi.PolicySet{policySet("open", openRule), policySet("github", githubRule)}, binding("b", "open", "github"),
	)
	withPlaceholder := header(authorization, "Bearer "+githubCredential.Placeholder())
	for _, request := range []Request{
		outbound(host("untrusted.example.org"), withPlaceholder),
		outbound(path("/outside-github-rule"), withPlaceholder),
	} {
		assertDecision(t, index.Evaluate(caller, request), Denied{decision.PlaceholderUnresolved})
	}
}

var matrixCredential = secretCredential("matrix-login", "token", resources.JSONField{Field: "password"})

const matrixPath = "/_matrix/client/v3/login"

func matrixIndex() *Index {
	return newIndex(
		[]*policyapi.PolicySet{policySet(
			"matrix",
			egress([]string{"matrix.test"}, []string{"POST"}, []string{matrixPath}, "matrix-login"),
			egress([]string{"matrix.test", "other.test"}, nil, nil, ""),
		)},
		[]*policyapi.PolicyBinding{binding("b", "matrix")},
		[]resources.Credential{matrixCredential}, patSecret,
	)
}

func matrixRequest(options ...func(*Request)) Request {
	request := outbound(method("POST"), host("matrix.test"), path(matrixPath), header("content-type", "application/json"))
	request.Body = []byte(`{"password":"` + matrixCredential.Placeholder() + `"}`)
	for _, option := range options {
		option(&request)
	}
	return request
}

func body(body string) func(*Request) { return func(r *Request) { r.Body = []byte(body) } }

func TestAJSONSecretIsSubstitutedOnlyAfterCredentialAuthorization(t *testing.T) {
	got, ok := matrixIndex().Evaluate(caller, matrixRequest()).(Allowed)

	if !ok || got.BodyRewrite == nil {
		t.Fatalf("decision = %#v, want an Allowed with a body rewrite", got)
	}
	var rewritten map[string]string
	if err := json.Unmarshal(got.BodyRewrite.Content, &rewritten); err != nil || !reflect.DeepEqual(rewritten, map[string]string{"password": secretValue}) {
		t.Errorf("rewritten body = %s (%v), want the secret in place of the placeholder", got.BodyRewrite.Content, err)
	}
	if strings.Contains(fmt.Sprintf("%+v", got), secretValue) {
		t.Error("the decision prints the secret")
	}
}

func TestOtherwiseAllowedRequestsCannotRedeemJSONCredentialsOffRoute(t *testing.T) {
	for name, request := range map[string]Request{
		"method": matrixRequest(method("GET")), "host": matrixRequest(host("other.test")), "path": matrixRequest(path("/elsewhere")),
	} {
		t.Run(name, func(t *testing.T) {
			assertDecision(t, matrixIndex().Evaluate(caller, request), Denied{decision.PlaceholderUnresolved})
		})
	}
}

func TestAJSONRouteFailsClosedForInvalidBodyMissingSecretOrRevokedBinding(t *testing.T) {
	index := matrixIndex()
	assertDecision(t, index.Evaluate(caller, matrixRequest(body("{broken"))), Denied{decision.InvalidBody})

	index.DeleteSecret("pat")
	assertDecision(t, index.Evaluate(caller, matrixRequest()), Denied{decision.CredentialUnavailable})

	index.Rules.DeleteBinding("b")
	assertDecision(t, index.Evaluate(caller, matrixRequest()), Denied{decision.NoBinding})
}

func TestNonJSONUploadsToUnrelatedRoutesAreUnchanged(t *testing.T) {
	assertDecision(t, matrixIndex().Evaluate(caller, matrixRequest(path("/upload"), body("not json"))),
		Allowed{Binding: "b", Policy: "matrix", Rule: 1})
}

func TestABodyCredentialIsKnownEvenWithoutABindingNamingIt(t *testing.T) {
	index := matrixIndex()
	index.Rules.PutPolicySet(policySet("matrix", egress([]string{"matrix.test"}, nil, nil, "")))

	assertDecision(t, index.Evaluate(caller, matrixRequest()), Denied{decision.PlaceholderUnresolved})
}

func TestAPolicyBindingGrantsItsExistingSetsRulesBySetPosition(t *testing.T) {
	kubernetesRule := policyapi.Rule{Type: "kubernetes"}
	index := standardIndex(
		[]*policyapi.PolicySet{policySet("github", kubernetesRule, kubernetesRule, githubRule)}, binding("pb", "absent", "github"),
	)

	assertDecision(t, index.Evaluate(caller, outbound(header(authorization, "Bearer "+githubCredential.Placeholder()))),
		Allowed{Binding: "pb", Policy: "github", Rule: 2, Credential: githubCredential.Name, CredentialUID: githubCredential.UID, Rewrites: swapped(secretValue)})
}

func TestAPolicyBindingWithoutEgressRulesForTheCallerIsNoBinding(t *testing.T) {
	for name, index := range map[string]*Index{
		"no egress rules": standardIndex(
			[]*policyapi.PolicySet{policySet("kubernetes-only", policyapi.Rule{Type: "kubernetes"})}, binding("pb", "kubernetes-only"),
		),
		"another subject": standardIndex(
			[]*policyapi.PolicySet{policySet("github", githubRule)},
			bindingFor(reader.ServiceAccount{Namespace: namespace, Name: "another"}, "pb", "github"),
		),
	} {
		t.Run(name, func(t *testing.T) {
			assertDecision(t, index.Evaluate(caller, outbound()), Denied{decision.NoBinding})
		})
	}
}

// A set one of whose egress rules does not parse grants nothing, rather than part of what its
// author meant.
func TestARefusedPolicySetGrantsNothing(t *testing.T) {
	broken := policySet("github", githubRule, egress([]string{"*"}, nil, nil, "github-pat"))
	index := standardIndex([]*policyapi.PolicySet{policySet("github", githubRule)}, binding("b", "github"))
	assertDecision(t, index.Evaluate(caller, outbound()), Allowed{Binding: "b", Policy: "github"})

	index.Rules.PutPolicySet(broken)

	assertDecision(t, index.Evaluate(caller, outbound()), Denied{decision.NoBinding})

	partial := standardIndex([]*policyapi.PolicySet{broken, policySet("valid", githubRule)}, binding("b", "github", "missing", "valid"))
	assertDecision(t, partial.Evaluate(caller, outbound()), Allowed{Binding: "b", Policy: "valid"})
}

// The dial needs to know whether the rule that decided declared its hosts cluster-internal, so the
// flag comes from the deciding rule alone, whichever path decided.
func TestAllowedCarriesTheDecidingRulesClusterInternal(t *testing.T) {
	internal := func(rule policyapi.Rule) policyapi.Rule {
		rule.ClusterInternal = true
		return rule
	}
	anyGitHub := egress([]string{"api.github.com"}, nil, nil, "")
	withPlaceholder := outbound(header(authorization, "Bearer "+githubCredential.Placeholder()))

	for name, c := range map[string]struct {
		rules   []policyapi.Rule
		request Request
		want    Allowed
	}{
		"first match, rule declares it": {
			[]policyapi.Rule{internal(anyGitHub)}, outbound(), Allowed{Binding: "b", Policy: "p", ClusterInternal: true},
		},
		"first match, rule does not": {[]policyapi.Rule{anyGitHub}, outbound(), Allowed{Binding: "b", Policy: "p"}},
		"first match, a later matching rule declares it": {
			[]policyapi.Rule{anyGitHub, internal(anyGitHub)}, outbound(), Allowed{Binding: "b", Policy: "p"},
		},
		"credential, rule declares it": {
			[]policyapi.Rule{internal(githubRule)},
			withPlaceholder,
			Allowed{Binding: "b", Policy: "p", Credential: githubCredential.Name, CredentialUID: githubCredential.UID, Rewrites: swapped(secretValue), ClusterInternal: true},
		},
		"credential, rule does not": {
			[]policyapi.Rule{githubRule}, withPlaceholder, Allowed{Binding: "b", Policy: "p", Credential: githubCredential.Name, CredentialUID: githubCredential.UID, Rewrites: swapped(secretValue)},
		},
		"credential, an earlier matching rule declares it": {
			[]policyapi.Rule{internal(anyGitHub), githubRule},
			withPlaceholder,
			Allowed{Binding: "b", Policy: "p", Rule: 1, Credential: githubCredential.Name, CredentialUID: githubCredential.UID, Rewrites: swapped(secretValue)},
		},
		"credential, the resolving rule declares it beside an earlier one that does not": {
			[]policyapi.Rule{anyGitHub, internal(githubRule)},
			withPlaceholder,
			Allowed{Binding: "b", Policy: "p", Rule: 1, Credential: githubCredential.Name, CredentialUID: githubCredential.UID, Rewrites: swapped(secretValue), ClusterInternal: true},
		},
	} {
		t.Run(name, func(t *testing.T) {
			index := standardIndex([]*policyapi.PolicySet{policySet("p", c.rules...)}, binding("b", "p"))
			assertDecision(t, index.Evaluate(caller, c.request), c.want)
		})
	}
}

const apiServerHost = "kubernetes.test.invalid"

var accountCredential = resources.Credential{
	UID:     testCredentialUID("k8s-account-diagnostics"),
	Name:    "k8s-account-diagnostics",
	Source:  resources.KubernetesServiceAccount{Namespace: "accounts", Name: "diagnostics"},
	Targets: []resources.Target{bearer},
}

// accountIndex binds the caller to act as the account on the local API server, with token as the
// proxy's own bearer.
func accountIndex(token func() (string, error)) *Index {
	rule := egress([]string{apiServerHost, "elsewhere.test.invalid"}, nil, nil, accountCredential.Name)
	index := newIndex(
		[]*policyapi.PolicySet{policySet("account", rule)}, []*policyapi.PolicyBinding{binding("b", "account")},
		[]resources.Credential{accountCredential},
	)
	index.LocalAPIServer = &APIServer{Host: apiServerHost, Port: 443, Token: token}
	return index
}

func toAPIServer(options ...func(*Request)) Request {
	request := Request{
		Method: "GET", Host: apiServerHost, Port: 443, TLS: true, Path: "/api/v1/namespaces",
		Headers: http.Header{authorization: {"Bearer " + accountCredential.Placeholder()}},
	}
	for _, option := range options {
		option(&request)
	}
	return request
}

func proxyToken() (string, error) { return "proxy-own-token", nil }

// admit evaluates as the proxy does, with the API server token reader of this admission.
func admit(index *Index, subject reader.ServiceAccount, request Request) Decision {
	if index.LocalAPIServer != nil {
		request.APIServerToken = index.LocalAPIServer.Token
	}
	return index.Evaluate(subject, request)
}

func TestAKubernetesServiceAccountCredentialSendsTheProxysBearerAndNamesTheAccount(t *testing.T) {
	assertDecision(t, admit(accountIndex(proxyToken), caller, toAPIServer()), Allowed{
		Binding: "b", Policy: "account", Credential: accountCredential.Name, CredentialUID: accountCredential.UID,
		Rewrites: []presentation.HeaderRewrite{
			{Header: authorization, Values: []string{"Bearer proxy-own-token"}},
			{Header: ImpersonateUserHeader, Values: []string{"system:serviceaccount:accounts:diagnostics"}},
		},
		Impersonated: &policyapi.ServiceAccountRef{Namespace: "accounts", Name: "diagnostics"},
	})
}

func TestTheProxysBearerIsReadForEveryRequest(t *testing.T) {
	token := "first-token"
	index := accountIndex(func() (string, error) { return token, nil })
	first := admit(index, caller, toAPIServer()).(Allowed)
	token = "rotated-token"
	second := admit(index, caller, toAPIServer()).(Allowed)
	if first.Rewrites[0].Values[0] != "Bearer first-token" || second.Rewrites[0].Values[0] != "Bearer rotated-token" {
		t.Errorf("Authorization %q then %q, want each request to read the token file", first.Rewrites[0].Values, second.Rewrites[0].Values)
	}
}

func TestACallersOwnImpersonationHeadersRefuseTheRequest(t *testing.T) {
	for _, supplied := range []string{"Impersonate-User", "impersonate-group", "Impersonate-Uid", "Impersonate-Extra-Scopes"} {
		t.Run(supplied, func(t *testing.T) {
			request := toAPIServer(func(r *Request) { r.Headers[supplied] = []string{"system:masters"} })
			assertDecision(t, admit(accountIndex(proxyToken), caller, request), Denied{decision.ImpersonationForbidden})
		})
	}
}

func TestTheProxysBearerGoesOnlyToTheLocalAPIServerOverTLS(t *testing.T) {
	for name, c := range map[string]struct {
		request Request
		token   func() (string, error)
		server  bool
	}{
		"plaintext":             {toAPIServer(func(r *Request) { r.TLS = false }), proxyToken, true},
		"another admitted host": {toAPIServer(host("elsewhere.test.invalid")), proxyToken, true},
		"another port":          {toAPIServer(func(r *Request) { r.Port = 6443 }), proxyToken, true},
		"no local API server":   {toAPIServer(), proxyToken, false},
		"unreadable token":      {toAPIServer(), func() (string, error) { return "", errors.New("test: no token file") }, true},
		"empty token":           {toAPIServer(), func() (string, error) { return "", nil }, true},
	} {
		t.Run(name, func(t *testing.T) {
			index := accountIndex(c.token)
			if !c.server {
				index.LocalAPIServer = nil
			}
			assertDecision(t, admit(index, caller, c.request), Denied{decision.CredentialUnavailable})
		})
	}
	// Without this admission's token reader there is no bearer to send.
	assertDecision(t, accountIndex(proxyToken).Evaluate(caller, toAPIServer()), Denied{decision.CredentialUnavailable})
}

func TestLosingTheUseRuleStopsImpersonationOnTheNextRequest(t *testing.T) {
	index := accountIndex(proxyToken)
	other := reader.ServiceAccount{Namespace: namespace, Name: "other-sandbox"}
	index.Rules.PutBinding(bindingFor(other, "other", "account"))
	if _, ok := admit(index, caller, toAPIServer()).(Allowed); !ok {
		t.Fatal("the bound caller was refused")
	}
	index.Rules.DeleteBinding("b")
	assertDecision(t, admit(index, caller, toAPIServer()), Denied{decision.NoBinding})
	if _, ok := admit(index, other, toAPIServer()).(Allowed); !ok {
		t.Error("another subject acting as the same account lost it with the first's binding")
	}
}

func TestCredentialledHTTPRulesRefuseASameNameSuccessor(t *testing.T) {
	credential := secretCredential("test-pat", "token", bearer)
	credential.UID = "00000000-0000-4000-8000-000000000001"
	for _, test := range []struct {
		name string
		rule policyapi.Rule
		path string
	}{
		{"http", egress([]string{"api.github.com"}, nil, nil, credential.Name), "/test"},
		{"git", policyapi.Rule{Type: resources.GitSmartHTTPRuleType, GitSmartHTTP: &policyapi.GitSmartHTTPRule{
			RepositoryURL: "https://api.github.com/test/repo.git", Fetch: true,
		}}, "/test/repo.git/info/refs"},
		{"github-rest", policyapi.Rule{Type: resources.GitHubAPIRuleType, GitHubAPI: &policyapi.GitHubAPIRule{
			APIBaseURL: "https://api.github.com", Repository: "test/repo",
			PullRequests: &policyapi.GitHubPullRequestRule{Read: true},
		}}, "/repos/test/repo/pulls"},
		{"github-graphql", policyapi.Rule{Type: resources.GitHubAPIRuleType, GitHubAPI: &policyapi.GitHubAPIRule{
			APIBaseURL: "https://api.github.com", Repository: "test/repo", CredentialPrincipalID: "42",
			PullRequests: &policyapi.GitHubPullRequestRule{Read: true, Edit: &policyapi.GitHubPRAuthor{Author: "credentialPrincipal"}},
		}}, "/graphql"},
	} {
		t.Run(test.name, func(t *testing.T) {
			test.rule.CredentialRef = &policyapi.CredentialRef{Name: credential.Name, UID: credential.UID}
			index := newIndex([]*policyapi.PolicySet{policySet("test-policy", test.rule)},
				[]*policyapi.PolicyBinding{binding("grant", "test-policy")}, []resources.Credential{credential}, patSecret)
			request := Request{
				Method: http.MethodGet, Host: "api.github.com", Port: 443, TLS: true, Path: test.path,
				Headers: http.Header{"Authorization": {"Bearer " + credential.Placeholder()}},
			}
			if test.name == "github-graphql" {
				request.Method = http.MethodPost
			}
			if got, ok := index.Evaluate(caller, request).(Allowed); !ok || got.CredentialUID != credential.UID {
				t.Fatalf("matching UID did not authorize the request: %+v", got)
			}
			successor := credential
			successor.UID = "00000000-0000-4000-8000-000000000002"
			index.PutCredential(successor)
			if got := index.EvaluateKnown(caller, request); got != (Denied{decision.CredentialUnavailable}) {
				t.Fatalf("same-name successor decision = %+v, want credential-unavailable", got)
			}
			if got := index.Evaluate(caller, Request{Method: http.MethodConnect, Host: request.Host, Port: request.Port}); got != (Denied{decision.CredentialUnavailable}) {
				t.Fatalf("CONNECT with only a mismatched credential rule = %+v", got)
			}
			if got := index.ListEffectivePolicies(caller)[0].Rules[0].Credential; got != nil {
				t.Fatalf("effective rules advertised the successor: %q", got.Name)
			}
		})
	}
}

func TestCredentialReferenceNeedsResolvedUIDForEnforcementAndDiagnostics(t *testing.T) {
	for name, uid := range map[string]string{
		"empty UID":      "",
		"unresolved UID": policyapi.UnresolvedCredentialUID,
	} {
		t.Run(name, func(t *testing.T) {
			rule := githubRule
			rule.CredentialRef = &policyapi.CredentialRef{Name: githubCredential.Name, UID: uid}
			index := standardIndex([]*policyapi.PolicySet{policySet("github", rule)}, binding("grant", "github"))
			assertDecision(t, index.Evaluate(caller, outbound(header(authorization, "Bearer "+githubCredential.Placeholder()))), Denied{decision.CredentialUnavailable})

			if got := index.ListEffectivePolicies(caller)[0].Rules[0].Credential; got != nil {
				t.Fatalf("rules diagnostics exposed unpinned credential %q", got.Name)
			}
		})
	}
}
