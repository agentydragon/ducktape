package rpc

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"

	"github.com/agentydragon/ducktape/agentplane/egress/resources"
	resourcepb "github.com/agentydragon/ducktape/agentplane/policy/api/resourcev1"
	policyapi "github.com/agentydragon/ducktape/agentplane/policy/api/v1alpha1"
	"github.com/agentydragon/ducktape/agentplane/policy/internal/identitystore"
	policypb "github.com/agentydragon/ducktape/agentplane/policy/v1"
	"github.com/google/uuid"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// diagnosticSetUID is the UID egressDiagnosticRecord gives the set name.
func diagnosticSetUID(name string) uuid.UUID { return uuid.NewSHA1(uuid.Nil, []byte(name)) }

func egressDiagnosticRecord(t *testing.T, name string, rules ...policyapi.Rule) identitystore.PolicyRecord {
	t.Helper()
	stored, err := StoredPolicy(&policyapi.PolicySet{
		ObjectMeta: metav1.ObjectMeta{Name: name, Generation: 4},
		Spec:       policyapi.PolicySetSpec{Rules: rules},
	})
	if err != nil {
		t.Fatal(err)
	}
	return identitystore.PolicyRecord{Kind: identitystore.Set, Name: name, UID: diagnosticSetUID(name), Revision: 4, Proto: stored}
}

func TestLegacyJSONProjectionsDoNotSupplyStoredReferences(t *testing.T) {
	var stored policyapi.PolicyBinding
	if err := json.Unmarshal([]byte(`{"spec":{"policySets":["web"],"policySetUids":{"web":"set-uid"}}}`), &stored); err != nil {
		t.Fatal(err)
	}
	binding, err := bindingMessage(&stored)
	if err != nil {
		t.Fatal(err)
	}
	if refs := binding.GetSpec().GetPolicySetRefs(); len(refs) != 0 {
		t.Fatalf("watch reconstructed references from legacy JSON: %v", refs)
	}
	project, err := egressDiagnostics([]identitystore.PolicyRecord{
		egressDiagnosticRecord(t, "web", policyapi.Rule{Type: resources.EgressRuleType, Hosts: []string{"example.org"}}),
	}, "policy-test")
	if err != nil {
		t.Fatal(err)
	}
	project(binding)
	if resolved := binding.GetEgressDiagnostics().GetResolvedSets(); len(resolved) != 0 {
		t.Fatalf("legacy JSON binding resolved: %v", resolved)
	}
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
	}, "policy-test")
	if err != nil {
		t.Fatal(err)
	}
	binding := &policypb.PolicyBinding{Spec: &resourcepb.PolicyBindingSpec{
		PolicySetRefs: []*resourcepb.SetReference{
			{Uid: diagnosticSetUID("postgres-only").String()},
			{Uid: diagnosticSetUID("invalid-postgres").String()},
			{Uid: diagnosticSetUID("invalid-http").String()},
		},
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
