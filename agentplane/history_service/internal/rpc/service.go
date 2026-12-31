// Package rpc serves the History Service's HistoryService gRPC API: the reads of retained Session history and
// of its folded Session views, raw entry follows and summary change watches.
//
// Methods admits a live workload SVID subject. An Identity reads its own Sessions and those covered by session_access: a public Session UUID is not itself authority to read a transcript.
package rpc

import (
	"context"
	"errors"
	"log/slog"
	"maps"
	"time"

	"github.com/agentydragon/ducktape/agentplane/policy/client/reader"
	"github.com/agentydragon/ducktape/agentplane/policy/client/sessionaccess"
	"google.golang.org/grpc"

	historypb "github.com/agentydragon/ducktape/agentplane/history_service/api/history_servicepb"
	"github.com/agentydragon/ducktape/agentplane/history_service/internal/reads"
	"github.com/agentydragon/ducktape/agentplane/history_service/internal/storage"
	"github.com/agentydragon/ducktape/agentplane/identity/auth"
	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	"github.com/agentydragon/ducktape/agentplane/postgres/wakeups"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// Service is the HistoryService server.
type Service struct {
	historypb.UnimplementedHistoryServiceServer
	reader         *reads.Reader
	access         func(reader.Identity) sessionaccess.Scope
	actionAdmin    func(reader.Identity) bool
	wakeups        *wakeups.Hub
	requestTimeout time.Duration
	lease          time.Duration
	draining       context.Context
	drain          context.CancelFunc
}

// Options are what a Service reads.
type Options struct {
	Reader *reads.Reader
	Access func(reader.Identity) sessionaccess.Scope
	// ActionAdmin checks a History admin grant for an effective Action caller.
	ActionAdmin func(reader.Identity) bool
	// Wakeups listens to raw history, summary changes and Sessions.
	Wakeups *wakeups.Hub
	// RequestTimeout bounds a call's backend work and each write to a watch or follow stream.
	RequestTimeout time.Duration
	// WatchLease ends each watch and follow after this long: a stream is admitted once, so the lease bounds
	// how long a revoked caller credential keeps reading.
	WatchLease time.Duration
}

// Methods admits workload SVID subjects on every ReadMethods RPC; exact service peers require explicit service
// caller rules.
func Methods(subjects auth.SubjectResolver) auth.Methods {
	rule := auth.AnySubject(subjects)
	methods := auth.Methods{}
	for _, method := range ReadMethods() {
		methods[method] = rule
	}
	return methods
}

// ReadMethods returns the exact read surface whose service callers and delegators may be configured.
func ReadMethods() []string {
	return []string{
		historypb.HistoryService_ReadSessionEvents_FullMethodName,
		historypb.HistoryService_FollowSession_FullMethodName,
		historypb.HistoryService_ListSessionTurns_FullMethodName,
		historypb.HistoryService_ReadEventBodies_FullMethodName,
		historypb.HistoryService_ReadSessionObservations_FullMethodName,
		historypb.HistoryService_GetSessionSummary_FullMethodName,
		historypb.HistoryService_BatchGetSessionSummaries_FullMethodName,
		historypb.HistoryService_ReadSessionViewEntities_FullMethodName,
		historypb.HistoryService_ReadEntityEvidence_FullMethodName,
		historypb.HistoryService_ReadNativeFrames_FullMethodName,
		historypb.HistoryService_FindSessions_FullMethodName,
		historypb.HistoryService_WatchSessionSummaries_FullMethodName,
	}
}

func NewService(options Options) *Service {
	draining, drain := context.WithCancel(context.Background())
	return &Service{
		reader: options.Reader, access: options.Access, actionAdmin: options.ActionAdmin, wakeups: options.Wakeups,
		requestTimeout: options.RequestTimeout, lease: options.WatchLease, draining: draining, drain: drain,
	}
}

// Drain ends every open watch and follow, so a shutdown that waits for open calls is not held up until their leases.
func (s *Service) Drain() { s.drain() }

func (s *Service) scopedReader(ctx context.Context) (*reads.Reader, func() bool, error) {
	admission, err := auth.Admitted(ctx)
	if err != nil {
		return nil, nil, err
	}
	var caller reader.Identity
	switch identity := admission.(type) {
	case auth.IdentityAdmission:
		caller = reader.Identity{UID: identity.Caller.Identity.UID}
	case auth.ServiceAdmission:
		return s.reader.WithReadScope(storage.AllSessions()), nil, nil
	case auth.DelegatedServiceIdentityAdmission:
		caller = reader.Identity{UID: identity.EffectiveCaller.UID}
		if identity.Actor.SPIFFEID == peertls.ActionsURI && identity.Provenance.GetAction() != nil && s.actionAdmin != nil && s.actionAdmin(caller) {
			return s.reader.WithReadScope(storage.AllSessions()), func() bool { return s.actionAdmin(caller) }, nil
		}
	default:
		return s.reader.WithReadScope(storage.ReadScope{}), nil, nil
	}
	if s.access == nil {
		return s.reader.WithReadScope(storage.OwnedByIdentity(storage.Identity{UID: caller.UID})), nil, nil
	}
	scope := s.access(caller)
	var owners []storage.Identity
	for owner := range scope {
		if scope.Allows(owner, sessionaccess.Read) {
			owners = append(owners, storage.Identity{UID: owner.UID})
		}
	}
	// A stream pins its original view. Stop before sending any more data if a
	// grant was withdrawn while waiting for or constructing the next frame.
	current := func() bool { return maps.Equal(scope, s.access(caller)) }
	return s.reader.WithReadScope(storage.OwnedByIdentities(owners)), current, nil
}

type scopedStream[T any] struct {
	grpc.ServerStreamingServer[T]
	current func() bool
}

func (s scopedStream[T]) Send(frame *T) error {
	if s.current != nil && !s.current() {
		return status.Error(codes.PermissionDenied, "Session access changed; reopen the stream")
	}
	return s.ServerStreamingServer.Send(frame)
}

// serve runs read, a method of the caller's scoped Reader, under the request timeout.
func serve[Request, Response any](ctx context.Context, s *Service, request *Request, read func(*reads.Reader, context.Context, *Request) (*Response, error)) (*Response, error) {
	reader, _, err := s.scopedReader(ctx)
	if err != nil {
		return nil, failure(ctx, err)
	}
	ctx, cancel := context.WithTimeout(ctx, s.requestTimeout)
	defer cancel()
	response, err := read(reader, ctx, request)
	if err != nil {
		return nil, failure(ctx, err)
	}
	return response, nil
}

func (s *Service) ReadSessionEvents(ctx context.Context, request *historypb.ReadSessionEventsRequest) (*historypb.ReadSessionEventsResponse, error) {
	return serve(ctx, s, request, (*reads.Reader).ReadSessionEvents)
}

func (s *Service) ListSessionTurns(ctx context.Context, request *historypb.ListSessionTurnsRequest) (*historypb.ListSessionTurnsResponse, error) {
	return serve(ctx, s, request, (*reads.Reader).ListSessionTurns)
}

func (s *Service) ReadEventBodies(ctx context.Context, request *historypb.ReadEventBodiesRequest) (*historypb.ReadEventBodiesResponse, error) {
	return serve(ctx, s, request, (*reads.Reader).ReadEventBodies)
}

func (s *Service) ReadSessionObservations(ctx context.Context, request *historypb.ReadSessionObservationsRequest) (*historypb.ReadSessionObservationsResponse, error) {
	return serve(ctx, s, request, (*reads.Reader).ReadSessionObservations)
}

func (s *Service) GetSessionSummary(ctx context.Context, request *historypb.GetSessionSummaryRequest) (*historypb.GetSessionSummaryResponse, error) {
	summary, err := serve(ctx, s, request, (*reads.Reader).GetSessionSummary)
	if err != nil {
		return nil, err
	}
	return &historypb.GetSessionSummaryResponse{Summary: summary}, nil
}

func (s *Service) BatchGetSessionSummaries(ctx context.Context, request *historypb.BatchGetSessionSummariesRequest) (*historypb.BatchGetSessionSummariesResponse, error) {
	return serve(ctx, s, request, (*reads.Reader).BatchGetSessionSummaries)
}

func (s *Service) FindSessions(ctx context.Context, request *historypb.FindSessionsRequest) (*historypb.FindSessionsResponse, error) {
	return serve(ctx, s, request, (*reads.Reader).FindSessions)
}

func (s *Service) ReadSessionViewEntities(ctx context.Context, request *historypb.ReadSessionViewEntitiesRequest) (*historypb.ReadSessionViewEntitiesResponse, error) {
	return serve(ctx, s, request, (*reads.Reader).ReadSessionViewEntities)
}

func (s *Service) ReadEntityEvidence(ctx context.Context, request *historypb.ReadEntityEvidenceRequest) (*historypb.ReadEntityEvidenceResponse, error) {
	return serve(ctx, s, request, (*reads.Reader).ReadEntityEvidence)
}

func (s *Service) ReadNativeFrames(ctx context.Context, request *historypb.ReadNativeFramesRequest) (*historypb.ReadNativeFramesResponse, error) {
	return serve(ctx, s, request, (*reads.Reader).ReadNativeFrames)
}

// failure answers a failed call. The client gets a fixed message per kind of failure: no SQL, bearer or
// Kubernetes response text reaches it. The cause is logged where the message names none.
func failure(ctx context.Context, err error) error {
	switch {
	case status.Code(err) != codes.Unknown:
		// A failure already answered.
		return err
	case errors.Is(err, storage.ErrNotFound):
		return status.Error(codes.NotFound, "session history not found")
	case errors.Is(err, reads.ErrEvidenceNotFound):
		return status.Error(codes.NotFound, "entity evidence not found")
	case errors.Is(err, reads.ErrScopeReset):
		return status.Error(codes.FailedPrecondition, "Session view projection epoch was reset")
	case errors.Is(err, reads.ErrInvalidStoredEntity):
		// A stored row outside the published view contract is a server fault, not a bad request.
		slog.Error("stored Session view entity failed validation", "error", err)
		return status.Error(codes.Internal, "stored Session view entity is invalid")
	case errors.Is(err, storage.ErrInvalidArgument):
		return status.Error(codes.InvalidArgument, "invalid session history request")
	case errors.Is(err, storage.ErrOutOfRange):
		return status.Error(codes.OutOfRange, "cursor beyond committed session history")
	case errors.Is(err, storage.ErrEntryTooLarge):
		return status.Error(codes.ResourceExhausted, err.Error())
	case errors.Is(ctx.Err(), context.DeadlineExceeded):
		return status.Error(codes.DeadlineExceeded, "history read deadline expired")
	case ctx.Err() != nil:
		return status.FromContextError(ctx.Err()).Err()
	default:
		slog.Warn("history read failed", "error", err)
		return status.Error(codes.Unavailable, "history or authentication unavailable")
	}
}
