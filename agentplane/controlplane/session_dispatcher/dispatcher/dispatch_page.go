package dispatcher

import (
	"context"
	"encoding/json"
	"slices"

	dispatcherpb "github.com/agentydragon/ducktape/agentplane/controlplane/session_dispatcher/api/session_dispatcherpb"
	"github.com/agentydragon/ducktape/agentplane/controlplane/session_dispatcher/dispatcher/internal/resumetoken"
	"github.com/agentydragon/ducktape/agentplane/controlplane/session_dispatcher/internal/store"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

func dispatchPageDigest(sessionID string, caller store.Caller) [32]byte {
	scope := sessionWatchDigest(caller)
	data, _ := json.Marshal(struct {
		Resource, Session string
		Scope             [32]byte
	}{"session-dispatch-page-v1", sessionID, scope})
	return resumetoken.Digest(data)
}

func (s *Service) ListSessionDispatches(ctx context.Context, request *dispatcherpb.ListSessionDispatchesRequest) (*dispatcherpb.ListSessionDispatchesResponse, error) {
	caller, err := s.readCaller(ctx)
	if err != nil {
		return nil, err
	}
	id := request.GetSessionId()
	if err := required(id); err != nil {
		return nil, err
	}
	limit := request.GetLimit()
	if limit > 100 {
		return nil, status.Error(codes.InvalidArgument, "limit must be at most 100")
	}
	if limit == 0 {
		limit = 25
	}
	var before int64
	if token := request.GetPageToken(); token != "" {
		if len(token) > 80 {
			return nil, status.Error(codes.InvalidArgument, "invalid dispatch page token")
		}
		before, err = resumetoken.Decode(token, dispatchPageDigest(id, caller))
		if err != nil || before <= 0 {
			return nil, status.Error(codes.InvalidArgument, "invalid dispatch page token")
		}
	}
	response, next, err := s.Store.ReadDispatchPage(ctx, id, caller, int(limit), before)
	if err != nil {
		return nil, apiError(ctx, err)
	}
	if next != 0 {
		response.NextPageToken = resumetoken.Encode(next, dispatchPageDigest(id, caller))
	}
	return response, nil
}

func (s *Service) BatchGetDispatches(ctx context.Context, request *dispatcherpb.BatchGetDispatchesRequest) (*dispatcherpb.BatchGetDispatchesResponse, error) {
	caller, err := s.readCaller(ctx)
	if err != nil {
		return nil, err
	}
	if err := required(request.GetSessionId()); err != nil {
		return nil, err
	}
	ids := request.GetCommandIds()
	if len(ids) < 1 || len(ids) > 16 || slices.Contains(ids, "") {
		return nil, status.Error(codes.InvalidArgument, "supply 1-16 distinct nonempty command IDs")
	}
	sorted := slices.Clone(ids)
	slices.Sort(sorted)
	if len(slices.Compact(sorted)) != len(ids) {
		return nil, status.Error(codes.InvalidArgument, "command IDs must be distinct")
	}
	result, err := s.Store.BatchGetDispatches(ctx, request.GetSessionId(), caller, ids)
	return result, apiError(ctx, err)
}
