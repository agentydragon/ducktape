package adapter

import (
	"context"
	"errors"
	"time"

	executorpb "github.com/agentydragon/ducktape/agentplane/env/runtime/execution/executorpb"
	"github.com/agentydragon/ducktape/agentplane/grpc/streaming"
	"github.com/coder/websocket"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
)

const openSessionSendTimeout = 10 * time.Second

func sendOpenSessionResponse(ctx context.Context, stream executorpb.Executor_OpenSessionServer, response *executorpb.OpenSessionResponse) error {
	return streaming.SendWithin(ctx, openSessionSendTimeout, stream.Send, response)
}

func (a *Adapter) reserveOpen(r *executorpb.OpenSessionRequest) (*connection, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.closed || a.ctx.Err() != nil {
		return nil, status.Error(codes.Unavailable, "execution adapter is stopping")
	}
	previous := a.sessions[r.GetResumeSessionId()]
	if previous != nil {
		if !proto.Equal(previous.scope, r.Scope) {
			return nil, status.Error(codes.PermissionDenied, "execution session belongs to a different scope")
		}
		delete(a.sessions, previous.id)
	}
	if a.opening+len(a.sessions) >= maxOpenConnections {
		return nil, status.Error(codes.ResourceExhausted, "environment has too many open execution connections")
	}
	a.opening++
	a.workers.Add(1)
	return previous, nil
}

// OpenSession holds one local WebSocket for the stream lifetime. Closing the
// stream closes the connection; it never sends process/terminate.
func (a *Adapter) OpenSession(r *executorpb.OpenSessionRequest, stream executorpb.Executor_OpenSessionServer) error {
	if r.RequestId == "" || len(r.RequestId) > 256 {
		return invalid("request ID is required and limited to 256 bytes")
	}
	if r.ResumeSessionId != nil && r.GetResumeSessionId() == "" {
		return invalid("resume execution Session ID cannot be empty")
	}
	if err := a.authorize(stream.Context(), r.Scope); err != nil {
		return err
	}
	previous, err := a.reserveOpen(r)
	if err != nil {
		return err
	}
	defer a.workers.Done()
	sessionCtx, cancel := context.WithCancel(stream.Context())
	defer cancel()
	stopRoot := context.AfterFunc(a.ctx, cancel)
	defer stopRoot()
	sessionDone := make(chan struct{})
	var c *connection
	defer func() {
		a.mu.Lock()
		if c == nil {
			a.opening--
		} else if a.sessions[c.id] == c {
			delete(a.sessions, c.id)
		}
		close(sessionDone)
		a.mu.Unlock()
	}()
	if previous != nil {
		previous.cancelSession()
		select {
		case <-previous.sessionDone:
		case <-sessionCtx.Done():
			return status.FromContextError(sessionCtx.Err()).Err()
		}
	}
	response := new(executorpb.OpenSessionResponse)
	var frames []*executorpb.ExecutionNativeFrame
	endpoint, err := a.config.Acquire(sessionCtx)
	if err == nil {
		dialCtx, cancelDial := context.WithTimeout(sessionCtx, 20*time.Second)
		var ws *websocket.Conn
		ws, _, err = websocket.Dial(dialCtx, endpoint, nil)
		cancelDial()
		if err == nil {
			ws.SetReadLimit(maxNativeBytes)
			wsCtx, wsCancel := context.WithCancel(sessionCtx)
			current := &connection{
				scope: proto.CloneOf(r.Scope), id: "", ws: ws,
				cancelSession: cancel, sessionDone: sessionDone,
				ctx: wsCtx, cancel: wsCancel,
				notifications: make(chan []byte, maxQueuedNotifications), calls: make(chan struct{}, 64),
			}
			readDone := make(chan struct{})
			current.done = readDone
			stopSession := context.AfterFunc(sessionCtx, current.stop)
			defer stopSession()
			go func() { current.read(); close(readDone) }()
			defer func() { current.stop(); <-readDone }()
			var initialized *executorInitialized
			initialized, err = rpcResult[executorInitialized](current, r.RequestId, "initialize", executorInitialize{ClientName: "agentplane-runner", ResumeSessionID: r.ResumeSessionId}, &frames)
			if err != nil {
				if _, raw := current.failure(); len(raw) != 0 {
					frames = append(frames, &executorpb.ExecutionNativeFrame{Direction: "response", Payload: raw})
				}
			}
			if err == nil && (initialized.SessionID == "" || r.ResumeSessionId != nil && initialized.SessionID != *r.ResumeSessionId) {
				err = errors.New("executor initialized an unexpected execution session")
			}
			if err == nil {
				err = current.initialized(&frames)
			}
			if err == nil {
				current.id = initialized.SessionID
				a.mu.Lock()
				if a.closed || sessionCtx.Err() != nil {
					err = errors.New("execution adapter stopped during initialization")
				} else if a.sessions[current.id] != nil {
					err = &executorRejectedError{method: "initialize", code: -32602, message: "execution session already has an open connection"}
				} else {
					a.opening--
					a.sessions[current.id] = current
					c = current
				}
				a.mu.Unlock()
				if err == nil {
					response.ExecutionSessionId = current.id
					if initialized.EnvironmentInfo != nil {
						response.Shell = &executorpb.ExecutionShell{Name: initialized.EnvironmentInfo.Shell.Name, Path: initialized.EnvironmentInfo.Shell.Path}
					}
				}
			}
		}
	}
	if status.Code(err) == codes.FailedPrecondition {
		err = &executionAdmissionRejectedError{message: status.Convert(err).Message()}
	}
	response.Status = executionOutcome(err)
	response.NativeFrames = frames
	if err := sendOpenSessionResponse(sessionCtx, stream, response); err != nil {
		return err
	}
	if c == nil {
		return nil
	}
	for {
		select {
		case payload := <-c.notifications:
			if err := sendOpenSessionResponse(sessionCtx, stream, &executorpb.OpenSessionResponse{
				ExecutionSessionId: c.id,
				NativeFrames:       []*executorpb.ExecutionNativeFrame{{Direction: "notification", Payload: payload}},
			}); err != nil {
				return err
			}
		case <-sessionCtx.Done():
			if err := stream.Context().Err(); err != nil {
				return status.FromContextError(err).Err()
			}
			return status.FromContextError(sessionCtx.Err()).Err()
		case <-c.done:
			if sessionCtx.Err() != nil {
				if err := stream.Context().Err(); err != nil {
					return status.FromContextError(err).Err()
				}
				return status.FromContextError(sessionCtx.Err()).Err()
			}
			for {
				select {
				case payload := <-c.notifications:
					if err := sendOpenSessionResponse(sessionCtx, stream, &executorpb.OpenSessionResponse{
						ExecutionSessionId: c.id,
						NativeFrames:       []*executorpb.ExecutionNativeFrame{{Direction: "notification", Payload: payload}},
					}); err != nil {
						return err
					}
				default:
					goto notificationsDrained
				}
			}
		notificationsDrained:
			cause, raw := c.failure()
			if len(raw) != 0 {
				if err := sendOpenSessionResponse(sessionCtx, stream, &executorpb.OpenSessionResponse{
					ExecutionSessionId: c.id,
					NativeFrames:       []*executorpb.ExecutionNativeFrame{{Direction: "notification", Payload: raw}},
				}); err != nil {
					return err
				}
			}
			if cause == nil {
				cause = sessionCtx.Err()
			}
			return status.Errorf(codes.Unavailable, "local execution session connection ended: %v", cause)
		}
	}
}
