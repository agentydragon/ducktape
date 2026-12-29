package rpc

import (
	"context"
	"errors"
	"time"

	"github.com/agentydragon/ducktape/agentplane/grpc/streaming"
	historypb "github.com/agentydragon/ducktape/agentplane/history_service/api/history_servicepb"
	"github.com/agentydragon/ducktape/agentplane/history_service/internal/projection"
	"github.com/agentydragon/ducktape/agentplane/history_service/internal/storage"
	"github.com/lib/pq"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/emptypb"
)

type watchStream = grpc.ServerStreamingServer[historypb.WatchSessionSummariesResponse]

var errWatchLeaseExpired = errors.New("summary watch lease expired")

// WatchSessionSummaries opens with an upsert per selected summary, then caught_up, and then sends each change
// and removal. It sends `reconnect_required` when the lease ends or the server drains while idle or reading.
// If either ends during a write, the handler returns without another send. A wakeup carries no data, only prompts a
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
	leased, endLease := context.WithTimeoutCause(ctx, s.lease, errWatchLeaseExpired)
	defer endLease()
	defer context.AfterFunc(s.draining, endLease)()
	// Subscribed before the first read, so nothing committed after it goes unsent. Recording a Session
	// creates its summary.
	changed, unsubscribe, err := s.wakeups.Subscribe(projection.ChannelSummaries, storage.ChannelSessions)
	if err != nil {
		return failure(ctx, err)
	}
	defer unsubscribe()
	query := &historypb.BatchGetSessionSummariesRequest{SessionIds: selected.GetSessionIds()}
	var previous map[string]*historypb.SessionSummary
	for leased.Err() == nil {
		if !s.wakeups.Connected() {
			return status.Error(codes.Unavailable, "summary change listener is disconnected")
		}
		readCtx, cancel := context.WithTimeout(leased, s.requestTimeout)
		result, err := reader.BatchGetSessionSummaries(readCtx, query)
		// Capture the cause before cancel marks a live read canceled. The read's own
		// deadline is a failure, even if the lease expires while PostgreSQL unwinds.
		cause := context.Cause(readCtx)
		cancel()
		if err != nil {
			if (cause == errWatchLeaseExpired || cause == context.Canceled) && canceledRead(err) {
				break
			}
			return failure(ctx, err)
		}
		if leased.Err() != nil {
			break
		}
		previous, err = s.sendSelectedSummaries(leased, stream, result.GetSummaries(), fields, previous)
		if err != nil {
			// A timed-out Send may still be in flight. Never follow it with another write.
			return err
		}
		select {
		case <-changed:
		case <-leased.Done():
		}
	}
	if err := ctx.Err(); err != nil {
		return status.FromContextError(err).Err()
	}
	return s.send(ctx, stream, &historypb.WatchSessionSummariesResponse{Observation: &historypb.WatchSessionSummariesResponse_ReconnectRequired{ReconnectRequired: &emptypb.Empty{}}})
}

// A query interrupted by its context can surface through database/sql or through lib/pq.
func canceledRead(err error) bool {
	var pgErr *pq.Error
	return errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) ||
		(errors.As(err, &pgErr) && pgErr.Code == "57014")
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
	rows []*historypb.SessionSummary,
	fields summaryFields,
	previous map[string]*historypb.SessionSummary,
) (map[string]*historypb.SessionSummary, error) {
	// Rows are compared and sent as reduced to the requested fields, so a change outside them sends nothing.
	next := make(map[string]*historypb.SessionSummary, len(rows))
	for _, row := range rows {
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
