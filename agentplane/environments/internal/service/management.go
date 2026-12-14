package service

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"google.golang.org/protobuf/proto"

	identitypb "github.com/agentydragon/ducktape/agentplane/proto/identity"

	"github.com/agentydragon/ducktape/agentplane/environments/internal/service/management"
	environmentpb "github.com/agentydragon/ducktape/agentplane/environments/v1"
	"github.com/agentydragon/ducktape/agentplane/identity/auth"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/emptypb"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
)

// manager requires an explicitly configured direct service role. Delegation and read access do not confer write authority.
func (s *Service) manager(ctx context.Context) (*management.Access, error) {
	return s.managementAccess(ctx, nil)
}

func (s *Service) managementAccess(ctx context.Context, origin *environmentpb.EnvironmentLaunchOrigin) (*management.Access, error) {
	admission, err := auth.Admitted(ctx)
	if err != nil {
		return nil, err
	}
	switch admitted := admission.(type) {
	case auth.ServiceAdmission:
		if origin == nil {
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
		}
		return management.New(s.namespace, s.writes, s.identities, s.claims, management.Actor{ServiceSPIFFEID: admitted.Caller.SPIFFEID})
	default:
		return nil, status.Error(codes.PermissionDenied, "environment management requires a direct caller")
	}
}

func validateLaunchOrigin(origin *environmentpb.EnvironmentLaunchOrigin) error {
	account, identity := origin.GetCaller(), origin.GetCallerIdentity()
	validAccount := account != nil && account.GetNamespace() != "" && account.GetName() != ""
	validIdentity := identity != nil && identity.GetName() != "" && identity.GetUid() != ""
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

func (s *Service) ListEnvironmentTemplates(ctx context.Context, _ *emptypb.Empty) (*environmentpb.ListEnvironmentTemplatesResponse, error) {
	if err := s.templateLister(ctx); err != nil {
		return nil, err
	}
	names, err := s.records.TemplateNames(ctx)
	if err != nil {
		return nil, templateError(ctx, err)
	}
	return &environmentpb.ListEnvironmentTemplatesResponse{Names: names}, nil
}

func (s *Service) CreateEnvironment(ctx context.Context, request *environmentpb.CreateEnvironmentRequest) (*identitypb.EnvironmentTarget, error) {
	if request.GetLaunchOrigin() != nil && (request.GetHarnessStoreUid() != "" || request.GetWorkspaceVolumeUid() != "") {
		return nil, status.Error(codes.PermissionDenied, "only direct managers may attach independent volumes")
	}
	access, err := s.managementAccess(ctx, request.GetLaunchOrigin())
	if err != nil {
		return nil, err
	}
	if selector := request.GetActingIdentity(); selector != nil {
		if request.GetActingIdentityUid() != "" || request.GetIdentity() != "" || request.GetIdentityUid() != "" || selector.GetUid() == "" {
			return nil, status.Error(codes.InvalidArgument, "supply exactly one acting Identity UID")
		}
		request = proto.CloneOf(request)
		request.IdentityUid = selector.GetUid()
		request.ActingIdentity = nil
	} else if uid := request.GetActingIdentityUid(); uid != "" {
		if request.GetIdentity() != "" || request.GetIdentityUid() != "" {
			return nil, status.Error(codes.InvalidArgument, "supply exactly one acting Identity UID")
		}
		// Preserve the normalized create request used for retry receipts.
		request = proto.CloneOf(request)
		request.IdentityUid = uid
		request.ActingIdentityUid = ""
	}
	if request.GetIdentity() == "" && request.GetIdentityUid() != "" {
		name, err := s.launchIdentityName(ctx, request.GetIdentityUid())
		if err != nil {
			return nil, err
		}
		request = proto.CloneOf(request)
		request.Identity = name
	}
	created, err := access.Create(ctx, request)
	if err != nil {
		return nil, managementError(ctx, err)
	}
	if created.GetNamespace() != s.namespace || created.GetName() != request.GetName() || created.GetUid() == "" {
		return nil, status.Error(codes.Unavailable, "created environment identity is incomplete")
	}
	return created, nil
}

func (s *Service) mutateEnvironment(
	ctx context.Context, request environmentRequest, apply func(*management.Access, string, string) error,
) (*emptypb.Empty, error) {
	access, err := s.manager(ctx)
	if err != nil {
		return nil, err
	}
	target, err := s.requestTarget(ctx, request)
	if err != nil {
		return nil, err
	}
	if err := apply(access, target.Name, target.Uid); err != nil {
		return nil, managementError(ctx, err)
	}
	return &emptypb.Empty{}, nil
}

func (s *Service) SuspendEnvironment(ctx context.Context, request *environmentpb.EnvironmentMutationRequest) (*emptypb.Empty, error) {
	return s.mutateEnvironment(ctx, request, func(access *management.Access, name, uid string) error {
		return access.Suspend(ctx, name, uid)
	})
}

func (s *Service) DeleteEnvironment(ctx context.Context, request *environmentpb.EnvironmentMutationRequest) (*emptypb.Empty, error) {
	return s.mutateEnvironment(ctx, request, func(access *management.Access, name, uid string) error {
		return access.Delete(ctx, name, uid)
	})
}

func (s *Service) SetEnvironmentWakeOnSend(ctx context.Context, request *environmentpb.SetEnvironmentWakeOnSendRequest) (*emptypb.Empty, error) {
	return s.mutateEnvironment(ctx, request, func(access *management.Access, name, uid string) error {
		return access.SetWakeOnSend(ctx, name, uid, request.GetWakeOnSend())
	})
}

func (s *Service) SetEnvironmentIdleSuspend(ctx context.Context, request *environmentpb.SetEnvironmentIdleSuspendRequest) (*emptypb.Empty, error) {
	return s.mutateEnvironment(ctx, request, func(access *management.Access, name, uid string) error {
		return access.SetIdleSuspendAfter(ctx, name, uid, request.GetIdleSuspendAfter())
	})
}

func (s *Service) SetEnvironmentIdentity(ctx context.Context, request *environmentpb.SetEnvironmentIdentityRequest) (*emptypb.Empty, error) {
	return s.mutateEnvironment(ctx, request, func(access *management.Access, name, uid string) error {
		identityName := request.GetIdentityName()
		identityUID := request.GetIdentityUid()
		if selector := request.GetActingIdentity(); selector != nil {
			// Older services interpret a legacy target with no Identity fields as a clear.
			if (request.GetEnvironment() == nil && request.GetEnvironmentUid() == "") || request.ActingIdentityUid != nil || identityName != "" || identityUID != "" || selector.GetUid() == "" {
				return &management.InvalidSandboxError{Reason: "acting_identity requires an Environment selector and exactly one Identity UID"}
			}
			identityUID = selector.GetUid()
		} else if request.ActingIdentityUid != nil {
			// A server predating acting_identity_uid must reject the target, never clear it.
			if request.GetEnvironmentUid() == "" || identityName != "" || identityUID != "" || request.GetActingIdentityUid() == "" {
				return &management.InvalidSandboxError{Reason: "acting_identity_uid requires environment_uid and exactly one Identity UID"}
			}
			identityUID = request.GetActingIdentityUid()
		}
		if identityName == "" {
			if identityUID == "" {
				return access.SetIdentity(ctx, name, uid, nil)
			}
			resolved, err := s.identityName(identityUID)
			if err != nil {
				return err
			}
			identityName = resolved
		}
		if identityUID == "" {
			return &management.InvalidSandboxError{Reason: "the Identity UID is required when setting a binding"}
		}
		identity, err := access.ResolveIdentity(ctx, identityName)
		if err != nil {
			return err
		}
		if expected := identityUID; expected != identity.GetUid() {
			return &management.InvalidSandboxError{Reason: "the named Identity no longer has the requested UID"}
		}
		return access.SetIdentity(ctx, name, uid, identity)
	})
}

func managementError(ctx context.Context, err error) error {
	var missing *management.SandboxNotFoundError
	var invalid *management.InvalidSandboxError
	var conflict *management.SandboxConflictError
	var running *management.SandboxRunningError
	var unknown *management.SandboxModeUnknownError
	var teardown *management.SandboxTearingDownError
	var notStopped *management.SandboxNotStoppedError
	switch {
	case status.Code(err) == codes.Unavailable || status.Code(err) == codes.InvalidArgument:
		return err
	case errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded):
		return status.FromContextError(err).Err()
	case errors.As(err, &missing), apierrors.IsNotFound(err):
		return status.Error(codes.NotFound, err.Error())
	case errors.As(err, &invalid):
		return status.Error(codes.InvalidArgument, err.Error())
	case apierrors.IsInvalid(err):
		return status.Error(codes.FailedPrecondition, err.Error())
	case errors.As(err, &conflict), apierrors.IsAlreadyExists(err):
		return status.Error(codes.AlreadyExists, err.Error())
	case errors.As(err, &running), errors.As(err, &unknown), errors.As(err, &teardown), errors.As(err, &notStopped),
		apierrors.IsConflict(err):
		return status.Error(codes.FailedPrecondition, err.Error())
	default:
		slog.ErrorContext(ctx, "environment management failed", "error", err)
		return status.Error(codes.Unavailable, "environment management is unavailable")
	}
}

// Launchers can create an Identity and immediately use its UID before the
// Policy watch has delivered it. Bound that wait; Access still checks the live binding.
func (s *Service) launchIdentityName(ctx context.Context, uid string) (string, error) {
	catalog, ok := s.identities.(interface {
		WaitForUID(context.Context, string) (auth.Identity, error)
	})
	if !ok {
		return s.identityName(uid)
	}
	wait, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	identity, err := catalog.WaitForUID(wait, uid)
	switch {
	case err == nil:
		return identity.Name, nil
	case ctx.Err() != nil:
		return "", status.FromContextError(ctx.Err()).Err()
	case errors.Is(err, context.DeadlineExceeded):
		return "", status.Error(codes.InvalidArgument, "unknown identity UID")
	default:
		return "", status.Error(codes.Unavailable, "identity catalog unavailable")
	}
}

// identityName supplies a routing hint only. Access rechecks the live UID before writing.
func (s *Service) identityName(uid string) (string, error) {
	catalog, ok := s.identities.(interface {
		LookupUID(string) (auth.Identity, bool, error)
	})
	if !ok {
		return "", status.Error(codes.Unavailable, "identity catalog unavailable")
	}
	identity, found, err := catalog.LookupUID(uid)
	if err != nil {
		return "", status.Error(codes.Unavailable, "identity catalog unavailable")
	}
	if found {
		return identity.Name, nil
	}
	return "", status.Error(codes.InvalidArgument, "unknown identity UID")
}
