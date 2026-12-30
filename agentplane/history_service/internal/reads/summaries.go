package reads

import (
	"context"
	"database/sql"
	"fmt"
	"strings"

	"github.com/agentydragon/ducktape/agentplane/history_service/internal/sqlcdb"

	historypb "github.com/agentydragon/ducktape/agentplane/history_service/api/history_servicepb"
	"github.com/agentydragon/ducktape/agentplane/history_service/internal/storage"
	eventpb "github.com/agentydragon/ducktape/agentplane/proto/event"
	sessionpb "github.com/agentydragon/ducktape/agentplane/proto/session"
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
	if limit < 1 || limit > maxSummaries {
		return nil, invalid("a search pages 1-200 Sessions")
	}
	p.PageSize = int32(limit + 1)
	if cursor := request.GetAfterSessionId(); cursor != "" {
		after, err := parseSessionID(cursor)
		if err != nil {
			return nil, err
		}
		p.AfterID = &after
	}
	p.Unrestricted, p.Uids = r.scope.Bind()
	rows, err := sqlcdb.New(r.DB).FindSessions(ctx, p)
	if err != nil {
		return nil, err
	}

	response := &historypb.FindSessionsResponse{}
	for _, row := range rows {
		if len(response.Sessions) == int(limit) {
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
	all, uids := r.scope.Bind()
	rows, err := sqlcdb.New(r.DB).SessionSummaries(ctx, sessionIDs, all, uids)
	if err != nil {
		return nil, err
	}

	var summaries []*historypb.SessionSummary
	for _, row := range rows {
		sessionID, attached := row.ID, row.Attached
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
			summary.FeedStatus = historypb.FeedStatus_FEED_STATUS_ACTIVE
			if row.Ended.Bool {
				summary.FeedStatus = historypb.FeedStatus_FEED_STATUS_ENDED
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
