package dispatcher

import (
	"context"
	"encoding/json"
	"errors"

	dispatcherpb "github.com/agentydragon/ducktape/agentplane/controlplane/session_dispatcher/api/session_dispatcherpb"
	"github.com/agentydragon/ducktape/agentplane/controlplane/session_dispatcher/dispatcher/internal/resumetoken"
	"github.com/agentydragon/ducktape/agentplane/controlplane/session_dispatcher/internal/store"
	"github.com/agentydragon/ducktape/agentplane/grpc/rpcerror"
	"github.com/agentydragon/ducktape/agentplane/grpc/streaming"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/emptypb"
)

// Session notifications carry only a routing key, never Session data or instructions.
func sessionWatchKey(caller store.Caller) string {
	// CLEANUP(added 2026-12-30): The migration that drops session_record.execution_identity_name recreates
	//   version_session_write() without the identity:<name>:<UID> notification 00083 keeps for the previous image.
	if identity, ok := caller.(store.IdentityCaller); ok && len(identity.AdditionalOwners) == 0 {
		return "identity:" + identity.Identity.GetUid()
	}
	return "all"
}

func sessionWatchDigest(caller store.Caller) [32]byte {
	// The owner scope is the complete ListSessions filter. Service actors with the same read
	// scope share tokens; delegating to another Identity changes the digest.
	data, err := json.Marshal(struct {
		Resource string
		Scope    store.OwnerScope
	}{"sessions", store.ScopeOf(caller)})
	if err != nil {
		panic(err)
	} // OwnerScope holds only strings and booleans.
	return resumetoken.Digest(data)
}

// Recheck before sending even when a grant changes during a query.
type accessStream[T any] struct {
	grpc.ServerStreamingServer[T]
	service *Service
	caller  store.Caller
}

func (s accessStream[T]) Send(frame *T) error {
	current, err := s.service.readCaller(s.Context())
	if err != nil {
		return err
	}
	if sessionWatchDigest(current) != sessionWatchDigest(s.caller) {
		return status.Error(codes.PermissionDenied, "Session access changed; restart the watch")
	}
	return s.ServerStreamingServer.Send(frame)
}

func (s *Service) WatchSessions(request *dispatcherpb.WatchSessionsRequest, stream grpc.ServerStreamingServer[dispatcherpb.WatchSessionsResponse]) error {
	ctx := stream.Context()
	caller, err := s.readCaller(ctx)
	if err != nil {
		return err
	}
	stream = accessStream[dispatcherpb.WatchSessionsResponse]{stream, s, caller}
	watch := currentRecordWatch[*store.Session, dispatcherpb.WatchSessionsResponse]{
		key:         sessionWatchKey(caller),
		digest:      sessionWatchDigest(caller),
		highVersion: s.Store.SessionsWatchVersion,
		rows: func(ctx context.Context, last int64) ([]*store.Session, error) {
			return s.Store.SessionsAfter(ctx, last, caller)
		},
		rowFrame: func(session *store.Session) (*dispatcherpb.WatchSessionsResponse, int64, error) {
			resource, err := s.describeSession(ctx, session)
			return &dispatcherpb.WatchSessionsResponse{Frame: &dispatcherpb.WatchSessionsResponse_Session{Session: resource}}, session.Version, err
		},
		caughtUp: func() *dispatcherpb.WatchSessionsResponse {
			return &dispatcherpb.WatchSessionsResponse{Frame: &dispatcherpb.WatchSessionsResponse_CaughtUp{CaughtUp: &dispatcherpb.CaughtUp{}}}
		},
		reconnect: func() *dispatcherpb.WatchSessionsResponse {
			return &dispatcherpb.WatchSessionsResponse{Frame: &dispatcherpb.WatchSessionsResponse_ReconnectRequired{ReconnectRequired: &emptypb.Empty{}}}
		},
		setToken: func(frame *dispatcherpb.WatchSessionsResponse, token string) { frame.ResumeToken = token },
	}
	return watch.run(s, request.GetResumeToken(), stream)
}

// Sessions and historical Threads use independent committed version counters and notification keys.
// Both replay current rows in version order and checkpoint only records sent to this subscriber.
type currentRecordWatch[Row, Frame any] struct {
	key                 string
	highVersion         func(context.Context) (int64, error)
	digest              [32]byte
	rows                func(context.Context, int64) ([]Row, error)
	rowFrame            func(Row) (*Frame, int64, error)
	caughtUp, reconnect func() *Frame
	setToken            func(*Frame, string)
}

func (w currentRecordWatch[Row, Frame]) run(s *Service, token string, stream grpc.ServerStreamingServer[Frame]) error {
	ctx := stream.Context()
	last, err := resumetoken.Decode(token, w.digest)
	if err != nil {
		return status.Error(codes.InvalidArgument, err.Error())
	}
	if s.Hub == nil {
		return status.Error(codes.Unavailable, "record watch listener unavailable")
	}
	generation := s.Hub.Generation()
	// Subscribe before reading so a commit cannot fall between the read and subscription.
	changed, unsubscribe, err := s.Hub.SubscribeKey(store.SessionNotifyChannel, w.key)
	if err != nil {
		return rpcerror.Fail(ctx, codes.Unavailable, "record watch listener unavailable", err)
	}
	defer unsubscribe()
	if s.WatchLease <= 0 {
		return status.Error(codes.Internal, "watch lease must be positive")
	}
	leaseCtx, endLease := context.WithTimeout(ctx, s.WatchLease)
	defer endLease()
	high, err := w.highVersion(leaseCtx)
	if err != nil {
		return watchEnd(ctx, leaseCtx, apiError(err))
	}
	if last > high {
		return status.Error(codes.InvalidArgument, "watch resume version is ahead of stored records")
	}
	caughtUp := false
	send := func(sendCtx context.Context, frame *Frame) error {
		w.setToken(frame, resumetoken.Encode(last, w.digest))
		err := streaming.SendWithin(sendCtx, s.watchWriteTimeout(), stream.Send, frame)
		if errors.Is(err, streaming.ErrSendTimeout) {
			return status.Error(codes.DeadlineExceeded, "record watch write deadline expired")
		}
		return err
	}
	for {
		if current := s.Hub.Generation(); current != generation {
			generation, last, caughtUp = current, 0, false
		}
		if s.Hub.Connected() {
			rows, err := w.rows(leaseCtx, last)
			if err != nil {
				return watchEnd(ctx, leaseCtx, apiError(err))
			}
			for _, row := range rows {
				frame, version, err := w.rowFrame(row)
				if err != nil {
					return apiError(err)
				}
				last = version
				if err := send(leaseCtx, frame); err != nil {
					return watchEnd(ctx, leaseCtx, err)
				}
			}
			if len(rows) > 0 {
				continue
			}
			if !caughtUp && s.Hub.Connected() && s.Hub.Generation() == generation {
				if err := send(leaseCtx, w.caughtUp()); err != nil {
					return watchEnd(ctx, leaseCtx, err)
				}
				caughtUp = true
			}
		}
		select {
		case <-leaseCtx.Done():
			if ctx.Err() != nil {
				return ctx.Err()
			}
			return send(ctx, w.reconnect())
		case <-changed:
		}
	}
}
