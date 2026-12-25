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

type watchStream = grpc.ServerStreamingServer[historypb.WatchSessionSummariesResponse]

// WatchSessionSummaries opens with an upsert per selected summary, then caught_up, and then sends each change
// and removal. It sends `reconnect_required` when the lease ends or the server drains while idle. If either
// ends during a write, the handler returns without another send. A wakeup carries no data, only prompts a
// reread of the selected rows; the watch fails UNAVAILABLE while the listener is disconnected, since it would
// miss them.
func (s *Service) WatchSessionSummaries(request *historypb.WatchSessionSummariesRequest, stream watchStream) error {
	selected := request.GetSelected()
	if selected == nil {
		return status.Error(codes.InvalidArgument, "selected is required")
	}
	fields, err := newSummaryFields(selected.GetFieldMask())
	if err != nil {
		return err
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
	// Subscribed before the first read, so nothing committed after it goes unsent. Recording a Session
	// creates its summary.
	changed, unsubscribe, err := s.wakeups.Subscribe(projection.ChannelSummaries, storage.ChannelSessions)
	if err != nil {
		return failure(ctx, err)
	}
	defer unsubscribe()
	var previous map[string]*historypb.SessionSummary
	for {
		if previous, err = s.sendSelectedSummaries(leased, stream, reader, selected, fields, previous); err != nil {
			return err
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

// send writes within the request timeout: a caller that stops reading would otherwise hold the stream open
// past its lease.
func (s *Service) send(ctx context.Context, stream watchStream, response *historypb.WatchSessionSummariesResponse) error {
	return sendWithin(ctx, stream, s.requestTimeout, response)
}

func sendWithin[Response any](ctx context.Context, stream interface{ Send(*Response) error }, timeout time.Duration, response *Response) error {
	return streaming.SendWithinStatus(ctx, timeout, stream.Send, response, "history stream write deadline expired")
}

// sendSelectedSummaries sends an upsert per summary and caught_up on the first read, and changes and removals on
// later reads. Any summary wakeup rereads every selected row, which the field set does not reduce (it saves
// frames, not reads); track dirty Sessions per wakeup only if History database load shows the rereads matter.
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
	for _, row := range result.GetSummaries() {
		next[row.GetSessionId()] = fields.apply(row)
	}
	for id, row := range next {
		if !proto.Equal(row, previous[id]) {
			if err := s.send(ctx, stream, &historypb.WatchSessionSummariesResponse{Observation: &historypb.WatchSessionSummariesResponse_Upsert{Upsert: row}}); err != nil {
				return nil, err
			}
		}
	}
	if previous == nil {
		return next, s.send(ctx, stream, &historypb.WatchSessionSummariesResponse{Observation: &historypb.WatchSessionSummariesResponse_CaughtUp{CaughtUp: &emptypb.Empty{}}})
	}
	for id := range previous {
		if next[id] == nil {
			removal := &historypb.SessionSummaryRemoval{SessionId: id}
			if err := s.send(ctx, stream, &historypb.WatchSessionSummariesResponse{Observation: &historypb.WatchSessionSummariesResponse_Removed{Removed: removal}}); err != nil {
				return nil, err
			}
		}
	}
	return next, nil
}
