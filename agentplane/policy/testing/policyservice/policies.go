package policyservice

import (
	"testing"

	"github.com/agentydragon/ducktape/agentplane/identity/auth"
	"github.com/agentydragon/ducktape/agentplane/policy/api/policypb"
	resourcepb "github.com/agentydragon/ducktape/agentplane/policy/api/resourcev1"
	"github.com/agentydragon/ducktape/agentplane/policy/internal/identitystore"
	"github.com/google/uuid"
	"google.golang.org/protobuf/proto"
)

// SeedDatabasePolicyBinding creates a binding through the policy manager.
func (f *Fixture) SeedDatabasePolicyBinding(t *testing.T, name string, spec *resourcepb.PolicyBindingSpec) {
	t.Helper()
	if _, err := f.policyManager(t).CreatePolicyBinding(t.Context(), &policypb.CreatePolicyBindingRequest{Name: name, Spec: spec}); err != nil {
		t.Fatalf("create PolicyBinding %q: %v", name, err)
	}
}

// DatabasePolicySet reads a PolicySet as PolicyService serves it.
func (f *Fixture) DatabasePolicySet(t *testing.T, name string) *policypb.PolicySet {
	t.Helper()
	response, err := f.policyManager(t).GetPolicySet(t.Context(), &policypb.GetPolicySetRequest{Name: name})
	if err != nil {
		t.Fatal(err)
	}
	return response.GetPolicySet()
}

// DatabasePolicyBinding reads a PolicyBinding as PolicyService serves it.
func (f *Fixture) DatabasePolicyBinding(t *testing.T, name string) *policypb.PolicyBinding {
	t.Helper()
	response, err := f.policyManager(t).GetPolicyBinding(t.Context(), &policypb.GetPolicyBindingRequest{Name: name})
	if err != nil {
		t.Fatal(err)
	}
	return response.GetBinding()
}

func (f *Fixture) UpdateDatabasePolicySet(t *testing.T, set *policypb.PolicySet) {
	t.Helper()
	if _, err := f.policyManager(t).UpdatePolicySet(t.Context(), &policypb.UpdatePolicySetRequest{
		RecordUid: set.GetIdentity().GetUid(), Spec: set.GetSpec(),
	}); err != nil {
		t.Fatal(err)
	}
}

func (f *Fixture) DeleteDatabasePolicySet(t *testing.T, set *policypb.PolicySet) {
	t.Helper()
	if _, err := f.policyManager(t).DeletePolicySet(t.Context(), &policypb.DeletePolicySetRequest{
		RecordUid: set.GetIdentity().GetUid(),
	}); err != nil {
		t.Fatal(err)
	}
}

// DeletePolicySetRecord deletes a PolicySet even while bindings grant it, which DeletePolicySet refuses: the state
// that rows written before that refusal can hold, for tests of readers facing a binding whose set is gone.
func (f *Fixture) DeletePolicySetRecord(t *testing.T, set *policypb.PolicySet) {
	t.Helper()
	uid := uuid.MustParse(set.GetIdentity().GetUid())
	if err := f.records.PolicyTransaction(t.Context(), func(tx *identitystore.PolicyTx) error {
		record, err := tx.PolicyByUID(identitystore.Set, uid)
		if err != nil {
			return err
		}
		return tx.Delete(record)
	}); err != nil {
		t.Fatal(err)
	}
}

// ReportBindingCondition uses the same writer as the reader under test.
func (f *Fixture) ReportBindingCondition(t *testing.T, name string, condition *resourcepb.Condition) {
	t.Helper()
	binding := f.DatabasePolicyBinding(t, name)
	if _, err := f.policy.ReportPolicyBindingCondition(t.Context(), &policypb.ReportPolicyBindingConditionRequest{
		Uid: binding.GetIdentity().GetUid(), Generation: binding.GetGeneration(), Condition: condition,
	}); err != nil {
		t.Fatal(err)
	}
}

// SeedPolicies creates the given PolicySets and PolicyBindings by their names and specs.
func (f *Fixture) SeedPolicies(t *testing.T, objects ...proto.Message) {
	t.Helper()
	for _, object := range objects {
		switch object := object.(type) {
		case *policypb.PolicySet:
			f.SeedDatabasePolicySet(t, object.GetIdentity().GetName(), object.GetSpec())
		case *policypb.PolicyBinding:
			f.SeedDatabasePolicyBinding(t, object.GetIdentity().GetName(), object.GetSpec())
		default:
			t.Fatalf("unsupported policy fixture resource %T", object)
		}
	}
}

// GrantIdentityPolicy creates a grant owned by the exact Identity incarnation.
func (f *Fixture) GrantIdentityPolicy(t *testing.T, identity auth.Identity, sets ...string) {
	t.Helper()
	if _, err := f.policy.GrantIdentityPolicyBinding(t.Context(), &policypb.GrantIdentityPolicyBindingRequest{
		IdentityUid: identity.UID, PolicySets: sets,
	}); err != nil {
		t.Fatal(err)
	}
}
