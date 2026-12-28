package policy

import (
	"context"
	"testing"

	"github.com/agentydragon/ducktape/agentplane/policy/api/policypb"
	resourcepb "github.com/agentydragon/ducktape/agentplane/policy/api/resourcev1"
	"github.com/agentydragon/ducktape/cluster/providers/agentplane/apis/v1alpha1"
	"github.com/agentydragon/ducktape/cluster/providers/agentplane/internal/records"
	"github.com/agentydragon/ducktape/cluster/providers/agentplane/internal/records/recordstest"
	"google.golang.org/grpc"
	"google.golang.org/protobuf/encoding/protowire"
	"google.golang.org/protobuf/proto"
)

func identity(key records.Key) *policypb.PolicyResourceIdentity {
	return &policypb.PolicyResourceIdentity{Name: key.Name, Uid: key.UID}
}

type setService struct {
	PolicyService
	*recordstest.Store[*resourcepb.PolicySetSpec]
}

func (f setService) GetPolicySet(_ context.Context, in *policypb.GetPolicySetRequest, _ ...grpc.CallOption) (*policypb.GetPolicySetResponse, error) {
	got, err := f.Get(in.GetName(), in.GetCreateIdempotencyKey())
	return &policypb.GetPolicySetResponse{PolicySet: &policypb.PolicySet{Identity: identity(got.Key), Spec: got.Spec}}, err
}

func (f setService) CreatePolicySet(_ context.Context, in *policypb.CreatePolicySetRequest, _ ...grpc.CallOption) (*policypb.CreatePolicySetResponse, error) {
	return &policypb.CreatePolicySetResponse{}, f.Create(in.GetName(), in.GetIdempotencyKey(), in.GetSpec())
}

func (f setService) UpdatePolicySet(_ context.Context, in *policypb.UpdatePolicySetRequest, _ ...grpc.CallOption) (*policypb.UpdatePolicySetResponse, error) {
	return &policypb.UpdatePolicySetResponse{}, f.Update(records.Key{Name: in.GetName(), UID: in.GetRecordUid()}, in.GetSpec())
}

func (f setService) DeletePolicySet(_ context.Context, in *policypb.DeletePolicySetRequest, _ ...grpc.CallOption) (*policypb.DeletePolicySetResponse, error) {
	return &policypb.DeletePolicySetResponse{}, f.Delete(records.Key{Name: in.GetName(), UID: in.GetRecordUid()})
}

// A rolling PolicyService also returns field 2 (names) and 4 (UID map).
// Exercise those wire fields even after the client reserves their numbers.
func addLegacyProjection(spec proto.Message, refs []*resourcepb.SetReference) error {
	var wire []byte
	for _, ref := range refs {
		wire = protowire.AppendString(protowire.AppendTag(wire, 2, protowire.BytesType), ref.Name)
		entry := protowire.AppendString(protowire.AppendTag(nil, 1, protowire.BytesType), ref.Name)
		entry = protowire.AppendString(protowire.AppendTag(entry, 2, protowire.BytesType), ref.Uid)
		wire = protowire.AppendBytes(protowire.AppendTag(wire, 4, protowire.BytesType), entry)
	}
	return (proto.UnmarshalOptions{Merge: true}).Unmarshal(wire, spec)
}

type bindingService struct {
	PolicyService
	*recordstest.Store[*resourcepb.PolicyBindingSpec]
}

func (bindingService) GetIdentity(_ context.Context, in *policypb.GetIdentityRequest, _ ...grpc.CallOption) (*policypb.GetIdentityResponse, error) {
	return &policypb.GetIdentityResponse{Identity: &policypb.Identity{
		Identity: &policypb.PolicyResourceIdentity{Name: in.GetName(), Uid: "identity-uid"},
	}}, nil
}

func (bindingService) GetPolicySet(_ context.Context, in *policypb.GetPolicySetRequest, _ ...grpc.CallOption) (*policypb.GetPolicySetResponse, error) {
	return &policypb.GetPolicySetResponse{PolicySet: &policypb.PolicySet{
		Identity: &policypb.PolicyResourceIdentity{Name: in.GetName(), Uid: "policy-set-" + in.GetName()},
	}}, nil
}

func (f bindingService) GetPolicyBinding(_ context.Context, in *policypb.GetPolicyBindingRequest, _ ...grpc.CallOption) (*policypb.GetPolicyBindingResponse, error) {
	got, err := f.Get(in.GetName(), in.GetCreateIdempotencyKey())
	if err != nil {
		return nil, err
	}
	spec := proto.CloneOf(got.Spec)
	if err := addLegacyProjection(spec, spec.PolicySetRefs); err != nil {
		return nil, err
	}
	return &policypb.GetPolicyBindingResponse{Binding: &policypb.PolicyBinding{Identity: identity(got.Key), Spec: spec}}, nil
}

func (f bindingService) CreatePolicyBinding(_ context.Context, in *policypb.CreatePolicyBindingRequest, _ ...grpc.CallOption) (*policypb.CreatePolicyBindingResponse, error) {
	return &policypb.CreatePolicyBindingResponse{}, f.Create(in.GetName(), in.GetIdempotencyKey(), in.GetSpec())
}

func (f bindingService) UpdatePolicyBinding(_ context.Context, in *policypb.UpdatePolicyBindingRequest, _ ...grpc.CallOption) (*policypb.UpdatePolicyBindingResponse, error) {
	return &policypb.UpdatePolicyBindingResponse{}, f.Update(records.Key{Name: in.GetName(), UID: in.GetRecordUid()}, in.GetSpec())
}

func (f bindingService) DeletePolicyBinding(_ context.Context, in *policypb.DeletePolicyBindingRequest, _ ...grpc.CallOption) (*policypb.DeletePolicyBindingResponse, error) {
	return &policypb.DeletePolicyBindingResponse{}, f.Delete(records.Key{Name: in.GetName(), UID: in.GetRecordUid()})
}

func TestPolicySetLifecycle(t *testing.T) {
	recordstest.CheckLifecycle(t, func() *v1alpha1.PolicySet {
		return &v1alpha1.PolicySet{Spec: v1alpha1.PolicySetSpec{
			ForProvider: v1alpha1.PolicySetParameters{Rules: []v1alpha1.Rule{{Type: "egress", Hosts: []string{"one.test"}}}},
		}}
	}, func(store *recordstest.Store[*resourcepb.PolicySetSpec]) records.Operations[*v1alpha1.PolicySet, *resourcepb.PolicySetSpec] {
		return sets(setService{Store: store})
	}, &resourcepb.PolicySetSpec{Grants: []*resourcepb.Grant{{Permission: &resourcepb.Grant_Http{Http: &resourcepb.HttpAccess{Hosts: []string{"one.test"}}}}}},
		&resourcepb.PolicySetSpec{Grants: []*resourcepb.Grant{{Permission: &resourcepb.Grant_Http{Http: &resourcepb.HttpAccess{Hosts: []string{"two.test"}}}}}},
		func(cr *v1alpha1.PolicySet) { cr.Spec.ForProvider.Rules[0].Hosts = []string{"two.test"} })
}

func TestPolicySetCarriesProfileScopeToPolicyService(t *testing.T) {
	policySet := &v1alpha1.PolicySet{Spec: v1alpha1.PolicySetSpec{
		ForProvider: v1alpha1.PolicySetParameters{Rules: []v1alpha1.Rule{{
			Type: "action_auto_approve",
			Policy: &v1alpha1.ActionPolicy{
				Type: "exact_actions", Actions: map[string]v1alpha1.ActionNames{"sessions": {"change_model"}},
				ExecutionProfileID: new("caller"),
			},
		}}},
	}}
	wire, err := sets(nil).Desired(context.Background(), policySet, nil)
	if err != nil {
		t.Fatal(err)
	}
	if got := wire.GetGrants()[0]; got.GetAutoApprove().GetExecutionProfileId() != "caller" {
		t.Fatalf("PolicyService received %v", got)
	}
}

func TestStoragePoolReadForAllIdentities(t *testing.T) {
	set := &v1alpha1.PolicySet{}
	set.Spec.ForProvider.Rules = []v1alpha1.Rule{{Type: "storage_pool", Operations: []string{"read"}}}
	wire, err := sets(nil).Desired(t.Context(), set, nil)
	if err != nil {
		t.Fatal(err)
	}
	if got := wire.GetRules()[0]; got.GetType() != "storage_pool" || len(got.GetOperations()) != 1 || got.GetOperations()[0] != "read" {
		t.Fatalf("PolicyService received %v", got)
	}
	binding := &v1alpha1.PolicyBinding{}
	binding.Spec.ForProvider = v1alpha1.PolicyBindingParameters{
		Subject: v1alpha1.Subject{AllIdentities: true}, PolicySets: []string{"pool-reader"},
	}
	spec, err := bindings(bindingService{}).Desired(t.Context(), binding, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !spec.GetSubject().GetAllIdentities() || spec.GetSubject().GetIdentity() != nil || spec.GetPolicySetRefs()[0].GetUid() != "policy-set-pool-reader" {
		t.Fatalf("expected all Identities and a pinned set: %v", spec)
	}
}

func TestPolicyBindingLifecycle(t *testing.T) {
	recordstest.CheckLifecycle(t, func() *v1alpha1.PolicyBinding {
		return &v1alpha1.PolicyBinding{Spec: v1alpha1.PolicyBindingSpec{
			ForProvider: v1alpha1.PolicyBindingParameters{
				Subject: v1alpha1.Subject{Identity: &v1alpha1.IdentityRef{Name: "test-identity"}}, PolicySets: []string{"test-set-one"},
			},
		}}
	}, func(store *recordstest.Store[*resourcepb.PolicyBindingSpec]) records.Operations[*v1alpha1.PolicyBinding, *resourcepb.PolicyBindingSpec] {
		return bindings(bindingService{Store: store})
	}, &resourcepb.PolicyBindingSpec{
		Subject:       &resourcepb.Subject{Selector: &resourcepb.Subject_Identity{Identity: &resourcepb.IdentityRef{Uid: "identity-uid"}}},
		PolicySetRefs: []*resourcepb.SetReference{{Uid: "policy-set-test-set-one"}},
	}, &resourcepb.PolicyBindingSpec{
		Subject:       &resourcepb.Subject{Selector: &resourcepb.Subject_Identity{Identity: &resourcepb.IdentityRef{Uid: "identity-uid"}}},
		PolicySetRefs: []*resourcepb.SetReference{{Uid: "policy-set-test-set-two"}},
	},
		func(cr *v1alpha1.PolicyBinding) { cr.Spec.ForProvider.PolicySets = []string{"test-set-two"} })
}

type credentialService struct {
	policypb.PolicyServiceClient
	update        *policypb.UpdateEgressCredentialRequest
	deleteRequest *policypb.DeleteEgressCredentialRequest
}

func (f *credentialService) UpdateEgressCredential(_ context.Context, in *policypb.UpdateEgressCredentialRequest, _ ...grpc.CallOption) (*policypb.UpdateEgressCredentialResponse, error) {
	f.update = in
	return &policypb.UpdateEgressCredentialResponse{}, nil
}

func (f *credentialService) DeleteEgressCredential(_ context.Context, in *policypb.DeleteEgressCredentialRequest, _ ...grpc.CallOption) (*policypb.DeleteEgressCredentialResponse, error) {
	f.deleteRequest = in
	return &policypb.DeleteEgressCredentialResponse{}, nil
}

func TestEgressCredentialMutationsUseObservedUID(t *testing.T) {
	service := &credentialService{}
	ops := egressCredentialOperations(service)
	spec := &policypb.EgressCredentialSpec{Description: "test credential"}
	if err := ops.Update(t.Context(), recordstest.RecordUID, spec); err != nil {
		t.Fatal(err)
	}
	if err := ops.Delete(t.Context(), recordstest.RecordUID); err != nil {
		t.Fatal(err)
	}
	if !proto.Equal(service.update, &policypb.UpdateEgressCredentialRequest{RecordUid: recordstest.RecordUID, Spec: spec}) ||
		!proto.Equal(service.deleteRequest, &policypb.DeleteEgressCredentialRequest{RecordUid: recordstest.RecordUID}) {
		t.Fatalf("credential mutations: update %v, delete %v", service.update, service.deleteRequest)
	}
}
