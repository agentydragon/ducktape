// Package sessions owns browser Session creation routes. It consumes the current Environment identity
// and narrow Session, Environment and metadata dependencies, and emits generated AppService
// responses. The caller registrar enforces browser authentication; the Dispatcher owns durable
// Session delivery, and the metadata package owns Session metadata.
package sessions

import (
	"context"
	"errors"
	"log/slog"
	"strings"
	"unicode/utf8"

	apppb "github.com/agentydragon/ducktape/agentplane/app/api/appservicepb"
	"github.com/agentydragon/ducktape/agentplane/app/publicconfig"
	"github.com/agentydragon/ducktape/agentplane/canonicaluuid"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/api/environmentpb"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/client/reference"
	dispatcherpb "github.com/agentydragon/ducktape/agentplane/controlplane/session_dispatcher/api/session_dispatcherpb"
	"github.com/agentydragon/ducktape/agentplane/observability"
	"github.com/agentydragon/ducktape/agentplane/policy/api/policypb"
	sessionpb "github.com/agentydragon/ducktape/agentplane/proto/session"
	"github.com/agentydragon/ducktape/agentplane/proto/sessionplacement"
	"github.com/google/uuid"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

type Dispatcher interface {
	CreateSession(context.Context, *dispatcherpb.CreateSessionRequest) (*dispatcherpb.CreateSessionResponse, error)
}

type EnvironmentReader interface {
	GetEnvironment(context.Context, *environmentpb.GetEnvironmentRequest, ...grpc.CallOption) (*environmentpb.GetEnvironmentResponse, error)
}

// IdentityReader resolves an Identity UID to its current incarnation.
type IdentityReader interface {
	GetIdentity(context.Context, *policypb.GetIdentityRequest, ...grpc.CallOption) (*policypb.GetIdentityResponse, error)
}

type SessionMetadataOpener interface {
	OpenSessionMetadata(context.Context, uuid.UUID) error
}

type Dependencies struct {
	EnvironmentPresets    map[string]*publicconfig.EnvironmentPreset
	SessionPresets        map[string]*publicconfig.SessionPreset
	Environments          EnvironmentReader
	Identities            IdentityReader
	Dispatcher            Dispatcher
	SessionMetadataOpener SessionMetadataOpener
}

// Handler implements the Session browser operation.
type Handler struct {
	environmentPresets map[string]*publicconfig.EnvironmentPreset
	sessionPresets     map[string]*publicconfig.SessionPreset
	environments       EnvironmentReader
	identities         IdentityReader
	dispatcher         Dispatcher
	metadata           SessionMetadataOpener
}

func NewHandler(dependencies Dependencies) *Handler {
	return &Handler{
		environmentPresets: dependencies.EnvironmentPresets, sessionPresets: dependencies.SessionPresets,
		environments: dependencies.Environments, identities: dependencies.Identities, dispatcher: dependencies.Dispatcher,
		metadata: dependencies.SessionMetadataOpener,
	}
}

func validateSessionID(id string) (uuid.UUID, error) {
	parsed, err := canonicaluuid.Parse(id)
	if err != nil {
		return uuid.Nil, status.Error(codes.InvalidArgument, "session_id must be a UUID")
	}
	return parsed, nil
}

func (h *Handler) CreateSession(ctx context.Context, request *apppb.CreateSessionRequest) (_ *apppb.CreateSessionResponse, routeErr error) {
	ctx, span := observability.Start(ctx, "agentplane.session.create")
	defer func() { observability.End(span, routeErr) }()
	id, err := validateSessionID(request.GetSessionId())
	if err != nil {
		return nil, err
	}
	overrides, err := readSessionOverrides(request)
	if err != nil {
		return nil, status.Error(codes.InvalidArgument, err.Error())
	}
	environmentUID := request.GetEnvironmentUid()
	if central := overrides.typed.GetPlacement().GetCentralSamplerV1(); central != nil &&
		(central.ExecutorEnvironmentUid != nil || environmentUID != "") {
		return nil, status.Error(codes.InvalidArgument, "a new Sampler Session cannot select an Environment")
	}
	identityUID := request.GetIdentityUid()
	var environment *environmentpb.EnvironmentDescriptor
	if environmentUID != "" {
		read, err := h.environments.GetEnvironment(ctx, &environmentpb.GetEnvironmentRequest{EnvironmentUid: environmentUID})
		if err != nil {
			return nil, sessionRPCError(err, "Environment service could not look up the Environment")
		}
		environment = read.GetEnvironment()
		if !reference.IsValidEnvironmentName(environment.GetName()) || environment.GetUid() != environmentUID {
			return nil, status.Error(codes.NotFound, "Environment not found")
		}
		if identityUID == "" || identityUID != environment.GetIdentityUid() {
			return nil, status.Error(codes.FailedPrecondition, "the selected Identity is not the Identity the Environment runs as")
		}
	} else if identityUID == "" {
		return nil, status.Error(codes.InvalidArgument, "identity_uid is required for a Session without an Environment")
	}
	defaults, setupScript, options, err := sessionDefaults(h.environmentPresets, h.sessionPresets, environment, request.SessionPreset, overrides)
	if err != nil {
		return nil, err
	}
	if request.GetOptions() != nil {
		options = request.GetOptions()
	}
	spec := overrides.apply(defaults)
	if !matchesPlacement(environmentUID, spec.GetPlacement()) {
		if environmentUID == "" {
			return nil, status.Error(codes.InvalidArgument, "a Session without an Environment requires central_sampler_v1 placement without an executor")
		}
		return nil, status.Error(codes.InvalidArgument, "Session placement does not match requested Environment")
	}
	if setupScript != nil && utf8.RuneCountInString(*setupScript) > MaxSetupScriptCharacters {
		return nil, status.Error(codes.InvalidArgument, "setup script exceeds maximum length")
	}
	if environmentUID != "" {
		spec.Cwd = replaceSessionID(spec.GetCwd(), id.String())
	}
	if err := h.checkIdentity(ctx, identityUID, environmentUID != ""); err != nil {
		return nil, err
	}
	if err := h.metadata.OpenSessionMetadata(ctx, id); err != nil {
		slog.ErrorContext(ctx, "create Session metadata", "session_id", id, "error", err)
		return nil, status.Error(codes.Unavailable, "Session metadata is unavailable")
	}
	opening := &dispatcherpb.CreateSessionRequest{
		SessionId: id.String(), Spec: spec, SetupScript: setupScript,
		IdentityUid: new(identityUID), Options: options,
	}
	dispatchCtx, dispatchSpan := observability.Start(ctx, "agentplane.dispatcher.create_session")
	response, err := h.dispatcher.CreateSession(dispatchCtx, opening)
	observability.End(dispatchSpan, err)
	if err != nil {
		return nil, sessionRPCError(err, "Session Dispatcher could not confirm Session creation; check this attempt before retrying")
	}
	session := response.GetSession()
	if session.GetSessionId() != id.String() || !matchesPlacement(environmentUID, session.GetPlacement()) {
		slog.ErrorContext(ctx, "Dispatcher session response did not confirm requested identity", "session_id", id)
		return nil, status.Errorf(codes.Unknown, "Dispatcher result for session %s was not confirmed; reconcile this identity", id)
	}
	return &apppb.CreateSessionResponse{Session: session}, nil
}

func (h *Handler) checkIdentity(ctx context.Context, uid string, boundToEnvironment bool) error {
	identity, err := h.identities.GetIdentity(ctx, &policypb.GetIdentityRequest{Uid: uid})
	if err != nil {
		if boundToEnvironment && status.Code(err) == codes.NotFound {
			return status.Error(codes.FailedPrecondition, "the Environment's bound Identity incarnation is unavailable")
		}
		return sessionRPCError(err, "Policy service could not look up the Identity")
	}
	resource := identity.GetIdentity().GetIdentity()
	if resource.GetName() == "" || resource.GetUid() != uid {
		if boundToEnvironment {
			return status.Error(codes.FailedPrecondition, "the Environment's bound Identity incarnation is unavailable")
		}
		return status.Error(codes.NotFound, "the selected Identity incarnation is unavailable")
	}
	return nil
}

func matchesPlacement(uid string, placement *sessionpb.SessionPlacement) bool {
	if uid == "" {
		return sessionplacement.HasNoExecutor(placement)
	}
	return sessionplacement.TargetUID(placement) == uid
}

func sessionRPCError(err error, operation string) error {
	switch {
	case errors.Is(err, context.Canceled):
		return status.Error(codes.Canceled, "Request canceled")
	case errors.Is(err, context.DeadlineExceeded):
		return sessionUpstreamRPCError(codes.DeadlineExceeded, "", err, operation)
	}
	if upstream, ok := status.FromError(err); ok {
		return sessionUpstreamRPCError(upstream.Code(), upstream.Message(), err, operation)
	}
	return sessionUpstreamRPCError(codes.Unavailable, "", err, operation)
}

func sessionUpstreamRPCError(code codes.Code, message string, cause error, operation string) error {
	switch code {
	case codes.Unknown, codes.DeadlineExceeded, codes.Unimplemented, codes.Internal, codes.Unavailable, codes.DataLoss:
		slog.Error("Session dependency failed", "operation", operation, "error", cause)
		return status.Errorf(code, "%s (%s)", operation, code)
	default:
		if upstream, ok := status.FromError(cause); ok && upstream.Code() == code {
			return upstream.Err()
		}
		return status.Error(code, message)
	}
}

func sessionDefaults(environmentPresets map[string]*publicconfig.EnvironmentPreset, sessionPresets map[string]*publicconfig.SessionPreset, environment *environmentpb.EnvironmentDescriptor, requestedPreset *string, overrides sessionOverrides) (*sessionpb.SessionSpec, *string, *dispatcherpb.SessionOptions, error) {
	var preset *publicconfig.SessionPreset
	if requestedPreset != nil {
		preset = sessionPresets[*requestedPreset]
		if preset == nil {
			return nil, nil, nil, status.Errorf(codes.InvalidArgument, "unknown SessionPreset %q", *requestedPreset)
		}
	} else if name := environment.GetConfiguration().GetPreset(); name != "" {
		envPreset := environmentPresets[name]
		if envPreset == nil {
			return nil, nil, nil, status.Errorf(codes.FailedPrecondition, "Environment preset %q is not in the app's preset catalog", name)
		}
		preset = sessionPresets[envPreset.GetSessionPreset()]
		if preset == nil {
			return nil, nil, nil, status.Errorf(codes.FailedPrecondition, "Environment preset %q names an unknown SessionPreset", name)
		}
	}
	defaults := &sessionpb.SessionSpec{}
	var setupScript *string
	if environment == nil {
		if overrides.typed.Cwd != nil || overrides.setupWasSet {
			return nil, nil, nil, status.Error(codes.InvalidArgument, "a Session without an Environment cannot set setup_script or cwd")
		}
		if preset != nil && (preset.Cwd != nil || preset.SetupScript != nil) {
			return nil, nil, nil, status.Error(codes.InvalidArgument, "the selected SessionPreset defines setup_script or cwd and requires an Environment")
		}
	}
	if preset != nil {
		if preset.GetHarness() == sessionpb.Harness_HARNESS_CENTRAL_SAMPLER {
			if environment != nil {
				return nil, nil, nil, status.Error(codes.InvalidArgument, "a new Sampler Session cannot select an Environment")
			}
			defaults.Placement = &sessionpb.SessionPlacement{Kind: &sessionpb.SessionPlacement_CentralSamplerV1{
				CentralSamplerV1: &sessionpb.CentralSamplerV1Placement{},
			}}
		} else if environment != nil {
			defaults.Placement = sessionplacement.ForHarness(preset.GetHarness(), environment.GetUid())
			defaults.Cwd = preset.GetCwd()
			setupScript = new(preset.GetSetupScript())
		}
		defaults.Model = preset.GetModel()
		defaults.ReasoningEffort = preset.GetReasoningEffort()
		defaults.Instructions = preset.GetInstructions()
	}
	if overrides.setupWasSet {
		setupScript = overrides.setupScript
	}
	return defaults, setupScript, preset.GetOptions(), nil
}

func replaceSessionID(value, sessionID string) string {
	return strings.ReplaceAll(value, "{session_id}", sessionID)
}
