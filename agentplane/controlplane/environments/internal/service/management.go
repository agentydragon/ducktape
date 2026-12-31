package service

import (
	"context"
	"errors"
	"log/slog"

	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/api/environmentpb"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/internal/recordstore"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/internal/service/management"
	"github.com/agentydragon/ducktape/agentplane/grpc/rpcerror"
	"github.com/agentydragon/ducktape/agentplane/identity/auth"
	resourcepb "github.com/agentydragon/ducktape/agentplane/policy/api/resourcev1"
	"github.com/agentydragon/ducktape/agentplane/policy/client/identityclaims"
	identitypb "github.com/agentydragon/ducktape/agentplane/proto/identity"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	"k8s.io/apimachinery/pkg/util/sets"
)

// managementCaller requires a direct service, including on methods that admit delegation.
func managementCaller(ctx context.Context) (string, error) {
	admission, err := auth.Admitted(ctx)
	if err != nil {
		return "", err
	}
	service, ok := admission.(auth.ServiceAdmission)
	if !ok {
		return "", status.Error(codes.PermissionDenied, "environment management requires a direct caller")
	}
	return service.Caller.SPIFFEID, nil
}

func (s *Service) managementAccess() (*management.Access, error) {
	return management.New(s.namespace, s.writes, s.identities, s.claims, s.minimumIdleSuspend)
}

func (s *Service) authorizeCreate(caller string) error {
	if !s.useMethodGrants && !s.serviceManagers.Has(caller) && !s.directCreators.Has(caller) {
		return status.Error(codes.PermissionDenied, "service caller cannot create environments directly")
	}
	return nil
}

func (s *Service) CreateEnvironment(ctx context.Context, request *environmentpb.CreateEnvironmentRequest) (*environmentpb.CreateEnvironmentResponse, error) {
	caller, err := managementCaller(ctx)
	if err != nil {
		return nil, err
	}
	if err := s.authorizeCreate(caller); err != nil {
		return nil, err
	}
	access, err := s.managementAccess()
	if err != nil {
		return nil, err
	}
	created, err := access.Create(ctx, management.Actor{ServiceSPIFFEID: caller}, request)
	if err != nil {
		return nil, managementError(ctx, err)
	}
	if created.GetNamespace() != s.namespace || created.GetName() != request.GetName() || created.GetUid() == "" {
		return nil, status.Error(codes.Unavailable, "created environment identity is incomplete")
	}
	return &environmentpb.CreateEnvironmentResponse{Uid: created.GetUid(), Name: created.GetName()}, nil
}

// controlEnvironment accepts an admitted service or checks the effective Identity's target grant.
func (s *Service) controlEnvironment(
	ctx context.Context, request environmentRequest, operation resourcepb.EnvironmentAccess_Operation,
	services sets.Set[string], apply func(*management.Access, string, string) error,
) error {
	admission, err := auth.Admitted(ctx)
	if err != nil {
		return err
	}
	var identity *identitypb.Identity
	switch admitted := admission.(type) {
	case auth.ServiceAdmission:
		if !s.useMethodGrants && !services.Has(admitted.Caller.SPIFFEID) {
			return status.Error(codes.PermissionDenied, "service caller cannot manage environments")
		}
	case auth.IdentityAdmission:
		identity = &identitypb.Identity{Uid: admitted.Caller.Identity.UID}
	case auth.DelegatedServiceIdentityAdmission:
		identity = &identitypb.Identity{Uid: admitted.EffectiveCaller.UID}
	default:
		return status.Error(codes.PermissionDenied, "this call requires a service manager or an Identity")
	}
	target, err := s.requestTarget(ctx, request)
	if err != nil {
		return err
	}
	if identity != nil {
		if err := s.lifecycle.CheckGrant(ctx, target, identity, operation); err != nil {
			return err
		}
	}
	return s.applyMutation(ctx, target, apply)
}

func (s *Service) applyMutation(ctx context.Context, target *identitypb.EnvironmentTarget, apply func(*management.Access, string, string) error) error {
	access, err := s.managementAccess()
	if err != nil {
		return err
	}
	if err := apply(access, target.Name, target.Uid); err != nil {
		return managementError(ctx, err)
	}
	return nil
}

// mutated returns response when the mutation succeeded.
func mutated[T any](response *T, err error) (*T, error) {
	if err != nil {
		return nil, err
	}
	return response, nil
}

func (s *Service) SuspendEnvironment(ctx context.Context, request *environmentpb.SuspendEnvironmentRequest) (*environmentpb.SuspendEnvironmentResponse, error) {
	return mutated(&environmentpb.SuspendEnvironmentResponse{}, s.controlEnvironment(ctx, request, resourcepb.EnvironmentAccess_OPERATION_SUSPEND, s.suspenders, func(access *management.Access, name, uid string) error {
		return access.Suspend(ctx, name, uid)
	}))
}

func (s *Service) DeleteEnvironment(ctx context.Context, request *environmentpb.DeleteEnvironmentRequest) (*environmentpb.DeleteEnvironmentResponse, error) {
	caller, err := managementCaller(ctx)
	if err != nil {
		return nil, err
	}
	if !s.useMethodGrants && !s.serviceManagers.Has(caller) && !s.deleters.Has(caller) {
		return nil, status.Error(codes.PermissionDenied, "service caller cannot delete environments")
	}
	target, err := s.requestTarget(ctx, request)
	if err != nil {
		return nil, err
	}
	return mutated(&environmentpb.DeleteEnvironmentResponse{}, s.applyMutation(ctx, target, func(access *management.Access, name, uid string) error {
		return access.Delete(ctx, name, uid)
	}))
}

func (s *Service) SetEnvironmentWakeOnSend(ctx context.Context, request *environmentpb.SetEnvironmentWakeOnSendRequest) (*environmentpb.SetEnvironmentWakeOnSendResponse, error) {
	return mutated(&environmentpb.SetEnvironmentWakeOnSendResponse{}, s.controlEnvironment(ctx, request, resourcepb.EnvironmentAccess_OPERATION_CONFIGURE, s.settingsWriters, func(access *management.Access, name, uid string) error {
		return access.SetWakeOnSend(ctx, name, uid, request.GetWakeOnSend())
	}))
}

func (s *Service) SetEnvironmentIdleSuspend(ctx context.Context, request *environmentpb.SetEnvironmentIdleSuspendRequest) (*environmentpb.SetEnvironmentIdleSuspendResponse, error) {
	return mutated(&environmentpb.SetEnvironmentIdleSuspendResponse{}, s.controlEnvironment(ctx, request, resourcepb.EnvironmentAccess_OPERATION_CONFIGURE, s.settingsWriters, func(access *management.Access, name, uid string) error {
		return access.SetIdleSuspendAfter(ctx, name, uid, request.GetIdleSuspendAfter())
	}))
}

func (s *Service) SetEnvironmentIdentity(ctx context.Context, request *environmentpb.SetEnvironmentIdentityRequest) (*environmentpb.SetEnvironmentIdentityResponse, error) {
	caller, err := managementCaller(ctx)
	if err != nil {
		return nil, err
	}
	if !s.useMethodGrants && !s.serviceManagers.Has(caller) && !s.identityBinders.Has(caller) {
		return nil, status.Error(codes.PermissionDenied, "service caller cannot change Environment Identities")
	}
	target, err := s.requestTarget(ctx, request)
	if err != nil {
		return nil, err
	}
	return mutated(&environmentpb.SetEnvironmentIdentityResponse{}, s.applyMutation(ctx, target, func(access *management.Access, name, uid string) error {
		// Never interpret a retired wire field as an instruction to unbind.
		if len(request.ProtoReflect().GetUnknown()) != 0 {
			return &management.InvalidEnvironmentError{Reason: "unknown Identity binding fields"}
		}
		if request.ActingIdentityUid == nil {
			return access.SetIdentity(ctx, name, uid, nil)
		}
		identityUID := request.GetActingIdentityUid()
		if identityUID == "" {
			return &management.InvalidEnvironmentError{Reason: "acting Identity UID is required"}
		}
		identityName, err := access.WaitForIdentityName(ctx, identityUID)
		if err != nil {
			return err
		}
		identity, err := access.ResolveIdentity(ctx, identityName)
		if err != nil {
			return err
		}
		if expected := identityUID; expected != identity.GetUid() {
			return &management.InvalidEnvironmentError{Reason: "the named Identity no longer has the requested UID"}
		}
		return access.SetIdentity(ctx, name, uid, identity)
	}))
}

func managementError(ctx context.Context, err error) error {
	var missing *management.EnvironmentNotFoundError
	var invalid *management.InvalidEnvironmentError
	var conflict *management.EnvironmentConflictError
	var running *management.EnvironmentRunningError
	var unknown *management.EnvironmentModeUnknownError
	var teardown *management.EnvironmentTearingDownError
	var notStopped *management.EnvironmentNotStoppedError
	switch {
	case errors.Is(err, identityclaims.ErrLoginIdentity):
		return status.Error(codes.FailedPrecondition, identityclaims.ErrLoginIdentity.Error())
	case status.Code(err) == codes.Unavailable || status.Code(err) == codes.InvalidArgument ||
		status.Code(err) == codes.PermissionDenied || status.Code(err) == codes.FailedPrecondition:
		return err
	case errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded):
		return status.FromContextError(err).Err()
	case errors.As(err, &missing), errors.Is(err, recordstore.ErrNotFound):
		return status.Error(codes.NotFound, err.Error())
	case errors.As(err, &invalid), errors.Is(err, recordstore.ErrHarnessStoreRequired), errors.Is(err, recordstore.ErrWorkspaceRequired):
		return status.Error(codes.InvalidArgument, err.Error())
	case apierrors.IsInvalid(err):
		return status.Error(codes.FailedPrecondition, err.Error())
	case errors.As(err, &conflict), errors.Is(err, recordstore.ErrNameTaken):
		return status.Error(codes.AlreadyExists, err.Error())
	case errors.As(err, &running), errors.As(err, &unknown), errors.As(err, &teardown), errors.As(err, &notStopped),
		errors.Is(err, recordstore.ErrVolumeIdentity), recordstore.IsConflict(err):
		return status.Error(codes.FailedPrecondition, err.Error())
	default:
		slog.ErrorContext(ctx, "environment management failed", "error", err)
		return status.Error(codes.Unavailable, "environment management is unavailable")
	}
}

// identityName supplies a routing hint only. Access rechecks the live UID before writing.
func (s *Service) identityName(ctx context.Context, uid string) (string, error) {
	catalog, ok := s.identities.(interface {
		LookupUID(string) (auth.Identity, bool, error)
	})
	if !ok {
		return "", status.Error(codes.Unavailable, "identity catalog unavailable")
	}
	identity, found, err := catalog.LookupUID(uid)
	if err != nil {
		return "", rpcerror.Fail(ctx, codes.Unavailable, "identity catalog unavailable", err)
	}
	if found {
		return identity.Name, nil
	}
	return "", status.Error(codes.InvalidArgument, "unknown identity UID")
}
