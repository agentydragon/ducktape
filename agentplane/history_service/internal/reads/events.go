package reads

import (
	"context"

	historypb "github.com/agentydragon/ducktape/agentplane/history_service/api/history/history_servicepb"
)

// ReadSessionEvents reads the window of a Session's retained journal entries that the request selects.
func (r *Reader) ReadSessionEvents(ctx context.Context, request *historypb.ReadSessionEventsRequest) (*historypb.ReadSessionEventsResponse, error) {
	sessionID, err := parseSessionID(request.GetSessionId())
	if err != nil {
		return nil, err
	}
	return r.History.ReadSelectedPage(ctx, sessionID, request)
}

// ListSessionTurns lists a Session's turns newest first.
func (r *Reader) ListSessionTurns(ctx context.Context, request *historypb.ListSessionTurnsRequest) (*historypb.ListSessionTurnsResponse, error) {
	sessionID, err := parseSessionID(request.GetSessionId())
	if err != nil {
		return nil, err
	}
	return r.History.ListTurns(ctx, sessionID, int(request.GetLimit()), request.GetBeforeTurnId())
}

// ReadEventBodies reads the text of bodies a view cut.
func (r *Reader) ReadEventBodies(ctx context.Context, request *historypb.ReadEventBodiesRequest) (*historypb.ReadEventBodiesResponse, error) {
	sessionID, err := parseSessionID(request.GetSessionId())
	if err != nil {
		return nil, err
	}
	return r.History.ReadBodies(ctx, sessionID, request.GetReads(), int(request.GetMaxBytes()))
}

// ReadSessionObservations reads a window of a Session's observation metadata, or its tail when neither bound is set.
func (r *Reader) ReadSessionObservations(ctx context.Context, request *historypb.ReadSessionObservationsRequest) (*historypb.ReadSessionObservationsResponse, error) {
	sessionID, err := parseSessionID(request.GetSessionId())
	if err != nil {
		return nil, err
	}
	return r.History.ReadObservations(ctx, sessionID, request.BeforeCursor, request.AfterCursor, int(request.GetLimit()))
}
