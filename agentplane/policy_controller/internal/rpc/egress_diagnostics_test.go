package rpc

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/agentydragon/ducktape/agentplane/egress/resources"
	resourcepb "github.com/agentydragon/ducktape/agentplane/policy/api/resourcev1"
	policyapi "github.com/agentydragon/ducktape/agentplane/policy/api/v1alpha1"
	policypb "github.com/agentydragon/ducktape/agentplane/policy/v1"
	"github.com/agentydragon/ducktape/agentplane/policy_controller/internal/identitystore"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

func egressDiagnosticRecord(t *testing.T, name string, rules ...policyapi.Rule) identitystore.PolicyRecord {
	t.Helper()
	set := policyapi.PolicySet{
		ObjectMeta: metav1.ObjectMeta{Name: name, Generation: 4, UID: "set-uid"},
		Spec:       policyapi.PolicySetSpec{Rules: rules},
	}
	object, err := json.Marshal(set)
	if err != nil {
		t.Fatal(err)
	}
	return identitystore.PolicyRecord{Kind: identitystore.Set, Name: name, Revision: 4, Object: object}
}

func TestEgressDiagnosticsIncludesPostgresAndRefusesMixedInvalidSets(t *testing.T) {
	credential := &policyapi.CredentialRef{Name: "db-reader"}
	postgres := policyapi.Rule{
		Type: resources.PostgresRuleType, CredentialRef: credential,
		Postgres: &policyapi.PostgresRule{Host: "db.example.org", Port: 5432, Username: "app_reader", Databases: []string{"app"}},
	}
	http := policyapi.Rule{Type: resources.EgressRuleType, Hosts: []string{"api.example.org"}}
	invalidPostgres := postgres
	invalidPostgres.Postgres = &policyapi.PostgresRule{Host: "db.example.org", Port: 0, Username: "app_reader", Databases: []string{"app"}}
	invalidHTTP := policyapi.Rule{Type: resources.EgressRuleType, Hosts: []string{strings.Repeat("x", 257)}}

	project, err := egressDiagnostics([]identitystore.PolicyRecord{
		egressDiagnosticRecord(t, "postgres-only", postgres),
		egressDiagnosticRecord(t, "invalid-postgres", http, invalidPostgres),
		egressDiagnosticRecord(t, "invalid-http", postgres, invalidHTTP),
	})
	if err != nil {
		t.Fatal(err)
	}
	binding := &policypb.PolicyBinding{Spec: &resourcepb.PolicyBindingSpec{
		PolicySetUids: map[string]string{"postgres-only": "set-uid", "invalid-postgres": "set-uid", "invalid-http": "set-uid"}, PolicySets: []string{"postgres-only", "invalid-postgres", "invalid-http"},
	}}
	project(binding)

	diagnostics := binding.GetEgressDiagnostics()
	resolved := diagnostics.GetResolvedSets()
	if len(resolved) != 1 || resolved[0].GetIdentity().GetName() != "postgres-only" ||
		resolved[0].GetGeneration() != 4 || !slices.Equal(resolved[0].GetRuleIndices(), []uint32{0}) {
		t.Fatalf("Postgres-only set should resolve at its original rule index: %v", resolved)
	}
	invalid := diagnostics.GetInvalidSets()
	if len(invalid) != 2 || invalid[0].GetIdentity().GetName() != "invalid-postgres" ||
		!strings.HasPrefix(invalid[0].GetReason(), "rules[1]: invalid postgres rule") ||
		invalid[1].GetIdentity().GetName() != "invalid-http" ||
		!strings.Contains(invalid[1].GetReason(), "rules[1]: a host is longer than") {
		t.Fatalf("mixed protocol sets should be refused whole at the failing rule: %v", invalid)
	}
}
