package policy

import (
	"errors"
	"log/slog"
	"net/http"
	"slices"
	"strconv"
	"strings"

	policypb "github.com/agentydragon/ducktape/agentplane/policy/v1"

	"github.com/agentydragon/ducktape/agentplane/egress/internal/decision"
	"github.com/agentydragon/ducktape/agentplane/egress/internal/github_api"
	"github.com/agentydragon/ducktape/agentplane/egress/internal/presentation"
	"github.com/agentydragon/ducktape/agentplane/egress/resources"
	policyapi "github.com/agentydragon/ducktape/agentplane/policy/api/v1alpha1"
	"github.com/agentydragon/ducktape/agentplane/policy/reader"
)

// Request is one admission as the proxy sees it: the connection target, never the Host header.
type Request struct {
	Method string
	Host   string
	Port   int
	// TLS is whether the proxy reaches the upstream over TLS, which it verifies.
	TLS bool
	// Path is the request target of a request inside a tunnel; a CONNECT has none.
	Path    string
	Headers http.Header
	// Body is the request body when a JSON credential could be presented in it, else nil.
	Body []byte
	// APIServerToken reads the proxy's own bearer for LocalAPIServer, once per admission so every
	// evaluation of one request sees the same value; nil leaves that bearer unavailable.
	APIServerToken func() (string, error)
}

func (r Request) isConnect() bool { return r.Method == http.MethodConnect }

// Decision is the result of Evaluate: Allowed or Denied.
type Decision interface{ isDecision() }

// Allowed is a request a rule admits, and what it is forwarded as.
type Allowed struct {
	Binding string
	Policy  string
	Rule    int
	// Credential is the credential actually substituted; empty on uncredentialed requests.
	Credential   string
	ProtocolRule *resources.Rule
	// GitHubGraphQL combines repository scopes granted for this credential on the shared endpoint.
	GitHubGraphQL map[githubapi.GraphQLScope]struct{}
	// Rewrites are the headers to forward with the real credential in place of its placeholder.
	Rewrites []presentation.HeaderRewrite
	// BodyRewrite is the JSON body to forward in place of the one sent, or nil.
	BodyRewrite *presentation.BodyRewrite
	// ClusterInternal is whether the deciding rule declared its hosts cluster-internal, which the
	// dial needs: the address check happens where the connection is made, not here.
	ClusterInternal bool
	// Impersonated is the ServiceAccount the proxy acts as on the API server, or nil.
	Impersonated *policyapi.ServiceAccountRef
}

// Denied is a request no rule admits, and why.
type Denied struct{ Reason decision.Reason }

func (Allowed) isDecision() {}
func (Denied) isDecision()  {}

// match is a rule that admits the request, and where the subject got it.
type match struct {
	binding string
	policy  string
	number  int
	rule    resources.Rule
}

// Evaluate fails closed: only a matching rule admits, and the placeholder the request presents
// picks which.
//
// A request presenting a known placeholder is decided by a matching rule naming exactly that
// credential; one presenting none is decided by the first matching rule and is forwarded as it
// came. So a placeholder is never forwarded, and widening what a subject may reach never takes a
// credential away from it.
func (i *Index) Evaluate(caller reader.Subject, request Request) Decision {
	return i.evaluate(i.Rules.Grants(caller), request)
}

// EvaluateKnown rechecks already admitted traffic against locally known policy and expiries.
func (i *Index) EvaluateKnown(caller reader.Subject, request Request) Decision {
	return i.evaluate(i.Rules.KnownGrants(caller), request)
}

func (i *Index) evaluate(grants []reader.Grant[resources.Rule], request Request) Decision {
	if len(grants) == 0 {
		return Denied{decision.NoBinding}
	}
	matches := matchingRules(grants, request)
	if len(matches) == 0 {
		return Denied{decision.NoRule}
	}
	i.mu.RLock()
	defer i.mu.RUnlock()
	// The presentation cannot be interpreted without the definition. Do not forward
	// a placeholder unchanged or infer weaker rules when a matching reference is missing.
	for _, candidate := range matches {
		if ref := candidate.rule.CredentialRef; ref != nil {
			if _, available := i.credentials[*ref]; !available {
				return Denied{decision.CredentialUnavailable}
			}
		}
	}
	// A CONNECT is decided on host alone: its headers belong to the tunnel, and the requests
	// inside it are decided one by one, which is where a target applies.
	var body *presentation.JSONObject
	if !request.isConnect() && i.anyJSONFieldCredential() {
		var err error
		body, err = presentation.ParseJSONBody(request.Headers, request.Body)
		if errors.Is(err, presentation.ErrInvalidJSONBody) && i.demandsBody(matches, request) {
			return Denied{decision.InvalidBody}
		}
	}
	presented := map[string]presentation.Presentation{}
	if !request.isConnect() {
		presented = i.presentedCredentials(request, body)
	}
	if len(presented) == 0 {
		for _, first := range matches {
			if first.rule.Endpoint == nil || request.isConnect() {
				return Allowed{
					Binding: first.binding, Policy: first.policy, Rule: first.number, ClusterInternal: first.rule.ClusterInternal,
				}
			}
		}
		return Denied{decision.PlaceholderUnresolved}
	}
	resolving := -1
	for index, candidate := range matches {
		if resolves(candidate.rule, presented) {
			resolving = index
			break
		}
	}
	if resolving < 0 {
		return Denied{decision.PlaceholderUnresolved}
	}
	decided := matches[resolving]
	// `resolves` admitted exactly one presented credential, and every presented one is in the index.
	name := *decided.rule.CredentialRef
	credential := i.credentials[name]
	account := credential.Source.GetKubernetesServiceAccount()
	impersonating := account != nil
	// The proxy's bearer may act only as the account the credential names: a caller's own
	// impersonation request would ride on the proxy's rights instead.
	if impersonating && suppliesImpersonation(request.Headers) {
		return Denied{decision.ImpersonationForbidden}
	}
	value, ok := i.credentialValue(credential, request)
	if !ok {
		return Denied{decision.CredentialUnavailable}
	}
	bodyRewrite, err := presented[name].BodyRewrite(value)
	if err != nil {
		return Denied{decision.CredentialUnavailable}
	}
	allowed := Allowed{
		Binding:         decided.binding,
		Policy:          decided.policy,
		Rule:            decided.number,
		Credential:      name,
		Rewrites:        presented[name].Rewrites(value),
		BodyRewrite:     bodyRewrite,
		ClusterInternal: decided.rule.ClusterInternal,
	}
	if decided.rule.Endpoint != nil {
		allowed.ProtocolRule = &decided.rule
	}
	if request.Method == http.MethodPost && request.Path != "" && request.Path == decided.rule.GitHubGraphQLPath {
		allowed.GitHubGraphQL = make(map[githubapi.GraphQLScope]struct{})
		for _, candidate := range matches {
			rule := candidate.rule
			if rule.GitHubGraphQLPath != request.Path || rule.ClusterInternal != decided.rule.ClusterInternal ||
				rule.CredentialRef == nil || *rule.CredentialRef != name {
				continue
			}
			allowed.GitHubGraphQL[githubapi.GraphQLScope{
				Repository: rule.GitHubAPI.Repository, Read: rule.GitHubAPI.Read,
				CredentialPrincipalID: rule.GitHubAPI.CredentialPrincipalID,
			}] = struct{}{}
		}
	}
	if impersonating {
		// One decision carries the bearer and the header naming the account, so the proxy's own
		// token is never forwarded without it.
		allowed.Rewrites = append(allowed.Rewrites, presentation.HeaderRewrite{
			Header: ImpersonateUserHeader, Values: []string{"system:serviceaccount:" + account.GetNamespace() + ":" + account.GetName()},
		})
		allowed.Impersonated = &policyapi.ServiceAccountRef{Namespace: account.Namespace, Name: account.Name}
	}
	return allowed
}

// ImpersonateUserHeader is the Kubernetes impersonation header naming the user to act as.
const ImpersonateUserHeader = "Impersonate-User"

// suppliesImpersonation reports whether the request carries any Kubernetes impersonation header:
// Impersonate-User, -Group, -Uid or an Impersonate-Extra-* key.
func suppliesImpersonation(headers http.Header) bool {
	for key := range headers {
		if len(key) >= len("impersonate-") && strings.EqualFold(key[:len("impersonate-")], "impersonate-") {
			return true
		}
	}
	return false
}

// demandsBody reports whether an invalid body must fail the request: some matching rule authorizes
// a credential that a JSON field can carry and the request did not present it in a header target
// instead. Ordinary uploads and header-only credentials are not JSON-only.
func (i *Index) demandsBody(matches []match, request Request) bool {
	for _, candidate := range matches {
		if candidate.rule.CredentialRef == nil {
			continue
		}
		credential, ok := i.credentials[*candidate.rule.CredentialRef]
		if !ok || !credential.HasJSONFieldTarget() {
			continue
		}
		if _, presented := presentation.Present(credential, request.Headers, nil); !presented {
			return true
		}
	}
	return false
}

func (i *Index) anyJSONFieldCredential() bool {
	for _, credential := range i.credentials {
		if credential.HasJSONFieldTarget() {
			return true
		}
	}
	return false
}

// presentedCredentials returns every known credential this request presents, by name.
//
// Known is namespace-wide: any EgressCredential in the index counts, whether or not the subject
// is bound to an egress policy naming it, so a placeholder the subject was never granted is
// recognised and refused rather than forwarded.
func (i *Index) presentedCredentials(request Request, body *presentation.JSONObject) map[string]presentation.Presentation {
	presented := map[string]presentation.Presentation{}
	for name, credential := range i.credentials {
		if p, ok := presentation.Present(credential, request.Headers, body); ok {
			presented[name] = p
		}
	}
	return presented
}

// resolves reports whether the rule names exactly the one credential the request presents.
func resolves(rule resources.Rule, presented map[string]presentation.Presentation) bool {
	if rule.CredentialRef == nil || len(presented) != 1 {
		return false
	}
	_, ok := presented[*rule.CredentialRef]
	return ok
}

// credentialValue is the real value of a credential. A Secret is the proxy's; the API server
// bearer is the proxy's too, and goes only to that server over verified TLS.
func (i *Index) credentialValue(credential resources.Credential, request Request) (string, bool) {
	switch source := credential.Source.GetSource().(type) {
	case *policypb.EgressCredentialSpec_Source_SecretRef:
		ref := source.SecretRef
		secret, ok := i.secrets[ref.GetName()]
		if !ok {
			return "", false
		}
		return secret.Value(ref.GetKey())
	case *policypb.EgressCredentialSpec_Source_KubernetesServiceAccount_:
		// The proxy's own bearer is for the API server LocalAPIServer configures and nowhere else.
		server := i.LocalAPIServer
		if server == nil || !request.TLS || request.Port != server.Port || !strings.EqualFold(request.Host, server.Host) {
			return "", false
		}
		if request.APIServerToken == nil {
			return "", false
		}
		token, err := request.APIServerToken()
		if err != nil {
			slog.Warn("API server token unreadable; refusing", "error", err)
			return "", false
		}
		return token, token != ""
	}
	return "", false
}

// matchingRules returns every rule that admits the request, in walk order: bindings by name, then
// each binding's sets and their rules as listed.
func matchingRules(grants []reader.Grant[resources.Rule], request Request) []match {
	var matches []match
	for _, granted := range grants {
		for _, set := range granted.Sets {
			for _, numbered := range set.Rules {
				if ruleMatches(numbered.Rule, request) {
					matches = append(matches, match{
						binding: granted.Binding, policy: set.Name, number: numbered.Number, rule: numbered.Rule,
					})
				}
			}
		}
	}
	return matches
}

// ruleMatches admits a CONNECT on host alone; the requests inside the tunnel are decided one by one.
func ruleMatches(rule resources.Rule, request Request) bool {
	hostMatched := false
	for _, pattern := range rule.Hosts {
		if hostMatches(pattern, request.Host) {
			hostMatched = true
			break
		}
	}
	if !hostMatched {
		return false
	}
	if rule.Endpoint != nil {
		port := rule.Endpoint.Port()
		if port == "" {
			port = "443"
		}
		if port != strconv.Itoa(request.Port) || !request.isConnect() && !request.TLS {
			return false
		}
	}
	if request.isConnect() {
		return true
	}
	if rule.Methods != nil && !slices.ContainsFunc(rule.Methods, func(method string) bool {
		return strings.EqualFold(method, request.Method)
	}) {
		return false
	}
	if rule.Paths == nil {
		return true
	}
	path := request.Path
	if path == "" {
		path = "/"
	}
	for _, glob := range rule.Paths {
		if glob.Matches(path) {
			return true
		}
	}
	return false
}

// hostMatches: `*` admits any host; suffix wildcards match subdomains, not the apex;
// case-insensitive.
func hostMatches(pattern, host string) bool {
	if pattern == "*" {
		return host != ""
	}
	host, pattern = strings.ToLower(host), strings.ToLower(pattern)
	if domain, wildcard := strings.CutPrefix(pattern, "*."); wildcard {
		return strings.HasSuffix(host, "."+domain) && len(host) > len(domain)+1
	}
	return host == pattern
}
