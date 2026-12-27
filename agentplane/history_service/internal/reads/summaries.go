package reads

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/agentydragon/ducktape/agentplane/history_service/internal/sqlcdb"

	historypb "github.com/agentydragon/ducktape/agentplane/history_service/api/history_servicepb"
	"github.com/agentydragon/ducktape/agentplane/history_service/internal/storage"
	eventpb "github.com/agentydragon/ducktape/agentplane/proto/event"
	sessionpb "github.com/agentydragon/ducktape/agentplane/proto/session"
	"github.com/agentydragon/ducktape/agentplane/proto/sessionplacement"
	"github.com/google/uuid"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"
)

const maxSummaries = 200

// likeEscaper makes text match itself in a LIKE pattern.
var likeEscaper = strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`)

func (r *Reader) GetSessionSummary(ctx context.Context, request *historypb.GetSessionSummaryRequest) (*historypb.SessionSummary, error) {
	sessionID, err := parseSessionID(request.GetSessionId())
	if err != nil {
		return nil, err
	}
	summaries, err := r.summaries(ctx, []uuid.UUID{sessionID})
	if err != nil {
		return nil, err
	}
	if len(summaries) == 0 {
		return nil, fmt.Errorf("%w: %s", storage.ErrNotFound, sessionID)
	}
	return summaries[0], nil
}

// BatchGetSessionSummaries leaves out a Session that has no history.
func (r *Reader) BatchGetSessionSummaries(ctx context.Context, request *historypb.BatchGetSessionSummariesRequest) (*historypb.BatchGetSessionSummariesResponse, error) {
	distinct := map[uuid.UUID]struct{}{}
	for _, id := range request.GetSessionIds() {
		sessionID, err := parseSessionID(id)
		if err != nil {
			return nil, err
		}
		distinct[sessionID] = struct{}{}
	}
	if len(distinct) > maxSummaries {
		return nil, invalid("too many Sessions in one summary read")
	}
	sessionIDs := make([]uuid.UUID, 0, len(distinct))
	for sessionID := range distinct {
		sessionIDs = append(sessionIDs, sessionID)
	}
	summaries, err := r.summaries(ctx, sessionIDs)
	return &historypb.BatchGetSessionSummariesResponse{Summaries: summaries}, err
}

// ErrSearchNeedsLimit prevents pre-pagination clients from accepting a truncated result.
var ErrSearchNeedsLimit = errors.New("too many sessions for an unpaged search")

// FindSessions reads a bounded page ordered by Session ID.
func (r *Reader) FindSessions(ctx context.Context, request *historypb.FindSessionsRequest) (*historypb.FindSessionsResponse, error) {
	var name string
	var p sqlcdb.FindSessionsParams
	switch environment := request.GetEnvironment().(type) {
	case *historypb.FindSessionsRequest_EnvironmentName:
		name = environment.EnvironmentName
		p.ExactName = &name
	case *historypb.FindSessionsRequest_EnvironmentNameContains:
		name = likeEscaper.Replace(environment.EnvironmentNameContains)
		p.PartialName = &name
	case *historypb.FindSessionsRequest_EnvironmentUid:
		name = environment.EnvironmentUid
		p.ExactUID = &name
	}
	if name == "" {
		return nil, invalid("a non-empty environment name or UID match is required")
	}
	limit := request.GetLimit()
	if limit > maxSummaries {
		return nil, invalid("too many Sessions in one search")
	}
	if limit == 0 {
		limit = maxSummaries
	}
	p.PageSize = int32(limit + 1)
	if cursor := request.GetAfterSessionId(); cursor != "" {
		after, err := parseSessionID(cursor)
		if err != nil {
			return nil, err
		}
		p.AfterID = &after
	}
	p.Unrestricted, p.Names, p.Uids = r.scope.Bind()
	rows, err := sqlcdb.New(r.DB).FindSessions(ctx, p)
	if err != nil {
		return nil, err
	}

	response := &historypb.FindSessionsResponse{}
	for _, row := range rows {
		if len(response.Sessions) == int(limit) {
			if request.GetLimit() == 0 {
				return nil, ErrSearchNeedsLimit
			}
			response.NextAfterSessionId = response.Sessions[limit-1].SessionId
			break
		}
		found := &historypb.SessionEnvironment{SessionId: row.ID.String(), EnvironmentUid: row.EnvironmentUID}
		if row.EnvironmentName != nil {
			found.EnvironmentName = *row.EnvironmentName
		}
		response.Sessions = append(response.Sessions, found)
	}
	return response, nil
}

// summaries joins outer: a Session the fold has not discovered yet has neither a summary nor a checkpoint row.
func (r *Reader) summaries(ctx context.Context, sessionIDs []uuid.UUID) ([]*historypb.SessionSummary, error) {
	all, names, uids := r.scope.Bind()
	rows, err := sqlcdb.New(r.DB).SessionSummaries(ctx, sqlcdb.SessionSummariesParams{SessionIds: sessionIDs, Unrestricted: all, Names: names, Uids: uids})
	if err != nil {
		return nil, err
	}

	var summaries []*historypb.SessionSummary
	for _, row := range rows {
		sessionID, attached, end := row.ID, row.Attached, row.End
		summary := &historypb.SessionSummary{
			SessionId: sessionID.String(), CommittedCursor: uint64(row.LastCursor), FoldedThrough: uint64(row.ThroughCursor.Int64),
			FirstEventAt: timestamp(row.FirstEventAt), LastEventAt: timestamp(row.LastEventAt), LastModelActivityAt: timestamp(row.LastModelActivityAt), IdleSince: timestamp(row.IdleSince),
			EnvironmentName: row.EnvironmentName, EnvironmentUid: row.EnvironmentUID, ProjectionEpoch: row.ProjectionEpoch,
		}
		if row.LastTurnStatus.Valid {
			summary.LastTurnStatus = new(eventpb.TurnStatus(row.LastTurnStatus.Int64))
		}
		if attached != nil {
			summary.Attached = &sessionpb.Attached{}
			if err := proto.Unmarshal(attached, summary.Attached); err != nil {
				return nil, fmt.Errorf("attachment of Session %s: %w", sessionID, err)
			}
			placement := summary.Attached.GetSpec().GetPlacement()
			sessionplacement.SetTargetUID(placement, sessionplacement.TargetUID(placement))
			if summary.FeedStatus, summary.FeedError, err = feedStatus(end); err != nil {
				return nil, fmt.Errorf("end of Session %s: %w", sessionID, err)
			}
		}
		summaries = append(summaries, summary)
	}
	return summaries, nil
}

func timestamp(at sql.NullTime) *timestamppb.Timestamp {
	if !at.Valid {
		return nil
	}
	return timestamppb.New(at.Time)
}

// feedStatus reads the stored end of a feed: NULL while it runs, `{}` when it ended cleanly, or the failure.
func feedStatus(end []byte) (historypb.FeedStatus, *string, error) {
	if end == nil {
		return historypb.FeedStatus_FEED_STATUS_ACTIVE, nil, nil
	}
	var failure map[string]string
	if err := json.Unmarshal(end, &failure); err != nil {
		return 0, nil, err
	}
	if len(failure) == 0 {
		return historypb.FeedStatus_FEED_STATUS_ENDED, nil, nil
	}
	message, found := failure["message"]
	if !found {
		return 0, nil, fmt.Errorf("failure without a message: %s", end)
	}
	return historypb.FeedStatus_FEED_STATUS_FAILED, &message, nil
}
