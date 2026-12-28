package policy

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"github.com/agentydragon/ducktape/agentplane/egress/internal/decision"
	"github.com/agentydragon/ducktape/agentplane/egress/internal/policytest"
	"github.com/agentydragon/ducktape/agentplane/egress/resources"
	"github.com/agentydragon/ducktape/agentplane/policy/api/policypb"
	resourcepb "github.com/agentydragon/ducktape/agentplane/policy/api/resourcev1"
)

func TestPostgresGrantSelectsOneCredential(t *testing.T) {
	credential := secretCredential("db-reader", "token", resources.PostgresPassword{})
	credential.UID = "00000000-0000-4000-8000-000000000001"
	rule := &resourcepb.Grant{Permission: &resourcepb.Grant_Postgres{Postgres: &resourcepb.PostgresAccess{CredentialRef: &resourcepb.CredentialRef{Name: credential.Name, Uid: credential.UID}, Endpoint: &resourcepb.PostgresRule{Host: "db.example.com", Port: 5432, Username: "reader", Databases: []string{"app"}}}}}
	index := newIndex([]*policypb.PolicySet{policySet("db", rule)}, []*policypb.PolicyBinding{binding("grant", "db")}, []resources.Credential{credential}, patSecret)
	request := PostgresRequest{Host: "db.example.com", Username: "reader", Database: "app"}
	allowed, denial := index.EvaluatePostgres(caller, request, false)
	if denial != "" || allowed.Credential != "db-reader" || allowed.CredentialUID != credential.UID || allowed.Placeholder != resources.Placeholder("db-reader") ||
		allowed.Password != secretValue || allowed.Port != 5432 || allowed.ClusterInternal {
		t.Fatalf("unexpected admission: credential=%q denial=%q", allowed.Credential, denial)
	}
	if formatted := fmt.Sprintf("%v %+v %#v", allowed, allowed, allowed); strings.Contains(formatted, secretValue) {
		t.Fatalf("admission formatting exposed password: %s", formatted)
	}
	encoded, err := json.Marshal(allowed)
	if err != nil || strings.Contains(string(encoded), secretValue) || strings.Contains(string(encoded), "Password") {
		t.Fatalf("admission JSON exposed password: %s, error %v", encoded, err)
	}
	for _, denied := range []PostgresRequest{
		{Host: "elsewhere.example.com", Username: "reader", Database: "app"},
		{Host: "db.example.com", Username: "writer", Database: "app"},
		{Host: "db.example.com", Username: "reader", Database: "other"},
	} {
		if _, reason := index.EvaluatePostgres(caller, denied, false); reason != decision.NoRule {
			t.Errorf("request %+v: expected no-rule, got %q", denied, reason)
		}
	}
	successor := credential
	successor.UID = "00000000-0000-4000-8000-000000000002"
	index.PutCredential(successor)
	if _, reason := index.EvaluatePostgres(caller, request, true); reason != decision.CredentialUnavailable {
		t.Fatalf("same-name successor admission: %q", reason)
	}
	index.PutCredential(credential)
	index.DeleteSecret("pat")
	if _, reason := index.EvaluatePostgres(caller, request, false); reason != decision.CredentialUnavailable {
		t.Fatalf("missing secret: %q", reason)
	}
}

func TestPostgresAmbiguousCredentialIsDenied(t *testing.T) {
	first := secretCredential("first", "token", resources.PostgresPassword{})
	second := secretCredential("second", "token", resources.PostgresPassword{})
	pg := &resourcepb.PostgresRule{Host: "db.example.com", Port: 5432, Username: "reader", Databases: []string{"app"}}
	a := &resourcepb.Grant{Permission: &resourcepb.Grant_Postgres{Postgres: &resourcepb.PostgresAccess{CredentialRef: policytest.CredentialRef(first.Name), Endpoint: pg}}}
	b := &resourcepb.Grant{Permission: &resourcepb.Grant_Postgres{Postgres: &resourcepb.PostgresAccess{CredentialRef: policytest.CredentialRef(second.Name), Endpoint: pg}}}
	index := newIndex([]*policypb.PolicySet{policySet("db", a, b)}, []*policypb.PolicyBinding{binding("grant", "db")}, []resources.Credential{first, second}, patSecret)
	_, reason := index.EvaluatePostgres(caller, PostgresRequest{Host: pg.Host, Username: pg.Username, Database: "app"}, false)
	if reason != decision.PlaceholderUnresolved {
		t.Fatalf("ambiguous credential: %q", reason)
	}
}

func TestPostgresAmbiguousEndpointOrAddressModeIsDenied(t *testing.T) {
	credential := secretCredential("db-reader", "token", resources.PostgresPassword{})
	for _, tc := range []struct {
		name  string
		other func(*resourcepb.PostgresRule)
	}{
		{"port", func(rule *resourcepb.PostgresRule) { rule.Port = 6432 }},
		{"cluster internal", func(rule *resourcepb.PostgresRule) { rule.ClusterInternal = true }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			first := &resourcepb.PostgresRule{Host: "db.example.com", Port: 5432, Username: "reader", Databases: []string{"app"}}
			second := *first
			second.Databases = append([]string(nil), first.Databases...)
			tc.other(&second)
			a := &resourcepb.Grant{Permission: &resourcepb.Grant_Postgres{Postgres: &resourcepb.PostgresAccess{CredentialRef: policytest.CredentialRef(credential.Name), Endpoint: first}}}
			b := &resourcepb.Grant{Permission: &resourcepb.Grant_Postgres{Postgres: &resourcepb.PostgresAccess{CredentialRef: policytest.CredentialRef(credential.Name), Endpoint: &second}}}
			index := newIndex([]*policypb.PolicySet{policySet("db", a, b)}, []*policypb.PolicyBinding{binding("grant", "db")}, []resources.Credential{credential}, patSecret)
			_, reason := index.EvaluatePostgres(caller, PostgresRequest{Host: first.Host, Username: first.Username, Database: "app"}, false)
			if reason != decision.PlaceholderUnresolved {
				t.Fatalf("ambiguous rule selection: %q", reason)
			}
		})
	}
}

func TestPostgresDoesNotUseWildcardHTTPRulesOrNonSecretCredentials(t *testing.T) {
	wildcard := &resourcepb.Grant{Permission: &resourcepb.Grant_Http{Http: &resourcepb.HttpAccess{Hosts: []string{"*"}}}}
	wildcardIndex := newIndex([]*policypb.PolicySet{policySet("all", wildcard)}, []*policypb.PolicyBinding{binding("grant", "all")}, nil, patSecret)
	request := PostgresRequest{Host: "db.example.com", Username: "reader", Database: "app"}
	if _, reason := wildcardIndex.EvaluatePostgres(caller, request, false); reason != decision.NoRule {
		t.Fatalf("wildcard HTTP rule authorized PostgreSQL: %q", reason)
	}

	accountCredential := resources.Credential{
		UID: policytest.CredentialUID("account"), Name: "account", Source: resources.KubernetesServiceAccount{Namespace: "users", Name: "reader"},
		Targets: []resources.Target{resources.PostgresPassword{}},
	}
	pg := &resourcepb.PostgresRule{Host: "db.example.com", Port: 5432, Username: "reader", Databases: []string{"app"}}
	rule := &resourcepb.Grant{Permission: &resourcepb.Grant_Postgres{Postgres: &resourcepb.PostgresAccess{CredentialRef: policytest.CredentialRef(accountCredential.Name), Endpoint: pg}}}
	index := newIndex([]*policypb.PolicySet{policySet("db", rule)}, []*policypb.PolicyBinding{binding("grant", "db")}, []resources.Credential{accountCredential}, patSecret)
	if _, reason := index.EvaluatePostgres(caller, request, false); reason != decision.CredentialUnavailable {
		t.Fatalf("non-Secret credential was used for PostgreSQL: %q", reason)
	}
}
