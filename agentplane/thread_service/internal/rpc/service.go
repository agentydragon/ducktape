// Package rpc serves authored Threads to operators and agent Identities.
package rpc

import (
	"context"
	"database/sql"
	"errors"
	"log/slog"
	"strings"
	"time"

	"github.com/agentydragon/ducktape/agentplane/grpc/streaming"
	"github.com/agentydragon/ducktape/agentplane/identity/auth"
	"github.com/agentydragon/ducktape/agentplane/identity/auth/delegationconfig"
	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	"github.com/agentydragon/ducktape/agentplane/postgres/wakeups"
	delegationpb "github.com/agentydragon/ducktape/agentplane/proto/delegation"
	identitypb "github.com/agentydragon/ducktape/agentplane/proto/identity"
	pb "github.com/agentydragon/ducktape/agentplane/thread_service/api/threadspb"
	"github.com/agentydragon/ducktape/agentplane/thread_service/internal/store"
	"github.com/google/uuid"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/emptypb"
)

type Service struct {
	pb.UnimplementedThreadServiceServer
	Store store.Store
	// ActionAdmin checks the effective caller’s Threads admin grant.
	ActionAdmin func(auth.Identity) bool
	// Changes wakes the inventory and individual Thread watches on commits and LISTEN reconnects.
	Changes        *wakeups.Hub
	Timeout, Lease time.Duration
}

// Methods admits operators through the App, agents as themselves, and delegation's actors as an Identity on the methods
// it names and every Action method. Absent delegation admits no actor.
func Methods(subjects auth.SubjectResolver, identities auth.IdentityUIDReader, delegation *delegationconfig.ServiceDelegation) (auth.Methods, error) {
	operator, err := auth.Services([]string{peertls.AppURI})
	if err != nil {
		return nil, err
	}
	member, err := auth.AnySubject(subjects).AllowServiceCallers([]string{peertls.AppURI})
	if err != nil {
		return nil, err
	}
	m := auth.HealthMethods()
	m[pb.ThreadService_CreateThread_FullMethodName] = operator
	m[pb.ThreadService_SetThreadClosed_FullMethodName] = operator
	m[pb.ThreadService_RevokeParticipant_FullMethodName] = operator
	for _, method := range []string{
		pb.ThreadService_ListThreads_FullMethodName, pb.ThreadService_WatchThreads_FullMethodName,
		pb.ThreadService_WatchThread_FullMethodName, pb.ThreadService_ReadThread_FullMethodName,
		pb.ThreadService_ReadThreadMessage_FullMethodName, pb.ThreadService_PostThreadMessage_FullMethodName,
		pb.ThreadService_EditThreadMessage_FullMethodName,
	} {
		m[method] = member
	}
	if delegation == nil {
		return m, nil
	}
	return m.WithConfiguredDelegation(delegation, identities, &pb.ThreadService_ServiceDesc)
}

func caller(ctx context.Context) (store.Participant, error) {
	a, err := auth.Admitted(ctx)
	if err != nil {
		return store.Participant{}, err
	}
	var id auth.Identity
	switch c := a.(type) {
	case auth.ServiceAdmission:
		if c.Caller.SPIFFEID != peertls.AppURI {
			return store.Participant{}, status.Error(codes.PermissionDenied, "operator required")
		}
		return store.Participant{Operator: true}, nil
	case auth.IdentityAdmission:
		id = c.Caller.Identity
	case auth.DelegatedServiceIdentityAdmission:
		if !c.DirectTool && c.Provenance.GetAction() == nil {
			return store.Participant{}, status.Error(codes.PermissionDenied, "action provenance required")
		}
		id = c.EffectiveCaller
	default:
		return store.Participant{}, status.Error(codes.PermissionDenied, "participant required")
	}
	return store.Participant{Agent: &identitypb.Identity{Name: id.Name, Uid: id.UID}}, nil
}

func (s *Service) reader(ctx context.Context) (store.Participant, error) {
	p, err := caller(ctx)
	if err != nil || s.ActionAdmin == nil {
		return p, err
	}
	// WatchThread also calls ReadThread. Keep its membership scope.
	method, _ := grpc.Method(ctx)
	switch method {
	case pb.ThreadService_ListThreads_FullMethodName, pb.ThreadService_ReadThread_FullMethodName, pb.ThreadService_ReadThreadMessage_FullMethodName:
		p.AdminRead = s.adminAction(ctx) != nil
	}
	return p, nil
}

func (s *Service) adminAction(ctx context.Context) *delegationpb.ActionProvenance {
	if s.ActionAdmin == nil {
		return nil
	}
	admitted, err := auth.Admitted(ctx)
	if err != nil {
		return nil
	}
	action, ok := admitted.(auth.DelegatedServiceIdentityAdmission)
	if !ok || action.Actor.SPIFFEID != peertls.ActionsURI || action.Provenance.GetAction() == nil ||
		!s.ActionAdmin(action.EffectiveCaller) {
		return nil
	}
	return action.Provenance.GetAction()
}

func failure(err error) error {
	if err == nil {
		return nil
	}
	if errors.Is(err, sql.ErrNoRows) {
		return status.Error(codes.NotFound, "thread or message unavailable")
	}
	if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
		return status.FromContextError(err).Err()
	}
	if _, ok := status.FromError(err); ok {
		return err
	}
	slog.Error("Thread operation failed", "error", err)
	return status.Error(codes.Internal, "Thread database operation failed")
}

func valid(s string) bool {
	id, err := uuid.Parse(s)
	return err == nil && id != uuid.Nil && id.String() == s
}

func present(s string) bool { return strings.TrimSpace(s) != "" && !strings.ContainsRune(s, 0) }

func validAgent(a *identitypb.Identity) bool {
	return present(a.GetUid()) && (a.GetName() == "" || present(a.GetName()))
}

func page(n int32) int32 {
	if n == 0 {
		return 20
	}
	return n
}
func validLimit(n int32) bool { return n >= 0 && n <= 100 }

func (s *Service) CreateThread(ctx context.Context, r *pb.CreateThreadRequest) (*pb.CreateThreadResponse, error) {
	if !valid(r.ThreadId) || (r.Agent != nil && !validAgent(r.Agent)) {
		return nil, status.Error(codes.InvalidArgument, "expected thread UUID and, for an agent, its Identity UID")
	}
	ctx, cancel := context.WithTimeout(ctx, s.Timeout)
	defer cancel()
	t, err := s.Store.Create(ctx, r)
	return &pb.CreateThreadResponse{Thread: t}, failure(err)
}

func (s *Service) SetThreadClosed(ctx context.Context, r *pb.SetThreadClosedRequest) (*pb.SetThreadClosedResponse, error) {
	if !valid(r.ThreadId) || r.Closed == nil || r.ExpectedLifecycleVersion < 0 {
		return nil, status.Error(codes.InvalidArgument, "thread UUID, desired state and valid lifecycle version required")
	}
	ctx, cancel := context.WithTimeout(ctx, s.Timeout)
	defer cancel()
	return &pb.SetThreadClosedResponse{}, failure(s.Store.SetClosed(ctx, r))
}

func (s *Service) RevokeParticipant(ctx context.Context, r *pb.RevokeParticipantRequest) (*pb.RevokeParticipantResponse, error) {
	if !valid(r.ThreadId) || !validAgent(r.Agent) {
		return nil, status.Error(codes.InvalidArgument, "thread UUID and Identity UID required")
	}
	ctx, cancel := context.WithTimeout(ctx, s.Timeout)
	defer cancel()
	return &pb.RevokeParticipantResponse{}, failure(s.Store.Revoke(ctx, r))
}

func (s *Service) ListThreads(ctx context.Context, r *pb.ListThreadsRequest) (*pb.ListThreadsResponse, error) {
	if (r.AfterThreadId != "" && !valid(r.AfterThreadId)) || !validLimit(r.Limit) {
		return nil, status.Error(codes.InvalidArgument, "invalid cursor or limit")
	}
	p, err := s.reader(ctx)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, s.Timeout)
	defer cancel()
	out, err := s.Store.List(ctx, p, r.AfterThreadId, page(r.Limit), r.IncludeClosed)
	return out, failure(err)
}

func (s *Service) ReadThread(ctx context.Context, r *pb.ReadThreadRequest) (*pb.ReadThreadResponse, error) {
	if !valid(r.ThreadId) || r.GetBeforePosition() < 0 || r.GetAfterChange() < 0 || !validLimit(r.Limit) {
		return nil, status.Error(codes.InvalidArgument, "invalid thread, cursor or limit")
	}
	p, err := s.reader(ctx)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, s.Timeout)
	defer cancel()
	out, err := s.Store.Read(ctx, p, &pb.ReadThreadRequest{ThreadId: r.ThreadId, Cursor: r.Cursor, Limit: page(r.Limit)})
	return out, failure(err)
}

func (s *Service) ReadThreadMessage(ctx context.Context, r *pb.ReadThreadMessageRequest) (*pb.ReadThreadMessageResponse, error) {
	if !valid(r.ThreadId) || !valid(r.MessageId) || r.Revision < 0 {
		return nil, status.Error(codes.InvalidArgument, "invalid thread, message or revision")
	}
	p, err := s.reader(ctx)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, s.Timeout)
	defer cancel()
	m, err := s.Store.Get(ctx, p, r)
	return &pb.ReadThreadMessageResponse{Message: m}, failure(err)
}

func (s *Service) write(ctx context.Context, w store.Mutation) (*pb.Message, error) {
	if !valid(w.ThreadID) || !present(w.Key) || len(w.Key) > 200 || !present(w.Body) || len(w.Body) > 32768 {
		return nil, status.Error(codes.InvalidArgument, "thread UUID, key (1–200 bytes) and body (1–32768 bytes) required")
	}
	p, err := caller(ctx)
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, s.Timeout)
	defer cancel()
	if action := s.adminAction(ctx); action != nil {
		p.Operator = true
		w.Action = action
	}
	m, err := s.Store.Write(ctx, p, w)
	return m, failure(err)
}

func (s *Service) PostThreadMessage(ctx context.Context, r *pb.PostThreadMessageRequest) (*pb.PostThreadMessageResponse, error) {
	m, err := s.write(ctx, store.Mutation{ThreadID: r.ThreadId, Key: r.IdempotencyKey, Body: r.Body})
	return &pb.PostThreadMessageResponse{Message: m}, err
}

func (s *Service) EditThreadMessage(ctx context.Context, r *pb.EditThreadMessageRequest) (*pb.EditThreadMessageResponse, error) {
	if !valid(r.MessageId) || r.ExpectedRevision < 1 {
		return nil, status.Error(codes.InvalidArgument, "message UUID and positive revision required")
	}
	m, err := s.write(ctx, store.Mutation{ThreadID: r.ThreadId, Key: r.IdempotencyKey, Body: r.Body, MessageID: r.MessageId, Expected: r.ExpectedRevision})
	return &pb.EditThreadMessageResponse{Message: m}, err
}

func (s *Service) WatchThread(r *pb.WatchThreadRequest, stream grpc.ServerStreamingServer[pb.WatchThreadResponse]) error {
	ctx := stream.Context()
	// Subscribe before the first read so a commit during it wakes the next one.
	changed, unsubscribe, err := s.Changes.SubscribeKey(store.ChangesChannel, r.ThreadId)
	if err != nil {
		return status.Errorf(codes.Internal, "subscribe to Thread changes: %v", err)
	}
	defer unsubscribe()
	lease := time.NewTimer(s.Lease)
	defer lease.Stop()
	var checkpoint *pb.Thread
	cursor := r.AfterChange
	for {
		if err := auth.RevalidateStream(ctx); err != nil {
			return err
		}
		page, err := s.ReadThread(ctx, &pb.ReadThreadRequest{ThreadId: r.ThreadId, Cursor: &pb.ReadThreadRequest_AfterChange{AfterChange: cursor}})
		if err != nil {
			return err
		}
		for _, m := range page.Messages {
			if err := streaming.SendWithin(ctx, s.Timeout, stream.Send, &pb.WatchThreadResponse{Message: m}); err != nil {
				return err
			}
			cursor = m.Change
		}
		if cursor < page.Thread.LastChange {
			select {
			case <-lease.C:
				return nil
			default:
				continue
			}
		}
		if r.IncludeThread && !proto.Equal(checkpoint, page.Thread) {
			if err := streaming.SendWithin(ctx, s.Timeout, stream.Send, &pb.WatchThreadResponse{Thread: page.Thread}); err != nil {
				return err
			}
			checkpoint = page.Thread
		}
		select {
		case <-lease.C:
			return nil
		case <-ctx.Done():
			return ctx.Err()
		case <-changed:
		}
	}
}

// WatchThreads reselects the entire requested prefix: a change outside the
// window can displace its oldest Thread, and revocation can pull one back in.
func (s *Service) WatchThreads(r *pb.WatchThreadsRequest, stream grpc.ServerStreamingServer[pb.WatchThreadsResponse]) error {
	ctx := stream.Context()
	if r.Limit < 0 {
		return status.Error(codes.InvalidArgument, "invalid Thread window")
	}
	p, err := caller(ctx)
	if err != nil {
		return err
	}
	changed, stop, err := s.Changes.Subscribe(store.ChangesChannel)
	if err != nil {
		return status.Errorf(codes.Internal, "subscribe to Threads: %v", err)
	}
	defer stop()
	lease := time.NewTimer(s.Lease)
	defer lease.Stop()
	send := func(frame *pb.WatchThreadsResponse) error {
		return streaming.SendWithin(ctx, s.Timeout, stream.Send, frame)
	}
	var shown map[string]*pb.Thread
	for {
		if err := auth.RevalidateStream(ctx); err != nil {
			return err
		}
		if !s.Changes.Connected() {
			return status.Error(codes.Unavailable, "Thread listener disconnected")
		}
		read, cancel := context.WithTimeout(ctx, s.Timeout)
		list, err := s.Store.List(read, p, "", page(r.Limit), r.IncludeClosed)
		cancel()
		if err != nil {
			return failure(err)
		}
		next := make(map[string]*pb.Thread, len(list.Threads))
		dirty := shown == nil
		for _, t := range list.Threads {
			next[t.ThreadId] = t
			if proto.Equal(shown[t.ThreadId], t) {
				continue
			}
			dirty = true
			if err := send(&pb.WatchThreadsResponse{Frame: &pb.WatchThreadsResponse_Upsert{Upsert: t}}); err != nil {
				return err
			}
		}
		for id := range shown {
			if next[id] != nil {
				continue
			}
			dirty = true
			if err := send(&pb.WatchThreadsResponse{Frame: &pb.WatchThreadsResponse_Removed{Removed: id}}); err != nil {
				return err
			}
		}
		if dirty {
			if err := send(&pb.WatchThreadsResponse{Frame: &pb.WatchThreadsResponse_CaughtUp{CaughtUp: &emptypb.Empty{}}}); err != nil {
				return err
			}
		}
		shown = next
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-lease.C:
			return send(&pb.WatchThreadsResponse{Frame: &pb.WatchThreadsResponse_ReconnectRequired{ReconnectRequired: &emptypb.Empty{}}})
		case <-changed:
		}
	}
}
