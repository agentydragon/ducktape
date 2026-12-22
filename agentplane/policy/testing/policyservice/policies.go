package policyservice

import (
	"encoding/json"
	"errors"
	"testing"

	"github.com/google/uuid"
	"k8s.io/apimachinery/pkg/types"

	"github.com/agentydragon/ducktape/agentplane/identity/auth"
	resourcepb "github.com/agentydragon/ducktape/agentplane/policy/api/resourcev1"
	policyapi "github.com/agentydragon/ducktape/agentplane/policy/api/v1alpha1"
	"github.com/agentydragon/ducktape/agentplane/policy/internal/identitystore"
	"github.com/agentydragon/ducktape/agentplane/policy/internal/rpc"
	policypb "github.com/agentydragon/ducktape/agentplane/policy/v1"
	"github.com/agentydragon/ducktape/agentplane/proto/resourceproto"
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

// Reader tests still need pre-upgrade records until ServiceAccount readers retire. The row is the stored
// Kubernetes-object JSON the Policy Controller keeps.
func (f *Fixture) seedLegacyBinding(t *testing.T, name string, wire *resourcepb.PolicyBindingSpec) {
	t.Helper()
	uid := uuid.New()
	binding := &policyapi.PolicyBinding{}
	if err := resourceproto.Decode(wire, &binding.Spec); err != nil {
		t.Fatal(err)
	}
	binding.Name, binding.Namespace, binding.UID, binding.Generation = name, f.namespace, types.UID(uid.String()), 1
	err := f.records.PolicyTransaction(t.Context(), func(tx *identitystore.PolicyTx) error {
		for i, ref := range binding.Spec.PolicySetRefs {
			if ref.UID != "" {
				binding.Spec.PolicySetRefs[i].Name = ""
				continue
			}
			set, err := tx.Policy(identitystore.Set, ref.Name)
			if err != nil && !errors.Is(err, identitystore.ErrPolicyNotFound) {
				return err
			}
			if errors.Is(err, identitystore.ErrPolicyNotFound) {
				// Model a target deleted after admission.
				set.UID = uuid.New()
			}
			binding.Spec.PolicySetRefs[i] = policyapi.SetReference{UID: set.UID.String()}
		}
		data, err := json.Marshal(binding)
		if err != nil {
			return err
		}
		stored, err := rpc.StoredPolicy(binding)
		if err != nil {
			return err
		}
		return tx.Insert(&identitystore.PolicyRecord{Kind: identitystore.Binding, Name: name, UID: uid, Object: data, Proto: stored})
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
