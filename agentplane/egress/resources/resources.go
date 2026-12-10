// Package resources reads the objects the egress proxy gets from the API server into the types its
// decision runs on, once, at the boundary: an EgressCredential, the egress rules of a PolicySet,
// and a Secret.
package resources

import (
	"errors"
	"fmt"
	"net/url"
	"regexp"
	"strconv"
	"strings"

	"buf.build/go/protovalidate"
	egressrulespb "github.com/agentydragon/ducktape/agentplane/egress/api/rules/egress_rulespb"
	"github.com/agentydragon/ducktape/agentplane/egress/internal/git_smart_http"
	"github.com/agentydragon/ducktape/agentplane/egress/internal/github_api"
	"google.golang.org/protobuf/proto"

	policyapi "github.com/agentydragon/ducktape/agentplane/policy/api/v1alpha1"
	policypb "github.com/agentydragon/ducktape/agentplane/policy/v1"
	"golang.org/x/net/http/httpguts"
	corev1 "k8s.io/api/core/v1"
	"k8s.io/apimachinery/pkg/util/validation"
)

const (
	// CredentialsPlural is the plural of the EgressCredential kind.
	CredentialsPlural = "egresscredentials"
	// EgressRuleType is the PolicySet rule type this proxy enforces.
	EgressRuleType       = "egress"
	GitSmartHTTPRuleType = "gitSmartHttp"
	GitHubAPIRuleType    = "githubApi"
	// PlaceholderPrefix starts every placeholder; see Placeholder.
	PlaceholderPrefix = "agentplane-credential-"

	maxHostsPerRule = 256
	maxHostLength   = 256
)

// Placeholder is what a sandbox sends where the credential goes. It is derived and never
// authored, so one placeholder means one credential without anything having to check that two
// spellings agree; the separator is `-` and not `:` because a `:` cannot be a basicUsername
// component, which ends at the first one.
func Placeholder(credentialName string) string { return PlaceholderPrefix + credentialName }

// Credential is a credential a sandbox may present without holding, named so that its
// placeholder is unique.
type Credential struct {
	UID         string
	Name        string
	Description string
	Source      *policypb.EgressCredentialSpec_Source
	Targets     []*egressrulespb.Target
}

func (c Credential) Placeholder() string { return Placeholder(c.Name) }

// HasJSONFieldTarget reports whether a body, not only a header, can carry this credential.
func (c Credential) HasJSONFieldTarget() bool {
	for _, target := range c.Targets {
		if target.GetMethod() == egressrulespb.Target_METHOD_JSON_FIELD {
			return true
		}
	}
	return false
}

// CredentialFromAPI reads one EgressCredential into the closed variants the proxy dispatches on.
// PolicyService validates writes; the proxy checks again because a credential read wrongly is a
// placeholder forwarded raw or a secret sent where it should not go.
func CredentialFromAPI(credential *policypb.EgressCredential) (Credential, error) {
	name := credential.GetIdentity().GetName()
	if name == "" {
		return Credential{}, errors.New("EgressCredential: metadata.name is required")
	}
	if credential.GetSpec() == nil {
		return Credential{}, fmt.Errorf("EgressCredential %s: spec is required", name)
	}
	if err := protovalidate.Validate(credential.GetSpec()); err != nil {
		return Credential{}, fmt.Errorf("EgressCredential %s: %w", name, err)
	}
	source, err := sourceFromAPI(credential.GetSpec().GetSource())
	if err != nil {
		return Credential{}, fmt.Errorf("EgressCredential %s: spec.source: %w", name, err)
	}
	parsed := Credential{UID: credential.GetIdentity().GetUid(), Name: name, Description: credential.GetSpec().GetDescription(), Source: source}
	for i, target := range credential.GetSpec().GetTargets() {
		targeted, err := targetFromAPI(target)
		if err != nil {
			return Credential{}, fmt.Errorf("EgressCredential %s: spec.targets[%d]: %w", name, i, err)
		}
		parsed.Targets = append(parsed.Targets, targeted)
	}
	return parsed, nil
}

func sourceFromAPI(source *policypb.EgressCredentialSpec_Source) (*policypb.EgressCredentialSpec_Source, error) {
	switch variant := source.GetSource().(type) {
	case *policypb.EgressCredentialSpec_Source_SecretRef:
		if variant == nil {
			return nil, errors.New("secretRef is required")
		}
		if len(validation.IsDNS1123Subdomain(variant.SecretRef.GetName())) != 0 || len(validation.IsConfigMapKey(variant.SecretRef.GetKey())) != 0 {
			return nil, errors.New("secretRef must name a valid Secret and key")
		}
		return source, nil
	case *policypb.EgressCredentialSpec_Source_KubernetesServiceAccount_:
		if variant == nil {
			return nil, errors.New("kubernetesServiceAccount is required")
		}
		account := variant.KubernetesServiceAccount
		// The API server builds the username from these, so a name it would not accept must not reach a header.
		if problems := validation.IsDNS1123Label(account.GetNamespace()); len(problems) > 0 {
			return nil, fmt.Errorf("kubernetesServiceAccount.namespace %q: %s", account.GetNamespace(), strings.Join(problems, "; "))
		}
		if problems := validation.IsDNS1123Subdomain(account.GetName()); len(problems) > 0 {
			return nil, fmt.Errorf("kubernetesServiceAccount.name %q: %s", account.GetName(), strings.Join(problems, "; "))
		}
		return source, nil
	default:
		return nil, errors.New("source must name a Secret or ServiceAccount")
	}
}

func targetFromAPI(target *policypb.EgressCredentialSpec_Target) (*egressrulespb.Target, error) {
	if target == nil {
		return nil, errors.New("target is required")
	}
	if target.Method != "jsonField" && !httpguts.ValidHeaderFieldName(target.Header) {
		return nil, errors.New("valid header name is required")
	}
	methods := map[string]egressrulespb.Target_Method{
		"wholeValue":    egressrulespb.Target_METHOD_WHOLE_VALUE,
		"schemeToken":   egressrulespb.Target_METHOD_SCHEME_TOKEN,
		"basicUsername": egressrulespb.Target_METHOD_BASIC_USERNAME,
		"basicPassword": egressrulespb.Target_METHOD_BASIC_PASSWORD,
		"basicWhole":    egressrulespb.Target_METHOD_BASIC_WHOLE,
		"jsonField":     egressrulespb.Target_METHOD_JSON_FIELD,
	}
	method, ok := methods[target.Method]
	if !ok {
		return nil, fmt.Errorf("unknown target method %q", target.Method)
	}
	out := &egressrulespb.Target{Method: method}
	if target.Header != "" {
		out.Header = proto.String(target.Header)
	}
	if target.Field != "" {
		out.Field = proto.String(target.Field)
	}
	if target.Scheme != "" {
		out.Scheme = proto.String(target.Scheme)
	}
	return out, nil
}

// Rule is an egress rule of a PolicySet: the hosts, methods and paths it admits and the credential
// it substitutes.
type Rule struct {
	// Hosts are exact hosts, `*.` suffix wildcards (`*.github.com`), or `*` for any public destination.
	Hosts []string
	// Methods are the HTTP methods admitted. Nil admits any; a present empty list admits none.
	Methods []string
	// Paths are globs: `*` within one segment, `**` across segments. Nil admits any; a present
	// empty list admits none.
	Paths []PathGlob
	// CredentialRef names the EgressCredential in the policy's namespace this rule substitutes.
	CredentialRef *string
	// ClusterInternal declares the hosts are inside the cluster and meant to be, so the proxy's
	// refusal of private addresses does not apply to them.
	ClusterInternal   bool
	Endpoint          *url.URL
	GitSmartHTTP      *gitsmarthttp.SmartHTTPPolicy
	GitHubAPI         *githubapi.PullRequestPolicy
	GitHubGraphQLPath string
}

// PathGlob is a path pattern compiled once.
type PathGlob struct {
	Pattern string
	regex   *regexp.Regexp
}

// NewPathGlob compiles a glob over the path without its query: `*` stays within a segment,
// `**` crosses segments.
func NewPathGlob(pattern string) PathGlob {
	var regex strings.Builder
	regex.WriteString(`\A(?:`)
	for rest := pattern; rest != ""; {
		switch {
		case strings.HasPrefix(rest, "**"):
			regex.WriteString(".*")
			rest = rest[2:]
		case rest[0] == '*':
			regex.WriteString("[^/]*")
			rest = rest[1:]
		default:
			next := strings.IndexByte(rest, '*')
			if next < 0 {
				next = len(rest)
			}
			regex.WriteString(regexp.QuoteMeta(rest[:next]))
			rest = rest[next:]
		}
	}
	regex.WriteString(`)\z`)
	return PathGlob{Pattern: pattern, regex: regexp.MustCompile(regex.String())}
}

// Matches reports whether the glob matches the path, ignoring any query.
func (g PathGlob) Matches(path string) bool {
	path, _, _ = strings.Cut(path, "?")
	return g.regex.MatchString(path)
}

// ParseRule validates one egress rule of a PolicySet.
func ParseRule(rule policyapi.Rule) (Rule, error) {
	if rule.Type == GitSmartHTTPRuleType || rule.Type == GitHubAPIRuleType {
		return parseProtocolRule(rule)
	}
	if rule.GitSmartHTTP != nil || rule.GitHubAPI != nil {
		return Rule{}, errors.New("protocol settings must match the rule type")
	}
	if len(rule.Hosts) == 0 || len(rule.Hosts) > maxHostsPerRule {
		return Rule{}, fmt.Errorf("hosts needs 1 to %d entries", maxHostsPerRule)
	}
	blanket := false
	for _, host := range rule.Hosts {
		if len(host) > maxHostLength {
			return Rule{}, fmt.Errorf("a host is longer than %d characters", maxHostLength)
		}
		blanket = blanket || host == "*"
	}
	if blanket && (rule.ClusterInternal || rule.CredentialRef != nil) {
		return Rule{}, errors.New("a blanket host rule cannot set clusterInternal or credentialRef")
	}
	parsed := Rule{Hosts: rule.Hosts, Methods: rule.Methods, ClusterInternal: rule.ClusterInternal}
	if rule.Paths != nil {
		parsed.Paths = make([]PathGlob, len(rule.Paths))
		for i, pattern := range rule.Paths {
			parsed.Paths[i] = NewPathGlob(pattern)
		}
	}
	if rule.CredentialRef != nil {
		parsed.CredentialRef = &rule.CredentialRef.Name
	}
	return parsed, nil
}

func parseProtocolRule(raw policyapi.Rule) (Rule, error) {
	if raw.CredentialRef == nil || raw.CredentialRef.Name == "" || raw.Hosts != nil ||
		raw.Methods != nil || raw.Paths != nil || raw.ClusterInternal || raw.Role != nil ||
		raw.Namespaces != nil || raw.ClusterRole != "" || raw.Policy != nil ||
		raw.Operations != nil || raw.Targets != nil || raw.Environments != nil {
		return Rule{}, errors.New("protocol rule requires a credentialRef and its protocol settings")
	}
	rule := Rule{CredentialRef: &raw.CredentialRef.Name}
	var err error
	switch raw.Type {
	case GitSmartHTTPRuleType:
		cfg := raw.GitSmartHTTP
		if cfg == nil || raw.GitHubAPI != nil {
			return Rule{}, errors.New("expected gitSmartHttp settings")
		}
		p := gitsmarthttp.SmartHTTPPolicy{RepositoryURL: cfg.RepositoryURL, Fetch: cfg.Fetch}
		for _, push := range cfg.Push {
			permission := gitsmarthttp.PushPermission{Refs: push.Refs}
			for _, action := range push.Operations {
				switch action {
				case "create":
					permission.Create = true
				case "forcePush":
					permission.ForcePush = true
				case "delete":
					permission.Delete = true
				default:
					return Rule{}, errors.New("unsupported Git push operation")
				}
			}
			p.Push = append(p.Push, permission)
		}
		rule.Endpoint, err = p.Endpoint()
		if err != nil {
			return Rule{}, err
		}
		rule.GitSmartHTTP = &p
		path := strings.TrimRight(rule.Endpoint.Path, "/")
		rule.Methods = []string{"GET", "POST"}
		rule.Paths = []PathGlob{NewPathGlob(path + "/info/refs"), NewPathGlob(path + "/git-upload-pack"), NewPathGlob(path + "/git-receive-pack")}
	case GitHubAPIRuleType:
		cfg := raw.GitHubAPI
		if cfg == nil || raw.GitSmartHTTP != nil {
			return Rule{}, errors.New("expected githubApi settings")
		}
		pr := cfg.PullRequests
		var principalID int64
		if cfg.CredentialPrincipalID != "" {
			principalID, err = strconv.ParseInt(cfg.CredentialPrincipalID, 10, 64)
			if err != nil || principalID <= 0 || strconv.FormatInt(principalID, 10) != cfg.CredentialPrincipalID {
				return Rule{}, errors.New("invalid GitHub credential principal ID")
			}
		}
		p := githubapi.PullRequestPolicy{
			APIBaseURL: cfg.APIBaseURL, Repository: cfg.Repository,
			CredentialPrincipalID: principalID,
		}
		if pr != nil {
			p.Read = pr.Read
			if pr.Create != nil {
				if len(pr.Create.HeadRefs) == 0 {
					return Rule{}, errors.New("creating PRs requires headRefs")
				}
				p.CreateHeadRefs = pr.Create.HeadRefs
			}
			for _, auth := range []*policyapi.GitHubPRAuthor{pr.Edit, pr.Close} {
				if auth != nil && auth.Author != "credentialPrincipal" {
					return Rule{}, errors.New("unsupported PR author selector")
				}
			}
			p.EditOwn, p.CloseOwn = pr.Edit != nil, pr.Close != nil
		}
		if stacks := cfg.Stacks; stacks != nil {
			p.Stacks = &githubapi.StackPolicy{Read: stacks.Read, Create: stacks.Create, Append: stacks.Append, Unstack: stacks.Unstack}
			if members := stacks.MemberPullRequests; members != nil {
				p.Stacks.MemberPullRequests = &githubapi.StackMemberSelector{Author: members.Author, HeadRefs: members.HeadRefs}
			}
		}
		rule.Endpoint, err = p.Endpoint()
		if err != nil {
			return Rule{}, err
		}
		rule.GitHubAPI = &p
		path := strings.TrimRight(rule.Endpoint.Path, "/") + "/repos/" + p.Repository
		rule.Methods = []string{"GET", "POST", "PATCH"}
		if pr != nil {
			rule.Paths = []PathGlob{NewPathGlob(path + "/pulls"), NewPathGlob(path + "/pulls/*")}
		}
		if p.EditOwn {
			rule.GitHubGraphQLPath = githubapi.GraphQLPath(rule.Endpoint.Path)
			rule.Paths = append(rule.Paths, NewPathGlob(rule.GitHubGraphQLPath))
		}
		if p.Stacks != nil {
			rule.Paths = append(rule.Paths, NewPathGlob(path+"/stacks"), NewPathGlob(path+"/stacks/*"), NewPathGlob(path+"/stacks/*/add"))
			if p.Stacks.Unstack {
				rule.Paths = append(rule.Paths, NewPathGlob(path+"/stacks/*/unstack"))
			}
		}
	}
	rule.Hosts = []string{rule.Endpoint.Hostname()}
	return rule, nil
}

// Secret is one Secret's data, never logged: it holds credential values.
type Secret struct {
	Name string
	data map[string]string
}

// NewSecret returns a Secret holding data.
func NewSecret(name string, data map[string]string) Secret { return Secret{Name: name, data: data} }

// SecretFromV1 reads a Secret off the API server; the client has already base64-decoded `data`.
func SecretFromV1(secret *corev1.Secret) Secret {
	data := make(map[string]string, len(secret.Data))
	for key, value := range secret.Data {
		data[key] = string(value)
	}
	return Secret{Name: secret.Name, data: data}
}

// Value returns the value of key, if the Secret holds it.
func (s Secret) Value(key string) (string, bool) {
	value, ok := s.data[key]
	return value, ok
}

func (Secret) String() string   { return "Secret{redacted}" }
func (Secret) GoString() string { return "Secret{redacted}" }
