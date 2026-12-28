package dispatcher

import (
	"context"
	"encoding/base64"
	"errors"

	dispatcherpb "github.com/agentydragon/ducktape/agentplane/controlplane/session_dispatcher/api/session_dispatcherpb"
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

func (s *Service) requireHistoricalSessionAccess(ctx context.Context) error {
	caller, err := s.caller(ctx)
	if err != nil {
		return err
	}
	if !isAppCaller(caller) {
		return status.Error(codes.PermissionDenied, "historical Sessions require the App service")
	}
	return nil
}

func describeHistoricalSession(row store.HistoricalSession) *dispatcherpb.HistoricalSession {
	return &dispatcherpb.HistoricalSession{SessionId: row.SessionID, Archived: row.Archived}
}

func (s *Service) ArchiveHistoricalSession(ctx context.Context, request *dispatcherpb.ArchiveHistoricalSessionRequest) (*dispatcherpb.ArchiveHistoricalSessionResponse, error) {
	session, err := s.setHistoricalSessionArchived(ctx, request.GetSessionId(), true)
	if err != nil {
		return nil, err
	}
	return &dispatcherpb.ArchiveHistoricalSessionResponse{Session: session}, nil
}

func (s *Service) UnarchiveHistoricalSession(ctx context.Context, request *dispatcherpb.UnarchiveHistoricalSessionRequest) (*dispatcherpb.UnarchiveHistoricalSessionResponse, error) {
	session, err := s.setHistoricalSessionArchived(ctx, request.GetSessionId(), false)
	if err != nil {
		return nil, err
	}
	return &dispatcherpb.UnarchiveHistoricalSessionResponse{Session: session}, nil
}

func (s *Service) setHistoricalSessionArchived(ctx context.Context, id string, archived bool) (*dispatcherpb.HistoricalSession, error) {
	if err := s.requireHistoricalSessionAccess(ctx); err != nil {
		return nil, err
	}
	if err := canonicalSessionID(id); err != nil {
		return nil, err
	}
	row, err := s.Store.SetHistoricalSessionArchived(ctx, id, archived)
	if errors.Is(err, store.ErrNotFound) {
		return nil, status.Error(codes.NotFound, "historical Session not found")
	}
	if err != nil {
		return nil, apiError(err)
	}
	return describeHistoricalSession(*row), nil
}

func (s *Service) ListHistoricalSessions(ctx context.Context, request *dispatcherpb.ListHistoricalSessionsRequest) (*dispatcherpb.ListHistoricalSessionsResponse, error) {
	if err := s.requireHistoricalSessionAccess(ctx); err != nil {
		return nil, err
	}
	limit, after, err := sessionListPage(request.GetLimit(), request.GetPageToken())
	if err != nil {
		return nil, err
	}
	rows, err := s.Store.ListHistoricalSessions(ctx, after, int(limit)+1)
	if err != nil {
		return nil, apiError(err)
	}
	response := &dispatcherpb.ListHistoricalSessionsResponse{}
	if len(rows) > int(limit) {
		rows = rows[:limit]
		response.NextPageToken = base64.RawURLEncoding.EncodeToString([]byte(rows[len(rows)-1].SessionID))
	}
	for _, row := range rows {
		response.Sessions = append(response.Sessions, describeHistoricalSession(row))
	}
	return response, nil
}

func (s *Service) WatchHistoricalSessions(request *dispatcherpb.WatchHistoricalSessionsRequest, stream grpc.ServerStreamingServer[dispatcherpb.WatchHistoricalSessionsResponse]) error {
	if err := s.requireHistoricalSessionAccess(stream.Context()); err != nil {
		return err
	}
	watch := currentRecordWatch[store.HistoricalSession, dispatcherpb.WatchHistoricalSessionsResponse]{
		key:         "historical_threads",
		digest:      resumetoken.Digest([]byte("historical_threads:app")),
		highVersion: s.Store.HistoricalSessionWatchVersion,
		rows:        s.Store.HistoricalSessionsAfter,
		rowFrame: func(row store.HistoricalSession) (*dispatcherpb.WatchHistoricalSessionsResponse, int64, error) {
			return &dispatcherpb.WatchHistoricalSessionsResponse{Frame: &dispatcherpb.WatchHistoricalSessionsResponse_Session{Session: describeHistoricalSession(row)}}, row.Version, nil
		},
		caughtUp: func() *dispatcherpb.WatchHistoricalSessionsResponse {
			return &dispatcherpb.WatchHistoricalSessionsResponse{Frame: &dispatcherpb.WatchHistoricalSessionsResponse_CaughtUp{CaughtUp: &dispatcherpb.CaughtUp{}}}
		},
		reconnect: func() *dispatcherpb.WatchHistoricalSessionsResponse {
			return &dispatcherpb.WatchHistoricalSessionsResponse{Frame: &dispatcherpb.WatchHistoricalSessionsResponse_ReconnectRequired{ReconnectRequired: &emptypb.Empty{}}}
		},
		setToken: func(frame *dispatcherpb.WatchHistoricalSessionsResponse, token string) { frame.ResumeToken = token },
	}
	return watch.run(s, request.GetResumeToken(), stream)
}
