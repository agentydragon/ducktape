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

	"github.com/agentydragon/ducktape/agentplane/egress/internal/git_smart_http"
	"github.com/agentydragon/ducktape/agentplane/egress/internal/github_api"

	"github.com/agentydragon/ducktape/agentplane/policy/api/policypb"
	resourcepb "github.com/agentydragon/ducktape/agentplane/policy/api/resourcev1"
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
	PostgresRuleType     = "postgres"
	// PlaceholderPrefix starts every placeholder; see Placeholder.
	PlaceholderPrefix = "agentplane-credential-"

	maxHostsPerRule = 256
	maxHostLength   = 256
	maxFieldLength  = 256
)

// TargetMethod names a Target variant where an EgressCredential declares it.
type TargetMethod string

const (
	MethodWholeValue       TargetMethod = "wholeValue"
	MethodSchemeToken      TargetMethod = "schemeToken"
	MethodBasicUsername    TargetMethod = "basicUsername"
	MethodBasicPassword    TargetMethod = "basicPassword"
	MethodBasicWhole       TargetMethod = "basicWhole"
	MethodJSONField        TargetMethod = "jsonField"
	MethodPostgresPassword TargetMethod = "postgresPassword"
)

// EgressRuleTypes is the complete set of PolicySet rule types parsed by egress enforcement and
// PolicyService diagnostics. It returns a fresh slice so callers cannot change the shared catalog.
func EgressRuleTypes() []string {
	return []string{EgressRuleType, GitSmartHTTPRuleType, GitHubAPIRuleType, PostgresRuleType}
}

// Placeholder is what a sandbox sends where the credential goes. It is derived and never
// authored, so one placeholder means one credential without anything having to check that two
// spellings agree; the separator is `-` and not `:` because a `:` cannot be a basicUsername
// component, which ends at the first one.
func Placeholder(credentialName string) string { return PlaceholderPrefix + credentialName }

// Target is one exact location a credential may be presented in: a closed set of variants,
// dispatched on with a type switch. Each names a total parse of that value into the credential
// component and the text around it; adding a presentation means adding a variant, never loosening one.
type Target interface {
	isTarget()
	// ToAPI is the target as an EgressCredential declares it, which is also how a sandbox is told it.
	ToAPI() *policypb.EgressCredentialSpec_Target
}

// WholeValue is `<credential>`: the header value is the credential and nothing else.
type WholeValue struct{ Header string }

// SchemeToken is `<scheme> <credential>`; the scheme is compared case-insensitively.
type SchemeToken struct{ Header, Scheme string }

// BasicUsername is `Basic base64(<credential>:<password>)`.
type BasicUsername struct{ Header string }

// BasicPassword is `Basic base64(<username>:<credential>)`.
type BasicPassword struct{ Header string }

// BasicWhole is `Basic base64(<credential>)`: a payload that is the credential, colon or no colon.
type BasicWhole struct{ Header string }

// JSONField is an exact string value in one top-level JSON object field; no paths or templates.
type JSONField struct{ Field string }

// PostgresPassword is a placeholder password used in a PostgreSQL authentication exchange.
type PostgresPassword struct{}

func (WholeValue) isTarget()       {}
func (SchemeToken) isTarget()      {}
func (BasicUsername) isTarget()    {}
func (BasicPassword) isTarget()    {}
func (BasicWhole) isTarget()       {}
func (JSONField) isTarget()        {}
func (PostgresPassword) isTarget() {}

func (PostgresPassword) ToAPI() *policypb.EgressCredentialSpec_Target {
	return &policypb.EgressCredentialSpec_Target{Method: string(MethodPostgresPassword)}
}

func (t WholeValue) ToAPI() *policypb.EgressCredentialSpec_Target {
	return &policypb.EgressCredentialSpec_Target{Method: string(MethodWholeValue), Header: t.Header}
}

func (t SchemeToken) ToAPI() *policypb.EgressCredentialSpec_Target {
	return &policypb.EgressCredentialSpec_Target{Method: string(MethodSchemeToken), Header: t.Header, Scheme: t.Scheme}
}

func (t BasicUsername) ToAPI() *policypb.EgressCredentialSpec_Target {
	return &policypb.EgressCredentialSpec_Target{Method: string(MethodBasicUsername), Header: t.Header}
}

func (t BasicPassword) ToAPI() *policypb.EgressCredentialSpec_Target {
	return &policypb.EgressCredentialSpec_Target{Method: string(MethodBasicPassword), Header: t.Header}
}

func (t BasicWhole) ToAPI() *policypb.EgressCredentialSpec_Target {
	return &policypb.EgressCredentialSpec_Target{Method: string(MethodBasicWhole), Header: t.Header}
}

func (t JSONField) ToAPI() *policypb.EgressCredentialSpec_Target {
	return &policypb.EgressCredentialSpec_Target{Method: string(MethodJSONField), Field: t.Field}
}

// Source is where a credential's value comes from: a closed set of variants.
type Source interface{ isSource() }

// SecretKey reads a key of a Secret in the credentials namespace.
type SecretKey struct{ Name, Key string }

// KubernetesServiceAccount is a ServiceAccount the proxy acts as by impersonation on its own API
// server: it presents its own bearer there with Impersonate-User naming the account.
type KubernetesServiceAccount struct{ Namespace, Name string }

// Username is the account as the API server names it, which is what Impersonate-User carries. A
// ServiceAccount username is the one form `impersonate` on `serviceaccounts` authorizes.
func (a KubernetesServiceAccount) Username() string {
	return "system:serviceaccount:" + a.Namespace + ":" + a.Name
}

func (SecretKey) isSource()                {}
func (KubernetesServiceAccount) isSource() {}

// Credential is a credential a sandbox may present without holding, named so that its
// placeholder is unique.
type Credential struct {
	UID         string
	Name        string
	Description string
	Source      Source
	Targets     []Target
}

func (c Credential) Placeholder() string { return Placeholder(c.Name) }

// HasJSONFieldTarget reports whether a body, not only a header, can carry this credential.
func (c Credential) HasJSONFieldTarget() bool {
	for _, target := range c.Targets {
		if _, ok := target.(JSONField); ok {
			return true
		}
	}
	return false
}

// CredentialFromAPI reads one EgressCredential into the closed variants the proxy dispatches on.
// PolicyService runs it before it stores a credential, and the proxy again on every credential it
// reads, because a credential read wrongly is a placeholder forwarded raw or a secret sent where it
// should not go.
func CredentialFromAPI(credential *policypb.EgressCredential) (Credential, error) {
	name := credential.GetIdentity().GetName()
	if name == "" {
		return Credential{}, errors.New("EgressCredential: identity.name is required")
	}
	spec := credential.GetSpec()
	if spec.GetDescription() == "" {
		return Credential{}, fmt.Errorf("EgressCredential %s: spec.description is required", name)
	}
	if len(spec.GetTargets()) == 0 {
		return Credential{}, fmt.Errorf("EgressCredential %s: spec.targets needs at least one target", name)
	}
	source, err := sourceFromAPI(spec.GetSource())
	if err != nil {
		return Credential{}, fmt.Errorf("EgressCredential %s: spec.source: %w", name, err)
	}
	parsed := Credential{UID: credential.GetIdentity().GetUid(), Name: name, Description: spec.GetDescription(), Source: source}
	for i, target := range spec.GetTargets() {
		targeted, err := targetFromAPI(target)
		if err != nil {
			return Credential{}, fmt.Errorf("EgressCredential %s: spec.targets[%d]: %w", name, i, err)
		}
		parsed.Targets = append(parsed.Targets, targeted)
	}
	if _, ok := source.(KubernetesServiceAccount); ok && !onlyAuthorizationBearer(parsed.Targets) {
		// The value is the proxy's own API server bearer: anywhere but that header, a JSON field above
		// all, it could be written into an object other callers read.
		return Credential{}, fmt.Errorf(
			"EgressCredential %s: spec.targets: a kubernetesServiceAccount credential has exactly one target, "+
				"schemeToken Bearer on Authorization", name,
		)
	}
	return parsed, nil
}

func onlyAuthorizationBearer(targets []Target) bool {
	if len(targets) != 1 {
		return false
	}
	bearer, ok := targets[0].(SchemeToken)
	return ok && strings.EqualFold(bearer.Header, "Authorization") && strings.EqualFold(bearer.Scheme, "Bearer")
}

func sourceFromAPI(source *policypb.EgressCredentialSpec_Source) (Source, error) {
	switch source := source.GetSource().(type) {
	case *policypb.EgressCredentialSpec_Source_SecretRef:
		ref := source.SecretRef
		if len(validation.IsDNS1123Subdomain(ref.GetName())) != 0 || len(validation.IsConfigMapKey(ref.GetKey())) != 0 {
			return nil, errors.New("secretRef must name a valid Secret and key")
		}
		return SecretKey{Name: ref.GetName(), Key: ref.GetKey()}, nil
	case *policypb.EgressCredentialSpec_Source_KubernetesServiceAccount_:
		account := source.KubernetesServiceAccount
		// The API server builds the username from these, so a name it would not accept must not reach a header.
		if problems := validation.IsDNS1123Label(account.GetNamespace()); len(problems) > 0 {
			return nil, fmt.Errorf("kubernetesServiceAccount.namespace %q: %s", account.GetNamespace(), strings.Join(problems, "; "))
		}
		if problems := validation.IsDNS1123Subdomain(account.GetName()); len(problems) > 0 {
			return nil, fmt.Errorf("kubernetesServiceAccount.name %q: %s", account.GetName(), strings.Join(problems, "; "))
		}
		return KubernetesServiceAccount{Namespace: account.GetNamespace(), Name: account.GetName()}, nil
	}
	return nil, errors.New("source must set one of secretRef or kubernetesServiceAccount")
}

func targetFromAPI(target *policypb.EgressCredentialSpec_Target) (Target, error) {
	method, header, field, scheme := TargetMethod(target.GetMethod()), target.GetHeader(), target.GetField(), target.GetScheme()
	if method == MethodPostgresPassword {
		if header != "" || field != "" || scheme != "" {
			return nil, errors.New("postgresPassword takes no arguments")
		}
		return PostgresPassword{}, nil
	}
	if method == MethodJSONField {
		if header != "" || scheme != "" {
			return nil, errors.New("jsonField takes only a field")
		}
		if field == "" || len(field) > maxFieldLength {
			return nil, fmt.Errorf("jsonField.field must be 1 to %d characters", maxFieldLength)
		}
		return JSONField{Field: field}, nil
	}
	if !httpguts.ValidHeaderFieldName(header) {
		return nil, errors.New("valid header name is required")
	}
	if field != "" {
		return nil, fmt.Errorf("%s takes no field", method)
	}
	if method != MethodSchemeToken && scheme != "" {
		return nil, fmt.Errorf("%s takes no scheme", method)
	}
	switch method {
	case MethodWholeValue:
		return WholeValue{Header: header}, nil
	case MethodSchemeToken:
		if scheme == "" {
			return nil, errors.New("schemeToken needs a scheme")
		}
		return SchemeToken{Header: header, Scheme: scheme}, nil
	case MethodBasicUsername:
		return BasicUsername{Header: header}, nil
	case MethodBasicPassword:
		return BasicPassword{Header: header}, nil
	case MethodBasicWhole:
		return BasicWhole{Header: header}, nil
	}
	return nil, fmt.Errorf("unknown target method %q", method)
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
	// CredentialRef identifies the EgressCredential this rule substitutes.
	CredentialRef *resourcepb.CredentialRef
	// ClusterInternal declares the hosts are inside the cluster and meant to be, so the proxy's
	// refusal of private addresses does not apply to them.
	ClusterInternal   bool
	Endpoint          *url.URL
	GitSmartHTTP      *gitsmarthttp.SmartHTTPPolicy
	GitHubAPI         *githubapi.PullRequestPolicy
	GitHubGraphQLPath string
	Postgres          *resourcepb.PostgresRule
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
func ParseRule(rule *resourcepb.Rule) (Rule, error) {
	if rule.Type == PostgresRuleType {
		cfg := rule.Postgres
		if cfg == nil || rule.CredentialRef == nil || rule.CredentialRef.Name == "" ||
			rule.GitSmartHttp != nil || rule.GithubApi != nil || rule.Hosts != nil ||
			rule.Methods != nil || rule.Paths != nil || rule.ClusterInternal || rule.Role != nil ||
			rule.Namespaces != nil || rule.ClusterRole != "" || rule.Policy != nil ||
			rule.Operations != nil || rule.Targets != nil || rule.Environments != nil ||
			cfg.Host == "" || len(cfg.Host) > maxHostLength || len(validation.IsDNS1123Subdomain(cfg.Host)) != 0 ||
			cfg.Port < 1 || cfg.Port > 65535 || !validPostgresName(cfg.Username) || len(cfg.Databases) == 0 {
			return Rule{}, errors.New("invalid postgres rule")
		}
		seenDatabases := make(map[string]struct{}, len(cfg.Databases))
		for _, database := range cfg.Databases {
			if !validPostgresName(database) {
				return Rule{}, errors.New("postgres database must be 1 to 63 bytes and contain no NUL")
			}
			if _, duplicate := seenDatabases[database]; duplicate {
				return Rule{}, fmt.Errorf("postgres database %q is repeated", database)
			}
			seenDatabases[database] = struct{}{}
		}
		return Rule{CredentialRef: rule.CredentialRef, Postgres: cfg}, nil
	}
	if rule.Postgres != nil {
		return Rule{}, errors.New("postgres settings must match the rule type")
	}
	if rule.Type == GitSmartHTTPRuleType || rule.Type == GitHubAPIRuleType {
		return parseProtocolRule(rule)
	}
	if rule.GitSmartHttp != nil || rule.GithubApi != nil {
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
		parsed.CredentialRef = rule.CredentialRef
	}
	return parsed, nil
}

// PostgreSQL role and database identifiers have a 63-byte limit with the default
// NAMEDATALEN, and protocol startup fields are NUL-terminated.
func validPostgresName(value string) bool {
	return len(value) > 0 && len(value) <= 63 && !strings.ContainsRune(value, '\x00')
}

func parseProtocolRule(raw *resourcepb.Rule) (Rule, error) {
	if raw.CredentialRef == nil || raw.CredentialRef.Name == "" || raw.Hosts != nil ||
		raw.Methods != nil || raw.Paths != nil || raw.ClusterInternal || raw.Role != nil ||
		raw.Namespaces != nil || raw.ClusterRole != "" || raw.Policy != nil ||
		raw.Operations != nil || raw.Targets != nil || raw.Environments != nil {
		return Rule{}, errors.New("protocol rule requires a credentialRef and its protocol settings")
	}
	rule := Rule{CredentialRef: raw.CredentialRef}
	var err error
	switch raw.Type {
	case GitSmartHTTPRuleType:
		cfg := raw.GitSmartHttp
		if cfg == nil || raw.GithubApi != nil {
			return Rule{}, errors.New("expected gitSmartHttp settings")
		}
		p := gitsmarthttp.SmartHTTPPolicy{RepositoryURL: cfg.RepositoryUrl, Fetch: cfg.Fetch}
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
		cfg := raw.GithubApi
		if cfg == nil || raw.GitSmartHttp != nil {
			return Rule{}, errors.New("expected githubApi settings")
		}
		pr := cfg.PullRequests
		var principalID int64
		if cfg.CredentialPrincipalId != "" {
			principalID, err = strconv.ParseInt(cfg.CredentialPrincipalId, 10, 64)
			if err != nil || principalID <= 0 || strconv.FormatInt(principalID, 10) != cfg.CredentialPrincipalId {
				return Rule{}, errors.New("invalid GitHub credential principal ID")
			}
		}
		p := githubapi.PullRequestPolicy{
			APIBaseURL: cfg.ApiBaseUrl, Repository: cfg.Repository,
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
			for _, auth := range []*resourcepb.GitHubPRAuthor{pr.Edit, pr.Close} {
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
