package actionclient

import (
	"context"
	"errors"
	"log/slog"
	"sync"
	"time"

	"github.com/agentydragon/ducktape/agentplane/grpc/rpcerror"
	"github.com/agentydragon/ducktape/agentplane/identity/auth"
	workloadgrpc "github.com/agentydragon/ducktape/agentplane/identity/auth/grpc"
	"github.com/agentydragon/ducktape/agentplane/mcp_edge/internal/connections"
	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	delegationpb "github.com/agentydragon/ducktape/agentplane/proto/delegation"
	identitypb "github.com/agentydragon/ducktape/agentplane/proto/identity"
	mcpauth "github.com/modelcontextprotocol/go-sdk/auth"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
)

type bearerKey struct{}

// GrantResolver resolves a presented Connection bearer against the live grant and Identity binding.
type GrantResolver func(context.Context, string) (*connections.ResolvedGrant, error)

// Config defines the edge's live grant resolver and stream recheck behavior.
type Config struct {
	ResolveGrant  GrantResolver
	RecheckPeriod time.Duration
	Logger        *slog.Logger
}

// Dial delegates each RPC using the current Connection grant and the edge's
// service SVID. Open streams recheck the original grant.
func (c Config) Dial(target string, timeout time.Duration, tls *peertls.ClientTLS) (*grpc.ClientConn, error) {
	if c.ResolveGrant == nil {
		return nil, errors.New("Connection grant resolver is required")
	}
	if c.RecheckPeriod <= 0 {
		c.RecheckPeriod = 5 * time.Second
	}
	return workloadgrpc.DialDelegated(target, timeout, tls, workloadgrpc.ClientInterceptors{
		Unary: c.unary, Stream: c.stream,
	})
}

// WithBearer attaches the external Connection bearer used to resolve the effective Identity for Action calls.
func WithBearer(ctx context.Context, bearer string) context.Context {
	return context.WithValue(ctx, bearerKey{}, bearer)
}

func (c *Config) resolve(ctx context.Context) (connections.ResolvedGrant, error) {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	bearer, _ := ctx.Value(bearerKey{}).(string)
	if bearer == "" {
		return connections.ResolvedGrant{}, status.Error(codes.Unauthenticated, "invalid bearer")
	}
	grant, err := c.ResolveGrant(ctx, bearer)
	switch {
	case errors.Is(err, mcpauth.ErrInvalidToken):
		return connections.ResolvedGrant{}, status.Error(codes.Unauthenticated, "invalid bearer")
	case err != nil:
		if c.Logger != nil {
			c.Logger.WarnContext(ctx, "resolving MCP Connection authority failed", "error", err)
		}
		return connections.ResolvedGrant{}, status.Error(codes.Unavailable, "Connection authority unavailable")
	}
	if grant == nil || grant.ConnectionID == [16]byte{} || grant.GrantID == [16]byte{} || grant.Identity.UID == "" {
		return connections.ResolvedGrant{}, status.Error(codes.Internal, "invalid Connection authority")
	}
	return *grant, nil
}

func (c *Config) envelope(ctx context.Context) (*delegationpb.Delegation, connections.ResolvedGrant, error) {
	grant, err := c.resolve(ctx)
	if err != nil {
		return nil, connections.ResolvedGrant{}, err
	}
	envelope := &delegationpb.Delegation{
		EffectiveCaller: &delegationpb.Delegation_Identity{Identity: &identitypb.Identity{
			Uid: grant.Identity.UID,
		}},
		Provenance: &delegationpb.Delegation_Connection{Connection: &delegationpb.ConnectionProvenance{
			ConnectionId: grant.ConnectionID.String(), GrantId: grant.GrantID.String(),
		}},
	}
	return envelope, grant, nil
}

// ToolContext resolves the Connection again at dispatch. The peer connection
// also serves workload-only reflection, so only the unary call is delegated.
func (c *Config) ToolContext(ctx context.Context) (context.Context, error) {
	md, _ := metadata.FromOutgoingContext(ctx)
	if len(md.Get("authorization"))+len(md.Get(auth.DelegationMetadataKey)) != 0 {
		return nil, status.Error(codes.Unauthenticated, "unexpected outgoing credential")
	}
	envelope, _, err := c.envelope(ctx)
	if err != nil {
		return nil, err
	}
	raw, err := auth.MarshalDelegation(envelope)
	if err != nil {
		return nil, err
	}
	return metadata.AppendToOutgoingContext(ctx, auth.DelegationMetadataKey, string(raw)), nil
}

func (c *Config) delegated(ctx context.Context) (context.Context, connections.ResolvedGrant, error) {
	envelope, grant, err := c.envelope(ctx)
	if err != nil {
		return nil, connections.ResolvedGrant{}, err
	}
	delegated, err := workloadgrpc.WithDelegation(ctx, envelope)
	if err != nil {
		return nil, connections.ResolvedGrant{}, rpcerror.Fail(ctx, codes.Internal, "could not construct Connection delegation", err)
	}
	return delegated, grant, nil
}

func (c *Config) recheck(ctx context.Context, original connections.ResolvedGrant) error {
	current, err := c.resolve(ctx)
	if err != nil {
		return err
	}
	if current != original {
		return status.Error(codes.Unauthenticated, "invalid bearer")
	}
	return nil
}

func (c *Config) unary(ctx context.Context, method string, request, reply any, connection *grpc.ClientConn, invoke grpc.UnaryInvoker, options ...grpc.CallOption) error {
	delegated, _, err := c.delegated(ctx)
	if err != nil {
		return err
	}
	return invoke(delegated, method, request, reply, connection, options...)
}

func (c *Config) stream(ctx context.Context, description *grpc.StreamDesc, connection *grpc.ClientConn, method string, start grpc.Streamer, options ...grpc.CallOption) (grpc.ClientStream, error) {
	delegated, grant, err := c.delegated(ctx)
	if err != nil {
		return nil, err
	}
	watchCtx, cancel := context.WithCancel(delegated)
	stream, err := start(watchCtx, description, connection, method, options...)
	if err != nil {
		cancel()
		return nil, err
	}
	checked := &checkedStream{ClientStream: stream, config: c, ctx: watchCtx, cancel: cancel, grant: grant}
	go checked.watch()
	return checked, nil
}

// checkedStream fails an open watch within one recheck period of grant revocation, Connection rebind, or Identity
// replacement. Frames are not rechecked individually; the receiving Action service also checks the live Identity UID.
type checkedStream struct {
	grpc.ClientStream
	config *Config
	ctx    context.Context
	cancel context.CancelFunc
	grant  connections.ResolvedGrant
	mu     sync.Mutex
	err    error
}

func (s *checkedStream) watch() {
	ticker := time.NewTicker(s.config.RecheckPeriod)
	defer ticker.Stop()
	for {
		select {
		case <-s.ctx.Done():
			return
		case <-ticker.C:
			if err := s.config.recheck(s.ctx, s.grant); err != nil {
				s.mu.Lock()
				s.err = err
				s.mu.Unlock()
				s.cancel()
				return
			}
		}
	}
}

func (s *checkedStream) RecvMsg(message any) error {
	err := s.ClientStream.RecvMsg(message)
	s.mu.Lock()
	revoked := s.err
	s.mu.Unlock()
	if revoked != nil {
		return revoked
	}
	if err != nil {
		s.cancel()
		return err
	}
	return nil
}

func (s *checkedStream) SendMsg(message any) error {
	err := s.ClientStream.SendMsg(message)
	if err != nil {
		s.cancel()
	}
	return err
}

func (s *checkedStream) CloseSend() error {
	err := s.ClientStream.CloseSend()
	if err != nil {
		s.cancel()
	}
	return err
}
