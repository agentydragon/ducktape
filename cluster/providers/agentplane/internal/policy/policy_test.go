package policy

import (
	"context"
	"testing"

	resourcepb "github.com/agentydragon/ducktape/agentplane/policy/api/resourcev1"
	policyapi "github.com/agentydragon/ducktape/agentplane/policy/api/v1alpha1"
	policypb "github.com/agentydragon/ducktape/agentplane/policy/v1"
	"github.com/agentydragon/ducktape/cluster/providers/agentplane/apis/v1alpha1"
	"github.com/agentydragon/ducktape/cluster/providers/agentplane/internal/records"
	"github.com/agentydragon/ducktape/cluster/providers/agentplane/internal/records/recordstest"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

func TestGeneratedCredentialProjection(t *testing.T) {
	cr := &v1alpha1.EgressCredential{}
	cr.Spec.ForProvider = v1alpha1.EgressCredentialParameters{
		Description: "API key",
		Source:      &v1alpha1.EgressCredentialParametersSource{SecretRef: &v1alpha1.EgressCredentialParametersSourceSecretRef{Name: "api", Key: "token"}},
		Targets:     []v1alpha1.EgressCredentialParametersTargets{{Method: "schemeToken", Header: "Authorization", Scheme: "Bearer"}},
	}
	got, err := egressCredentialOperations(rejectingCredentialService{}).Desired(cr)
	if err != nil {
		t.Fatal(err)
	}
	if got.GetSource().GetSecretRef().GetName() != "api" || got.GetTargets()[0].GetScheme() != "Bearer" {
		t.Fatalf("got %v", got)
	}
}

type rejectingCredentialService struct{ policypb.PolicyServiceClient }

func (rejectingCredentialService) GetEgressCredential(context.Context, *policypb.GetEgressCredentialRequest, ...grpc.CallOption) (*policypb.GetEgressCredentialResponse, error) {
	return nil, status.Error(codes.NotFound, "not found")
}

func (rejectingCredentialService) CreateEgressCredential(context.Context, *policypb.CreateEgressCredentialRequest, ...grpc.CallOption) (*policypb.CreateEgressCredentialResponse, error) {
	return nil, status.Error(codes.InvalidArgument, "credential target requires a scheme")
}

func TestCredentialServiceRejectionReachesStatus(t *testing.T) {
	cr := &v1alpha1.EgressCredential{}
	cr.Spec.ForProvider.Description = "test"
	recordstest.CheckCreateError(t, cr, egressCredentialOperations(rejectingCredentialService{}), "credential target requires a scheme")
}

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

func (f bindingService) GetPolicyBinding(_ context.Context, in *policypb.GetPolicyBindingRequest, _ ...grpc.CallOption) (*policypb.GetPolicyBindingResponse, error) {
	got, err := f.Get(in.GetName(), in.GetCreateIdempotencyKey())
	return &policypb.GetPolicyBindingResponse{Binding: &policypb.PolicyBinding{Identity: identity(got.Key), Spec: got.Spec}}, err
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
			ForProvider: policyapi.PolicySetSpec{Rules: []policyapi.Rule{{Type: "egress", Hosts: []string{"one.test"}}}},
		}}
	}, func(store *recordstest.Store[*resourcepb.PolicySetSpec]) records.Operations[*v1alpha1.PolicySet, *resourcepb.PolicySetSpec] {
		return sets(setService{Store: store})
	}, &resourcepb.PolicySetSpec{Rules: []*resourcepb.Rule{{Type: "egress", Hosts: []string{"one.test"}}}},
		&resourcepb.PolicySetSpec{Rules: []*resourcepb.Rule{{Type: "egress", Hosts: []string{"two.test"}}}},
		func(cr *v1alpha1.PolicySet) { cr.Spec.ForProvider.Rules[0].Hosts = []string{"two.test"} })
}

func TestPolicyBindingLifecycle(t *testing.T) {
	recordstest.CheckLifecycle(t, func() *v1alpha1.PolicyBinding {
		return &v1alpha1.PolicyBinding{Spec: v1alpha1.PolicyBindingSpec{
			ForProvider: policyapi.PolicyBindingSpec{
				Subject: policyapi.Subject{Identity: &policyapi.IdentityRef{Name: "test-identity"}}, PolicySets: []string{"test-set-one"},
			},
		}}
	}, func(store *recordstest.Store[*resourcepb.PolicyBindingSpec]) records.Operations[*v1alpha1.PolicyBinding, *resourcepb.PolicyBindingSpec] {
		return bindings(bindingService{Store: store})
	}, &resourcepb.PolicyBindingSpec{Subject: &resourcepb.Subject{Identity: &resourcepb.IdentityRef{Name: "test-identity"}}, PolicySets: []string{"test-set-one"}},
		&resourcepb.PolicyBindingSpec{Subject: &resourcepb.Subject{Identity: &resourcepb.IdentityRef{Name: "test-identity"}}, PolicySets: []string{"test-set-two"}},
		func(cr *v1alpha1.PolicyBinding) { cr.Spec.ForProvider.PolicySets = []string{"test-set-two"} })
}
