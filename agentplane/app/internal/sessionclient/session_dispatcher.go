package sessionclient

import (
	"context"
	"errors"
	"time"

	"github.com/agentydragon/ducktape/agentplane/grpc/bearer"
	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	dispatcherpb "github.com/agentydragon/ducktape/agentplane/session_dispatcher/dispatcher/api/session/session_dispatcherpb"
	"google.golang.org/grpc"
)

// SessionDispatcherConfig controls one fresh, non-retrying connection per unary
// Session Dispatcher call. A projected token is reread per RPC in bearer mode;
// service SVID mode sends no bearer metadata.
type SessionDispatcherConfig struct {
	TLS       *peertls.ClientTLS
	Target    string
	TokenFile string
	Timeout   time.Duration
}

// SessionDispatcherClient is the generated Session Dispatcher transport adapter.
type SessionDispatcherClient struct{ config SessionDispatcherConfig }

// NewSessionDispatcherClient validates a Session Dispatcher transport configuration.
func NewSessionDispatcherClient(config SessionDispatcherConfig) (*SessionDispatcherClient, error) {
	if config.Target == "" || config.Timeout <= 0 {
		return nil, errors.New("Session Dispatcher target and positive timeout are required")
	}
	if err := config.TLS.ValidateCaller(config.TokenFile, peertls.AppURI); err != nil {
		return nil, errors.New("Session Dispatcher caller authentication is invalid")
	}
	return &SessionDispatcherClient{config: config}, nil
}

func (c *SessionDispatcherClient) dial() (*grpc.ClientConn, error) {
	return bearer.Dial(c.config.Target, c.config.TokenFile, c.config.Timeout, c.config.TLS)
}

// CreateSession calls the durable, idempotent Session RPC exactly once.
// DEADLINE_EXCEEDED means callers must reconcile or retry with the same Session ID.
func (c *SessionDispatcherClient) CreateSession(ctx context.Context, request *dispatcherpb.CreateSessionRequest) (*dispatcherpb.CreateSessionResponse, error) {
	conn, err := c.dial()
	if err != nil {
		return nil, err
	}
	defer conn.Close()
	return dispatcherpb.NewSessionDispatcherClient(conn).CreateSession(ctx, request)
}

// GetSession checks the Session before accessing operator notices.
func (c *SessionDispatcherClient) GetSession(ctx context.Context, request *dispatcherpb.GetSessionRequest) (*dispatcherpb.GetSessionResponse, error) {
	conn, err := c.dial()
	if err != nil {
		return nil, err
	}
	defer conn.Close()
	return dispatcherpb.NewSessionDispatcherClient(conn).GetSession(ctx, request)
}
