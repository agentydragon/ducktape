package policyservice

import (
	"encoding/json"
	"testing"

	"github.com/agentydragon/ducktape/agentplane/identity/auth"
	resourcepb "github.com/agentydragon/ducktape/agentplane/policy/api/resourcev1"
	policyapi "github.com/agentydragon/ducktape/agentplane/policy/api/v1alpha1"
	policypb "github.com/agentydragon/ducktape/agentplane/policy/v1"
	"github.com/agentydragon/ducktape/agentplane/policy_controller/internal/identitystore"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
)

func encodeSpec(t *testing.T, spec any, wire proto.Message) {
	t.Helper()
	doc, err := json.Marshal(spec)
	if err != nil {
		t.Fatal(err)
	}
	if err := protojson.Unmarshal(doc, wire); err != nil {
		t.Fatal(err)
	}
}

// SeedDatabasePolicyBinding creates a standing binding through the policy manager.
func (f *Fixture) SeedDatabasePolicyBinding(t *testing.T, name string, spec policyapi.PolicyBindingSpec) {
	t.Helper()
	wire := &resourcepb.PolicyBindingSpec{}
	encodeSpec(t, spec, wire)
	if _, err := f.manager.CreatePolicyBinding(t.Context(), &policypb.CreatePolicyBindingRequest{Name: name, Spec: wire}); err != nil {
		t.Fatalf("create PolicyBinding %q: %v", name, err)
	}
}

func (f *Fixture) DatabasePolicySet(t *testing.T, name string) *policyapi.PolicySet {
	t.Helper()
	result := &policyapi.PolicySet{}
	record, err := f.records.Policy(t.Context(), identitystore.Set, name)
	if err != nil {
		t.Fatal(err)
	}
	if err := record.Decode(result); err != nil {
		t.Fatal(err)
	}
	return result
}

func (f *Fixture) DatabasePolicyBinding(t *testing.T, name string) *policyapi.PolicyBinding {
	t.Helper()
	result := &policyapi.PolicyBinding{}
	record, err := f.records.Policy(t.Context(), identitystore.Binding, name)
	if err != nil {
		t.Fatal(err)
	}
	if err := record.Decode(result); err != nil {
		t.Fatal(err)
	}
	return result
}

func (f *Fixture) UpdateDatabasePolicySet(t *testing.T, set *policyapi.PolicySet) {
	t.Helper()
	wire := &resourcepb.PolicySetSpec{}
	encodeSpec(t, set.Spec, wire)
	if _, err := f.manager.UpdatePolicySet(t.Context(), &policypb.UpdatePolicySetRequest{Name: set.Name, RecordUid: string(set.UID), Spec: wire}); err != nil {
		t.Fatal(err)
	}
}

func (f *Fixture) DeleteDatabasePolicySet(t *testing.T, set *policyapi.PolicySet) {
	t.Helper()
	if _, err := f.manager.DeletePolicySet(t.Context(), &policypb.DeletePolicySetRequest{Name: set.Name, RecordUid: string(set.UID)}); err != nil {
		t.Fatal(err)
	}
}

// ReportBindingCondition uses the same writer as the reader under test.
func (f *Fixture) ReportBindingCondition(t *testing.T, name string, condition *resourcepb.Condition) {
	t.Helper()
	binding := f.DatabasePolicyBinding(t, name)
	if _, err := f.policy.ReportPolicyBindingCondition(t.Context(), &policypb.ReportPolicyBindingConditionRequest{
		Name: name, Uid: string(binding.UID), Generation: binding.Generation, Condition: condition,
	}); err != nil {
		t.Fatal(err)
	}
}

// SeedPolicies creates policy records through the manager. The objects are only
// typed spec builders; nothing is sent to Kubernetes.
func (f *Fixture) SeedPolicies(t *testing.T, objects ...interface{ GetName() string }) {
	t.Helper()
	for _, object := range objects {
		switch object := object.(type) {
		case *policyapi.PolicySet:
			f.SeedDatabasePolicySet(t, object.Name, object.Spec)
		case *policyapi.PolicyBinding:
			f.SeedDatabasePolicyBinding(t, object.Name, object.Spec)
		default:
			t.Fatalf("unsupported policy fixture resource %T", object)
		}
	}
}

// GrantIdentityPolicy creates a grant owned by the exact Identity incarnation.
func (f *Fixture) GrantIdentityPolicy(t *testing.T, identity auth.Identity, sets ...string) {
	t.Helper()
	if _, err := f.policy.GrantIdentityPolicyBinding(t.Context(), &policypb.GrantIdentityPolicyBindingRequest{
		IdentityName: identity.Name, IdentityUid: identity.UID, PolicySets: sets,
	}); err != nil {
		t.Fatal(err)
	}
}
