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

func encodeSpec(t *testing.T, spec any, wire proto.Message) {
	t.Helper()
	if _, err := resourceproto.Encode(spec, wire); err != nil {
		t.Fatal(err)
	}
}

// SeedDatabasePolicyBinding creates Identity bindings through the policy manager.
// ServiceAccount fixtures represent persisted records from before Identity-only admission.
func (f *Fixture) SeedDatabasePolicyBinding(t *testing.T, name string, spec policyapi.PolicyBindingSpec) {
	t.Helper()
	if spec.Subject.Identity == nil && spec.Subject.Namespace != "" && spec.Subject.Name != "" {
		f.seedLegacyBinding(t, name, spec)
		return
	}
	wire := &resourcepb.PolicyBindingSpec{}
	encodeSpec(t, spec, wire)
	if _, err := f.manager.CreatePolicyBinding(t.Context(), &policypb.CreatePolicyBindingRequest{Name: name, Spec: wire}); err != nil {
		t.Fatalf("create PolicyBinding %q: %v", name, err)
	}
}

// Reader tests still need pre-upgrade records until ServiceAccount readers retire.
func (f *Fixture) seedLegacyBinding(t *testing.T, name string, spec policyapi.PolicyBindingSpec) {
	t.Helper()
	uid := uuid.New()
	binding := &policyapi.PolicyBinding{Spec: *spec.DeepCopy()}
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

// SeedPolicies creates policy records for reader tests. The objects are only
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
