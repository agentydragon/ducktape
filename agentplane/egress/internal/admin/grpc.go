// Package admin is the egress proxy's cluster-internal read side: recent decisions per subject, when
// they change, and health.
package admin

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"time"

	egressadminpb "github.com/agentydragon/ducktape/agentplane/egress/api/egress_adminpb"
	"github.com/agentydragon/ducktape/agentplane/egress/internal/decision"
	"github.com/agentydragon/ducktape/agentplane/egress/internal/history"
	"github.com/agentydragon/ducktape/agentplane/egress/internal/policy"
	"github.com/agentydragon/ducktape/agentplane/grpc/streaming"
	"github.com/agentydragon/ducktape/agentplane/identity/auth"
	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	"github.com/agentydragon/ducktape/agentplane/policy/client/reader"
	identitypb "github.com/agentydragon/ducktape/agentplane/proto/identity"
	"github.com/agentydragon/ducktape/agentplane/watchhealth"
	"github.com/google/uuid"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/emptypb"
	"google.golang.org/protobuf/types/known/timestamppb"
)

// Decisions reads a subject's retained decisions; a nil subject selects the refusals that never
// authenticated.
type Decisions interface {
	Recent(ctx context.Context, subject decision.Subject) ([]decision.Record, error)
	ByEventIDs(ctx context.Context, eventIDs []uuid.UUID) ([]decision.Record, error)
	Readable(ctx context.Context) error
	Window() history.Window
}

// Changes follows decision commits; see history.Changes.Follow.
type Changes interface {
	Follow(ctx context.Context, subject decision.Subject, changed func(history.Change) error) error
}

// HistoryHealth reports the decision writer's counters.
type HistoryHealth interface {
	Health() history.Health
}

// Index is read once per call, so the verdict and the failures it rests on agree.
type Index interface {
	Status() watchhealth.Status
}

// Service is the admin gRPC API. Methods admits its callers.
type Service struct {
	watchWriteTimeout time.Duration
	egressadminpb.UnimplementedEgressAdminServiceServer
	decisions     Decisions
	changes       Changes
	windows       *decisionWindows
	historyHealth HistoryHealth
	index         Index
	credentials   *policy.Index
	draining      context.Context
	drain         context.CancelFunc
}

// ServiceOptions are what a Service reads.
type ServiceOptions struct {
	WatchWriteTimeout     time.Duration
	WindowSubscriberQueue int

	Decisions     Decisions
	Changes       Changes
	HistoryHealth HistoryHealth
	Index         Index
	Credentials   *policy.Index
}

// Methods admits exact service peers to EgressAdmin's read methods, and workloads, as their Identity, to the unary
// ones.
func Methods(serviceCallers []string, workloads auth.SubjectResolver) (auth.Methods, error) {
	services, err := auth.Services(serviceCallers)
	if err != nil {
		return nil, err
	}
	unary, err := auth.AnySubject(workloads).AllowServiceCallers(serviceCallers)
	if err != nil {
		return nil, err
	}
	return auth.Methods{
		egressadminpb.EgressAdminService_ListDecisions_FullMethodName:    unary,
		egressadminpb.EgressAdminService_WatchDecisions_FullMethodName:   services,
		egressadminpb.EgressAdminService_GetHealth_FullMethodName:        unary,
		egressadminpb.EgressAdminService_WatchCredentials_FullMethodName: services,
	}, nil
}

func NewService(options ServiceOptions) *Service {
	draining, drain := context.WithCancel(context.Background())
	var windows *decisionWindows
	if options.Decisions != nil && options.Changes != nil {
		windows = newDecisionWindows(options.Decisions, options.Changes, options.WindowSubscriberQueue)
	}
	return &Service{
		watchWriteTimeout: cmp.Or(options.WatchWriteTimeout, 5*time.Second),
		decisions:         options.Decisions, changes: options.Changes, historyHealth: options.HistoryHealth,
		index: options.Index, credentials: options.Credentials, draining: draining, drain: drain,
		windows: windows,
	}
}

// Drain ends every open watch, so a shutdown that waits for open calls is not held up until their leases.
func (s *Service) Drain() { s.drain() }

var errHistoryUnavailable = status.Error(codes.Unavailable, "decision-history-unavailable")

// historyFailure answers a failed history read. The error can carry connection details; the response
// and the log name only its type.
func historyFailure(err error) error {
	slog.Warn("decision history read failed", "error_type", fmt.Sprintf("%T", err))
	return errHistoryUnavailable
}

// GetHealth combines policy health and admission write availability into the readiness verdict.
func (s *Service) GetHealth(ctx context.Context, _ *egressadminpb.GetHealthRequest) (*egressadminpb.GetHealthResponse, error) {
	index := s.index.Status()
	counters := s.historyHealth.Health()
	failing := make([]*egressadminpb.KindFailure, 0, len(index.Failing))
	for kind, failure := range index.Failing {
		failing = append(failing, &egressadminpb.KindFailure{Kind: kindOf(kind), Error: failure.Error, Since: timestamppb.New(failure.Since)})
	}
	slices.SortFunc(failing, func(a, b *egressadminpb.KindFailure) int { return cmp.Compare(a.GetKind(), b.GetKind()) })
	return &egressadminpb.GetHealthResponse{
		Ready: readyOf(index, counters.Available), Synced: index.Synced, Draining: index.Draining,
		DecisionHistory: &egressadminpb.DecisionHistoryHealth{
			Accepted: int64(counters.Accepted), Acknowledged: int64(counters.Acknowledged),
			DroppedOverflow: int64(counters.DroppedOverflow), DroppedUnavailable: int64(counters.DroppedUnavailable),
			DroppedExpired: int64(counters.DroppedExpired), DroppedShutdown: int64(counters.DroppedShutdown),
			WriteFailures: int64(counters.WriteFailures), CleanupFailures: int64(counters.CleanupFailures),
			Available: counters.Available, Queued: int64(counters.Queued), WriterRunning: counters.WriterRunning,
		},
		Failing: failing,
	}, nil
}

func (s *Service) ListDecisions(ctx context.Context, request *egressadminpb.ListDecisionsRequest) (*egressadminpb.ListDecisionsResponse, error) {
	subject, err := subjectOf(request.GetFilter())
	if err != nil {
		return nil, err
	}
	if err := s.requireReadable(ctx, subject); err != nil {
		return nil, err
	}
	records, err := s.decisions.Recent(ctx, subject)
	if err != nil {
		return nil, historyFailure(err)
	}
	return &egressadminpb.ListDecisionsResponse{Decisions: decisionsOf(records)}, nil
}

// WatchDecisions opens with an upsert of each decision in the recent window, then caught_up, then
// sends changes to the window, each followed by caught_up. A quiet feed repeats caught_up only after
// the history read succeeds. It ends with reconnect_required when the service drains; no watch lease
// interrupts a healthy stream.
func (s *Service) WatchDecisions(request *egressadminpb.WatchDecisionsRequest, stream grpc.ServerStreamingServer[egressadminpb.WatchDecisionsResponse]) error {
	return s.watchDecisions(request, stream, auth.RevalidateStream)
}

func (s *Service) watchDecisions(request *egressadminpb.WatchDecisionsRequest, stream grpc.ServerStreamingServer[egressadminpb.WatchDecisionsResponse], revalidate func(context.Context) error) error {
	ctx := stream.Context()
	subject, err := subjectOf(request.GetFilter())
	if err != nil {
		return err
	}
	watchCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	defer context.AfterFunc(s.draining, cancel)()
	// The drain cancels watchCtx, so the planned end is written on the call's own context.
	reconnect := func() error {
		err := streaming.SendWithin(ctx, s.watchWriteTimeout, stream.Send, &egressadminpb.WatchDecisionsResponse{
			Frame: &egressadminpb.WatchDecisionsResponse_ReconnectRequired{ReconnectRequired: &emptypb.Empty{}},
		})
		if errors.Is(err, streaming.ErrSendTimeout) {
			return status.Error(codes.DeadlineExceeded, "decision watch write deadline expired")
		}
		return err
	}
	if s.windows == nil {
		return historyFailure(errors.New("decision history feed is unavailable"))
	}
	subscription, snapshot, err := s.windows.subscribe(watchCtx, subject)
	if err != nil {
		if ctx.Err() != nil {
			return status.FromContextError(ctx.Err()).Err()
		}
		if s.draining.Err() != nil {
			return reconnect()
		}
		return historyFailure(err)
	}
	defer s.windows.unsubscribe(subject, subscription)
	if err := revalidate(ctx); err != nil {
		return err
	}
	send := func(frame *egressadminpb.WatchDecisionsResponse) error {
		return streaming.SendWithin(watchCtx, s.watchWriteTimeout, stream.Send, frame)
	}
	if err := sendWindowChange(send, windowUpdate{added: snapshot}); err != nil {
		return watchWriteError(ctx, s.draining, err)
	}
	ticker := time.NewTicker(5 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return status.FromContextError(ctx.Err()).Err()
		case <-s.draining.Done():
			return reconnect()
		case <-ticker.C:
			if err := revalidate(ctx); err != nil {
				return err
			}
		case <-subscription.done:
			if s.draining.Err() != nil {
				return reconnect()
			}
			if subscription.err == nil {
				subscription.err = errors.New("decision history feed ended")
			}
			return historyFailure(subscription.err)
		case update := <-subscription.updates:
			if err := revalidate(ctx); err != nil {
				return err
			}
			if err := sendWindowChange(send, update); err != nil {
				return watchWriteError(ctx, s.draining, err)
			}
		}
	}
}

// sendWindowChange sends a change's removals and additions, then caught_up; a heartbeat has neither.
func sendWindowChange(send func(*egressadminpb.WatchDecisionsResponse) error, update windowUpdate) error {
	for _, eventID := range update.removed {
		if err := send(&egressadminpb.WatchDecisionsResponse{Frame: &egressadminpb.WatchDecisionsResponse_Removed{
			Removed: &egressadminpb.DecisionRemoval{EventId: eventID},
		}}); err != nil {
			return err
		}
	}
	for _, item := range update.added {
		if err := send(&egressadminpb.WatchDecisionsResponse{Frame: &egressadminpb.WatchDecisionsResponse_Upsert{Upsert: item}}); err != nil {
			return err
		}
	}
	return send(&egressadminpb.WatchDecisionsResponse{Frame: &egressadminpb.WatchDecisionsResponse_CaughtUp{CaughtUp: &emptypb.Empty{}}})
}

func watchWriteError(ctx, draining context.Context, err error) error {
	if ctx.Err() != nil {
		return status.FromContextError(ctx.Err()).Err()
	}
	if draining.Err() != nil {
		return nil
	}
	if errors.Is(err, streaming.ErrSendTimeout) {
		return status.Error(codes.DeadlineExceeded, "decision watch write deadline expired")
	}
	return err
}

// windowChange compares bounded windows by their durable event identity. This also reports
// late commits and expiry, which cannot safely be represented by an advancing timestamp cursor.
func windowChange(previous, current []*egressadminpb.Decision) windowUpdate {
	old := make(map[string]bool, len(previous))
	fresh := make(map[string]bool, len(current))
	for _, item := range previous {
		old[item.GetEventId()] = true
	}
	for _, item := range current {
		fresh[item.GetEventId()] = true
	}
	var update windowUpdate
	for _, item := range current {
		if !old[item.GetEventId()] {
			update.added = append(update.added, item)
		}
	}
	for _, item := range previous {
		if !fresh[item.GetEventId()] {
			update.removed = append(update.removed, item.GetEventId())
		}
	}
	return update
}

// requireReadable gives direct readers and Actions acting as an Egress admin the full decision scope.
// Other Identities can only read their own decisions.
func (s *Service) requireReadable(ctx context.Context, subject decision.Subject) error {
	admission, err := auth.Admitted(ctx)
	if err != nil {
		return err
	}
	var uid string
	switch caller := admission.(type) {
	case auth.ServiceAdmission:
		return nil
	case auth.DelegatedServiceIdentityAdmission:
		uid = caller.EffectiveCaller.UID
		if caller.Actor.SPIFFEID == peertls.ActionsURI && caller.Provenance.GetAction() != nil && s.credentials.IsEgressAdmin(uid) {
			return nil
		}
	case auth.IdentityAdmission:
		uid = caller.Caller.Identity.UID
	default:
		return status.Error(codes.PermissionDenied, "decisions caller is not admitted")
	}
	if own, ok := subject.(decision.Identity); ok && own.UID == uid {
		return nil
	}
	return status.Error(codes.PermissionDenied, "an Identity reads only its own decisions")
}

// subjectOf is the decisions' subject the filter selects; nil selects the refusals that never
// authenticated.
func subjectOf(filter *egressadminpb.DecisionFilter) (decision.Subject, error) {
	switch scope := filter.GetScope().(type) {
	case *egressadminpb.DecisionFilter_Subject:
		if scope.Subject.GetNamespace() == "" || scope.Subject.GetName() == "" {
			return nil, status.Error(codes.InvalidArgument, "subject needs a namespace and a name")
		}
		return decision.ServiceAccount{Namespace: scope.Subject.GetNamespace(), Name: scope.Subject.GetName()}, nil
	case *egressadminpb.DecisionFilter_IdentityUid:
		if scope.IdentityUid == "" {
			return nil, status.Error(codes.InvalidArgument, "exact identity needs a UID")
		}
		return decision.Identity{UID: scope.IdentityUid}, nil
	case *egressadminpb.DecisionFilter_Unauthenticated:
		return nil, nil
	default:
		return nil, status.Error(codes.InvalidArgument, "filter must select a subject, an exact identity or the unauthenticated")
	}
}

func decisionsOf(records []decision.Record) []*egressadminpb.Decision {
	decisions := make([]*egressadminpb.Decision, len(records))
	for i, record := range records {
		decisions[i] = &egressadminpb.Decision{
			EventId: record.EventID.String(), At: timestamppb.New(record.At), Method: record.Method, Host: record.Host, Port: int32(record.Port),
			Outcome: outcomeOf(record.Outcome), Binding: record.Binding, Policy: record.Policy,
			Substituted: record.Substituted, Address: record.Address,
		}
		if identity, ok := record.Subject.(decision.Identity); ok {
			decisions[i].IdentityUid = identity.UID
		}
		if record.Impersonated != nil {
			decisions[i].Impersonated = &identitypb.ServiceAccount{
				Namespace: record.Impersonated.Namespace, Name: record.Impersonated.Name,
			}
		}
		if record.Reason != nil {
			decisions[i].Reason = reasonOf(*record.Reason).Enum()
		}
		if record.Rule != nil {
			decisions[i].Rule = proto.Int32(int32(*record.Rule))
		}
	}
	return decisions
}

func outcomeOf(outcome decision.Outcome) egressadminpb.Decision_Outcome {
	switch outcome {
	case decision.Allow:
		return egressadminpb.Decision_OUTCOME_ALLOW
	case decision.Deny:
		return egressadminpb.Decision_OUTCOME_DENY
	}
	// A replica of a newer release may have recorded an outcome this one does not name.
	return egressadminpb.Decision_OUTCOME_UNSPECIFIED
}

func reasonOf(reason decision.Reason) egressadminpb.Decision_Reason {
	switch reason {
	case decision.TokenMissing:
		return egressadminpb.Decision_REASON_TOKEN_MISSING
	case decision.TokenRejected:
		return egressadminpb.Decision_REASON_TOKEN_REJECTED
	case decision.PodMismatch:
		return egressadminpb.Decision_REASON_POD_MISMATCH
	case decision.NoBinding:
		return egressadminpb.Decision_REASON_NO_BINDING
	case decision.NoRule:
		return egressadminpb.Decision_REASON_NO_RULE
	case decision.InvalidBody:
		return egressadminpb.Decision_REASON_INVALID_BODY
	case decision.PlaceholderUnresolved:
		return egressadminpb.Decision_REASON_PLACEHOLDER_UNRESOLVED
	case decision.CredentialUnavailable:
		return egressadminpb.Decision_REASON_CREDENTIAL_UNAVAILABLE
	case decision.ImpersonationForbidden:
		return egressadminpb.Decision_REASON_IMPERSONATION_FORBIDDEN
	case decision.AddressForbidden:
		return egressadminpb.Decision_REASON_ADDRESS_FORBIDDEN
	case decision.HostUnresolved:
		return egressadminpb.Decision_REASON_HOST_UNRESOLVED
	case decision.Unavailable:
		return egressadminpb.Decision_REASON_UNAVAILABLE
	}
	// A replica of a newer release may have recorded a reason this one does not name.
	return egressadminpb.Decision_REASON_UNKNOWN
}

func kindOf(kind watchhealth.Kind) egressadminpb.KindFailure_Kind {
	switch kind {
	case reader.PolicySets:
		return egressadminpb.KindFailure_KIND_POLICY_SETS
	case reader.PolicyBindings:
		return egressadminpb.KindFailure_KIND_POLICY_BINDINGS
	case reader.Identities:
		return egressadminpb.KindFailure_KIND_IDENTITIES
	case policy.Credentials:
		return egressadminpb.KindFailure_KIND_EGRESS_CREDENTIALS
	case policy.Secrets:
		return egressadminpb.KindFailure_KIND_SECRETS
	}
	// The informers' kinds are named by request path; its error says which request failed.
	return egressadminpb.KindFailure_KIND_UNKNOWN
}
