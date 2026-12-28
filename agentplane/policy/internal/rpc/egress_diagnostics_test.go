package rpc

import (
	"slices"
	"strings"
	"testing"

	"github.com/agentydragon/ducktape/agentplane/policy/api/policypb"
	resourcepb "github.com/agentydragon/ducktape/agentplane/policy/api/resourcev1"
	"github.com/agentydragon/ducktape/agentplane/policy/internal/identitystore"
	recordspb "github.com/agentydragon/ducktape/agentplane/policy/internal/identitystore/records"
	"github.com/google/uuid"
)

// diagnosticSetUID is the UID egressDiagnosticRecord gives the set name.
func diagnosticSetUID(name string) uuid.UUID { return uuid.NewSHA1(uuid.Nil, []byte(name)) }

func egressDiagnosticRecord(name string, rules ...*resourcepb.Grant) identitystore.PolicyRecord {
	return identitystore.PolicyRecord{
		Kind: identitystore.Set, Name: name, UID: diagnosticSetUID(name), Revision: 4,
		Proto: &recordspb.PolicySet{Generation: 4, Spec: &resourcepb.PolicySetSpec{Grants: rules}},
	}
}

func TestEgressDiagnosticsIncludesPostgresAndRefusesMixedInvalidSets(t *testing.T) {
	postgres := func(port int32) *resourcepb.Grant {
		return &resourcepb.Grant{Permission: &resourcepb.Grant_Postgres{Postgres: &resourcepb.PostgresAccess{CredentialRef: &resourcepb.CredentialRef{Name: "db-reader"}, Endpoint: &resourcepb.PostgresRule{Host: "db.example.org", Port: port, Username: "app_reader", Databases: []string{"app"}}}}}
	}
	http := &resourcepb.Grant{Permission: &resourcepb.Grant_Http{Http: &resourcepb.HttpAccess{Hosts: []string{"api.example.org"}}}}
	invalidHTTP := &resourcepb.Grant{Permission: &resourcepb.Grant_Http{Http: &resourcepb.HttpAccess{Hosts: []string{strings.Repeat("x", 257)}}}}

	project, err := egressDiagnostics([]identitystore.PolicyRecord{
		egressDiagnosticRecord("postgres-only", postgres(5432)),
		egressDiagnosticRecord("invalid-postgres", http, postgres(0)),
		egressDiagnosticRecord("invalid-http", postgres(5432), invalidHTTP),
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
		!strings.HasPrefix(invalid[0].GetReason(), "grants[1]: invalid postgres rule") ||
		invalid[1].GetIdentity().GetName() != "invalid-http" ||
		!strings.Contains(invalid[1].GetReason(), "grants[1]: a host is longer than") {
		t.Fatalf("mixed protocol sets should be refused whole at the failing rule: %v", invalid)
	}
}
