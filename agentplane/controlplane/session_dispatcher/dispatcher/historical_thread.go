package dispatcher

import (
	"context"
	"encoding/base64"
	"errors"

	dispatcherpb "github.com/agentydragon/ducktape/agentplane/controlplane/session_dispatcher/dispatcher/api/session/session_dispatcherpb"
	"github.com/agentydragon/ducktape/agentplane/controlplane/session_dispatcher/dispatcher/internal/resumetoken"
	"github.com/agentydragon/ducktape/agentplane/controlplane/session_dispatcher/internal/store"
	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/emptypb"
)

func isAppCaller(caller store.Caller) bool {
	service, ok := caller.(store.ServiceCaller)
	return ok && service.SPIFFEID == peertls.AppURI
}

func (s *Service) requireHistoricalThreadAccess(ctx context.Context) error {
	caller, err := s.caller(ctx)
	if err != nil {
		return err
	}
	if !isAppCaller(caller) {
		return status.Error(codes.PermissionDenied, "historical Threads require the App service")
	}
	return nil
}

func describeHistoricalThread(row store.HistoricalThread) *dispatcherpb.HistoricalThread {
	return &dispatcherpb.HistoricalThread{SessionId: row.SessionID, Archived: row.Archived}
}

func (s *Service) ArchiveHistoricalThread(ctx context.Context, request *dispatcherpb.ArchiveHistoricalThreadRequest) (*dispatcherpb.ArchiveHistoricalThreadResponse, error) {
	thread, err := s.setHistoricalThreadArchived(ctx, request.GetSessionId(), true)
	if err != nil {
		return nil, err
	}
	return &dispatcherpb.ArchiveHistoricalThreadResponse{Thread: thread}, nil
}

func (s *Service) UnarchiveHistoricalThread(ctx context.Context, request *dispatcherpb.UnarchiveHistoricalThreadRequest) (*dispatcherpb.UnarchiveHistoricalThreadResponse, error) {
	thread, err := s.setHistoricalThreadArchived(ctx, request.GetSessionId(), false)
	if err != nil {
		return nil, err
	}
	return &dispatcherpb.UnarchiveHistoricalThreadResponse{Thread: thread}, nil
}

func (s *Service) setHistoricalThreadArchived(ctx context.Context, id string, archived bool) (*dispatcherpb.HistoricalThread, error) {
	if err := s.requireHistoricalThreadAccess(ctx); err != nil {
		return nil, err
	}
	if err := canonicalSessionID(id); err != nil {
		return nil, err
	}
	row, err := s.Store.SetHistoricalThreadArchived(ctx, id, archived)
	if errors.Is(err, store.ErrNotFound) {
		return nil, status.Error(codes.NotFound, "historical Thread not found")
	}
	if err != nil {
		return nil, apiError(err)
	}
	return describeHistoricalThread(*row), nil
}

func (s *Service) ListHistoricalThreads(ctx context.Context, request *dispatcherpb.ListHistoricalThreadsRequest) (*dispatcherpb.ListHistoricalThreadsResponse, error) {
	if err := s.requireHistoricalThreadAccess(ctx); err != nil {
		return nil, err
	}
	limit, after, err := sessionListPage(request.GetLimit(), request.GetPageToken())
	if err != nil {
		return nil, err
	}
	rows, err := s.Store.ListHistoricalThreads(ctx, after, int(limit)+1)
	if err != nil {
		return nil, apiError(err)
	}
	response := &dispatcherpb.ListHistoricalThreadsResponse{}
	if len(rows) > int(limit) {
		rows = rows[:limit]
		response.NextPageToken = base64.RawURLEncoding.EncodeToString([]byte(rows[len(rows)-1].SessionID))
	}
	for _, row := range rows {
		response.Threads = append(response.Threads, describeHistoricalThread(row))
	}
	return response, nil
}

func (s *Service) WatchHistoricalThreads(request *dispatcherpb.WatchHistoricalThreadsRequest, stream grpc.ServerStreamingServer[dispatcherpb.WatchHistoricalThreadsResponse]) error {
	if err := s.requireHistoricalThreadAccess(stream.Context()); err != nil {
		return err
	}
	watch := currentRecordWatch[store.HistoricalThread, dispatcherpb.WatchHistoricalThreadsResponse]{
		key:          "historical_threads",
		digest:       resumetoken.Digest([]byte("historical_threads:app")),
		counterQuery: "SELECT version FROM historical_thread_watch_version WHERE singleton",
		rows:         s.Store.HistoricalThreadsAfter,
		rowFrame: func(row store.HistoricalThread) (*dispatcherpb.WatchHistoricalThreadsResponse, int64, error) {
			return &dispatcherpb.WatchHistoricalThreadsResponse{Frame: &dispatcherpb.WatchHistoricalThreadsResponse_Thread{Thread: describeHistoricalThread(row)}}, row.Version, nil
		},
		caughtUp: func() *dispatcherpb.WatchHistoricalThreadsResponse {
			return &dispatcherpb.WatchHistoricalThreadsResponse{Frame: &dispatcherpb.WatchHistoricalThreadsResponse_CaughtUp{CaughtUp: &dispatcherpb.CaughtUp{}}}
		},
		reconnect: func() *dispatcherpb.WatchHistoricalThreadsResponse {
			return &dispatcherpb.WatchHistoricalThreadsResponse{Frame: &dispatcherpb.WatchHistoricalThreadsResponse_ReconnectRequired{ReconnectRequired: &emptypb.Empty{}}}
		},
		setToken: func(frame *dispatcherpb.WatchHistoricalThreadsResponse, token string) { frame.ResumeToken = token },
	}
	return watch.run(s, request.GetResumeToken(), stream)
}
