package dispatcher

import (
	"context"
	"database/sql"
	"encoding/base64"
	"errors"
	"slices"
	"strings"
	"time"

	resourcepb "github.com/agentydragon/ducktape/agentplane/policy/api/resourcev1"

	"google.golang.org/protobuf/proto"

	"github.com/agentydragon/ducktape/agentplane/canonicaluuid"
	"github.com/agentydragon/ducktape/agentplane/grpc/rpcerror"
	"github.com/agentydragon/ducktape/agentplane/policy/client/adminaccess"
	"github.com/agentydragon/ducktape/agentplane/policy/client/adminaccess/adminrule"
	"github.com/agentydragon/ducktape/agentplane/policy/client/routeaccess"
	"github.com/agentydragon/ducktape/agentplane/policy/client/sessionaccess"

	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/api/environmentpb"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/client/access"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/client/observedstate"
	dispatcherpb "github.com/agentydragon/ducktape/agentplane/controlplane/session_dispatcher/api/session_dispatcherpb"
	"github.com/agentydragon/ducktape/agentplane/controlplane/session_dispatcher/dispatcherconfig"
	"github.com/agentydragon/ducktape/agentplane/controlplane/session_dispatcher/internal/placement"
	"github.com/agentydragon/ducktape/agentplane/controlplane/session_dispatcher/internal/store"
	"github.com/agentydragon/ducktape/agentplane/identity/auth"
	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	"github.com/agentydragon/ducktape/agentplane/observability"
	"github.com/agentydragon/ducktape/agentplane/policy/client/reader"
	"github.com/agentydragon/ducktape/agentplane/postgres/wakeups"
	commandpb "github.com/agentydragon/ducktape/agentplane/proto/command"
	eventlogpb "github.com/agentydragon/ducktape/agentplane/proto/event_log"
	identitypb "github.com/agentydragon/ducktape/agentplane/proto/identity"
	"github.com/agentydragon/ducktape/agentplane/proto/sessionplacement"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/trace"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"k8s.io/apimachinery/pkg/types"
	"k8s.io/apimachinery/pkg/util/sets"
)

// EnvironmentSnapshotReader looks up an Environment by UID. Service uses authoritative
// reads for admission. Workers can use the synchronized watch for readiness.
type EnvironmentSnapshotReader interface {
	GetEnvironmentSnapshot(context.Context, string) (EnvironmentSnapshot, bool, error)
}

// ExecutionIdentityReader resolves the exact Identity the live Environment names. Its UID is live
// delivery/write authority; retained reads use the UID recorded in the Session.
type ExecutionIdentityReader interface {
	GetExecutionIdentity(context.Context, EnvironmentSnapshot) (*identitypb.Identity, bool, error)
}

// EnvironmentReader reads the exact live Environment selected by a native CreateSession placement
// from EnvironmentService, uncached. Identity grants are evaluated against its current
// configuration after Dispatcher has taken the shared Environment admission lock.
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
	PlacementGeneration int64
	Name, UID           string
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
	DispatcherServices sets.Set[string]
	Environments       EnvironmentSnapshotReader
	EnvironmentRules   *reader.Index[access.Rule]
	SessionRules       *reader.Index[sessionaccess.Rule]
	AdminRules         *reader.Index[adminrule.Rule]
	// RouteRules holds the LLM route grants CreateSession and ChangeModel check a model against; nil when
	// `route_grant_check` is disabled.
	RouteRules  *reader.Index[routeaccess.Rule]
	PolicyReady func() error
	Hub         *wakeups.Hub
	WatchLease  time.Duration
	// ProviderWatchDrain ends provider snapshots while their RPCs can still send a reconnect marker.
	ProviderWatchDrain          context.Context
	DispatchLimits              *dispatcherconfig.DispatchLimits
	WatchWriteTimeout           time.Duration
	CentralTarget               *dispatcherconfig.CentralSampler
	CheckSamplerMidRequestInput func(context.Context) error
	// MailboxLimits bound direct messages appended through AppendMailboxMessage.
	MailboxLimits store.MailboxLimits
	// IdentityNames and EnvironmentNames read a UID's current name from process-local views. Records
	// name Identities and mailbox senders by UID; responses carry these names as labels.
	IdentityNames    func(uid string) (auth.Identity, bool, error)
	EnvironmentNames func(uid string) (string, bool, error)
	// MailboxNoticeDebounce is the window the notice worker applies, which WatchMailboxStatus reports against.
	MailboxNoticeDebounce store.NoticeDebounce
	// Claims claims the Identity of every open Session at PolicyService; nil when `identity_claims` is disabled,
	// in which case no claim call is made.
	Claims *SessionClaims
	// SubscriptionLimits is nil until providers can serve Dispatcher-owned watches.
	SubscriptionLimits *dispatcherconfig.SubscriptionLimits
}

// NewService requires the live Identity view before the Dispatcher serves RPCs.
func NewService(service *Service) (*Service, error) {
	if service.IdentityNames == nil {
		return nil, errors.New("Dispatcher Identity lookup is required")
	}
	return service, nil
}

// NewIsolatedServiceForTest runs a Dispatcher fixture without an Environment schema.
func NewIsolatedServiceForTest(db *sql.DB, queueCap int, identityNames func(uid string) (auth.Identity, bool, error)) *Service {
	service, err := NewService(&Service{Store: store.NewIsolatedStoreForTest(db, queueCap), IdentityNames: identityNames})
	if err != nil {
		panic(err)
	}
	return service
}

// NewDeliveryWorker shares this Service's Store and opens a notification listener.
// Run closes that listener after joining the worker's goroutines. Injected Hubs
// remain owned by their caller.
func (s *Service) NewDeliveryWorker(ctx context.Context, databaseURL string) (*DeliveryWorker, error) {
	hub, err := wakeups.Listen(ctx, databaseURL, store.NotifyChannel)
	if err != nil {
		return nil, err
	}
	return &DeliveryWorker{Store: s.Store, Hub: hub, ownsHub: true, Ready: make(chan struct{}), IdentityNames: s.IdentityNames}, nil
}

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
		dispatcherpb.SessionDispatcherService_BatchGetDispatches_FullMethodName:    rule,
		dispatcherpb.SessionDispatcherService_ListSessionDispatches_FullMethodName: rule,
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

// lookupSessionIdentity resolves the exact Identity for an Environment-free Session.
func lookupSessionIdentity(ctx context.Context, lookup func(string) (auth.Identity, bool, error), uid string) (*identitypb.Identity, error) {
	if uid == "" {
		return nil, status.Error(codes.InvalidArgument, "identity_uid is required")
	}
	identity, found, err := lookup(uid)
	if err != nil {
		return nil, rpcerror.Fail(ctx, codes.Unavailable, "Identity view unavailable", err)
	}
	if !found || identity.Name == "" || identity.UID != uid {
		return nil, status.Error(codes.FailedPrecondition, "Session execution Identity unavailable")
	}
	return &identitypb.Identity{Name: identity.Name, Uid: identity.UID}, nil
}

// namedIdentity is identity with the name the Identity view holds for its UID now, empty once deleted.
func (s *Service) namedIdentity(ctx context.Context, identity *identitypb.Identity) (*identitypb.Identity, error) {
	current, _, err := s.IdentityNames(identity.GetUid())
	if err != nil {
		return nil, rpcerror.Fail(ctx, codes.Unavailable, "Identity view unavailable", err)
	}
	return &identitypb.Identity{Name: current.Name, Uid: identity.GetUid()}, nil
}

// describeSession is DescribeSession with the execution Identity's current name.
func (s *Service) describeSession(ctx context.Context, row *store.Session) (*dispatcherpb.Session, error) {
	session, err := DescribeSession(row)
	if err != nil {
		return session, err
	}
	if session.Identity != nil {
		session.Identity, err = s.namedIdentity(ctx, session.Identity)
		if err != nil {
			return nil, err
		}
	}
	handoff, err := s.Store.ReadHandoff(ctx, row.SessionID, row.PlacementGeneration)
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		return nil, apiError(ctx, err)
	}
	if handoff != nil {
		phase := dispatcherpb.SessionHandoff_PHASE_RESERVED
		if handoff.Completed {
			phase = dispatcherpb.SessionHandoff_PHASE_COMPLETED
		}
		session.Handoff = &dispatcherpb.SessionHandoff{
			SourceGeneration: handoff.Generation, DestinationEnvironmentUid: handoff.DestinationUID, Phase: phase,
		}
	}
	return session, nil
}

func identityKey(id *identitypb.Identity) reader.Identity {
	return reader.Identity{UID: id.GetUid()}
}

// checkRoute refuses a model the Session's Identity holds no LLM route grant for, which LLM ingress would refuse
// on each call. An empty model is the harness's default, which only LLM ingress sees.
func (s *Service) checkRoute(identity *identitypb.Identity, model string) error {
	if s.RouteRules == nil || model == "" {
		return nil
	}
	if s.PolicyReady == nil || s.PolicyReady() != nil {
		return status.Error(codes.Unavailable, "LLM route grants are unavailable")
	}
	if !routeaccess.Granted(s.RouteRules, identityKey(identity), model) {
		return status.Errorf(codes.PermissionDenied, "LLM route %q is not granted to the Session's Identity", model)
	}
	return nil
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
			c.AdditionalOwners = append(c.AdditionalOwners, &identitypb.Identity{Uid: target.UID})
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

// Caller-only message Actions and subscription mutations do not inherit service authority.
var adminActionMethods = sets.New(
	dispatcherpb.SessionDispatcherService_UpdateSessionOptions_FullMethodName,
	dispatcherpb.SessionDispatcherService_CloseSession_FullMethodName,
	dispatcherpb.SessionDispatcherService_ReopenSession_FullMethodName,
	dispatcherpb.SessionDispatcherService_SubmitInput_FullMethodName,
	dispatcherpb.SessionDispatcherService_ChangeModel_FullMethodName,
	dispatcherpb.SessionDispatcherService_ChangeReasoningEffort_FullMethodName,
	dispatcherpb.SessionDispatcherService_InterruptTurn_FullMethodName,
	dispatcherpb.SessionDispatcherService_AttachSession_FullMethodName,
	dispatcherpb.SessionDispatcherService_CreateSession_FullMethodName,
	dispatcherpb.SessionDispatcherService_GetSession_FullMethodName,
	dispatcherpb.SessionDispatcherService_ListSessions_FullMethodName,
	dispatcherpb.SessionDispatcherService_GetDispatch_FullMethodName,
	dispatcherpb.SessionDispatcherService_BatchGetDispatches_FullMethodName,
	dispatcherpb.SessionDispatcherService_ListSessionDispatches_FullMethodName,
	dispatcherpb.SessionDispatcherService_CancelDispatch_FullMethodName,
	dispatcherpb.SessionDispatcherService_GetSubscription_FullMethodName,
	dispatcherpb.SessionDispatcherService_ListSubscriptions_FullMethodName,
	dispatcherpb.SessionDispatcherService_ReadMailbox_FullMethodName,
	dispatcherpb.SessionDispatcherService_AcknowledgeMailbox_FullMethodName,
	dispatcherpb.SessionDispatcherService_GetMailboxStatus_FullMethodName,
)

func (s *Service) actionAdmin(ctx context.Context, admitted auth.DelegatedServiceIdentityAdmission) bool {
	method, _ := grpc.Method(ctx)
	return adminActionMethods.Has(method) && admitted.Actor.SPIFFEID == peertls.ActionsURI &&
		admitted.Provenance.GetAction() != nil && s.PolicyReady != nil && s.PolicyReady() == nil &&
		adminaccess.Granted(s.AdminRules, reader.Identity{UID: admitted.EffectiveCaller.UID}, resourcepb.AdminAccess_SERVICE_SESSIONS)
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
		effective := &identitypb.Identity{Name: identity.EffectiveCaller.Name, Uid: identity.EffectiveCaller.UID}
		var caller store.Caller
		if identity.DirectTool {
			caller = store.IdentityCaller{Identity: effective, Proof: store.IdentityHostDelegation{ActorSPIFFEID: identity.Actor.SPIFFEID}}
		} else {
			proof := store.IdentityServiceDelegation{ActorSPIFFEID: identity.Actor.SPIFFEID, Action: store.ActionCorrelation{
				RequestID: identity.Provenance.GetAction().GetRequestId(), ExecutionID: identity.Provenance.GetAction().GetExecutionId(),
			}}
			if s.actionAdmin(ctx, identity) {
				caller = store.AdminActionCaller{Identity: effective, Proof: proof}
			} else {
				caller = store.IdentityCaller{Identity: effective, Proof: proof}
			}
		}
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
		return nil, false, errors.New("Environment execution Identity reader unavailable")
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
		return nil, status.Error(codes.Unavailable, "environment reader unavailable")
	}
	environment, found, err := environmentReader.GetEnvironment(ctx, snapshot)
	if err != nil {
		return nil, rpcerror.Fail(ctx, codes.Unavailable, "environment unavailable", err)
	}
	if !found || environment.GetName() != snapshot.Name || environment.GetUid() != snapshot.UID {
		return nil, status.Error(codes.NotFound, "Environment not found")
	}
	identity, identityFound, err := s.executionIdentity(ctx, snapshot)
	if err != nil {
		return nil, rpcerror.Fail(ctx, codes.Unavailable, "Environment execution identity unavailable", err)
	}
	if !identityFound || identity == nil || identity.GetName() == "" || identity.GetUid() == "" ||
		environment.GetIdentityUid() != identity.GetUid() {
		return nil, status.Error(codes.NotFound, "Environment not found")
	}
	policyCaller := identityKey(caller.Identity)
	executionIdentity := identityKey(identity)
	bound := access.Environment{Name: environment.GetName(), UID: types.UID(environment.GetUid()), Identity: &executionIdentity}
	if access.Evaluate(s.EnvironmentRules, policyCaller, resourcepb.EnvironmentAccess_OPERATION_BIND_SESSION, bound) == access.Denied ||
		!sessionaccess.Resolve(s.SessionRules, policyCaller).Allows(executionIdentity, sessionaccess.Create) {
		if store.SameIdentity(identity, caller.Identity) {
			return nil, status.Error(codes.PermissionDenied, "caller may not bind a Session to this Environment")
		}
		return nil, status.Error(codes.NotFound, "Environment not found")
	}
	if stopRequested(environment) {
		return nil, status.Error(codes.FailedPrecondition, "Environment cannot accept a new Session")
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
		return status.Error(codes.FailedPrecondition, "Environment execution identity changed")
	}
	return nil
}

// requireLiveExecution checks the recorded target before applying scoped backend trust or proving
// that an Identity caller still matches its current and retained execution Identity.
func (s *Service) requireLiveExecution(ctx context.Context, session *store.Session, environment EnvironmentSnapshot, caller store.Caller) error {
	if session == nil || session.EnvironmentUID != environment.UID {
		return status.Error(codes.PermissionDenied, "Session target does not match")
	}
	if store.Privileged(caller) {
		return nil
	}
	switch c := caller.(type) {
	case store.IdentityCaller:
		return s.requireLiveIdentity(ctx, session, environment, c)
	default:
		return status.Error(codes.PermissionDenied, "caller does not own the Session")
	}
}

// requireLiveIdentity proves an Identity caller controls the Session and its Environment still names that
// exact Identity incarnation.
func (s *Service) requireLiveIdentity(ctx context.Context, session *store.Session, environment EnvironmentSnapshot, caller store.IdentityCaller) error {
	if !store.SameIdentity(session.ExecutionIdentity, caller.Identity) && !slices.ContainsFunc(caller.AdditionalOwners, func(owner *identitypb.Identity) bool { return store.SameIdentity(owner, session.ExecutionIdentity) }) {
		return status.Error(codes.PermissionDenied, "caller does not own the Session")
	}
	identity, found, err := s.executionIdentity(ctx, environment)
	if err != nil {
		return rpcerror.Fail(ctx, codes.Unavailable, "Environment execution identity unavailable", err)
	}
	if !found || !store.SameIdentity(identity, session.ExecutionIdentity) {
		return status.Error(codes.FailedPrecondition, "Environment execution identity changed")
	}
	return nil
}

func apiError(ctx context.Context, err error) error {
	switch {
	case err == nil:
		return nil
	case errors.Is(err, store.ErrCommandConflict):
		return status.Error(codes.AlreadyExists, "command_id was used for other work")
	case errors.Is(err, store.ErrSessionIDInUse):
		return status.Error(codes.AlreadyExists, err.Error())
	case errors.Is(err, store.ErrHandoff):
		return status.Error(codes.FailedPrecondition, err.Error())
	case errors.Is(err, store.ErrSessionConflict):
		return status.Error(codes.AlreadyExists, "session_id was opened with another request")
	case errors.Is(err, store.ErrEnvironmentDeleted):
		return status.Error(codes.FailedPrecondition, "Environment was deleted")
	case errors.Is(err, store.ErrSessionUnconfirmed):
		return status.Error(codes.FailedPrecondition, "Session is not confirmed")
	case errors.Is(err, store.ErrSessionArchived):
		return status.Error(codes.FailedPrecondition, "Session is archived")
	case errors.Is(err, store.ErrHarnessStoreUnavailable):
		return status.Error(codes.FailedPrecondition, "the Session's HarnessStore is being deleted or was deleted")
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
		return rpcerror.Fail(ctx, codes.Unavailable, "dispatcher storage failed", err)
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

func (s *Service) environment(ctx context.Context, uid string) (EnvironmentSnapshot, error) {
	current, found, err := s.Environments.GetEnvironmentSnapshot(ctx, uid)
	if err != nil {
		return EnvironmentSnapshot{}, rpcerror.Fail(ctx, codes.Unavailable, "Environment inventory unavailable", err)
	}
	if !found || current.UID != uid || current.Name == "" {
		return EnvironmentSnapshot{}, status.Error(codes.NotFound, "Environment not found")
	}
	return current, nil
}

// Detached input is authorized against the durable Session owner. Never look
// up a replacement Environment by name to authorize a retained Session.
func (s *Service) commandTarget(ctx context.Context, sessionID string, caller store.Caller, input bool) (*store.Session, error) {
	session, err := s.Store.GetSessionForCaller(ctx, sessionID, caller)
	if err != nil {
		return nil, apiError(ctx, err)
	}
	if session.EnvironmentUID == "" {
		if _, err := lookupSessionIdentity(ctx, s.IdentityNames, session.ExecutionIdentity.GetUid()); err != nil {
			return nil, err
		}
		return session, nil
	}
	if session.RetainDetachedInput && input {
		return session, nil
	}
	current, err := s.environment(ctx, session.EnvironmentUID)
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
	if change := command.GetChangeModel(); change != nil {
		if err := s.checkRoute(session.ExecutionIdentity, change.GetModel()); err != nil {
			return nil, err
		}
	}
	row, err := s.Store.Enqueue(ctx, sessionID, session.EnvironmentUID, command, caller)
	if err != nil {
		return nil, apiError(ctx, err)
	}
	return store.DescribeDispatch(row, false)
}

func (s *Service) SubmitInput(ctx context.Context, request *dispatcherpb.SubmitInputRequest) (*dispatcherpb.SubmitInputResponse, error) {
	row, err := s.enqueue(ctx, request.GetCommandId(), request.GetSessionId(),
		&commandpb.Command{CommandId: request.GetCommandId(), Operation: &commandpb.Command_SubmitInput{
			SubmitInput: &commandpb.SubmitInput{Text: request.GetText()},
		}})
	if status.Code(err) == codes.NotFound {
		return nil, status.Error(codes.NotFound, "target Session or Environment may not exist, or you may lack permission to submit input; to reply to a Session inbox, use agentplane rpc sessions AppendMailboxMessage @message.json")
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
	targetUID := sessionplacement.TargetUID(request.GetSpec().GetPlacement())
	ctx, span := observability.Start(
		ctx, "Dispatcher CreateSession",
		trace.WithAttributes(
			attribute.String("session.id", request.GetSessionId()),
			attribute.String("environment.uid", targetUID),
		),
	)
	defer func() { observability.End(span, resultErr) }()
	if err := required(request.GetSessionId()); err != nil {
		return nil, err
	}
	if err := canonicalSessionID(request.GetSessionId()); err != nil {
		return nil, err
	}
	identityUID := request.GetIdentityUid()
	caller, err := s.caller(ctx)
	if err != nil {
		return nil, err
	}
	if options := request.GetOptions(); options != nil {
		if !isAppCaller(caller) {
			return nil, status.Error(codes.PermissionDenied, "only the operator may set Session options")
		}
		if err := validateSessionOptions(options); err != nil {
			return nil, err
		}
	}
	// Recover an accepted request without consulting current owner availability. This
	// path only reads the receipt; it never queues, wakes, binds or materializes work.
	row, err := s.Store.GetSession(ctx, request.GetSessionId())
	if err == nil {
		if err := row.AuthorizeCreateRetry(caller); err != nil {
			return nil, apiError(ctx, err)
		}
		sessionPlacement, err := placement.PlacementFromRequest(request)
		if err != nil {
			return nil, apiError(ctx, store.ErrSessionConflict)
		}
		if err := row.MatchRequest(sessionPlacement, identityUID, request.GetSpec(), request.SetupScript, request.GetOptions()); err != nil {
			return nil, apiError(ctx, err)
		}
		session, err := s.describeSession(ctx, row)
		if err != nil {
			return nil, apiError(ctx, err)
		}
		return &dispatcherpb.CreateSessionResponse{Session: session}, nil
	}
	if !errors.Is(err, store.ErrNotFound) {
		return nil, apiError(ctx, err)
	}
	if central := request.GetSpec().GetPlacement().GetCentralSamplerV1(); central != nil && central.ExecutorEnvironmentUid != nil {
		return nil, status.Error(codes.InvalidArgument, "central_sampler_v1.executor_environment_uid must be omitted for new Sampler Sessions")
	}
	sessionPlacement, err := placement.PlacementFromRequest(request)
	if err != nil {
		return nil, err
	}
	if err := s.validateHostSessionOptions(ctx, sessionPlacement, request.GetOptions()); err != nil {
		return nil, err
	}
	identityCaller, checkCallerPlacement := caller.(store.IdentityCaller)
	_, isAdminActionCaller := caller.(store.AdminActionCaller)
	isIdentityCaller := checkCallerPlacement || isAdminActionCaller
	if err := ValidateRuntime(sessionPlacement, request.SetupScript, s.CentralTarget); err != nil {
		return nil, err
	}
	var execution store.SessionExecution
	var check func(context.Context) error
	if sessionplacement.HasNoExecutor(request.GetSpec().GetPlacement()) {
		resolve := func(ctx context.Context) (*identitypb.Identity, error) {
			identity, err := lookupSessionIdentity(ctx, s.IdentityNames, identityUID)
			if err != nil {
				return nil, err
			}
			if checkCallerPlacement {
				if s.PolicyReady == nil || s.PolicyReady() != nil {
					return nil, status.Error(codes.Unavailable, "Session policy is unavailable")
				}
				if !sessionaccess.Resolve(s.SessionRules, identityKey(identityCaller.Identity)).Allows(identityKey(identity), sessionaccess.Create) {
					return nil, status.Error(codes.PermissionDenied, "caller may not create a Session for this Identity")
				}
			}
			return identity, s.checkRoute(identity, request.GetSpec().GetModel())
		}
		execution.Identity, err = resolve(ctx)
		if err != nil {
			return nil, err
		}
		check = func(ctx context.Context) error {
			_, err := resolve(ctx)
			return err
		}
	} else {
		current, err := s.environment(ctx, targetUID)
		if err != nil {
			return nil, err
		}
		if checkCallerPlacement {
			identity, err := s.authorizeIdentityPlacement(ctx, identityCaller, current)
			if err != nil {
				return nil, err
			}
			execution.Identity = identity
		} else {
			identity, found, err := s.executionIdentity(ctx, current)
			if err != nil {
				return nil, rpcerror.Fail(ctx, codes.Unavailable, "Environment execution identity unavailable", err)
			}
			if !found || identity.GetName() == "" || identity.GetUid() == "" {
				return nil, status.Error(codes.FailedPrecondition, "Environment execution identity unavailable")
			}
			execution.Identity = identity
		}
		if identityUID != execution.Identity.GetUid() {
			return nil, status.Error(codes.FailedPrecondition, "the named Identity is not the Identity the Environment runs as")
		}
		if err := s.checkRoute(execution.Identity, request.GetSpec().GetModel()); err != nil {
			return nil, err
		}
		check = func(ctx context.Context) error {
			if checkCallerPlacement {
				return s.checkIdentityPlacement(ctx, identityCaller, current, execution.Identity)
			}
			latest, err := s.environment(ctx, targetUID)
			if err != nil {
				return err
			}
			if latest.UID != current.UID || latest.Name != current.Name {
				return status.Error(codes.FailedPrecondition, "Environment identity changed")
			}
			identityNow, found, err := s.executionIdentity(ctx, latest)
			if err != nil {
				return rpcerror.Fail(ctx, codes.Unavailable, "Environment execution identity unavailable", err)
			}
			if !found || identityNow.GetName() == "" || !store.SameIdentity(identityNow, execution.Identity) {
				return status.Error(codes.FailedPrecondition, "Environment execution identity changed")
			}
			return nil
		}
	}
	commit := func(ctx context.Context) (*store.Session, error) {
		return s.Store.CreateSessionWithAdmissionCheck(ctx, request.GetSessionId(), targetUID, sessionPlacement,
			request.GetSpec(), request.SetupScript, request.GetOptions(), execution, caller, check)
	}
	if s.Claims != nil {
		row, err = s.Claims.Bind(ctx, execution.Identity, request.GetSessionId(), commit)
	} else {
		row, err = commit(ctx)
	}
	if err != nil {
		if errors.Is(err, store.ErrSessionIDInUse) && !isAppCaller(caller) {
			return nil, status.Error(codes.NotFound, "session not found")
		}
		if isIdentityCaller && errors.Is(err, store.ErrEnvironmentDeleted) {
			return nil, status.Error(codes.NotFound, "Environment not found")
		}
		return nil, apiError(ctx, err)
	}
	if !isIdentityCaller {
		if _, err := s.Store.GetSessionForCaller(ctx, row.SessionID, caller); err != nil {
			return nil, apiError(ctx, err)
		}
	}
	session, err := s.describeSession(ctx, row)
	if err != nil {
		return nil, apiError(ctx, err)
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
		return nil, apiError(ctx, err)
	}
	session, err := s.describeSession(ctx, row)
	if err != nil {
		return nil, apiError(ctx, err)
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
		return nil, apiError(ctx, err)
	}
	response := &dispatcherpb.ListSessionsResponse{}
	if len(rows) > int(limit) {
		rows = rows[:limit]
		response.NextPageToken = base64.RawURLEncoding.EncodeToString([]byte(rows[len(rows)-1].SessionID))
	}
	for _, row := range rows {
		session, err := s.describeSession(ctx, row)
		if err != nil {
			return nil, apiError(ctx, err)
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
		return nil, apiError(ctx, err)
	}
	dispatch, err := store.DescribeDispatch(row, true)
	if err != nil {
		return nil, apiError(ctx, err)
	}
	return &dispatcherpb.GetDispatchResponse{Dispatch: dispatch}, nil
}

func (s *Service) CancelDispatch(ctx context.Context, request *dispatcherpb.CancelDispatchRequest) (*dispatcherpb.CancelDispatchResponse, error) {
	commandID := request.GetCommandId()
	if err := required(commandID); err != nil {
		return nil, err
	}
	caller, err := s.controlCaller(ctx)
	if err != nil {
		return nil, err
	}
	queued, err := s.Store.GetDispatchForCaller(ctx, commandID, caller)
	if err != nil {
		return nil, apiError(ctx, err)
	}
	if !store.Privileged(caller) {
		if _, err := s.commandTarget(ctx, queued.SessionID, caller, queued.Command.GetSubmitInput() != nil); err != nil {
			return nil, err
		}
	}
	row, err := s.Store.CancelForCaller(ctx, commandID, caller)
	if err != nil {
		return nil, apiError(ctx, err)
	}
	dispatch, err := store.DescribeDispatch(row, false)
	if err != nil {
		return nil, apiError(ctx, err)
	}
	return &dispatcherpb.CancelDispatchResponse{Dispatch: dispatch}, nil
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
