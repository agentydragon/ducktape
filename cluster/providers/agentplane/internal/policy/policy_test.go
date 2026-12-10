package policy

import (
	"bufio"
	"context"
	"os/exec"
	"strings"
	"testing"

	resourcepb "github.com/agentydragon/ducktape/agentplane/policy/api/resourcev1"
	policyapi "github.com/agentydragon/ducktape/agentplane/policy/api/v1alpha1"
	policypb "github.com/agentydragon/ducktape/agentplane/policy/v1"
	"github.com/agentydragon/ducktape/cluster/providers/agentplane/apis/v1alpha1"
	"github.com/agentydragon/ducktape/cluster/providers/agentplane/internal/records"
	"github.com/agentydragon/ducktape/cluster/providers/agentplane/internal/records/recordstest"
	"github.com/bazelbuild/rules_go/go/runfiles"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
)

func TestGeneratedCredentialProjection(t *testing.T) {
	cr := &v1alpha1.EgressCredential{}
	cr.Spec.ForProvider = v1alpha1.EgressCredentialParameters{
		Description: "API key",
		Source:      &v1alpha1.EgressCredentialParametersSource{SecretRef: &v1alpha1.EgressCredentialParametersSourceSecretRef{Name: "api", Key: "token"}},
		Targets:     []v1alpha1.EgressCredentialParametersTargets{{Method: "schemeToken", Header: "Authorization", Scheme: "Bearer"}},
	}
	got, err := egressCredentialOperations(nil).Desired(cr)
	if err != nil {
		t.Fatal(err)
	}
	if got.GetSource().GetSecretRef().GetName() != "api" || got.GetTargets()[0].GetScheme() != "Bearer" {
		t.Fatalf("got %v", got)
	}
}

var credentialServerRlocation string

func TestCredentialServiceRejectionReachesStatus(t *testing.T) {
	binary, err := runfiles.Rlocation(credentialServerRlocation)
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.CommandContext(t.Context(), binary)
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = cmd.Process.Kill(); _ = cmd.Wait() })
	address, err := bufio.NewReader(stdout).ReadString('\n')
	if err != nil {
		t.Fatalf("credential service did not start: %v", err)
	}
	connection, err := grpc.NewClient(strings.TrimSpace(address), grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = connection.Close() })
	cr := &v1alpha1.EgressCredential{}
	cr.Spec.ForProvider = v1alpha1.EgressCredentialParameters{
		Description: "API key",
		Source:      &v1alpha1.EgressCredentialParametersSource{SecretRef: &v1alpha1.EgressCredentialParametersSourceSecretRef{Name: "api", Key: "token"}},
		Targets:     []v1alpha1.EgressCredentialParametersTargets{{Method: "schemeToken", Header: "Authorization"}},
	}
	recordstest.CheckCreateError(t, cr, egressCredentialOperations(policypb.NewPolicyServiceClient(connection)), "target fields must match method")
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

func TestPolicySetCarriesProfileScopeToPolicyService(t *testing.T) {
	policySet := &v1alpha1.PolicySet{Spec: v1alpha1.PolicySetSpec{
		ForProvider: policyapi.PolicySetSpec{Rules: []policyapi.Rule{{
			Type: policyapi.ActionAutoApproveRuleType,
			Policy: &policyapi.ActionPolicy{
				Type: "exact_actions", Actions: map[string]policyapi.ActionNames{"sessions": {"change_model"}},
				ExecutionProfileID: new("caller"),
			},
		}}},
	}}
	wire, err := sets(nil).Desired(policySet)
	if err != nil {
		t.Fatal(err)
	}
	if got := wire.GetRules()[0]; got.GetPolicy().GetExecutionProfileId() != "caller" {
		t.Fatalf("PolicyService received %v", got)
	}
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
