package service

import (
	"context"
	"errors"
	"log/slog"

	"github.com/agentydragon/ducktape/agentplane/canonicaluuid"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/api/environmentpb"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/internal/recordstore"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/internal/service/management"
	"github.com/agentydragon/ducktape/agentplane/grpc/rpcerror"
	"github.com/agentydragon/ducktape/agentplane/identity/auth"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
)

// manager requires an explicitly configured direct service role. Delegation and read access do not confer write authority.
func (s *Service) manager(ctx context.Context) (*management.Access, error) {
	return s.managementAccess(ctx, nil)
}

func (s *Service) managementAccess(ctx context.Context, request *environmentpb.CreateEnvironmentRequest) (*management.Access, error) {
	admission, err := auth.Admitted(ctx)
	if err != nil {
		return nil, err
	}
	switch admitted := admission.(type) {
	case auth.ServiceAdmission:
		if origin := request.GetLaunchOrigin(); origin == nil {
			if !s.serviceManagers.Has(admitted.Caller.SPIFFEID) {
				return nil, status.Error(codes.PermissionDenied, "service caller cannot manage environments")
			}
		} else {
			if !s.serviceLaunchers.Has(admitted.Caller.SPIFFEID) {
				return nil, status.Error(codes.PermissionDenied, "service caller cannot launch environments")
			}
			if err := validateLaunchOrigin(origin); err != nil {
				return nil, err
			}
			if err := s.authorizeLaunchVolumes(admitted.Caller.SPIFFEID, request); err != nil {
				return nil, err
			}
		}
		return management.New(s.namespace, s.writes, s.identities, s.claims, management.Actor{ServiceSPIFFEID: admitted.Caller.SPIFFEID}, s.minimumIdleSuspend)
	default:
		return nil, status.Error(codes.PermissionDenied, "environment management requires a direct caller")
	}
}

func (s *Service) authorizeLaunchVolumes(caller string, request *environmentpb.CreateEnvironmentRequest) error {
	workspace, harness := request.GetWorkspaceVolumeUid(), request.GetHarnessStoreUid()
	if workspace == "" && harness == "" {
		return nil
	}
	if !s.pooledVolumeLaunchers.Has(caller) || request.GetLaunchOrigin().GetCallerIdentity() == nil {
		return status.Error(codes.PermissionDenied, "explicit launch volumes require a trusted launcher and an Identity origin")
	}
	_, workspaceErr := canonicaluuid.ParseCanonical(workspace)
	_, harnessErr := canonicaluuid.ParseCanonical(harness)
	if workspaceErr != nil || harnessErr != nil || workspace == harness {
		return status.Error(codes.InvalidArgument, "launch requires two distinct canonical workspace and harness store UIDs")
	}
	return nil
}

func validateLaunchOrigin(origin *environmentpb.EnvironmentLaunchOrigin) error {
	account, identity := origin.GetCaller(), origin.GetCallerIdentity()
	validAccount := account != nil && account.GetNamespace() != "" && account.GetName() != ""
	validIdentity := identity.GetUid() != ""
	if origin.GetActionGroup() == "" || !(validAccount && identity == nil || validIdentity && account == nil) {
		return status.Error(codes.InvalidArgument, "launch origin requires exactly one complete caller and Action group")
	}
	return nil
}

// templateLister admits the services that launch or manage Environments to list the templates they can name.
func (s *Service) templateLister(ctx context.Context) error {
	admission, err := auth.Admitted(ctx)
	if err != nil {
		return err
	}
	switch admitted := admission.(type) {
	case auth.ServiceAdmission:
		if !s.serviceLaunchers.Has(admitted.Caller.SPIFFEID) && !s.serviceManagers.Has(admitted.Caller.SPIFFEID) {
			return status.Error(codes.PermissionDenied, "service caller cannot list environment templates")
		}
		return nil
	default:
		return status.Error(codes.PermissionDenied, "caller cannot list environment templates")
	}
}

func (s *Service) ListEnvironmentTemplates(ctx context.Context, _ *environmentpb.ListEnvironmentTemplatesRequest) (*environmentpb.ListEnvironmentTemplatesResponse, error) {
	if err := s.templateLister(ctx); err != nil {
		return nil, err
	}
	names, err := s.records.TemplateNames(ctx)
	if err != nil {
		return nil, templateError(ctx, err)
	}
	return &environmentpb.ListEnvironmentTemplatesResponse{Names: names}, nil
}

func (s *Service) CreateEnvironment(ctx context.Context, request *environmentpb.CreateEnvironmentRequest) (*environmentpb.CreateEnvironmentResponse, error) {
	access, err := s.managementAccess(ctx, request)
	if err != nil {
		return nil, err
	}
	created, err := access.Create(ctx, request)
	if err != nil {
		return nil, managementError(ctx, err)
	}
	if created.GetNamespace() != s.namespace || created.GetName() != request.GetName() || created.GetUid() == "" {
		return nil, status.Error(codes.Unavailable, "created environment identity is incomplete")
	}
	return &environmentpb.CreateEnvironmentResponse{Uid: created.GetUid(), Name: created.GetName()}, nil
}

func (s *Service) mutateEnvironment(
	ctx context.Context, request environmentRequest, apply func(*management.Access, string, string) error,
) error {
	access, err := s.manager(ctx)
	if err != nil {
		return err
	}
	target, err := s.requestTarget(ctx, request)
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
	return mutated(&environmentpb.SuspendEnvironmentResponse{}, s.mutateEnvironment(ctx, request, func(access *management.Access, name, uid string) error {
		return access.Suspend(ctx, name, uid)
	}))
}

func (s *Service) DeleteEnvironment(ctx context.Context, request *environmentpb.DeleteEnvironmentRequest) (*environmentpb.DeleteEnvironmentResponse, error) {
	admission, err := auth.Admitted(ctx)
	if err != nil {
		return nil, err
	}
	service, ok := admission.(auth.ServiceAdmission)
	if !ok {
		return nil, status.Error(codes.PermissionDenied, "environment deletion requires a direct service")
	}
	caller := service.Caller.SPIFFEID
	manager := s.serviceManagers.Has(caller)
	if !manager && !s.pooledLaunchDeleters.Has(caller) {
		return nil, status.Error(codes.PermissionDenied, "service caller cannot delete environments")
	}
	access, err := management.New(s.namespace, s.writes, s.identities, s.claims, management.Actor{ServiceSPIFFEID: caller}, s.minimumIdleSuspend)
	if err != nil {
		return nil, err
	}
	target, err := s.requestTarget(ctx, request)
	if err != nil {
		return nil, err
	}
	if manager {
		err = access.Delete(ctx, target.Name, target.Uid)
	} else {
		err = access.DeletePooledLaunch(ctx, target.Name, target.Uid)
	}
	if err != nil {
		return nil, managementError(ctx, err)
	}
	return &environmentpb.DeleteEnvironmentResponse{}, nil
}

func (s *Service) SetEnvironmentWakeOnSend(ctx context.Context, request *environmentpb.SetEnvironmentWakeOnSendRequest) (*environmentpb.SetEnvironmentWakeOnSendResponse, error) {
	return mutated(&environmentpb.SetEnvironmentWakeOnSendResponse{}, s.mutateEnvironment(ctx, request, func(access *management.Access, name, uid string) error {
		return access.SetWakeOnSend(ctx, name, uid, request.GetWakeOnSend())
	}))
}

func (s *Service) SetEnvironmentIdleSuspend(ctx context.Context, request *environmentpb.SetEnvironmentIdleSuspendRequest) (*environmentpb.SetEnvironmentIdleSuspendResponse, error) {
	return mutated(&environmentpb.SetEnvironmentIdleSuspendResponse{}, s.mutateEnvironment(ctx, request, func(access *management.Access, name, uid string) error {
		return access.SetIdleSuspendAfter(ctx, name, uid, request.GetIdleSuspendAfter())
	}))
}

func (s *Service) SetEnvironmentIdentity(ctx context.Context, request *environmentpb.SetEnvironmentIdentityRequest) (*environmentpb.SetEnvironmentIdentityResponse, error) {
	return mutated(&environmentpb.SetEnvironmentIdentityResponse{}, s.mutateEnvironment(ctx, request, func(access *management.Access, name, uid string) error {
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
	case status.Code(err) == codes.Unavailable || status.Code(err) == codes.InvalidArgument || status.Code(err) == codes.PermissionDenied:
		return err
	case errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded):
		return status.FromContextError(err).Err()
	case errors.As(err, &missing), errors.Is(err, recordstore.ErrNotFound):
		return status.Error(codes.NotFound, err.Error())
	case errors.As(err, &invalid):
		return status.Error(codes.InvalidArgument, err.Error())
	case apierrors.IsInvalid(err):
		return status.Error(codes.FailedPrecondition, err.Error())
	case errors.As(err, &conflict), errors.Is(err, recordstore.ErrNameTaken):
		return status.Error(codes.AlreadyExists, err.Error())
	case errors.As(err, &running), errors.As(err, &unknown), errors.As(err, &teardown), errors.As(err, &notStopped),
		recordstore.IsConflict(err):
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
