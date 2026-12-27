package dispatcher

import (
	"context"
	"database/sql"
	"encoding/base64"
	"errors"
	"slices"
	"strings"
	"time"

	"google.golang.org/protobuf/proto"

	"github.com/agentydragon/ducktape/agentplane/canonicaluuid"
	"github.com/agentydragon/ducktape/agentplane/grpc/rpcerror"
	"github.com/agentydragon/ducktape/agentplane/policy/client/sessionaccess"

	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/api/environmentpb"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/client/access"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/client/observedstate"
	dispatcherpb "github.com/agentydragon/ducktape/agentplane/controlplane/session_dispatcher/api/session_dispatcherpb"
	"github.com/agentydragon/ducktape/agentplane/controlplane/session_dispatcher/dispatcherconfig"
	"github.com/agentydragon/ducktape/agentplane/controlplane/session_dispatcher/internal/placement"
	"github.com/agentydragon/ducktape/agentplane/controlplane/session_dispatcher/internal/store"
	"github.com/agentydragon/ducktape/agentplane/identity/auth"
	"github.com/agentydragon/ducktape/agentplane/observability"
	"github.com/agentydragon/ducktape/agentplane/policy/client/inboxaccess"
	"github.com/agentydragon/ducktape/agentplane/policy/client/reader"
	"github.com/agentydragon/ducktape/agentplane/postgres/wakeups"
	commandpb "github.com/agentydragon/ducktape/agentplane/proto/command"
	eventlogpb "github.com/agentydragon/ducktape/agentplane/proto/event_log"
	identitypb "github.com/agentydragon/ducktape/agentplane/proto/identity"
	"github.com/agentydragon/ducktape/agentplane/proto/sessionplacement"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/trace"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/sets"
)

// EnvironmentSnapshotReader is the shared, UID-fenced live Sandbox view supplied by the
// unified process. A missing Sandbox is distinct from a suspended one.
type EnvironmentSnapshotReader interface {
	GetEnvironmentSnapshot(context.Context, string) (EnvironmentSnapshot, bool, error)
}

// EnvironmentUIDReader supplies the authoritative name for UID-only placement.
// Keep the watch-backed, name-keyed catalog for existing consumers.
type EnvironmentUIDReader interface {
	GetEnvironmentByUID(context.Context, string) (EnvironmentSnapshot, bool, error)
}

// ExecutionIdentityReader resolves the exact Identity the live Sandbox names. Its UID is live
// delivery/write authority; retained reads use the UID recorded in the Session.
type ExecutionIdentityReader interface {
	GetExecutionIdentity(context.Context, EnvironmentSnapshot) (*identitypb.Identity, bool, error)
}

// EnvironmentReader reads the exact live Environment selected by a native CreateSession placement
// from EnvironmentService, uncached. Identity grants are evaluated against its current
// configuration after Dispatcher has taken the shared Sandbox admission lock.
type EnvironmentReader interface {
	GetEnvironment(context.Context, EnvironmentSnapshot) (*environmentpb.EnvironmentDescriptor, bool, error)
}

// stopRequested reports whether the Environment is being deleted or an operator asked it to stop,
// either of which refuses a new Session.
func stopRequested(environment *environmentpb.EnvironmentDescriptor) bool {
	state := environment.GetObservedState()
	return state.GetDeletionRequestedAt() != nil || !environment.GetConfiguration().GetRunning() ||
		state.GetSuspendedBy() == string(observedstate.SuspendedByRequested)
}

type EnvironmentSnapshot struct {
	// PlacementGeneration is set by the delivery worker for its leased Session.
	PlacementGeneration  int64
	Name, Namespace, UID string
	// Blocker is the current dispatch reason, empty only when the Runtime is Ready.
	Blocker        string
	WakeOnSend     bool
	WakeGeneration int64
	ManualStop     bool
	Incarnation    string
	Deleting       bool
	ReadyDetail    string
}

// SessionCommandDelivery delivers durable Session commands to the Runtime proxy or central sampler.
type SessionCommandDelivery interface {
	Deliver(context.Context, EnvironmentSnapshot, string, *commandpb.Command) (*eventlogpb.EventEntry, error)
}

type Service struct {
	dispatcherpb.UnimplementedSessionDispatcherServiceServer
	Store              *store.Store
	Host               *HarnessHostClient
	History            NativeHistory
	DispatcherServices sets.Set[string]
	Environments       EnvironmentSnapshotReader
	EnvironmentRules   *reader.Index[access.Rule]
	SessionRules       *reader.Index[sessionaccess.Rule]
	PolicyReady        func() error
	Hub                *wakeups.Hub
	WatchLease         time.Duration
	CentralTarget      *dispatcherconfig.CentralSampler
	// MailboxLimits bound direct messages appended through AppendMailboxMessage.
	MailboxLimits store.MailboxLimits
	// SendRules are the `session_inbox_access` rules an Identity sender needs for another Identity's Session.
	SendRules *reader.Index[inboxaccess.Rule]
	// MailboxNoticeDebounce is the window the notice worker applies, which WatchMailboxStatus reports against.
	MailboxNoticeDebounce store.NoticeDebounce
	// Claims claims the Identity of every open Session at PolicyService; nil when `identity_claims` is disabled,
	// in which case no claim call is made.
	Claims *SessionClaims
	// SubscriptionLimits is nil until providers can serve Dispatcher-owned watches.
	SubscriptionLimits *dispatcherconfig.SubscriptionLimits
}

// NewIsolatedServiceForTest runs a Dispatcher fixture without an Environment schema.
func NewIsolatedServiceForTest(db *sql.DB, queueCap int) *Service {
	return &Service{Store: store.NewIsolatedStoreForTest(db, queueCap)}
}

// NewDeliveryWorker shares this Service's Store and opens a notification listener.
// Run closes that listener after joining the worker's goroutines. Injected Hubs
// remain owned by their caller.
func (s *Service) NewDeliveryWorker(ctx context.Context, databaseURL string) (*DeliveryWorker, error) {
	hub, err := wakeups.Listen(ctx, databaseURL, store.NotifyChannel)
	if err != nil {
		return nil, err
	}
	return &DeliveryWorker{Store: s.Store, Hub: hub, ownsHub: true, Ready: make(chan struct{})}, nil
}

// maxFilterCommands bounds DispatchFilter.command_ids, the size of a Session's queue.
const maxFilterCommands = 1000

// Methods applies the caller's explicit authorization rule to every SessionDispatcher RPC. Handlers
// serve an IdentityAdmission as an IdentityCaller, so the rule may admit Identity callers.
func Methods(rule auth.Rule) auth.Methods {
	return auth.Methods{
		dispatcherpb.SessionDispatcherService_CreateSubscription_FullMethodName:    rule,
		dispatcherpb.SessionDispatcherService_GetSubscription_FullMethodName:       rule,
		dispatcherpb.SessionDispatcherService_ListSubscriptions_FullMethodName:     rule,
		dispatcherpb.SessionDispatcherService_RenewSubscription_FullMethodName:     rule,
		dispatcherpb.SessionDispatcherService_CancelSubscription_FullMethodName:    rule,
		dispatcherpb.SessionDispatcherService_WatchSubscriptions_FullMethodName:    rule,
		dispatcherpb.SessionDispatcherService_SubmitInput_FullMethodName:           rule,
		dispatcherpb.SessionDispatcherService_ChangeModel_FullMethodName:           rule,
		dispatcherpb.SessionDispatcherService_ChangeReasoningEffort_FullMethodName: rule,
		dispatcherpb.SessionDispatcherService_InterruptTurn_FullMethodName:         rule,
		dispatcherpb.SessionDispatcherService_AttachSession_FullMethodName:         rule,
		dispatcherpb.SessionDispatcherService_CreateSession_FullMethodName:         rule,
		dispatcherpb.SessionDispatcherService_GetSession_FullMethodName:            rule,
		dispatcherpb.SessionDispatcherService_ListSessions_FullMethodName:          rule,
		dispatcherpb.SessionDispatcherService_WatchSessions_FullMethodName:         rule,
		dispatcherpb.SessionDispatcherService_GetDispatch_FullMethodName:           rule,
		dispatcherpb.SessionDispatcherService_WatchDispatches_FullMethodName:       rule,
		dispatcherpb.SessionDispatcherService_ListDispatches_FullMethodName:        rule,
		dispatcherpb.SessionDispatcherService_BatchGetDispatches_FullMethodName:    rule,
		dispatcherpb.SessionDispatcherService_ListSessionDispatches_FullMethodName: rule,
		dispatcherpb.SessionDispatcherService_CancelInput_FullMethodName:           rule,
		dispatcherpb.SessionDispatcherService_CancelDispatch_FullMethodName:        rule,
		dispatcherpb.SessionDispatcherService_ReadMailbox_FullMethodName:           rule,
		dispatcherpb.SessionDispatcherService_FollowMailbox_FullMethodName:         rule,
		dispatcherpb.SessionDispatcherService_AcknowledgeMailbox_FullMethodName:    rule,
		dispatcherpb.SessionDispatcherService_WatchMailboxStatus_FullMethodName:    rule,
		dispatcherpb.SessionDispatcherService_GetMailboxStatus_FullMethodName:      rule,
		dispatcherpb.SessionDispatcherService_GetMailboxMessage_FullMethodName:     rule,
		dispatcherpb.SessionDispatcherService_AppendMailboxEvent_FullMethodName:    rule,
		dispatcherpb.SessionDispatcherService_AppendMailboxMessage_FullMethodName:  rule,
	}
}

func identityKey(id *identitypb.Identity) reader.Identity {
	return reader.Identity{Name: id.GetName(), UID: id.GetUid()}
}

// sessionCaller augments the row filter for this operation only. The caller
// on the receipt stays the authenticated Identity. Mailboxes have their own rules.
func (s *Service) sessionCaller(ctx context.Context, permission sessionaccess.Permission) (store.Caller, error) {
	caller, err := s.caller(ctx)
	c, ok := caller.(store.IdentityCaller)
	if err != nil || !ok || s.SessionRules == nil || s.PolicyReady == nil || s.PolicyReady() != nil {
		return caller, err
	}
	self := identityKey(c.Identity)
	scope := sessionaccess.Resolve(s.SessionRules, self)
	for target := range scope {
		if target != self && scope.Allows(target, permission) {
			c.AdditionalOwners = append(c.AdditionalOwners, &identitypb.Identity{Name: target.Name, Uid: target.UID})
		}
	}
	// Resume token digests must be stable across map iteration orders.
	slices.SortFunc(c.AdditionalOwners, func(a, b *identitypb.Identity) int {
		if n := strings.Compare(a.Name, b.Name); n != 0 {
			return n
		}
		return strings.Compare(a.Uid, b.Uid)
	})
	return c, nil
}

func (s *Service) readCaller(ctx context.Context) (store.Caller, error) {
	return s.sessionCaller(ctx, sessionaccess.Read)
}

func (s *Service) controlCaller(ctx context.Context) (store.Caller, error) {
	return s.sessionCaller(ctx, sessionaccess.Control)
}

func (s *Service) caller(ctx context.Context) (store.Caller, error) {
	admitted, err := auth.Admitted(ctx)
	if err != nil {
		return nil, err
	}
	switch identity := admitted.(type) {
	case auth.ServiceAdmission:
		if !s.DispatcherServices.Has(identity.Caller.SPIFFEID) {
			return nil, status.Error(codes.PermissionDenied, "service is not a Dispatcher caller")
		}
		return store.ServiceCaller{SPIFFEID: identity.Caller.SPIFFEID}, nil
	case auth.DelegatedServiceIdentityAdmission:
		caller := store.IdentityCaller{Identity: &identitypb.Identity{Name: identity.EffectiveCaller.Name, Uid: identity.EffectiveCaller.UID}, Proof: store.IdentityServiceDelegation{ActorSPIFFEID: identity.Actor.SPIFFEID, Action: store.ActionCorrelation{RequestID: identity.Provenance.GetAction().GetRequestId(), ExecutionID: identity.Provenance.GetAction().GetExecutionId()}}}
		if err := store.ValidateCaller(caller); err != nil {
			return nil, status.Error(codes.Unauthenticated, "delegated service attribution is incomplete")
		}
		return caller, nil
	case auth.IdentityAdmission:
		return identityCaller(identity.Caller)
	}
	return nil, status.Error(codes.Unauthenticated, "call not admitted")
}

func identityCaller(principal auth.IdentityPrincipal) (store.IdentityCaller, error) {
	if principal.Identity.Name == "" || principal.Identity.UID == "" || (principal.PodName == "") != (principal.PodUID == "") {
		return store.IdentityCaller{}, status.Error(codes.Unauthenticated, "Identity caller is incomplete")
	}
	proof := store.IdentitySVID{}
	if principal.PodName != "" {
		proof.Pod = &store.PodIdentity{Name: principal.PodName, UID: principal.PodUID}
	}
	return store.IdentityCaller{Identity: &identitypb.Identity{Name: principal.Identity.Name, Uid: principal.Identity.UID}, Proof: proof}, nil
}

func (s *Service) executionIdentity(ctx context.Context, environment EnvironmentSnapshot) (*identitypb.Identity, bool, error) {
	reader, ok := s.Environments.(ExecutionIdentityReader)
	if !ok {
		return nil, false, errors.New("Sandbox execution Identity reader unavailable")
	}
	return reader.GetExecutionIdentity(ctx, environment)
}

func (s *Service) authorizeIdentityPlacement(
	ctx context.Context,
	caller store.IdentityCaller,
	snapshot EnvironmentSnapshot,
) (*identitypb.Identity, error) {
	if s.EnvironmentRules == nil || s.PolicyReady == nil {
		return nil, status.Error(codes.Unavailable, "environment policy is unavailable")
	}
	if err := s.PolicyReady(); err != nil {
		return nil, rpcerror.Fail(ctx, codes.Unavailable, "environment policy is unavailable", err)
	}
	environmentReader, ok := s.Environments.(EnvironmentReader)
	if !ok {
		return nil, status.Error(codes.Unavailable, "sandbox environment reader unavailable")
	}
	environment, found, err := environmentReader.GetEnvironment(ctx, snapshot)
	if err != nil {
		return nil, rpcerror.Fail(ctx, codes.Unavailable, "sandbox environment unavailable", err)
	}
	if !found || environment.GetName() != snapshot.Name || environment.GetUid() != snapshot.UID {
		return nil, status.Error(codes.NotFound, "sandbox not found")
	}
	identity, identityFound, err := s.executionIdentity(ctx, snapshot)
	if err != nil {
		return nil, rpcerror.Fail(ctx, codes.Unavailable, "sandbox execution identity unavailable", err)
	}
	if !identityFound || identity == nil || identity.GetName() == "" || identity.GetUid() == "" ||
		environment.GetIdentityName() != identity.GetName() || environment.GetIdentityUid() != identity.GetUid() {
		return nil, status.Error(codes.NotFound, "sandbox not found")
	}
	policyCaller := identityKey(caller.Identity)
	executionIdentity := identityKey(identity)
	bound := access.Environment{Name: environment.GetName(), UID: types.UID(environment.GetUid()), Identity: &executionIdentity}
	if access.Evaluate(s.EnvironmentRules, policyCaller, "bind_session", bound) == access.Denied ||
		!sessionaccess.Resolve(s.SessionRules, policyCaller).Allows(executionIdentity, sessionaccess.Create) {
		if store.SameIdentity(identity, caller.Identity) {
			return nil, status.Error(codes.PermissionDenied, "caller may not bind a Session to this sandbox")
		}
		return nil, status.Error(codes.NotFound, "sandbox not found")
	}
	if stopRequested(environment) {
		return nil, status.Error(codes.FailedPrecondition, "sandbox cannot accept a new Session")
	}
	return identity, nil
}

func (s *Service) checkIdentityPlacement(
	ctx context.Context,
	caller store.IdentityCaller,
	environment EnvironmentSnapshot,
	execution *identitypb.Identity,
) error {
	identity, err := s.authorizeIdentityPlacement(ctx, caller, environment)
	if err != nil {
		return err
	}
	if !store.SameIdentity(identity, execution) {
		return status.Error(codes.FailedPrecondition, "sandbox execution identity changed")
	}
	return nil
}

// requireLiveExecution checks the recorded target before applying scoped backend trust or proving
// that an Identity caller still matches its current and retained execution Identity.
func (s *Service) requireLiveExecution(ctx context.Context, session *store.Session, environment EnvironmentSnapshot, caller store.Caller) error {
	if session == nil || session.EnvironmentName != environment.Name || session.EnvironmentUID != environment.UID {
		return status.Error(codes.PermissionDenied, "Session target does not match")
	}
	switch c := caller.(type) {
	case store.ServiceCaller:
		return nil
	case store.IdentityCaller:
		return s.requireLiveIdentity(ctx, session, environment, c)
	default:
		return status.Error(codes.PermissionDenied, "caller does not own the Session")
	}
}

// requireLiveIdentity proves an Identity caller controls the Session and its Sandbox still names that
// exact Identity incarnation.
func (s *Service) requireLiveIdentity(ctx context.Context, session *store.Session, environment EnvironmentSnapshot, caller store.IdentityCaller) error {
	if !store.SameIdentity(session.ExecutionIdentity, caller.Identity) && !slices.ContainsFunc(caller.AdditionalOwners, func(owner *identitypb.Identity) bool { return store.SameIdentity(owner, session.ExecutionIdentity) }) {
		return status.Error(codes.PermissionDenied, "caller does not own the Session")
	}
	identity, found, err := s.executionIdentity(ctx, environment)
	if err != nil {
		return rpcerror.Fail(ctx, codes.Unavailable, "sandbox execution identity unavailable", err)
	}
	if !found || !store.SameIdentity(identity, session.ExecutionIdentity) {
		return status.Error(codes.FailedPrecondition, "sandbox execution identity changed")
	}
	return nil
}

func apiError(err error) error {
	switch {
	case err == nil:
		return nil
	case errors.Is(err, store.ErrCommandConflict):
		return status.Error(codes.AlreadyExists, "command_id was used for other work")
	case errors.Is(err, store.ErrThreadIDInUse):
		return status.Error(codes.AlreadyExists, err.Error())
	case errors.Is(err, store.ErrHandoff):
		return status.Error(codes.FailedPrecondition, err.Error())
	case errors.Is(err, store.ErrSessionConflict):
		return status.Error(codes.AlreadyExists, "session_id was opened with another request")
	case errors.Is(err, store.ErrEnvironmentDeleted):
		return status.Error(codes.FailedPrecondition, "sandbox was deleted")
	case errors.Is(err, store.ErrSessionUnconfirmed):
		return status.Error(codes.FailedPrecondition, "Session is not confirmed")
	case errors.Is(err, store.ErrSessionArchived):
		return status.Error(codes.FailedPrecondition, "Session is archived")
	case errors.Is(err, store.ErrSessionClosed):
		return status.Error(codes.FailedPrecondition, "Session admission is closed")
	case errors.Is(err, store.ErrQueueFull):
		return status.Error(codes.ResourceExhausted, err.Error())
	case errors.Is(err, store.ErrNotFound):
		return status.Error(codes.NotFound, "dispatch not found")
	case errors.Is(err, store.ErrNotAuthorized):
		return status.Error(codes.PermissionDenied, "caller does not own the Session")
	case errors.Is(err, store.ErrMailboxEntryConflict):
		return status.Error(codes.AlreadyExists, err.Error())
	case errors.Is(err, store.ErrMailboxQuota):
		return status.Error(codes.ResourceExhausted, err.Error())
	case errors.Is(err, store.ErrMailboxAcknowledgeTooFar):
		return status.Error(codes.OutOfRange, err.Error())
	case errors.Is(err, store.ErrMailboxServiceCallerOnly):
		return status.Error(codes.PermissionDenied, err.Error())
	case errors.Is(err, store.ErrMailboxMessageBodyInvalid):
		return status.Error(codes.InvalidArgument, err.Error())
	case errors.Is(err, store.ErrNotCancellable):
		return status.Error(codes.FailedPrecondition, "delivery already began")
	default:
		if _, ok := status.FromError(err); ok {
			return err
		}
		return status.Error(codes.Unavailable, "dispatcher storage unavailable")
	}
}

func required(values ...string) error {
	for _, value := range values {
		if value == "" {
			return status.Error(codes.InvalidArgument, "required dispatcher field is empty")
		}
	}
	return nil
}

func (s *Service) environmentByUID(ctx context.Context, uid string) (EnvironmentSnapshot, error) {
	reader, ok := s.Environments.(EnvironmentUIDReader)
	if !ok {
		return EnvironmentSnapshot{}, status.Error(codes.Unavailable, "sandbox UID lookup unavailable")
	}
	current, found, err := reader.GetEnvironmentByUID(ctx, uid)
	if err != nil {
		return EnvironmentSnapshot{}, rpcerror.Fail(ctx, codes.Unavailable, "sandbox inventory unavailable", err)
	}
	if !found || current.UID != uid || current.Name == "" {
		return EnvironmentSnapshot{}, status.Error(codes.NotFound, "sandbox not found")
	}
	return current, nil
}

func (s *Service) environment(ctx context.Context, name string) (EnvironmentSnapshot, error) {
	current, found, err := s.Environments.GetEnvironmentSnapshot(ctx, name)
	if err != nil {
		return EnvironmentSnapshot{}, rpcerror.Fail(ctx, codes.Unavailable, "sandbox inventory unavailable", err)
	}
	if !found {
		return EnvironmentSnapshot{}, status.Error(codes.NotFound, "sandbox not found")
	}
	return current, nil
}

// Detached input is authorized against the durable Session owner. Never look
// up a replacement Sandbox by name to authorize a retained Session.
func (s *Service) commandTarget(ctx context.Context, sessionID string, caller store.Caller, input bool) (*store.Session, error) {
	session, err := s.Store.GetSessionForCaller(ctx, sessionID, caller)
	if err != nil {
		return nil, apiError(err)
	}
	if session.RetainDetachedInput && input {
		return session, nil
	}
	current, err := s.environment(ctx, session.EnvironmentName)
	if err != nil {
		return nil, err
	}
	if err := s.requireLiveExecution(ctx, session, current, caller); err != nil {
		return nil, err
	}
	return session, nil
}

func (s *Service) enqueue(ctx context.Context, commandID, sessionID string, command *commandpb.Command) (dispatch *dispatcherpb.Dispatch, resultErr error) {
	ctx, span := observability.Start(
		ctx, "Dispatcher Enqueue",
		trace.WithAttributes(attribute.String("session.id", sessionID)),
	)
	defer func() { observability.End(span, resultErr) }()
	caller, err := s.controlCaller(ctx)
	if err != nil {
		return nil, err
	}
	if err := required(commandID, sessionID); err != nil {
		return nil, err
	}
	session, err := s.commandTarget(ctx, sessionID, caller, command.GetSubmitInput() != nil)
	if err != nil {
		return nil, err
	}
	row, err := s.Store.Enqueue(ctx, sessionID, session.EnvironmentName, session.EnvironmentUID, command, caller)
	if err != nil {
		return nil, apiError(err)
	}
	return store.DescribeDispatch(row, false)
}

func (s *Service) SubmitInput(ctx context.Context, request *dispatcherpb.SubmitInputRequest) (*dispatcherpb.SubmitInputResponse, error) {
	row, err := s.enqueue(ctx, request.GetCommandId(), request.GetSessionId(),
		&commandpb.Command{CommandId: request.GetCommandId(), Operation: &commandpb.Command_SubmitInput{
			SubmitInput: &commandpb.SubmitInput{Text: request.GetText()},
		}})
	if status.Code(err) == codes.NotFound {
		return nil, status.Error(codes.NotFound, "target Session or Sandbox may not exist, or you may lack permission to submit input; to reply to a Session inbox, use agentplane notifications send")
	}
	if err != nil {
		return nil, err
	}
	return &dispatcherpb.SubmitInputResponse{Dispatch: row}, nil
}

func (s *Service) ChangeModel(ctx context.Context, request *dispatcherpb.ChangeModelRequest) (*dispatcherpb.ChangeModelResponse, error) {
	row, err := s.enqueue(ctx, request.GetCommandId(), request.GetSessionId(),
		&commandpb.Command{CommandId: request.GetCommandId(), Operation: &commandpb.Command_ChangeModel{
			ChangeModel: &commandpb.ChangeModel{Model: request.GetModel()},
		}})
	if err != nil {
		return nil, err
	}
	return &dispatcherpb.ChangeModelResponse{Dispatch: row}, nil
}

func (s *Service) ChangeReasoningEffort(ctx context.Context, request *dispatcherpb.ChangeReasoningEffortRequest) (*dispatcherpb.ChangeReasoningEffortResponse, error) {
	row, err := s.enqueue(ctx, request.GetCommandId(), request.GetSessionId(),
		&commandpb.Command{CommandId: request.GetCommandId(), Operation: &commandpb.Command_ChangeReasoningEffort{
			ChangeReasoningEffort: &commandpb.ChangeReasoningEffort{Effort: request.GetEffort()},
		}})
	if err != nil {
		return nil, err
	}
	return &dispatcherpb.ChangeReasoningEffortResponse{Dispatch: row}, nil
}

func (s *Service) CreateSession(ctx context.Context, request *dispatcherpb.CreateSessionRequest) (response *dispatcherpb.CreateSessionResponse, resultErr error) {
	request = proto.CloneOf(request)
	target := sessionplacement.Target(request.GetSpec().GetPlacement())
	uid := sessionplacement.TargetUID(request.GetSpec().GetPlacement())
	ctx, span := observability.Start(
		ctx, "Dispatcher CreateSession",
		trace.WithAttributes(
			attribute.String("session.id", request.GetSessionId()),
			attribute.String("sandbox.name", target.GetName()),
			attribute.String("sandbox.uid", uid),
		),
	)
	defer func() { observability.End(span, resultErr) }()
	if err := required(request.GetSessionId()); err != nil {
		return nil, err
	}
	if err := canonicalSessionID(request.GetSessionId()); err != nil {
		return nil, err
	}
	named := request.GetIdentity()
	if named.GetUid() == "" {
		return nil, status.Error(codes.InvalidArgument, "identity UID is required")
	}
	caller, err := s.caller(ctx)
	if err != nil {
		return nil, err
	}
	// Recover an accepted request without consulting current owner availability. This
	// path only reads the receipt; it never queues, wakes, binds or materializes work.
	row, err := s.Store.GetSession(ctx, request.GetSessionId())
	if err == nil {
		if err := row.AuthorizeCreateRetry(caller); err != nil {
			return nil, apiError(err)
		}
		if named.Name == "" {
			named.Name = row.ExecutionIdentity.GetName()
		}
		sessionPlacement, err := placement.PlacementFromRequest(request)
		if err != nil {
			return nil, apiError(store.ErrSessionConflict)
		}
		if err := row.MatchRequest(sessionPlacement, named, request.GetSpec(), request.SetupScript); err != nil {
			return nil, apiError(err)
		}
		session, err := DescribeSession(row)
		if err != nil {
			return nil, apiError(err)
		}
		return &dispatcherpb.CreateSessionResponse{Session: session}, nil
	}
	if !errors.Is(err, store.ErrNotFound) {
		return nil, apiError(err)
	}
	sessionPlacement, err := placement.PlacementFromRequest(request)
	if err != nil {
		return nil, err
	}
	identityCaller, isIdentityCaller := caller.(store.IdentityCaller)
	targetName := target.GetName()
	lookup := func(ctx context.Context) (EnvironmentSnapshot, error) {
		if targetName == "" {
			return s.environmentByUID(ctx, uid)
		}
		return s.environment(ctx, targetName)
	}
	current, err := lookup(ctx)
	if err != nil {
		return nil, err
	}
	if current.UID != uid || (targetName != "" && current.Name != targetName) {
		if isIdentityCaller {
			return nil, status.Error(codes.NotFound, "sandbox not found")
		}
		return nil, status.Error(codes.FailedPrecondition, "sandbox identity changed")
	}
	// Legacy callers could omit the name and pin just the UID. Resolve
	// that shorthand before the store's exact projection check.
	if target != nil && targetName == "" {
		target.Name = current.Name
	}
	if err := ValidateRuntime(sessionPlacement, request.SetupScript, s.CentralTarget); err != nil {
		return nil, err
	}
	// The Dispatcher is the authority for the Identity a Session executes as: the exact Identity its
	// Sandbox names now, recorded once with its UID. ServiceAccounts authenticate platform actors;
	// they are never Session execution principals.
	var execution store.SessionExecution
	if isIdentityCaller {
		identity, err := s.authorizeIdentityPlacement(ctx, identityCaller, current)
		if err != nil {
			return nil, err
		}
		execution.Identity = identity
	} else {
		identity, identityFound, err := s.executionIdentity(ctx, current)
		if err != nil {
			return nil, rpcerror.Fail(ctx, codes.Unavailable, "sandbox execution identity unavailable", err)
		}
		if !identityFound {
			return nil, status.Error(codes.FailedPrecondition, "sandbox execution identity unavailable")
		}
		if identity == nil || identity.GetName() == "" || identity.GetUid() == "" {
			return nil, status.Error(codes.FailedPrecondition, "sandbox execution identity is incomplete")
		}
		execution.Identity = identity
	}
	if named.Name == "" {
		named.Name = execution.Identity.GetName()
	}
	if !store.SameIdentity(named, execution.Identity) {
		return nil, status.Error(codes.FailedPrecondition, "the named Identity is not the Identity the Sandbox runs as")
	}
	commit := func(ctx context.Context) (*store.Session, error) {
		return s.Store.CreateSessionWithAdmissionCheck(ctx, request.GetSessionId(), current.Name, current.UID, sessionPlacement,
			request.GetSpec(), request.SetupScript, execution, caller, func(ctx context.Context) error {
				if isIdentityCaller {
					return s.checkIdentityPlacement(ctx, identityCaller, current, execution.Identity)
				}
				latest, err := lookup(ctx)
				if err != nil {
					return err
				}
				if latest.UID != current.UID || latest.Name != current.Name {
					return status.Error(codes.FailedPrecondition, "sandbox identity changed")
				}
				identityNow, found, err := s.executionIdentity(ctx, latest)
				if err != nil {
					return rpcerror.Fail(ctx, codes.Unavailable, "sandbox execution identity unavailable", err)
				}
				if !found || identityNow == nil || identityNow.GetName() == "" || identityNow.GetUid() == "" || !store.SameIdentity(identityNow, execution.Identity) {
					return status.Error(codes.FailedPrecondition, "sandbox execution identity changed")
				}
				return nil
			})
	}
	if s.Claims != nil {
		row, err = s.Claims.Bind(ctx, execution.Identity, request.GetSessionId(), commit)
	} else {
		row, err = commit(ctx)
	}
	if err != nil {
		if errors.Is(err, store.ErrThreadIDInUse) && !isAppCaller(caller) {
			return nil, status.Error(codes.NotFound, "session not found")
		}
		if isIdentityCaller && errors.Is(err, store.ErrEnvironmentDeleted) {
			return nil, status.Error(codes.NotFound, "sandbox not found")
		}
		return nil, apiError(err)
	}
	if !isIdentityCaller {
		if _, err := s.Store.GetSessionForCaller(ctx, row.SessionID, caller); err != nil {
			return nil, apiError(err)
		}
	}
	session, err := DescribeSession(row)
	if err != nil {
		return nil, apiError(err)
	}
	return &dispatcherpb.CreateSessionResponse{Session: session}, nil
}

func canonicalSessionID(value string) error {
	if !canonicaluuid.Valid(value) {
		return status.Error(codes.InvalidArgument, "session_id must be a canonical UUID")
	}
	return nil
}

func (s *Service) GetSession(ctx context.Context, request *dispatcherpb.GetSessionRequest) (*dispatcherpb.GetSessionResponse, error) {
	if err := required(request.GetSessionId()); err != nil {
		return nil, err
	}
	caller, err := s.readCaller(ctx)
	if err != nil {
		return nil, err
	}
	row, err := s.Store.GetSessionForCaller(ctx, request.GetSessionId(), caller)
	if err != nil {
		return nil, apiError(err)
	}
	session, err := DescribeSession(row)
	if err != nil {
		return nil, apiError(err)
	}
	return &dispatcherpb.GetSessionResponse{Session: session}, nil
}

func sessionListPage(limit uint32, token string) (uint32, string, error) {
	if limit == 0 {
		limit = 50
	}
	if limit > 100 {
		return 0, "", status.Error(codes.InvalidArgument, "limit must be between 1 and 100")
	}
	var after string
	if token != "" {
		if len(token) > 128 {
			return 0, "", status.Error(codes.InvalidArgument, "invalid session page token")
		}
		decoded, err := base64.RawURLEncoding.DecodeString(token)
		if err != nil || !canonicaluuid.Valid(string(decoded)) {
			return 0, "", status.Error(codes.InvalidArgument, "invalid session page token")
		}
		after = string(decoded)
	}
	return limit, after, nil
}

func (s *Service) ListSessions(ctx context.Context, request *dispatcherpb.ListSessionsRequest) (*dispatcherpb.ListSessionsResponse, error) {
	caller, err := s.readCaller(ctx)
	if err != nil {
		return nil, err
	}
	limit, after, err := sessionListPage(request.GetLimit(), request.GetPageToken())
	if err != nil {
		return nil, err
	}
	rows, err := s.Store.ListSessionsForCaller(ctx, after, int(limit)+1, caller)
	if err != nil {
		return nil, apiError(err)
	}
	response := &dispatcherpb.ListSessionsResponse{}
	if len(rows) > int(limit) {
		rows = rows[:limit]
		response.NextPageToken = base64.RawURLEncoding.EncodeToString([]byte(rows[len(rows)-1].SessionID))
	}
	for _, row := range rows {
		session, err := DescribeSession(row)
		if err != nil {
			return nil, apiError(err)
		}
		response.Sessions = append(response.Sessions, session)
	}
	return response, nil
}

func (s *Service) GetDispatch(ctx context.Context, request *dispatcherpb.GetDispatchRequest) (*dispatcherpb.GetDispatchResponse, error) {
	if err := required(request.GetCommandId()); err != nil {
		return nil, err
	}
	caller, err := s.readCaller(ctx)
	if err != nil {
		return nil, err
	}
	row, err := s.Store.GetDispatchForCaller(ctx, request.GetCommandId(), caller)
	if err != nil {
		return nil, apiError(err)
	}
	dispatch, err := store.DescribeDispatch(row, true)
	if err != nil {
		return nil, apiError(err)
	}
	return &dispatcherpb.GetDispatchResponse{Dispatch: dispatch}, nil
}

func (s *Service) CancelInput(ctx context.Context, request *dispatcherpb.CancelInputRequest) (*dispatcherpb.CancelInputResponse, error) {
	if !canonicaluuid.Valid(request.GetSessionId()) || !canonicaluuid.Valid(request.GetCommandId()) {
		return nil, status.Error(codes.InvalidArgument, "Session and command UUIDs required")
	}
	response, err := s.cancelDispatch(ctx, request.CommandId, request.SessionId)
	if err != nil {
		return nil, err
	}
	return &dispatcherpb.CancelInputResponse{Dispatch: response.Dispatch}, nil
}

func (s *Service) CancelDispatch(ctx context.Context, request *dispatcherpb.CancelDispatchRequest) (*dispatcherpb.CancelDispatchResponse, error) {
	return s.cancelDispatch(ctx, request.GetCommandId(), "")
}

// A nonempty inputSession restricts cancellation to a submitted input for that Session.
func (s *Service) cancelDispatch(ctx context.Context, commandID, inputSession string) (*dispatcherpb.CancelDispatchResponse, error) {
	if err := required(commandID); err != nil {
		return nil, err
	}
	caller, err := s.controlCaller(ctx)
	if err != nil {
		return nil, err
	}
	queued, err := s.Store.GetDispatchForCaller(ctx, commandID, caller)
	if err != nil {
		return nil, apiError(err)
	}
	if inputSession != "" && (queued.SessionID != inputSession || queued.Command.GetSubmitInput() == nil) {
		return nil, status.Error(codes.NotFound, "submitted input not found")
	}
	if !store.Privileged(caller) {
		if _, err := s.commandTarget(ctx, queued.SessionID, caller, queued.Command.GetSubmitInput() != nil); err != nil {
			return nil, err
		}
	}
	row, err := s.Store.CancelForCaller(ctx, commandID, caller)
	if err != nil {
		return nil, apiError(err)
	}
	dispatch, err := store.DescribeDispatch(row, false)
	if err != nil {
		return nil, apiError(err)
	}
	return &dispatcherpb.CancelDispatchResponse{Dispatch: dispatch}, nil
}

func (s *Service) ListDispatches(ctx context.Context, request *dispatcherpb.ListDispatchesRequest) (*dispatcherpb.ListDispatchesResponse, error) {
	caller, err := s.readCaller(ctx)
	if err != nil {
		return nil, err
	}
	filter, err := dispatchFilter(request.GetFilter())
	if err != nil {
		return nil, err
	}
	rows, err := s.Store.ListDispatchesForCaller(ctx, filter, caller)
	if err != nil {
		return nil, apiError(err)
	}
	return &dispatcherpb.ListDispatchesResponse{Dispatches: rows}, nil
}

func (s *Service) InterruptTurn(ctx context.Context, request *dispatcherpb.InterruptTurnRequest) (*dispatcherpb.InterruptTurnResponse, error) {
	if err := required(request.GetTurnId()); err != nil {
		return nil, err
	}
	row, err := s.enqueue(ctx, request.GetCommandId(), request.GetSessionId(),
		&commandpb.Command{CommandId: request.GetCommandId(), Operation: &commandpb.Command_InterruptTurn{
			InterruptTurn: &commandpb.InterruptTurn{TurnId: request.GetTurnId()},
		}})
	if err != nil {
		return nil, err
	}
	return &dispatcherpb.InterruptTurnResponse{Dispatch: row}, nil
}
