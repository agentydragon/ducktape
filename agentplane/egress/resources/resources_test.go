package resources

import (
	"fmt"
	"strings"
	"testing"

	"github.com/agentydragon/ducktape/agentplane/policy/api/policypb"
	resourcepb "github.com/agentydragon/ducktape/agentplane/policy/api/resourcev1"
	"google.golang.org/protobuf/proto"
)

func credential(from *policypb.EgressCredentialSpec_Source, targets ...*policypb.EgressCredentialSpec_Target) *policypb.EgressCredential {
	return &policypb.EgressCredential{
		Identity: &policypb.PolicyResourceIdentity{Name: "github-pat", Uid: "uid-github"},
		Spec:     &policypb.EgressCredentialSpec{Description: "d", Source: from, Targets: targets},
	}
}

func declared(method TargetMethod, header, field, scheme string) *policypb.EgressCredentialSpec_Target {
	return &policypb.EgressCredentialSpec_Target{Method: string(method), Header: header, Field: field, Scheme: scheme}
}

var (
	bearer       = declared(MethodSchemeToken, "Authorization", "", "Bearer")
	secretSource = &policypb.EgressCredentialSpec_Source{Source: &policypb.EgressCredentialSpec_Source_SecretRef{
		SecretRef: &policypb.EgressCredentialSpec_Source_SecretKeyRef{Name: "pat", Key: "token"},
	}}
)

func accountSource(namespace, name string) *policypb.EgressCredentialSpec_Source {
	return &policypb.EgressCredentialSpec_Source{Source: &policypb.EgressCredentialSpec_Source_KubernetesServiceAccount_{
		KubernetesServiceAccount: &policypb.EgressCredentialSpec_Source_KubernetesServiceAccount{Namespace: namespace, Name: name},
	}}
}

func TestCredentialFromAPISources(t *testing.T) {
	for name, tc := range map[string]struct {
		source *policypb.EgressCredentialSpec_Source
		want   Source
	}{
		"secret": {secretSource, SecretKey{Name: "pat", Key: "token"}},
		"account": {
			accountSource("accounts", "shared.diagnostics"),
			KubernetesServiceAccount{Namespace: "accounts", Name: "shared.diagnostics"},
		},
	} {
		t.Run(name, func(t *testing.T) {
			got, err := CredentialFromAPI(credential(tc.source, bearer))
			if err != nil {
				t.Fatal(err)
			}
			if got.Source != tc.want || got.UID != "uid-github" || got.Placeholder() != "agentplane-credential-github-pat" {
				t.Fatalf("got %#v", got)
			}
		})
	}
}

func TestCredentialFromAPITargets(t *testing.T) {
	for name, tc := range map[string]struct {
		target *policypb.EgressCredentialSpec_Target
		want   Target
	}{
		"whole value":       {declared(MethodWholeValue, "X-Api-Key", "", ""), WholeValue{Header: "X-Api-Key"}},
		"scheme token":      {bearer, SchemeToken{Header: "Authorization", Scheme: "Bearer"}},
		"basic username":    {declared(MethodBasicUsername, "Authorization", "", ""), BasicUsername{Header: "Authorization"}},
		"basic password":    {declared(MethodBasicPassword, "Authorization", "", ""), BasicPassword{Header: "Authorization"}},
		"basic whole":       {declared(MethodBasicWhole, "Authorization", "", ""), BasicWhole{Header: "Authorization"}},
		"json field":        {declared(MethodJSONField, "", "password", ""), JSONField{Field: "password"}},
		"postgres password": {declared(MethodPostgresPassword, "", "", ""), PostgresPassword{}},
	} {
		t.Run(name, func(t *testing.T) {
			got, err := CredentialFromAPI(credential(secretSource, tc.target))
			if err != nil || got.Targets[0] != tc.want {
				t.Fatalf("got %#v, %v", got.Targets, err)
			}
			if declared := got.Targets[0].ToAPI(); !proto.Equal(declared, tc.target) {
				t.Errorf("ToAPI() = %v, want the target as declared, %v", declared, tc.target)
			}
		})
	}
}

func TestCredentialFromAPIRefusesWhatItDoesNotUnderstand(t *testing.T) {
	noDescription := credential(secretSource, bearer)
	noDescription.Spec.Description = ""
	noName := credential(secretSource, bearer)
	noName.Identity.Name = ""
	for name, credential := range map[string]*policypb.EgressCredential{
		"no name":                         noName,
		"no description":                  noDescription,
		"no source":                       credential(&policypb.EgressCredentialSpec_Source{}, bearer),
		"no targets":                      credential(secretSource),
		"scheme token without scheme":     credential(secretSource, declared(MethodSchemeToken, "Authorization", "", "")),
		"scheme on a basic target":        credential(secretSource, declared(MethodBasicWhole, "Authorization", "", "Bearer")),
		"header on a json target":         credential(secretSource, declared(MethodJSONField, "X", "password", "")),
		"field on a header target":        credential(secretSource, declared(MethodWholeValue, "X", "password", "")),
		"json target without a field":     credential(secretSource, declared(MethodJSONField, "", "", "")),
		"unknown method":                  credential(secretSource, declared("bearer", "X", "", "")),
		"no header":                       credential(secretSource, declared(MethodWholeValue, "", "", "")),
		"account in an invalid namespace": credential(accountSource("Accounts", "diagnostics"), bearer),
		"account name with a colon":       credential(accountSource("accounts", "a:b"), bearer),
		"account in a json field":         credential(accountSource("accounts", "diagnostics"), declared(MethodJSONField, "", "token", "")),
		"account as postgres password":    credential(accountSource("accounts", "diagnostics"), declared(MethodPostgresPassword, "", "", "")),
		"postgres target with a header":   credential(secretSource, declared(MethodPostgresPassword, "Authorization", "", "")),
		"account in another header":       credential(accountSource("accounts", "diagnostics"), declared(MethodSchemeToken, "X-Token", "", "Bearer")),
		"account in two targets": credential(accountSource("accounts", "diagnostics"), bearer,
			declared(MethodBasicPassword, "Authorization", "", "")),
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := CredentialFromAPI(credential); err == nil {
				t.Fatal("converted")
			}
		})
	}
}

// The API server fixes this form: it is what `impersonate` on `serviceaccounts` authorizes.
func TestKubernetesServiceAccountUsernameIsTheAPIServersServiceAccountForm(t *testing.T) {
	account := KubernetesServiceAccount{Namespace: "accounts", Name: "diagnostics"}
	if got := account.Username(); got != "system:serviceaccount:accounts:diagnostics" {
		t.Errorf("Username() = %q", got)
	}
}

func TestParseRuleRefusesABlanketThatSubstitutesOrReachesIn(t *testing.T) {
	for _, hosts := range [][]string{{"*"}, {"api.github.com", "*"}} {
		for _, rule := range []*resourcepb.Grant{
			{Permission: &resourcepb.Grant_Http{Http: &resourcepb.HttpAccess{Hosts: hosts, CredentialRef: &resourcepb.CredentialRef{Name: "github-pat"}}}},
			{Permission: &resourcepb.Grant_Http{Http: &resourcepb.HttpAccess{Hosts: hosts, ClusterInternal: true}}},
		} {
			if _, err := ParseRule(rule); err == nil {
				t.Fatalf("parsed %#v", rule)
			}
		}
	}
	if _, err := ParseRule(&resourcepb.Grant{Permission: &resourcepb.Grant_Http{Http: &resourcepb.HttpAccess{}}}); err == nil {
		t.Fatal("a rule needs hosts")
	}
}

func TestExtensionMethod(t *testing.T) {
	rule, err := ParseRule(&resourcepb.Grant{Permission: &resourcepb.Grant_Http{Http: &resourcepb.HttpAccess{Hosts: []string{"a.test"}, Methods: []string{"M-SEARCH"}}}})
	if err != nil || len(rule.Methods) != 1 || rule.Methods[0] != "M-SEARCH" {
		t.Fatalf("extension method = %v, %v", rule.Methods, err)
	}
}

func TestParseRuleKeepsAbsentDistinctFromEmpty(t *testing.T) {
	rule, err := ParseRule(&resourcepb.Grant{Permission: &resourcepb.Grant_Http{Http: &resourcepb.HttpAccess{Hosts: []string{"a.test"}, Methods: []string{}, Paths: nil}}})
	if err != nil {
		t.Fatal(err)
	}
	if rule.Methods == nil || rule.Paths != nil {
		t.Fatalf("an empty method list admits none and an absent path list admits any: %#v", rule)
	}
}

func TestParsePostgresRuleRequiresAnExactValidTarget(t *testing.T) {
	valid := &resourcepb.Grant{Permission: &resourcepb.Grant_Postgres{Postgres: &resourcepb.PostgresAccess{CredentialRef: &resourcepb.CredentialRef{Name: "db-password"}, Endpoint: &resourcepb.PostgresRule{
		Host: "db.example.com", Port: 5432, Databases: []string{"application", "analytics"}, Username: "reader",
	}}}}
	parsed, err := ParseRule(valid)
	if err != nil || parsed.Postgres == nil || parsed.CredentialRef == nil || parsed.CredentialRef.Name != "db-password" {
		t.Fatalf("parsed %#v, error %v", parsed, err)
	}

	invalid := map[string]*resourcepb.Grant{
		"missing postgres settings": {Permission: &resourcepb.Grant_Postgres{Postgres: &resourcepb.PostgresAccess{CredentialRef: valid.GetPostgres().CredentialRef, Endpoint: nil}}},
		"missing credential":        {Permission: &resourcepb.Grant_Postgres{Postgres: &resourcepb.PostgresAccess{Endpoint: valid.GetPostgres().Endpoint}}},
		"wildcard host":             {Permission: &resourcepb.Grant_Postgres{Postgres: &resourcepb.PostgresAccess{CredentialRef: valid.GetPostgres().CredentialRef, Endpoint: &resourcepb.PostgresRule{Host: "*.example.com", Port: 5432, Databases: []string{"application"}, Username: "reader"}}}},
		"uppercase host":            {Permission: &resourcepb.Grant_Postgres{Postgres: &resourcepb.PostgresAccess{CredentialRef: valid.GetPostgres().CredentialRef, Endpoint: &resourcepb.PostgresRule{Host: "DB.example.com", Port: 5432, Databases: []string{"application"}, Username: "reader"}}}},
		"invalid port":              {Permission: &resourcepb.Grant_Postgres{Postgres: &resourcepb.PostgresAccess{CredentialRef: valid.GetPostgres().CredentialRef, Endpoint: &resourcepb.PostgresRule{Host: "db.example.com", Port: 65536, Databases: []string{"application"}, Username: "reader"}}}},
		"empty database":            {Permission: &resourcepb.Grant_Postgres{Postgres: &resourcepb.PostgresAccess{CredentialRef: valid.GetPostgres().CredentialRef, Endpoint: &resourcepb.PostgresRule{Host: "db.example.com", Port: 5432, Databases: []string{""}, Username: "reader"}}}},
		"duplicate database":        {Permission: &resourcepb.Grant_Postgres{Postgres: &resourcepb.PostgresAccess{CredentialRef: valid.GetPostgres().CredentialRef, Endpoint: &resourcepb.PostgresRule{Host: "db.example.com", Port: 5432, Databases: []string{"application", "application"}, Username: "reader"}}}},
		"NUL in username":           {Permission: &resourcepb.Grant_Postgres{Postgres: &resourcepb.PostgresAccess{CredentialRef: valid.GetPostgres().CredentialRef, Endpoint: &resourcepb.PostgresRule{Host: "db.example.com", Port: 5432, Databases: []string{"application"}, Username: "reader\x00admin"}}}},
	}
	for name, rule := range invalid {
		t.Run(name, func(t *testing.T) {
			if _, err := ParseRule(rule); err == nil {
				t.Fatalf("parsed invalid rule %#v", rule)
			}
		})
	}
}

func TestPathGlob(t *testing.T) {
	for _, tc := range []struct {
		pattern, path string
		want          bool
	}{
		{"/repos/*/contents", "/repos/a/contents", true},
		{"/repos/*/contents", "/repos/a/b/contents", false},
		{"/repos/**", "/repos/a/b/c", true},
		{"/repos/**", "/repos", false},
		{"/repos/**/contents", "/repos/a/b/contents", true},
		{"/user", "/user?x=1", true},
		{"/user", "/users", false},
		{"/**", "/anything/at/all", true},
		{"/a.b", "/axb", false},
	} {
		if got := NewPathGlob(tc.pattern).Matches(tc.path); got != tc.want {
			t.Errorf("%q against %q: got %v", tc.pattern, tc.path, got)
		}
	}
}

func TestSecretValueIsNotPrinted(t *testing.T) {
	secret := NewSecret("pat", map[string]string{"token": "real-value"})
	if got := fmt.Sprintf("%v %+v %#v", secret, secret, secret); strings.Contains(got, "real-value") {
		t.Fatalf("printed the value: %s", got)
	}
}

func TestGitHubWriteConstraints(t *testing.T) {
	repo := &resourcepb.GitHubAPIRule{Repository: "test/project", CredentialPrincipalId: "123", PullRequests: &resourcepb.GitHubPullRequestRule{CloseOwn: true}, Stacks: &resourcepb.GitHubStackRule{Append: true, MemberHeadRefs: []string{"refs/heads/test/*"}}}
	g := &resourcepb.Grant{Permission: &resourcepb.Grant_Github{Github: &resourcepb.GitHubAccess{CredentialRef: &resourcepb.CredentialRef{Name: "github"}, Repository: repo}}}
	got, err := ParseRule(g)
	if err != nil {
		t.Fatal(err)
	}
	if !got.GitHubAPI.CloseOwn || got.GitHubAPI.EditOwn {
		t.Fatal("close-only grant changed")
	}
	repo.CredentialPrincipalId = ""
	if _, err := ParseRule(g); err == nil {
		t.Fatal("accepted writes without principal")
	}
	repo.CredentialPrincipalId = "123"
	repo.Stacks.MemberHeadRefs = nil
	if _, err := ParseRule(g); err == nil {
		t.Fatal("accepted stack writes without member head refs")
	}
}
