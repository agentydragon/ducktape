package policy

import (
	"context"
	"strings"
	"testing"
	"time"

	policypb "github.com/agentydragon/ducktape/agentplane/policy/v1"
	"github.com/agentydragon/ducktape/cluster/providers/agentplane/apis/v1alpha1"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
)

type standingWorkloadService struct {
	policypb.PolicyServiceClient
	identityUID string
	view        *policypb.StandingWorkloadRegistrationView
	lastEnsure  *policypb.EnsureStandingWorkloadRegistrationRequest
	getIdentity int
	ignorePin   bool
}

func (s *standingWorkloadService) GetIdentity(_ context.Context, in *policypb.GetIdentityRequest, _ ...grpc.CallOption) (*policypb.GetIdentityResponse, error) {
	s.getIdentity++
	if s.identityUID == "" {
		return nil, status.Error(codes.NotFound, "Identity not found")
	}
	return &policypb.GetIdentityResponse{Identity: &policypb.Identity{
		Identity: &policypb.PolicyResourceIdentity{Name: in.GetName(), Uid: s.identityUID},
	}}, nil
}

func (s *standingWorkloadService) GetStandingWorkloadRegistration(_ context.Context, _ *policypb.StandingWorkloadRegistration, _ ...grpc.CallOption) (*policypb.StandingWorkloadRegistrationView, error) {
	if s.view == nil {
		return nil, status.Error(codes.NotFound, "registration not found")
	}
	return s.view, nil
}

func (s *standingWorkloadService) EnsureStandingWorkloadRegistration(_ context.Context, in *policypb.EnsureStandingWorkloadRegistrationRequest, _ ...grpc.CallOption) (*policypb.EnsureStandingWorkloadRegistrationResponse, error) {
	s.lastEnsure = in
	if s.view == nil {
		s.view = &policypb.StandingWorkloadRegistrationView{
			Registration: &policypb.PolicyResourceIdentity{Namespace: in.GetOwner().GetNamespace(), Name: in.GetOwner().GetName(), Uid: "registration-uid"},
			IdentityName: in.GetIdentityName(), Ready: true,
		}
	}
	if in.GetRecordUid() != "" && in.GetRecordUid() != s.view.GetRegistration().GetUid() {
		return nil, status.Error(codes.FailedPrecondition, "registration replaced")
	}
	if s.view.GetIdentityUid() != "" && s.view.GetIdentityUid() != in.GetIdentityUid() {
		return nil, status.Error(codes.FailedPrecondition, "registration already pinned")
	}
	if !s.ignorePin {
		s.view.IdentityUid = in.GetIdentityUid()
	}
	responseUID := s.view.GetIdentityUid()
	if s.ignorePin {
		responseUID = ""
	}
	return &policypb.EnsureStandingWorkloadRegistrationResponse{
		Registration: s.view.GetRegistration(), IdentityUid: responseUID,
	}, nil
}

func (s *standingWorkloadService) RevokeStandingWorkloadRegistration(_ context.Context, in *policypb.RevokeStandingWorkloadRegistrationRequest, _ ...grpc.CallOption) (*policypb.RevokeStandingWorkloadRegistrationResponse, error) {
	if s.view == nil || s.view.GetRegistration().GetUid() != in.GetRecordUid() {
		return nil, status.Error(codes.NotFound, "registration not found")
	}
	s.view = nil
	return &policypb.RevokeStandingWorkloadRegistrationResponse{}, nil
}

func standingWorkloadCR() *v1alpha1.StandingWorkloadRegistration {
	return &v1alpha1.StandingWorkloadRegistration{
		ObjectMeta: metav1.ObjectMeta{Namespace: "team", Name: "workload", UID: types.UID("declaration-uid")},
		Spec: v1alpha1.StandingWorkloadRegistrationSpec{
			ForProvider: v1alpha1.StandingWorkloadRegistrationParameters{IdentityName: "agent"},
		},
	}
}

func standingWorkloadView(identityUID string) *policypb.StandingWorkloadRegistrationView {
	return &policypb.StandingWorkloadRegistrationView{
		Registration: &policypb.PolicyResourceIdentity{Namespace: "team", Name: "workload", Uid: "registration-uid"},
		IdentityName: "agent", IdentityUid: identityUID, Ready: true,
	}
}

func TestStandingWorkloadCreateResolvesAndVerifiesIdentityPin(t *testing.T) {
	service := &standingWorkloadService{identityUID: "identity-uid"}
	if _, err := (standingWorkloads{service}).Create(context.Background(), standingWorkloadCR()); err != nil {
		t.Fatal(err)
	}
	if service.lastEnsure == nil || service.lastEnsure.GetIdentityUid() != "identity-uid" {
		t.Fatalf("Ensure request = %v, want identity UID pin", service.lastEnsure)
	}
	if service.lastEnsure.GetRecordUid() != "" {
		t.Fatalf("Create sent record UID %q", service.lastEnsure.GetRecordUid())
	}
}

func TestStandingWorkloadObserveUpdatesMissingPinWithObservedRecordUID(t *testing.T) {
	service := &standingWorkloadService{identityUID: "identity-uid", view: standingWorkloadView("")}
	cr := standingWorkloadCR()
	cr.Status.AtProvider.UID = "registration-uid"
	client := standingWorkloads{service}

	observed, err := client.Observe(context.Background(), cr)
	if err != nil {
		t.Fatal(err)
	}
	if !observed.ResourceExists || observed.ResourceUpToDate {
		t.Fatalf("Observe = %+v, want existing registration needing pin update", observed)
	}
	if _, err := client.Update(context.Background(), cr); err != nil {
		t.Fatal(err)
	}
	if service.lastEnsure.GetRecordUid() != "registration-uid" || service.lastEnsure.GetIdentityUid() != "identity-uid" {
		t.Fatalf("Update request = %v, want observed record UID and resolved Identity UID", service.lastEnsure)
	}
	observed, err = client.Observe(context.Background(), cr)
	if err != nil {
		t.Fatal(err)
	}
	if !observed.ResourceUpToDate {
		t.Fatalf("Observe after pin update = %+v, want up-to-date", observed)
	}
}

func TestStandingWorkloadIfNotPresentKeepsObservedIdentityPin(t *testing.T) {
	service := &standingWorkloadService{identityUID: "replacement-uid", view: standingWorkloadView("original-uid")}
	cr := standingWorkloadCR()
	cr.Status.AtProvider.UID = "registration-uid"

	observed, err := (standingWorkloads{service}).Observe(context.Background(), cr)
	if err != nil {
		t.Fatal(err)
	}
	if !observed.ResourceUpToDate || service.getIdentity != 0 {
		t.Fatalf("Observe = %+v; GetIdentity calls = %d, want existing pin retained without lookup", observed, service.getIdentity)
	}
}

func TestStandingWorkloadAlwaysRefusesIdentityReplacement(t *testing.T) {
	service := &standingWorkloadService{identityUID: "replacement-uid", view: standingWorkloadView("original-uid")}
	cr := standingWorkloadCR()
	cr.Status.AtProvider.UID = "registration-uid"
	cr.Spec.ReferencePolicies = &v1alpha1.StandingWorkloadRegistrationReferencePolicies{
		Identity: &v1alpha1.ReferencePolicy{Resolve: v1alpha1.ReferenceResolveAlways},
	}

	_, err := (standingWorkloads{service}).Observe(context.Background(), cr)
	if err == nil || !strings.Contains(err.Error(), "replace this declaration") {
		t.Fatalf("Observe error = %v, want replacement-required error", err)
	}
	if service.lastEnsure != nil {
		t.Fatalf("Observe unexpectedly changed registration: %v", service.lastEnsure)
	}
}

func TestStandingWorkloadRejectsIgnoredIdentityPin(t *testing.T) {
	service := &standingWorkloadService{identityUID: "identity-uid", ignorePin: true}
	_, err := (standingWorkloads{service}).Create(context.Background(), standingWorkloadCR())
	if err == nil || !strings.Contains(err.Error(), "did not retain") {
		t.Fatalf("Create error = %v, want ignored pin to fail", err)
	}
}

func TestStandingWorkloadDeleteObservationDoesNotResolveIdentity(t *testing.T) {
	service := &standingWorkloadService{view: standingWorkloadView("")}
	cr := standingWorkloadCR()
	cr.Status.AtProvider.UID = "registration-uid"
	deleted := metav1.NewTime(time.Now())
	cr.DeletionTimestamp = &deleted

	observed, err := (standingWorkloads{service}).Observe(context.Background(), cr)
	if err != nil {
		t.Fatal(err)
	}
	if !observed.ResourceExists || service.getIdentity != 0 {
		t.Fatalf("Observe = %+v; GetIdentity calls = %d, want deletion to proceed without resolution", observed, service.getIdentity)
	}
}
