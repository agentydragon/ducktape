package policyservice

import (
	"errors"
	"testing"

	"github.com/google/uuid"

	"github.com/agentydragon/ducktape/agentplane/identity/auth"
	"github.com/agentydragon/ducktape/agentplane/policy/api/policypb"
	resourcepb "github.com/agentydragon/ducktape/agentplane/policy/api/resourcev1"
	"github.com/agentydragon/ducktape/agentplane/policy/internal/identitystore"
	recordspb "github.com/agentydragon/ducktape/agentplane/policy/internal/identitystore/records"
	"google.golang.org/protobuf/proto"
)

// SeedDatabasePolicyBinding creates Identity bindings through the policy manager.
// ServiceAccount fixtures represent persisted records from before Identity-only admission.
func (f *Fixture) SeedDatabasePolicyBinding(t *testing.T, name string, spec *resourcepb.PolicyBindingSpec) {
	t.Helper()
	if subject := spec.GetSubject(); subject.GetIdentity() == nil && subject.GetNamespace() != "" && subject.GetName() != "" {
		f.seedLegacyBinding(t, name, spec)
		return
	}
	if _, err := f.policyManager(t).CreatePolicyBinding(t.Context(), &policypb.CreatePolicyBindingRequest{Name: name, Spec: spec}); err != nil {
		t.Fatalf("create PolicyBinding %q: %v", name, err)
	}
}

// Reader tests still need pre-upgrade records until ServiceAccount readers retire, so these are written to the
// store directly.
func (f *Fixture) seedLegacyBinding(t *testing.T, name string, wire *resourcepb.PolicyBindingSpec) {
	t.Helper()
	binding := &recordspb.PolicyBinding{Generation: 1, Spec: proto.CloneOf(wire)}
	err := f.records.PolicyTransaction(t.Context(), func(tx *identitystore.PolicyTx) error {
		for _, ref := range binding.GetSpec().GetPolicySetRefs() {
			if ref.GetUid() != "" {
				ref.Name = ""
				continue
			}
			set, err := tx.Policy(identitystore.Set, ref.GetName())
			if err != nil && !errors.Is(err, identitystore.ErrPolicyNotFound) {
				return err
			}
			if errors.Is(err, identitystore.ErrPolicyNotFound) {
				// Model a target deleted after admission.
				set.UID = uuid.New()
			}
			ref.Name, ref.Uid = "", set.UID.String()
		}
		return tx.Insert(&identitystore.PolicyRecord{Kind: identitystore.Binding, Name: name, UID: uuid.New(), Proto: binding})
	})
	if err != nil {
		t.Fatal(err)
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
		Name: set.GetIdentity().GetName(), RecordUid: set.GetIdentity().GetUid(), Spec: set.GetSpec(),
	}); err != nil {
		t.Fatal(err)
	}
}

func (f *Fixture) DeleteDatabasePolicySet(t *testing.T, set *policypb.PolicySet) {
	t.Helper()
	if _, err := f.policyManager(t).DeletePolicySet(t.Context(), &policypb.DeletePolicySetRequest{
		Name: set.GetIdentity().GetName(), RecordUid: set.GetIdentity().GetUid(),
	}); err != nil {
		t.Fatal(err)
	}
}

// ReportBindingCondition uses the same writer as the reader under test.
func (f *Fixture) ReportBindingCondition(t *testing.T, name string, condition *resourcepb.Condition) {
	t.Helper()
	binding := f.DatabasePolicyBinding(t, name)
	if _, err := f.policy.ReportPolicyBindingCondition(t.Context(), &policypb.ReportPolicyBindingConditionRequest{
		Name: name, Uid: binding.GetIdentity().GetUid(), Generation: binding.GetGeneration(), Condition: condition,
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
		IdentityName: identity.Name, IdentityUid: identity.UID, PolicySets: sets,
	}); err != nil {
		t.Fatal(err)
	}
}
