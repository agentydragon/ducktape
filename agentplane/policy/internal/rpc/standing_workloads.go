package rpc

import (
	"context"
	"errors"
	"slices"

	"github.com/agentydragon/ducktape/agentplane/canonicaluuid"
	"github.com/agentydragon/ducktape/agentplane/identity/auth"
	"github.com/agentydragon/ducktape/agentplane/identity/credentials/registration"
	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	"github.com/agentydragon/ducktape/agentplane/policy/api/policypb"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/validation"
)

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
	if len(owner.GetName()) > 200 || len(validation.IsDNS1123Subdomain(owner.GetName())) != 0 || !canonicaluuid.Valid(owner.GetDeclarationUid()) {
		return key, status.Error(codes.InvalidArgument, "standing registration requires a valid name and declaration UID")
	}
	return types.NamespacedName{Namespace: owner.GetNamespace(), Name: owner.GetName()}, nil
}

func isStandingRegistrationOwnedBy(record registration.Registration, uid string) bool {
	holder, standing := record.Holder.(registration.Standing)
	return standing && string(holder.DeclarationUID) == uid && record.Binding == nil && record.Status.Accepted == nil
}

func registrationIdentity(record registration.Registration) *policypb.PolicyResourceIdentity {
	return &policypb.PolicyResourceIdentity{Namespace: record.Namespace, Name: record.Name, Uid: record.UID.String()}
}

func (s *Service) standingRecord(ctx context.Context, key types.NamespacedName, raw string) (registration.Registration, error) {
	if raw == "" {
		return s.policies.WorkloadRegistration(ctx, key.Namespace, key.Name)
	}
	uid, err := parseRecordUID(raw)
	if err != nil {
		return registration.Registration{}, err
	}
	record, err := s.policies.WorkloadRegistrationByUID(ctx, uid)
	if err == nil && (key.Namespace != record.Namespace || key.Name != record.Name) {
		return registration.Registration{}, registration.ErrNotFound
	}
	return record, err
}

func (s *Service) EnsureStandingWorkloadRegistration(ctx context.Context, request *policypb.EnsureStandingWorkloadRegistrationRequest) (*policypb.EnsureStandingWorkloadRegistrationResponse, error) {
	owner := request.GetOwner()
	key, err := s.standingOwner(ctx, owner)
	if err != nil {
		return nil, err
	}
	subject := request.GetIdentityName()
	if subject != "" && len(validation.IsDNS1123Subdomain(subject)) != 0 {
		return nil, status.Error(codes.InvalidArgument, "standing registration requires a valid Identity name")
	}
	if uid := request.GetRecordUid(); uid != "" && !canonicaluuid.Valid(uid) {
		return nil, status.Error(codes.InvalidArgument, "invalid registration UID")
	}
	if !canonicaluuid.Valid(request.GetIdentityUid()) {
		return nil, status.Error(codes.InvalidArgument, "exact Identity UID is required")
	}
	record, err := s.standingRecord(ctx, key, request.GetRecordUid())
	missing := errors.Is(err, registration.ErrNotFound)
	if err != nil && !missing {
		return nil, unavailable(ctx, err)
	}
	if request.GetRecordUid() != "" && (missing || record.UID.String() != request.GetRecordUid()) {
		return nil, status.Error(codes.Aborted, "standing registration was removed or replaced")
	}
	if !missing && !isStandingRegistrationOwnedBy(record, owner.GetDeclarationUid()) {
		return nil, status.Error(codes.AlreadyExists, "registration belongs to another writer or declaration")
	}
	pinned, err := s.workloadIdentity(ctx, subject, request.GetIdentityUid())
	if err != nil {
		return nil, err
	}
	if missing {
		record, err = s.policies.CreateWorkloadRegistration(ctx, registration.Registration{
			Namespace: key.Namespace, Name: key.Name, Holder: registration.Standing{DeclarationUID: types.UID(owner.GetDeclarationUid())},
			Subject: pinned,
		})
		if errors.Is(err, registration.ErrExists) {
			return nil, status.Error(codes.Aborted, "registration appeared; reconcile again")
		} else if err != nil {
			return nil, unavailable(ctx, err)
		}
	} else if record.Subject != pinned {
		return nil, status.Error(codes.FailedPrecondition, "revoke the exact standing registration before retargeting")
	}
	return &policypb.EnsureStandingWorkloadRegistrationResponse{Registration: registrationIdentity(record), IdentityUid: string(pinned.UID)}, nil
}

func (s *Service) RevokeStandingWorkloadRegistration(ctx context.Context, request *policypb.RevokeStandingWorkloadRegistrationRequest) (*policypb.RevokeStandingWorkloadRegistrationResponse, error) {
	owner := request.GetOwner()
	key, err := s.standingOwner(ctx, owner)
	if err != nil {
		return nil, err
	}
	if !canonicaluuid.Valid(request.GetRecordUid()) {
		return nil, status.Error(codes.InvalidArgument, "exact registration UID is required")
	}
	response := &policypb.RevokeStandingWorkloadRegistrationResponse{}
	record, err := s.standingRecord(ctx, key, request.GetRecordUid())
	if errors.Is(err, registration.ErrNotFound) {
		return response, nil
	} else if err != nil {
		return nil, unavailable(ctx, err)
	}
	if record.UID.String() != request.GetRecordUid() || !isStandingRegistrationOwnedBy(record, owner.GetDeclarationUid()) {
		return nil, status.Error(codes.Aborted, "standing registration was replaced or is not owned by this declaration")
	}
	if err := s.policies.RevokeWorkloadRegistration(ctx, record); errors.Is(err, registration.ErrChanged) {
		return nil, status.Error(codes.Aborted, "standing registration changed")
	} else if err != nil {
		return nil, unavailable(ctx, err)
	}
	return response, nil
}

func (s *Service) GetStandingWorkloadRegistration(ctx context.Context, request *policypb.GetStandingWorkloadRegistrationRequest) (*policypb.GetStandingWorkloadRegistrationResponse, error) {
	owner := request.GetOwner()
	key, err := s.standingOwner(ctx, owner)
	if err != nil {
		return nil, err
	}
	record, err := s.policies.WorkloadRegistration(ctx, key.Namespace, key.Name)
	if errors.Is(err, registration.ErrNotFound) {
		return nil, status.Error(codes.NotFound, "standing workload registration not found")
	} else if err != nil {
		return nil, unavailable(ctx, err)
	}
	if !isStandingRegistrationOwnedBy(record, owner.GetDeclarationUid()) {
		return nil, status.Error(codes.NotFound, "standing workload registration not found for this declaration")
	}
	ready := record.Status.Ready
	return &policypb.GetStandingWorkloadRegistrationResponse{
		Registration: registrationIdentity(record), IdentityName: record.Subject.Name, IdentityUid: string(record.Subject.UID),
		Ready: record.Status.ObservedGeneration == record.Generation && ready != nil && ready.True,
	}, nil
}
