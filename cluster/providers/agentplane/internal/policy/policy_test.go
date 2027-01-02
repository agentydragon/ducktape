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

func (bindingService) ResolvePolicySetReferences(_ context.Context, in *policypb.ResolvePolicySetReferencesRequest, _ ...grpc.CallOption) (*policypb.ResolvePolicySetReferencesResponse, error) {
	response := &policypb.ResolvePolicySetReferencesResponse{}
	for _, name := range in.GetNames() {
		response.PolicySetIdentities = append(response.PolicySetIdentities, &policypb.PolicyResourceIdentity{
			Name: name, Uid: "policy-set-" + name,
		})
	}
	return response, nil
}

func (f bindingService) GetPolicyBinding(_ context.Context, in *policypb.GetPolicyBindingRequest, _ ...grpc.CallOption) (*policypb.GetPolicyBindingResponse, error) {
	got, err := f.Get(in.GetName(), in.GetCreateIdempotencyKey())
	if err != nil {
		return nil, err
	}
	spec := proto.CloneOf(got.Spec)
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
			ForProvider: v1alpha1.PolicySetParameters{Grants: []v1alpha1.Grant{{HTTP: &v1alpha1.HTTPAccess{Hosts: []string{"one.test"}}}}},
		}}
	}, func(store *recordstest.Store[*resourcepb.PolicySetSpec]) records.Operations[*v1alpha1.PolicySet, *resourcepb.PolicySetSpec] {
		return sets(setService{Store: store})
	}, &resourcepb.PolicySetSpec{Grants: []*resourcepb.Grant{{Permission: &resourcepb.Grant_Http{Http: &resourcepb.HttpAccess{Hosts: []string{"one.test"}}}}}},
		&resourcepb.PolicySetSpec{Grants: []*resourcepb.Grant{{Permission: &resourcepb.Grant_Http{Http: &resourcepb.HttpAccess{Hosts: []string{"two.test"}}}}}},
		func(cr *v1alpha1.PolicySet) { cr.Spec.ForProvider.Grants[0].HTTP.Hosts = []string{"two.test"} })
}

func TestPolicySetCarriesProfileScopeToPolicyService(t *testing.T) {
	policySet := &v1alpha1.PolicySet{Spec: v1alpha1.PolicySetSpec{
		ForProvider: v1alpha1.PolicySetParameters{Grants: []v1alpha1.Grant{{
			AutoApprove: &v1alpha1.ActionApproval{
				ExactActions: &v1alpha1.Marker{}, Actions: map[string]v1alpha1.ActionGroupNames{"sessions": {Names: v1alpha1.ActionNames{"change_model"}}},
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

func TestPolicySetCarriesVolumeOperationsAndPoolUIDs(t *testing.T) {
	const poolUID = "18a3ce80-7aa0-4538-9f78-7c1f4de972e8"
	set := &v1alpha1.PolicySet{}
	set.Spec.ForProvider.Grants = []v1alpha1.Grant{{Volume: &v1alpha1.VolumeAccess{
		Operations: []string{"OPERATION_CREATE", "OPERATION_DELETE"},
		PoolUIDs:   []string{poolUID},
	}}}
	got, err := sets(nil).Desired(t.Context(), set, nil)
	if err != nil {
		t.Fatal(err)
	}
	want := &resourcepb.PolicySetSpec{Grants: []*resourcepb.Grant{{Permission: &resourcepb.Grant_Volume{
		Volume: &resourcepb.VolumeAccess{
			Operations: []resourcepb.VolumeAccess_Operation{
				resourcepb.VolumeAccess_OPERATION_CREATE, resourcepb.VolumeAccess_OPERATION_DELETE,
			},
			PoolUids: []string{poolUID},
		},
	}}}}
	if !proto.Equal(got, want) {
		t.Fatalf("PolicyService spec = %v; want %v", got, want)
	}
}

func TestStoragePoolReadForAllIdentities(t *testing.T) {
	set := &v1alpha1.PolicySet{}
	set.Spec.ForProvider.Grants = []v1alpha1.Grant{{ReadStoragePoolInventory: &v1alpha1.Marker{}}}
	wire, err := sets(nil).Desired(t.Context(), set, nil)
	if err != nil {
		t.Fatal(err)
	}
	if got := wire.GetGrants(); len(got) != 1 || got[0].GetReadStoragePoolInventory() == nil {
		t.Fatalf("PolicyService received %v", got)
	}
	binding := &v1alpha1.PolicyBinding{}
	binding.Spec.ForProvider = v1alpha1.PolicyBindingParameters{
		Subject: v1alpha1.Subject{AllIdentities: true}, PolicySetRefs: []v1alpha1.SetReference{{Name: "pool-reader"}},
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
				Subject: v1alpha1.Subject{IdentityName: "test-identity"}, PolicySetRefs: []v1alpha1.SetReference{{Name: "test-set-one"}},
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
		func(cr *v1alpha1.PolicyBinding) {
			cr.Spec.ForProvider.PolicySetRefs = []v1alpha1.SetReference{{Name: "test-set-two"}}
		})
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
