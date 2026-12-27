// Package sessions owns browser Session creation routes. It consumes the current Sandbox identity
// and narrow Session, Environment and Thread dependencies, and emits generated AppService
// responses. The caller registrar enforces browser authentication; the Dispatcher owns durable
// Session delivery, and the threads package owns Thread metadata.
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
	identitypb "github.com/agentydragon/ducktape/agentplane/proto/identity"
	sessionpb "github.com/agentydragon/ducktape/agentplane/proto/session"
	"github.com/agentydragon/ducktape/agentplane/proto/sessionplacement"
	"github.com/google/uuid"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/structpb"
)

type Dispatcher interface {
	CreateSession(context.Context, *dispatcherpb.CreateSessionRequest) (*dispatcherpb.CreateSessionResponse, error)
}

type EnvironmentReader interface {
	GetEnvironment(context.Context, *environmentpb.GetEnvironmentRequest, ...grpc.CallOption) (*environmentpb.GetEnvironmentResponse, error)
}

// IdentityReader resolves an Identity name to its current incarnation.
type IdentityReader interface {
	GetIdentity(context.Context, *policypb.GetIdentityRequest, ...grpc.CallOption) (*policypb.GetIdentityResponse, error)
}

type ThreadOpener interface {
	OpenThread(context.Context, uuid.UUID) error
}

type Dependencies struct {
	EnvironmentPresets map[string]*publicconfig.SandboxPreset
	ThreadPresets      map[string]*publicconfig.ThreadPreset
	Environments       EnvironmentReader
	Identities         IdentityReader
	Dispatcher         Dispatcher
	ThreadOpener       ThreadOpener
}

// Handler implements the Session browser operation.
type Handler struct {
	environmentPresets map[string]*publicconfig.SandboxPreset
	threadPresets      map[string]*publicconfig.ThreadPreset
	environments       EnvironmentReader
	identities         IdentityReader
	dispatcher         Dispatcher
	thread             ThreadOpener
}

func NewHandler(dependencies Dependencies) *Handler {
	return &Handler{
		environmentPresets: dependencies.EnvironmentPresets, threadPresets: dependencies.ThreadPresets,
		environments: dependencies.Environments, identities: dependencies.Identities, dispatcher: dependencies.Dispatcher,
		thread: dependencies.ThreadOpener,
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
	if request.GetSpec() == nil || request.GetEnvironmentUid() == "" {
		return nil, status.Error(codes.InvalidArgument, "spec and environment_uid are required")
	}
	var setupScript *string
	if value := request.GetSetupScript(); value != nil {
		switch kind := value.GetKind().(type) {
		case *structpb.Value_NullValue:
		case *structpb.Value_StringValue:
			setupScript = new(kind.StringValue)
		default:
			return nil, status.Error(codes.InvalidArgument, "setup_script must be a string or null")
		}
	}
	read, err := h.environments.GetEnvironment(ctx, &environmentpb.GetEnvironmentRequest{EnvironmentUid: request.GetEnvironmentUid()})
	if err != nil {
		return nil, sessionRPCError(err, "Environment service could not look up the Sandbox")
	}
	environment := read.GetEnvironment()
	if !reference.IsValidEnvironmentName(environment.GetName()) || environment.GetUid() != request.GetEnvironmentUid() {
		return nil, status.Error(codes.NotFound, "Sandbox not found")
	}
	if environment.GetIdentityName() == "" || request.GetIdentityUid() == "" || request.GetIdentityUid() != environment.GetIdentityUid() {
		return nil, status.Error(codes.FailedPrecondition, "the selected Identity is not the Identity the Sandbox runs as")
	}
	// Confirm the recorded binding against PolicyService before creating Thread metadata.
	identity, err := h.identities.GetIdentity(ctx, &policypb.GetIdentityRequest{Name: environment.GetIdentityName()})
	if err != nil {
		return nil, sessionRPCError(err, "Policy service could not look up the Identity")
	}
	if environment.GetIdentityUid() == "" || identity.GetIdentity().GetDeletionTimestamp() != nil || identity.GetIdentity().GetIdentity().GetUid() != environment.GetIdentityUid() {
		return nil, status.Error(codes.FailedPrecondition, "the Sandbox's bound Identity incarnation is unavailable")
	}
	defaults, setupScript, err := sessionDefaults(h.environmentPresets, h.threadPresets, environment, request.GetSetupScript() != nil, setupScript)
	if err != nil {
		return nil, status.Error(codes.FailedPrecondition, err.Error())
	}
	spec, err := parseSessionSpec(defaults, request.GetSpec())
	if err != nil {
		return nil, status.Error(codes.InvalidArgument, err.Error())
	}
	if setupScript != nil && utf8.RuneCountInString(*setupScript) > MaxSetupScriptCharacters {
		return nil, status.Error(codes.InvalidArgument, "setup script exceeds maximum length")
	}
	if !matchesEnvironment(environment.GetName(), environment.GetUid(), spec.GetPlacement()) {
		return nil, status.Error(codes.InvalidArgument, "Session placement does not match requested Sandbox")
	}
	// During reader rollout the Dispatcher may still require a named placement.
	p := spec.GetPlacement()
	if exact := sessionplacement.Target(p); exact != nil {
		exact.Name = environment.GetName()
	} else {
		target := &sessionpb.ExactEnvironment{Name: environment.GetName(), Uid: environment.GetUid()}
		if hosted := p.GetEnvironmentHosted(); hosted != nil {
			hosted.Environment = target
			hosted.EnvironmentUid = ""
		} else {
			central := p.GetCentralSamplerV1()
			central.ExecutorEnvironment = target
			central.ExecutorEnvironmentUid = ""
		}
	}
	spec.Cwd = replaceSessionID(spec.GetCwd(), id.String())
	if err := h.thread.OpenThread(ctx, id); err != nil {
		slog.ErrorContext(ctx, "create Thread metadata", "session_id", id, "error", err)
		return nil, status.Error(codes.Unavailable, "Thread metadata is unavailable")
	}
	opening := &dispatcherpb.CreateSessionRequest{
		SessionId: id.String(), Spec: spec, SetupScript: setupScript,
		Identity: &identitypb.Identity{Name: environment.GetIdentityName(), Uid: environment.GetIdentityUid()},
	}
	dispatchCtx, dispatchSpan := observability.Start(ctx, "agentplane.dispatcher.create_session")
	response, err := h.dispatcher.CreateSession(dispatchCtx, opening)
	observability.End(dispatchSpan, err)
	if err != nil {
		return nil, sessionRPCError(err, "Session Dispatcher could not confirm Thread creation; check this attempt before retrying")
	}
	session := response.GetSession()
	if session.GetSessionId() != id.String() || !matchesEnvironment(environment.GetName(), environment.GetUid(), session.GetPlacement()) {
		slog.ErrorContext(ctx, "Dispatcher session response did not confirm requested identity", "session_id", id)
		return nil, status.Errorf(codes.Unknown, "Dispatcher result for session %s was not confirmed; reconcile this identity", id)
	}
	return &apppb.CreateSessionResponse{Session: session}, nil
}

func matchesEnvironment(name, uid string, placement *sessionpb.SessionPlacement) bool {
	target := sessionplacement.Target(placement)
	return uid != "" && sessionplacement.TargetUID(placement) == uid && (target.GetName() == "" || target.GetName() == name)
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

func sessionDefaults(environmentPresets map[string]*publicconfig.SandboxPreset, threadPresets map[string]*publicconfig.ThreadPreset, environment *environmentpb.EnvironmentDescriptor, setupWasSet bool, requestedSetup *string) (*sessionpb.SessionSpec, *string, error) {
	defaults := &sessionpb.SessionSpec{}
	var setupScript *string
	if presetName := environment.GetConfiguration().GetPreset(); presetName != "" {
		preset, ok := environmentPresets[presetName]
		if !ok {
			return nil, nil, errors.New("Sandbox names preset " + quote(presetName) + ", but it is not in the app's preset catalog")
		}
		thread, ok := threadPresets[preset.GetThreadPreset()]
		if !ok {
			return nil, nil, errors.New("Sandbox preset " + quote(presetName) + " names an unknown ThreadPreset")
		}
		exact := &sessionpb.ExactEnvironment{Name: environment.GetName(), Uid: environment.GetUid()}
		defaults.Placement = sessionplacement.ForHarness(thread.GetHarness(), exact)
		defaults.Model = thread.GetModel()
		defaults.Cwd = thread.GetCwd()
		defaults.ReasoningEffort = thread.GetReasoningEffort()
		defaults.Instructions = thread.GetInstructions()
		script := thread.GetSetupScript()
		setupScript = &script
	}
	if setupWasSet {
		setupScript = requestedSetup
	}
	return defaults, setupScript, nil
}

func replaceSessionID(value, sessionID string) string {
	return strings.ReplaceAll(value, "{session_id}", sessionID)
}

func quote(value string) string {
	return "'" + strings.ReplaceAll(value, "'", "\\'") + "'"
}
