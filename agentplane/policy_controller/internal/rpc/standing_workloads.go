package rpc

import (
	"context"
	"slices"

	"github.com/agentydragon/ducktape/agentplane/identity/auth"
	workloadapi "github.com/agentydragon/ducktape/agentplane/identity/credentials/api/v1alpha1"
	"github.com/agentydragon/ducktape/agentplane/identity/credentials/requester"
	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	policypb "github.com/agentydragon/ducktape/agentplane/policy/v1"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/api/meta"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/validation"
)

const standingOwnerLabel = "agentplane.allegedly.works/standing-workload-declaration-uid"

func (s *Service) standingOwner(ctx context.Context, owner *policypb.StandingWorkloadRegistration) (types.NamespacedName, error) {
	var key types.NamespacedName
	admission, err := auth.Admitted(ctx)
	if err != nil {
		return key, err
	}
	caller, ok := admission.(auth.ServiceAdmission)
	if !ok || caller.Caller.SPIFFEID != peertls.CrossplaneProviderAgentplaneURI ||
		!slices.Contains(s.workloadWriters.Standing, owner.GetNamespace()) {
		return key, status.Error(codes.PermissionDenied, "standing workload writer is not authorized in this namespace")
	}
	if len(owner.GetName()) > 200 || len(validation.IsDNS1123Subdomain(owner.GetName())) != 0 || !validRegistrationUID(owner.GetDeclarationUid()) {
		return key, status.Error(codes.InvalidArgument, "standing registration requires a valid name and declaration UID")
	}
	return types.NamespacedName{Namespace: owner.GetNamespace(), Name: owner.GetName()}, nil
}

func isStandingRegistrationOwnedBy(record *workloadapi.WorkloadCredential, uid string) bool {
	return record.Labels[standingOwnerLabel] == uid &&
		record.Labels[requester.UnownedLabel] == "true" && len(record.OwnerReferences) == 0 &&
		record.Spec.Binding == nil && record.Spec.Pod == nil && record.Status.AcceptedBinding == nil &&
		record.Spec.Subject.Identity != nil
}

func (s *Service) EnsureStandingWorkloadRegistration(ctx context.Context, request *policypb.EnsureStandingWorkloadRegistrationRequest) (*policypb.EnsureStandingWorkloadRegistrationResponse, error) {
	owner := request.GetOwner()
	key, err := s.standingOwner(ctx, owner)
	if err != nil {
		return nil, err
	}
	subject := request.GetIdentityName()
	if len(validation.IsDNS1123Subdomain(subject)) != 0 {
		return nil, status.Error(codes.InvalidArgument, "standing registration requires a valid Identity name")
	}
	if uid := request.GetRecordUid(); uid != "" && !validRegistrationUID(uid) {
		return nil, status.Error(codes.InvalidArgument, "invalid registration UID")
	}
	if uid := request.GetIdentityUid(); uid != "" && !validRegistrationUID(uid) {
		return nil, status.Error(codes.InvalidArgument, "invalid Identity UID")
	}
	records, err := openPostgresRegistrations(ctx, s.policies)
	if err != nil {
		return nil, unavailable(ctx, err)
	}
	record, err := records.Get(ctx, key)
	missing := apierrors.IsNotFound(err)
	if err != nil && !missing {
		return nil, unavailable(ctx, err)
	}
	if request.GetRecordUid() != "" && (missing || string(record.UID) != request.GetRecordUid()) {
		return nil, status.Error(codes.Aborted, "standing registration was removed or replaced")
	}
	if !missing {
		if !isStandingRegistrationOwnedBy(record, owner.GetDeclarationUid()) {
			return nil, status.Error(codes.AlreadyExists, "registration belongs to another writer or declaration")
		}
		if !record.DeletionTimestamp.IsZero() {
			return nil, status.Error(codes.Aborted, "registration is being deleted")
		}
		if record.Spec.Subject.Identity.Name != subject {
			return nil, status.Error(codes.FailedPrecondition, "revoke the exact standing registration before retargeting")
		}
	}
	uid, found, err := s.GetIdentityUID(ctx, subject)
	if err != nil {
		return nil, unavailable(ctx, err)
	}
	if !found || (request.GetIdentityUid() != "" && request.GetIdentityUid() != uid) {
		return nil, status.Error(codes.FailedPrecondition, "standing workload Identity is missing or was replaced")
	}
	if missing {
		record = &workloadapi.WorkloadCredential{
			ObjectMeta: metav1.ObjectMeta{
				Namespace: key.Namespace, Name: key.Name,
				Labels: map[string]string{standingOwnerLabel: owner.GetDeclarationUid(), requester.UnownedLabel: "true"},
			},
			Spec: workloadapi.WorkloadCredentialSpec{Subject: workloadapi.Subject{Identity: &workloadapi.IdentitySubject{Name: subject, UID: types.UID(uid)}}},
		}
		if err := records.Create(ctx, record); apierrors.IsAlreadyExists(err) {
			return nil, status.Error(codes.Aborted, "registration appeared; reconcile again")
		} else if err != nil {
			return nil, unavailable(ctx, err)
		}
	} else if pin := record.Spec.Subject.Identity.UID; pin == "" {
		if request.GetRecordUid() == "" {
			// A create retry from an older provider does not authorize an in-place update.
			return &policypb.EnsureStandingWorkloadRegistrationResponse{Registration: identity(record.ObjectMeta)}, nil
		}
		version, err := registrationVersion(record)
		if err != nil {
			return nil, unavailable(ctx, err)
		}
		if err := records.store.PinStandingIdentity(ctx, records.epoch, key.Namespace, key.Name, version, uid); err != nil {
			return nil, unavailable(ctx, err)
		}
	} else if string(pin) != uid {
		return nil, status.Error(codes.FailedPrecondition, "revoke the exact standing registration before retargeting")
	}
	return &policypb.EnsureStandingWorkloadRegistrationResponse{Registration: identity(record.ObjectMeta), IdentityUid: uid}, nil
}

func (s *Service) RevokeStandingWorkloadRegistration(ctx context.Context, request *policypb.RevokeStandingWorkloadRegistrationRequest) (*policypb.RevokeStandingWorkloadRegistrationResponse, error) {
	owner := request.GetOwner()
	key, err := s.standingOwner(ctx, owner)
	if err != nil {
		return nil, err
	}
	if !validRegistrationUID(request.GetRecordUid()) {
		return nil, status.Error(codes.InvalidArgument, "exact registration UID is required")
	}
	records, err := s.workloadRecords(ctx)
	if err != nil {
		return nil, unavailable(ctx, err)
	}
	response := &policypb.RevokeStandingWorkloadRegistrationResponse{}
	record, err := records.Get(ctx, key)
	if apierrors.IsNotFound(err) {
		return response, nil
	} else if err != nil {
		return nil, unavailable(ctx, err)
	}
	if record.UID != types.UID(request.GetRecordUid()) || !isStandingRegistrationOwnedBy(record, owner.GetDeclarationUid()) {
		return nil, status.Error(codes.Aborted, "standing registration was replaced or is not owned by this declaration")
	}
	if err := records.Delete(ctx, record); apierrors.IsConflict(err) {
		return nil, status.Error(codes.Aborted, "standing registration changed")
	} else if err != nil && !apierrors.IsNotFound(err) {
		return nil, unavailable(ctx, err)
	}
	return response, nil
}

func (s *Service) GetStandingWorkloadRegistration(ctx context.Context, owner *policypb.StandingWorkloadRegistration) (*policypb.StandingWorkloadRegistrationView, error) {
	key, err := s.standingOwner(ctx, owner)
	if err != nil {
		return nil, err
	}
	records, err := s.workloadRecords(ctx)
	if err != nil {
		return nil, unavailable(ctx, err)
	}
	record, err := records.Get(ctx, key)
	if apierrors.IsNotFound(err) {
		return nil, status.Error(codes.NotFound, "standing workload registration not found")
	} else if err != nil {
		return nil, unavailable(ctx, err)
	}
	if !isStandingRegistrationOwnedBy(record, owner.GetDeclarationUid()) {
		return nil, status.Error(codes.NotFound, "standing workload registration not found for this declaration")
	}
	return &policypb.StandingWorkloadRegistrationView{
		Registration: identity(record.ObjectMeta), IdentityName: record.Spec.Subject.Identity.Name, IdentityUid: string(record.Spec.Subject.Identity.UID),
		Ready: record.DeletionTimestamp.IsZero() && record.Status.ObservedGeneration == record.Generation &&
			meta.IsStatusConditionTrue(record.Status.Conditions, workloadapi.ConditionReady),
	}, nil
}
