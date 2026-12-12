package rpc

import (
	"context"
	"time"

	"github.com/agentydragon/ducktape/agentplane/grpc/streaming"
	historypb "github.com/agentydragon/ducktape/agentplane/history_service/api/history/history_servicepb"
	"github.com/agentydragon/ducktape/agentplane/history_service/internal/projection"
	"github.com/agentydragon/ducktape/agentplane/history_service/internal/reads"
	"github.com/agentydragon/ducktape/agentplane/history_service/internal/storage"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/emptypb"
)

const recordingsPage = 500

type watchStream = grpc.ServerStreamingServer[historypb.WatchSessionSummariesResponse]

// In notification mode, WatchSessionSummaries sends `changed` on recording and after each change, each Session recorded since when the
// request asks for them, and `reconnect_required` when the lease ends or the server drains while idle. If either
// ends during a write, the handler returns without another send. A wakeup only prompts the caller to re-read: what
// it follows is in the tables, so a notification lost on a replica or a dropped LISTEN connection costs at most a
// spurious `changed`.
func (s *Service) WatchSessionSummaries(request *historypb.WatchSessionSummariesRequest, stream watchStream) error {
	selected := request.GetSelected()
	if selected != nil && request.RecordedAfter != nil {
		return status.Error(codes.InvalidArgument, "selected summaries cannot be combined with recorded_after")
	}
	var fields summaryFields
	if selected != nil {
		var err error
		if fields, err = newSummaryFields(selected.GetFieldMask()); err != nil {
			return err
		}
	}
	ctx := stream.Context()
	reader, current, err := s.scopedReader(ctx)
	stream = scopedStream[historypb.WatchSessionSummariesResponse]{stream, current}
	if err != nil {
		return failure(ctx, err)
	}
	leased, endLease := context.WithTimeout(ctx, s.lease)
	defer endLease()
	defer context.AfterFunc(s.draining, endLease)()
	// Subscribed before the recording notice, so nothing committed after it goes unannounced. A recorded Session
	// also wakes a stream that asked for none: a spurious `changed` is harmless.
	changed, unsubscribe, err := s.wakeups.Subscribe(projection.ChannelSummaries, storage.ChannelSessions)
	if err != nil {
		return failure(ctx, err)
	}
	defer unsubscribe()
	recordedAfter := request.RecordedAfter
	var previous map[string]*historypb.SessionSummary
	for {
		if selected != nil {
			previous, err = s.sendSelectedSummaries(leased, stream, reader, selected, fields, previous)
			if err != nil {
				return err
			}
		} else {
			if err := s.send(leased, stream, &historypb.WatchSessionSummariesResponse{Observation: &historypb.WatchSessionSummariesResponse_Changed{Changed: &emptypb.Empty{}}}); err != nil {
				return err
			}
			if recordedAfter != nil {
				position, err := s.announceSessions(leased, stream, reader, *recordedAfter)
				if err != nil {
					return err
				}
				recordedAfter = &position
			}
		}
		select {
		case <-changed:
		case <-leased.Done():
			if ctx.Err() != nil {
				return status.FromContextError(ctx.Err()).Err()
			}
			// The lease ended or the server is draining; the caller connects again with fresh authorization.
			return s.send(ctx, stream, &historypb.WatchSessionSummariesResponse{Observation: &historypb.WatchSessionSummariesResponse_ReconnectRequired{ReconnectRequired: &emptypb.Empty{}}})
		}
	}
}

// announceSessions sends `session_recorded` for each Session recorded after the position, and returns the last
// position sent.
func (s *Service) announceSessions(ctx context.Context, stream watchStream, reader *reads.Reader, after uint64) (uint64, error) {
	for {
		page, err := s.recordedSessions(ctx, reader, after)
		if err != nil {
			return 0, err
		}
		for _, recorded := range page {
			response := &historypb.WatchSessionSummariesResponse{Observation: &historypb.WatchSessionSummariesResponse_SessionRecorded{
				SessionRecorded: &historypb.SessionRecorded{SessionId: recorded.SessionID.String(), Position: recorded.Position},
			}}
			if err := s.send(ctx, stream, response); err != nil {
				return 0, err
			}
			after = recorded.Position
		}
		if len(page) < recordingsPage {
			return after, nil
		}
	}
}

func (s *Service) recordedSessions(ctx context.Context, reader *reads.Reader, after uint64) ([]storage.RecordedSession, error) {
	ctx, cancel := context.WithTimeout(ctx, s.requestTimeout)
	defer cancel()
	page, err := reader.History.RecordedSessions(ctx, after, recordingsPage)
	if err != nil {
		return nil, failure(ctx, err)
	}
	return page, nil
}

// send writes within the request timeout: a caller that stops reading would otherwise hold the stream open
// past its lease.
func (s *Service) send(ctx context.Context, stream watchStream, response *historypb.WatchSessionSummariesResponse) error {
	return sendWithin(ctx, stream, s.requestTimeout, response)
}

func sendWithin[Response any](ctx context.Context, stream interface{ Send(*Response) error }, timeout time.Duration, response *Response) error {
	return streaming.SendWithinStatus(ctx, timeout, stream.Send, response, "history stream write deadline expired")
}

// sendSelectedSummaries sends a snapshot on the first read and changes on later reads. Any summary wakeup rereads
// every selected row, which the field set does not reduce (it saves frames, not reads); track dirty Sessions
// per wakeup only if History database load shows the rereads matter.
func (s *Service) sendSelectedSummaries(
	ctx context.Context,
	stream watchStream,
	reader *reads.Reader,
	request *historypb.SelectedSessionSummaries,
	fields summaryFields,
	previous map[string]*historypb.SessionSummary,
) (map[string]*historypb.SessionSummary, error) {
	if !s.wakeups.Connected() {
		return nil, status.Error(codes.Unavailable, "summary change listener is disconnected")
	}
	readCtx, cancel := context.WithTimeout(ctx, s.requestTimeout)
	result, err := reader.BatchGetSessionSummaries(readCtx, &historypb.BatchGetSessionSummariesRequest{SessionIds: request.GetSessionIds()})
	cancel()
	if err != nil {
		return nil, failure(stream.Context(), err)
	}
	// Rows are compared and sent as reduced to the requested fields, so a change outside them sends nothing.
	next := make(map[string]*historypb.SessionSummary, len(result.GetSummaries()))
	snapshot := &historypb.BatchGetSessionSummariesResponse{Summaries: make([]*historypb.SessionSummary, 0, len(result.GetSummaries()))}
	for _, row := range result.GetSummaries() {
		reduced := fields.apply(row)
		next[row.GetSessionId()] = reduced
		snapshot.Summaries = append(snapshot.Summaries, reduced)
	}
	if previous == nil {
		err := s.send(ctx, stream, &historypb.WatchSessionSummariesResponse{Observation: &historypb.WatchSessionSummariesResponse_Snapshot{Snapshot: snapshot}})
		return next, err
	}
	for id, row := range next {
		if !proto.Equal(row, previous[id]) {
			response := &historypb.WatchSessionSummariesResponse{Observation: &historypb.WatchSessionSummariesResponse_Summary{Summary: row}}
			if request.GetFieldUpdates() && previous[id] != nil {
				response.Observation = &historypb.WatchSessionSummariesResponse_SummaryUpdate{SummaryUpdate: fields.delta(previous[id], row)}
			}
			if err := s.send(ctx, stream, response); err != nil {
				return nil, err
			}
		}
	}
	for id := range previous {
		if next[id] == nil {
			if err := s.send(ctx, stream, &historypb.WatchSessionSummariesResponse{Observation: &historypb.WatchSessionSummariesResponse_RemovedSessionId{RemovedSessionId: id}}); err != nil {
				return nil, err
			}
		}
	}
	return next, nil
}
