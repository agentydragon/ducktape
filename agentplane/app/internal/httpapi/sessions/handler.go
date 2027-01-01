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
	"go.opentelemetry.io/otel"
	"go.opentelemetry.io/otel/metric"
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

// IdentityReader resolves an Identity name to its current incarnation.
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

// CLEANUP(added 2027-01-01): Remove this counter with the legacy request fields once
// the staged cutover has met the quiet-window gate.
const legacyCreateRequestsMetric = "agentplane_app_create_session_legacy_requests_total"

// Handler implements the Session browser operation.
type Handler struct {
	environmentPresets   map[string]*publicconfig.EnvironmentPreset
	sessionPresets       map[string]*publicconfig.SessionPreset
	environments         EnvironmentReader
	identities           IdentityReader
	dispatcher           Dispatcher
	metadata             SessionMetadataOpener
	legacyCreateRequests metric.Int64Counter
}

func NewHandler(dependencies Dependencies) *Handler {
	legacy, err := otel.Meter("agentplane/app").Int64Counter(legacyCreateRequestsMetric,
		metric.WithDescription("Decoded App CreateSession requests carrying spec or setup_script, including rejected requests."))
	if err != nil {
		panic(err)
	}
	// Publish zero on an idle replica so the cutover can distinguish quiet from missing data.
	legacy.Add(context.Background(), 0)
	return &Handler{
		environmentPresets: dependencies.EnvironmentPresets, sessionPresets: dependencies.SessionPresets,
		environments: dependencies.Environments, identities: dependencies.Identities, dispatcher: dependencies.Dispatcher,
		metadata: dependencies.SessionMetadataOpener, legacyCreateRequests: legacy,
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
	if request.GetSpec() != nil || request.GetSetupScript() != nil {
		h.legacyCreateRequests.Add(ctx, 1)
	}
	ctx, span := observability.Start(ctx, "agentplane.session.create")
	defer func() { observability.End(span, routeErr) }()
	id, err := validateSessionID(request.GetSessionId())
	if err != nil {
		return nil, err
	}
	if request.GetEnvironmentUid() == "" {
		return nil, status.Error(codes.InvalidArgument, "environment_uid is required")
	}
	overrides, err := readSessionOverrides(request)
	if err != nil {
		return nil, status.Error(codes.InvalidArgument, err.Error())
	}
	read, err := h.environments.GetEnvironment(ctx, &environmentpb.GetEnvironmentRequest{EnvironmentUid: request.GetEnvironmentUid()})
	if err != nil {
		return nil, sessionRPCError(err, "Environment service could not look up the Environment")
	}
	environment := read.GetEnvironment()
	if !reference.IsValidEnvironmentName(environment.GetName()) || environment.GetUid() != request.GetEnvironmentUid() {
		return nil, status.Error(codes.NotFound, "Environment not found")
	}
	if request.GetIdentityUid() == "" || request.GetIdentityUid() != environment.GetIdentityUid() {
		return nil, status.Error(codes.FailedPrecondition, "the selected Identity is not the Identity the Environment runs as")
	}
	// Confirm the recorded binding against PolicyService before creating Session metadata.
	identity, err := h.identities.GetIdentity(ctx, &policypb.GetIdentityRequest{Uid: environment.GetIdentityUid()})
	if err != nil {
		if status.Code(err) == codes.NotFound {
			// The UID names no live Identity: the recorded binding is stale.
			return nil, status.Error(codes.FailedPrecondition, "the Environment's bound Identity incarnation is unavailable")
		}
		return nil, sessionRPCError(err, "Policy service could not look up the Identity")
	}
	bound := identity.GetIdentity().GetIdentity()
	if bound.GetName() == "" || bound.GetUid() != environment.GetIdentityUid() {
		return nil, status.Error(codes.FailedPrecondition, "the Environment's bound Identity incarnation is unavailable")
	}
	defaults, setupScript, err := sessionDefaults(h.environmentPresets, h.sessionPresets, environment, overrides.setupWasSet, overrides.setupScript)
	if err != nil {
		return nil, status.Error(codes.FailedPrecondition, err.Error())
	}
	spec, err := overrides.apply(defaults)
	if err != nil {
		return nil, status.Error(codes.InvalidArgument, err.Error())
	}
	if setupScript != nil && utf8.RuneCountInString(*setupScript) > MaxSetupScriptCharacters {
		return nil, status.Error(codes.InvalidArgument, "setup script exceeds maximum length")
	}
	if !matchesEnvironment(environment.GetUid(), spec.GetPlacement()) {
		return nil, status.Error(codes.InvalidArgument, "Session placement does not match requested Environment")
	}
	spec.Cwd = replaceSessionID(spec.GetCwd(), id.String())
	if err := h.metadata.OpenSessionMetadata(ctx, id); err != nil {
		slog.ErrorContext(ctx, "create Session metadata", "session_id", id, "error", err)
		return nil, status.Error(codes.Unavailable, "Session metadata is unavailable")
	}
	opening := &dispatcherpb.CreateSessionRequest{
		SessionId: id.String(), Spec: spec, SetupScript: setupScript,
		IdentityUid: new(bound.GetUid()),
	}
	dispatchCtx, dispatchSpan := observability.Start(ctx, "agentplane.dispatcher.create_session")
	response, err := h.dispatcher.CreateSession(dispatchCtx, opening)
	observability.End(dispatchSpan, err)
	if err != nil {
		return nil, sessionRPCError(err, "Session Dispatcher could not confirm Session creation; check this attempt before retrying")
	}
	session := response.GetSession()
	if session.GetSessionId() != id.String() || !matchesEnvironment(environment.GetUid(), session.GetPlacement()) {
		slog.ErrorContext(ctx, "Dispatcher session response did not confirm requested identity", "session_id", id)
		return nil, status.Errorf(codes.Unknown, "Dispatcher result for session %s was not confirmed; reconcile this identity", id)
	}
	return &apppb.CreateSessionResponse{Session: session}, nil
}

func matchesEnvironment(uid string, placement *sessionpb.SessionPlacement) bool {
	return uid != "" && sessionplacement.TargetUID(placement) == uid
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

func sessionDefaults(environmentPresets map[string]*publicconfig.EnvironmentPreset, sessionPresets map[string]*publicconfig.SessionPreset, environment *environmentpb.EnvironmentDescriptor, setupWasSet bool, requestedSetup *string) (*sessionpb.SessionSpec, *string, error) {
	defaults := &sessionpb.SessionSpec{}
	var setupScript *string
	if presetName := environment.GetConfiguration().GetPreset(); presetName != "" {
		preset, ok := environmentPresets[presetName]
		if !ok {
			return nil, nil, errors.New("Environment names preset " + quote(presetName) + ", but it is not in the app's preset catalog")
		}
		sessionPreset, ok := sessionPresets[preset.GetSessionPreset()]
		if !ok {
			return nil, nil, errors.New("Environment preset " + quote(presetName) + " names an unknown SessionPreset")
		}
		defaults.Placement = sessionplacement.ForHarness(sessionPreset.GetHarness(), environment.GetUid())
		defaults.Model = sessionPreset.GetModel()
		defaults.Cwd = sessionPreset.GetCwd()
		defaults.ReasoningEffort = sessionPreset.GetReasoningEffort()
		defaults.Instructions = sessionPreset.GetInstructions()
		script := sessionPreset.GetSetupScript()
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
