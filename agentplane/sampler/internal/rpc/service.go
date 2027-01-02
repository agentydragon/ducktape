package rpc

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"strings"
	"time"

	"github.com/agentydragon/ducktape/agentplane/canonicaluuid"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/residentruntime"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/sessionconfig"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/sessionstore"

	harnesshostpb "github.com/agentydragon/ducktape/agentplane/harness_host/harnesshostpb"
	"github.com/agentydragon/ducktape/agentplane/identity/auth"
	"github.com/agentydragon/ducktape/agentplane/postgres/wakeups"
	commandpb "github.com/agentydragon/ducktape/agentplane/proto/command"
	eventlogpb "github.com/agentydragon/ducktape/agentplane/proto/event_log"
	sessionpb "github.com/agentydragon/ducktape/agentplane/proto/session"
	"github.com/agentydragon/ducktape/agentplane/proto/sessionplacement"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/providerrequest"
	samplersettings "github.com/agentydragon/ducktape/agentplane/sampler/internal/settings"
	"github.com/agentydragon/ducktape/agentplane/sampler/protocol"
	"github.com/agentydragon/ducktape/agentplane/sampler/providers/responses"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// Sampler holds the dependencies shared by HarnessHost and SamplerAdmin.
type Sampler struct {
	Store    *sessionstore.Store
	Runtime  *residentruntime.Runtime
	Settings samplersettings.Settings
	Wakeups  *wakeups.Hub
}

// admitted returns the exact service SPIFFE ID used as the Session owner key.
func (s *Sampler) admitted(ctx context.Context, method string) (context.Context, context.CancelFunc, string, error) {
	return admitted(ctx, s.Settings.RPCTimeout(), s.Settings.ServiceCallersFor(method))
}

func admitted(ctx context.Context, timeout time.Duration, serviceCallers []string) (context.Context, context.CancelFunc, string, error) {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	rule, err := auth.Services(serviceCallers)
	if err != nil {
		return ctx, cancel, "", samplerError(ctx, err)
	}
	admitted, err := rule.AdmitContext(ctx, 0)
	if err != nil {
		if status.Code(err) == codes.Unknown {
			err = samplerError(ctx, err)
		}
		return ctx, cancel, "", err
	}
	proof, err := auth.Admitted(admitted)
	if err != nil {
		return ctx, cancel, "", err
	}
	switch caller := proof.(type) {
	case auth.ServiceAdmission:
		return admitted, cancel, caller.Caller.SPIFFEID, nil
	default:
		return admitted, cancel, "", status.Error(codes.PermissionDenied, "session access refused")
	}
}

var (
	errModelUnavailable       = errors.New("selected model is no longer configured")
	errModelChangeUnavailable = errors.New("cannot change model because the current model configuration is no longer available")
	errModelIncompatible      = errors.New("cannot change to this model because its conversation format is incompatible with the current model")
	errModelChangeUnsettled   = errors.New("cannot change model while the conversation has unfinished work")
	errTargetModelUnavailable = errors.New("requested model or reasoning effort is not available")
	errEffortUnsupported      = errors.New("unsupported reasoning effort")
	errEffortFixed            = errors.New("model route has fixed reasoning effort")
	errCompactionUnavailable  = errors.New("model route has no manual compaction")
)

func samplerError(ctx context.Context, err error) error {
	if err == nil {
		return nil
	}
	switch {
	case errors.Is(err, sessionstore.ErrForbidden):
		return status.Error(codes.PermissionDenied, "session access refused")
	case errors.Is(err, sessionstore.ErrConflict):
		return status.Error(codes.AlreadyExists, "identifier already has another payload")
	case errors.Is(err, protocol.ErrMissing):
		return status.Error(codes.NotFound, "session or command not found")
	case errors.Is(err, sessionstore.ErrSessionBlocked):
		return status.Error(codes.FailedPrecondition, "session is blocked. Check the session status and history for recovery details")
	case errors.Is(err, sessionstore.ErrInterruptTurnInactive):
		return status.Error(codes.FailedPrecondition, "cannot interrupt because the requested turn is no longer active")
	case errors.Is(err, sessionstore.ErrInterruptOwnerMissing):
		return status.Error(codes.FailedPrecondition, "cannot interrupt because the requested turn has no sampler worker")
	case errors.Is(err, errModelUnavailable):
		return status.Error(codes.FailedPrecondition, "selected model is no longer configured; the conversation cannot continue with this model")
	case errors.Is(err, errModelChangeUnavailable):
		return status.Error(codes.FailedPrecondition, "cannot change model: the current model configuration is no longer available for compatibility checking")
	case errors.Is(err, errModelIncompatible):
		return status.Error(codes.FailedPrecondition, "cannot change model: the current sampler policy does not allow this model switch")
	case errors.Is(err, errModelChangeUnsettled):
		return status.Error(codes.FailedPrecondition, "cannot change model while the conversation has unfinished work")
	case errors.Is(err, errTargetModelUnavailable):
		return status.Error(codes.InvalidArgument, "requested model or reasoning effort is not available")
	case errors.Is(err, errEffortUnsupported):
		return status.Error(codes.InvalidArgument, "reasoning effort is not supported by the selected model")
	case errors.Is(err, errEffortFixed):
		return status.Error(codes.FailedPrecondition, "reasoning effort is fixed for the selected model during a session")
	case errors.Is(err, errCompactionUnavailable):
		return status.Error(codes.FailedPrecondition, "manual compaction is not available for the selected model")
	case errors.Is(err, protocol.ErrPrecondition):
		return status.Error(codes.FailedPrecondition, "session cannot apply this operation")
	case errors.Is(err, protocol.ErrInvalid):
		return status.Error(codes.InvalidArgument, "invalid sampler request")
	case ctx.Err() != nil:
		return status.FromContextError(ctx.Err()).Err()
	case errors.Is(err, context.DeadlineExceeded):
		return status.Error(codes.DeadlineExceeded, "sampler operation timed out")
	case errors.Is(err, context.Canceled):
		return status.Error(codes.Canceled, "sampler operation canceled")
	default:
		slog.Error("Sampler backend request failed", "error_type", fmt.Sprintf("%T", err))
		return status.Error(codes.Unavailable, "sampler backend unavailable")
	}
}

func (s *HarnessHost) CreateSession(ctx context.Context, request *harnesshostpb.CreateSessionRequest) (*harnesshostpb.CreateSessionResponse, error) {
	ctx, cancel, principal, err := s.admitted(ctx, harnesshostpb.HarnessHost_CreateSession_FullMethodName)
	defer cancel()
	if err != nil {
		return nil, err
	}
	spec := request.GetSpec()
	if !canonicaluuid.Valid(request.GetSessionId()) ||
		len(spec.GetInstructions()) > 1024*1024 || len(spec.GetCwd()) > 4096 || len(request.GetSetupScript()) > 65536 {
		return nil, status.Error(codes.InvalidArgument, "invalid sampler request")
	}
	configuration, err := s.sessionConfiguration(request)
	if err != nil {
		return nil, err
	}
	if configuration.GetExecutor() != nil && !strings.HasPrefix(spec.GetCwd(), "/") {
		return nil, status.Error(codes.InvalidArgument, "cwd must be absolute for a Sampler Session with an Environment")
	}
	modelConfig, modelConfigured := s.Settings.GetModels()[spec.GetModel()]
	if !modelConfigured {
		return nil, status.Error(codes.InvalidArgument, "model is not configured for the central sampler")
	}
	if !slices.Contains(modelConfig.GetReasoningEfforts(), spec.GetReasoningEffort()) {
		return nil, samplerError(ctx, errEffortUnsupported)
	}
	session, err := s.Store.CreateSession(ctx, configuration, principal, samplersettings.API(modelConfig), s.Settings.PlatformInstructions)
	if err != nil {
		return nil, samplerError(ctx, err)
	}
	if session.SetupState == sessionpb.SetupState_SETUP_STATE_RUNNING {
		s.Runtime.Wake(session.ID)
	}
	description, err := sessionstore.Describe(session)
	if err != nil {
		return nil, samplerError(ctx, err)
	}
	return &harnesshostpb.CreateSessionResponse{Attached: description.GetAttached()}, nil
}

func (s *HarnessHost) sessionConfiguration(request *harnesshostpb.CreateSessionRequest) (*sessionconfig.Configuration, error) {
	if sessionplacement.HasNoExecutor(request.GetSpec().GetPlacement()) &&
		(request.SetupScript != nil || request.GetSpec().GetCwd() != "") {
		return nil, status.Error(codes.InvalidArgument, "a Sampler Session without an Environment cannot set setup_script or cwd")
	}
	configuration, err := sessionstore.NewConfiguration(request)
	if err != nil {
		return nil, status.Error(codes.InvalidArgument, "invalid central_sampler_v1 placement")
	}
	return configuration, nil
}

func (s *Sampler) command(ctx context.Context, method, sessionID string, command *commandpb.Command) (*eventlogpb.EventEntry, error) {
	ctx, cancel, principal, err := s.admitted(ctx, method)
	defer cancel()
	if err != nil {
		return nil, err
	}
	if command.GetCommandId() == "" || len(command.GetCommandId()) > 128 {
		return nil, status.Error(codes.InvalidArgument, "invalid sampler request")
	}
	if input := command.GetSubmitInput(); input != nil && (input.GetText() == "" || len(input.GetText()) > 1024*1024) {
		return nil, status.Error(codes.InvalidArgument, "invalid sampler request")
	}
	validate := func(state sessionstore.AdmissionState) error {
		session := state.Session
		if model := command.GetChangeModel(); model != nil {
			return s.validateModelChange(state, model.GetModel())
		}
		currentConfig, currentConfigured := s.Settings.GetModels()[session.Model]
		if !currentConfigured {
			return errModelUnavailable
		}
		if effort := command.GetChangeReasoningEffort(); effort != nil {
			if !slices.Contains(currentConfig.GetReasoningEfforts(), effort.GetEffort()) {
				return errEffortUnsupported
			}
			native, err := providerrequest.For(samplersettings.API(currentConfig))
			if err != nil {
				return err
			}
			if !native.EffortChangeable(currentConfig) {
				return errEffortFixed
			}
		}
		if command.GetCompact() != nil && !providerrequest.SupportsCompaction(currentConfig) {
			return errCompactionUnavailable
		}
		return nil
	}
	entry, err := s.Store.Admit(ctx, sessionID, command, principal, validate)
	if err != nil {
		return nil, samplerError(ctx, err)
	}
	s.Runtime.Wake(sessionID)
	return entry, nil
}

func (s *Sampler) validateModelChange(state sessionstore.AdmissionState, targetID string) error {
	target, ok := s.Settings.GetModels()[targetID]
	if !ok || !slices.Contains(target.GetReasoningEfforts(), state.Session.Effort) {
		return errTargetModelUnavailable
	}
	currentID := state.Session.Model
	current, currentConfigured := s.Settings.GetModels()[currentID]
	conversation := state.Conversation
	targetAPI := samplersettings.API(target)
	if targetAPI != conversation.API {
		return errModelIncompatible
	}
	if currentConfigured && providerrequest.Compatible(current, target, false) {
		return nil
	}
	refusal := errModelIncompatible
	if !currentConfigured {
		refusal = errModelChangeUnavailable
	}
	connection := s.Settings.GetConnections()[target.GetConnection()]
	// ChatGPT subscription Lite routes also have an established continuation policy for
	// older catalogs and removed routes whose provider request history identifies the account.
	subscription := samplersettings.Dialect(target) == responses.DialectLite &&
		samplersettings.AuthType(connection.GetAuth()) == samplersettings.AuthTypeAgentplaneIngress && isChatGPTResponsesRoute(target.GetProviderModel()) &&
		(!currentConfigured || isChatGPTResponsesRoute(current.GetProviderModel()))
	members := s.Settings.ContextCompatibleRoutes(targetID)
	// A removed route has no catalog ID, so only its recorded requests (checked below) can tie it
	// to the target's group.
	grouped := len(members) > 0 && (!currentConfigured || slices.Contains(members, currentID))
	if (!grouped && !subscription) || (currentConfigured && !providerrequest.Compatible(current, target, true)) {
		return refusal
	}
	// A change behind a running command or queued commands waits in the queue: steering applies it at the
	// running input turn's next settled step boundary, NextCommand once the commands ahead finish. Both
	// check for unfinished work when it applies.
	deferred := currentConfigured && (state.Session.ActiveCommand != nil || state.HasQueuedCommands)
	if !deferred {
		if err := checkModelChangeSettled(state); err != nil {
			return err
		}
	}
	// Check all distinct recorded request contracts. A shared ingress alone does not
	// establish which upstream account and wire produced the retained items.
	routes, err := state.ProviderRoutes()
	if err != nil {
		return err
	}
	if !currentConfigured && len(routes) == 0 {
		return refusal
	}
	// Stored requests identify the provider model and connection. Catalog group members
	// are route IDs, which can differ from the provider model sent on the wire.
	groupModels := make(map[string]bool)
	if grouped {
		for _, id := range members {
			member := s.Settings.GetModels()[id]
			if providerrequest.Compatible(member, target, true) {
				groupModels[member.GetProviderModel()] = true
			}
		}
	}
	next := sessionstore.ProviderRequestIntent(sessionstore.PendingIntentSampling, connection, target).ProviderRequest
	for _, prior := range routes {
		knownModel := groupModels[prior.ProviderModel] || (subscription && isChatGPTResponsesRoute(prior.ProviderModel))
		if !knownModel || prior.API != next.API || prior.Connection != next.Connection || prior.URL != next.URL ||
			!sessionstore.ProviderRequestProjectionMatches(target, &prior) {
			return refusal
		}
	}
	if deferred {
		// Until the change applies, the Session can still sample on its interim models.
		for _, id := range state.InterimModels {
			interim, ok := s.Settings.GetModels()[id]
			knownModel := ok && (groupModels[interim.GetProviderModel()] || (subscription && isChatGPTResponsesRoute(interim.GetProviderModel())))
			if !knownModel || !providerrequest.Compatible(interim, target, true) {
				return refusal
			}
		}
	}
	// Replay the active context unchanged. In a Responses Lite probe through CLIProxyAPI,
	// GPT-6.2 Sol recalled an exact marker from GPT-6.1 Terra's unchanged opaque compaction
	// item and answered UNKNOWN without it. The provider also handles incompatible reasoning.
	return nil
}

// checkModelChangeSettled requires an idle Session with settled work.
func checkModelChangeSettled(state sessionstore.AdmissionState) error {
	session := state.Session
	if session.ActiveTurn != nil || session.ActiveCommand != nil || state.HasQueuedCommands || state.Conversation.Pending != nil {
		return errModelChangeUnsettled
	}
	conversation, err := state.LoadConversation()
	if err != nil {
		return err
	}
	if !conversation.SettledForModelChange() {
		return errModelChangeUnsettled
	}
	return nil
}

// The model catalog's route names encode the upstream account and wire. Identify the
// ChatGPT subscription Responses routes on Agentplane ingress, including removed routes.
func isChatGPTResponsesRoute(model string) bool {
	id, ok := strings.CutPrefix(model, "chatgpt-sub/oai-responses/")
	return ok && id != "" && !strings.Contains(id, "/")
}

func (s *HarnessHost) SubmitInput(ctx context.Context, r *harnesshostpb.SubmitInputRequest) (*harnesshostpb.SubmitInputResponse, error) {
	entry, err := s.command(ctx, harnesshostpb.HarnessHost_SubmitInput_FullMethodName, r.GetSessionId(), &commandpb.Command{CommandId: r.GetCommandId(), Operation: &commandpb.Command_SubmitInput{SubmitInput: &commandpb.SubmitInput{Text: r.GetText()}}})
	return &harnesshostpb.SubmitInputResponse{Admission: entry}, err
}

func (s *HarnessHost) ChangeModel(ctx context.Context, r *harnesshostpb.ChangeModelRequest) (*harnesshostpb.ChangeModelResponse, error) {
	entry, err := s.command(ctx, harnesshostpb.HarnessHost_ChangeModel_FullMethodName, r.GetSessionId(), &commandpb.Command{CommandId: r.GetCommandId(), Operation: &commandpb.Command_ChangeModel{ChangeModel: &commandpb.ChangeModel{Model: r.GetModel()}}})
	return &harnesshostpb.ChangeModelResponse{Admission: entry}, err
}

func (s *HarnessHost) ChangeReasoningEffort(ctx context.Context, r *harnesshostpb.ChangeReasoningEffortRequest) (*harnesshostpb.ChangeReasoningEffortResponse, error) {
	entry, err := s.command(ctx, harnesshostpb.HarnessHost_ChangeReasoningEffort_FullMethodName, r.GetSessionId(), &commandpb.Command{CommandId: r.GetCommandId(), Operation: &commandpb.Command_ChangeReasoningEffort{ChangeReasoningEffort: &commandpb.ChangeReasoningEffort{Effort: r.GetEffort()}}})
	return &harnesshostpb.ChangeReasoningEffortResponse{Admission: entry}, err
}

func (s *HarnessHost) InterruptTurn(ctx context.Context, r *harnesshostpb.InterruptTurnRequest) (*harnesshostpb.InterruptTurnResponse, error) {
	entry, err := s.command(ctx, harnesshostpb.HarnessHost_InterruptTurn_FullMethodName, r.GetSessionId(), &commandpb.Command{CommandId: r.GetCommandId(), Operation: &commandpb.Command_InterruptTurn{InterruptTurn: &commandpb.InterruptTurn{TurnId: r.GetTurnId()}}})
	return &harnesshostpb.InterruptTurnResponse{Admission: entry}, err
}
