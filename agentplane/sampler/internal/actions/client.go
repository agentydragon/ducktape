// Package actions is the Central Sampler's delegated client for the Action Service.
package actions

import (
	"context"
	"crypto/x509"
	"errors"
	"fmt"
	"io"
	"strings"
	"sync"
	"time"

	"github.com/agentydragon/ducktape/agentplane/action_service/api/action_servicepb"
	"github.com/agentydragon/ducktape/agentplane/action_service/client/actionstate"
	"github.com/agentydragon/ducktape/agentplane/action_service/client/actionwatch"
	"github.com/agentydragon/ducktape/agentplane/action_service/client/directtools"
	"github.com/agentydragon/ducktape/agentplane/canonicaluuid"
	dispatcherpb "github.com/agentydragon/ducktape/agentplane/controlplane/session_dispatcher/api/session_dispatcherpb"
	"github.com/agentydragon/ducktape/agentplane/grpc/rpcdeadline"
	"github.com/agentydragon/ducktape/agentplane/identity/auth"
	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	"github.com/agentydragon/ducktape/agentplane/net/peertls/peertlsconfig"
	"github.com/agentydragon/ducktape/agentplane/observability/grpctracing"
	delegationpb "github.com/agentydragon/ducktape/agentplane/proto/delegation"
	identitypb "github.com/agentydragon/ducktape/agentplane/proto/identity"
	"github.com/sethvargo/go-retry"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
)

// ErrDelegationContext marks a call context that already carries authentication metadata.
// A Central Sampler call must have exactly the SVID and the package-built delegation envelope.
var ErrDelegationContext = errors.New("Action Service call context contains authentication metadata")

// Client owns the Central Sampler's authenticated connection to the Action Service.
type Client struct {
	direct     *directtools.Hosts
	connection *grpc.ClientConn
	service    action_servicepb.ActionServiceClient
	security   *peertls.OpenedSecurity

	awaitRetryDelay time.Duration

	catalog   catalogCache
	stopWatch context.CancelFunc
	watches   sync.WaitGroup
	closeOnce sync.Once
	closeErr  error
}

// Dial opens a mutual-TLS connection pinned to the Action Service. The local SVID must identify
// the Central Sampler. Unary RPCs use rpcTimeout; streaming waits are bounded only by their caller's context.
func Dial(ctx context.Context, target string, tls peertls.Config, rpcTimeout time.Duration, peers ...*peertlsconfig.ToolPeer) (*Client, error) {
	if ctx == nil || target == "" || rpcTimeout <= 0 {
		return nil, errors.New("context, target and a positive RPC timeout are required")
	}
	security := peertls.Security{Mode: peertls.MutualTLS, TLS: &tls}
	opened, err := security.Open(ctx)
	if err != nil {
		return nil, fmt.Errorf("open Central Sampler TLS security: %w", err)
	}
	localIdentity, err := opened.LocalIdentity(x509.ExtKeyUsageClientAuth)
	if err != nil {
		_ = opened.Close()
		return nil, fmt.Errorf("read Central Sampler SVID: %w", err)
	}
	if localIdentity != peertls.CentralSamplerURI {
		_ = opened.Close()
		return nil, fmt.Errorf("local SVID identity %q is not the Central Sampler", localIdentity)
	}
	credentials, err := opened.ClientCredentials(peertls.ActionsURI)
	if err != nil {
		_ = opened.Close()
		return nil, fmt.Errorf("create Action Service credentials: %w", err)
	}
	connection, err := grpc.NewClient(target, grpctracing.ClientOptions(credentials,
		grpc.WithChainUnaryInterceptor(rpcdeadline.UnaryTimeout(rpcTimeout)),
		grpc.WithDisableRetry(),
	)...)
	if err != nil {
		_ = opened.Close()
		return nil, fmt.Errorf("create Action Service connection: %w", err)
	}
	watchCtx, stop := context.WithCancel(ctx)
	client := &Client{
		stopWatch:  stop,
		connection: connection,
		service:    action_servicepb.NewActionServiceClient(connection),
		security:   opened,

		awaitRetryDelay: 500 * time.Millisecond,
	}
	client.direct, err = directtools.Open(watchCtx, peers, opened.ClientCredentials)
	if err != nil {
		_ = client.Close()
		return nil, err
	}
	client.watches.Go(func() { watchCatalog(watchCtx, "groups", rpcTimeout, client.followGroups) })
	client.watches.Go(func() { watchCatalog(watchCtx, "profiles", rpcTimeout, client.followProfiles) })
	return client, nil
}

// WaitForDispatcherTools gates startup on reflection of the configured Dispatcher peer.
// Other peers continue discovery independently.
func (c *Client) WaitForDispatcherTools(ctx context.Context, peers []*peertlsconfig.ToolPeer) error {
	group, err := dispatcherToolGroup(peers)
	if err != nil {
		return err
	}
	return c.direct.WaitForDiscovery(ctx, group)
}

func dispatcherToolGroup(peers []*peertlsconfig.ToolPeer) (string, error) {
	service := dispatcherpb.SessionDispatcherService_ServiceDesc.ServiceName
	var group string
	var matches int
	for _, peer := range peers {
		if peer.GetService() == service {
			group = peer.GetGroup()
			matches++
		}
	}
	if matches != 1 {
		return "", fmt.Errorf("expected one tool peer for %s, got %d", service, matches)
	}
	return group, nil
}

// Close closes the gRPC connection and the opened SVID source. It is safe to call more than once.
func (c *Client) Close() error {
	if c == nil {
		return nil
	}
	c.closeOnce.Do(func() {
		if c.stopWatch != nil {
			c.stopWatch()
			c.watches.Wait()
		}
		c.direct.Close()
		if c.connection != nil {
			c.closeErr = c.connection.Close()
		}
		if c.security != nil {
			if err := c.security.Close(); c.closeErr == nil {
				c.closeErr = err
			}
		}
	})
	return c.closeErr
}

// Bind fixes the effective Identity and central Session provenance for every RPC made by the returned Session.
func (c *Client) Bind(sessionID string, identity *identitypb.Identity) (*Session, error) {
	if c == nil || c.service == nil {
		return nil, errors.New("Action Service client is required")
	}
	if !canonicaluuid.Valid(sessionID) {
		return nil, errors.New("Session ID must be a canonical UUID")
	}
	if identity == nil {
		return nil, errors.New("Session Identity is required")
	}
	trustedIdentity := &identitypb.Identity{Uid: identity.GetUid()}
	envelope := &delegationpb.Delegation{
		EffectiveCaller: &delegationpb.Delegation_Identity{Identity: trustedIdentity},
		Provenance:      &delegationpb.Delegation_Session{Session: &delegationpb.SessionProvenance{SessionId: sessionID}},
	}
	encoded, err := auth.MarshalDelegation(envelope)
	if err != nil {
		return nil, fmt.Errorf("invalid bound Session delegation: %w", err)
	}
	return &Session{client: c, delegation: encoded}, nil
}

// Session is the Action Service view for one fixed central Session and Identity.
type Session struct {
	client     *Client
	delegation []byte
}

// DirectTool uses the same runtime-bound Identity and Session as Action submissions.
func (s *Session) DirectTool(ctx context.Context, binding *directtools.Binding, args []byte) (any, error) {
	ctx, err := s.delegatedContext(ctx)
	if err != nil {
		return nil, err
	}
	return binding.Call(ctx, args)
}

// Submit submits a request once. A failed response is returned as-is so callers can recover by the same key.
func (s *Session) Submit(ctx context.Context, request *action_servicepb.SubmitActionRequestRequest) (*action_servicepb.ActionRequest, error) {
	if request == nil {
		return nil, errors.New("Action request is required")
	}
	callCtx, err := s.delegatedContext(ctx)
	if err != nil {
		return nil, err
	}
	// Let the channel reconnect within the unary deadline before sending. Once
	// sent, a lost response must be recovered by key, never by resubmitting.
	response, err := s.client.service.SubmitActionRequest(callCtx, proto.CloneOf(request), grpc.WaitForReady(true))
	if err != nil {
		return nil, err
	}
	receipt := response.GetActionRequest()
	if receipt == nil {
		return nil, errors.New("Action Service submitted without a receipt")
	}
	if receipt.GetIdempotencyKey() != request.GetIdempotencyKey() {
		return nil, errors.New("Action Service submitted a receipt for a different idempotency key")
	}
	if !canonicaluuid.Valid(receipt.GetId()) {
		return nil, errors.New("Action Service submitted a receipt with an invalid request ID")
	}
	return receipt, nil
}

// Get returns a single receipt for the bound Identity, even if a decision is pending.
func (s *Session) Get(ctx context.Context, id string) (*action_servicepb.ActionRequest, error) {
	if !canonicaluuid.Valid(id) {
		return nil, errors.New("Action request ID must be a canonical UUID")
	}
	callCtx, err := s.delegatedContext(ctx)
	if err != nil {
		return nil, err
	}
	response, err := s.client.service.GetActionRequest(callCtx, &action_servicepb.GetActionRequestRequest{RequestId: id}, grpc.WaitForReady(true))
	if err != nil {
		return nil, err
	}
	receipt := response.GetActionRequest()
	if receipt.GetId() != id {
		return nil, errors.New("Action Service returned a receipt for a different request")
	}
	return receipt, nil
}

// Recover reads the request recorded under exactly key. It never submits or changes the key.
// A missing receipt returns a gRPC NotFound error.
func (s *Session) Recover(ctx context.Context, key string) (*action_servicepb.ActionRequest, error) {
	if key == "" {
		return nil, errors.New("idempotency key is required")
	}
	callCtx, err := s.delegatedContext(ctx)
	if err != nil {
		return nil, err
	}
	response, err := s.client.service.QueryActionRequests(callCtx, &action_servicepb.QueryActionRequestsRequest{IdempotencyKey: proto.String(key)}, grpc.WaitForReady(true))
	if err != nil {
		return nil, err
	}
	switch len(response.GetActionRequests()) {
	case 0:
		return nil, status.Error(codes.NotFound, "Action request was not found under the idempotency key")
	case 1:
		request := response.GetActionRequests()[0]
		if request == nil || request.GetIdempotencyKey() != key {
			return nil, errors.New("Action Service returned a receipt for a different idempotency key")
		}
		if !canonicaluuid.Valid(request.GetId()) {
			return nil, errors.New("Action Service returned a receipt with an invalid request ID")
		}
		return request, nil
	default:
		return nil, fmt.Errorf("Action Service returned %d requests for one idempotency key", len(response.GetActionRequests()))
	}
}

// Await follows a request until the Action Service reports a terminal receipt. A dropped stream is
// re-opened with capped backoff; the caller context is the only overall wait bound.
func (s *Session) Await(ctx context.Context, requestID string) (*action_servicepb.ActionRequest, error) {
	if !canonicaluuid.Valid(requestID) {
		return nil, errors.New("Action request ID must be a canonical UUID")
	}
	callCtx, err := s.delegatedContext(ctx)
	if err != nil {
		return nil, err
	}
	var last *action_servicepb.ActionRequest
	backoff := retry.WithCappedDuration(30*time.Second,
		retry.WithJitterPercent(50, retry.NewExponential(s.client.awaitRetryDelay)))
	err = retry.Do(callCtx, backoff, func(ctx context.Context) error {
		// Every return leaves the stream unread; cancelling releases it instead of holding it for callCtx's lifetime.
		ctx, cancel := context.WithCancel(ctx)
		defer cancel()
		stream, err := s.client.service.WatchActionRequest(ctx, &action_servicepb.WatchActionRequestRequest{
			RequestId: requestID,
			Until:     action_servicepb.WatchUntil_WATCH_UNTIL_TERMINAL,
		})
		if err != nil {
			return retryableStreamError(ctx, err)
		}
		for {
			receipt, recvErr := actionwatch.Recv(stream, requestID)
			if recvErr != nil {
				return retryableStreamError(ctx, recvErr)
			}
			last = receipt
			if actionstate.Terminal(last.GetState()) {
				return nil
			}
		}
	})
	return last, rpcdeadline.Label(action_servicepb.ActionService_WatchActionRequest_FullMethodName, err)
}

func (s *Session) delegatedContext(ctx context.Context) (context.Context, error) {
	if s == nil || s.client == nil || s.client.service == nil {
		return nil, errors.New("bound Action Service Session is required")
	}
	if ctx == nil {
		return nil, errors.New("call context is required")
	}
	md, _ := metadata.FromOutgoingContext(ctx)
	for key := range md {
		if strings.EqualFold(key, "authorization") || strings.EqualFold(key, auth.DelegationMetadataKey) {
			return nil, ErrDelegationContext
		}
	}
	return metadata.AppendToOutgoingContext(ctx, auth.DelegationMetadataKey, string(s.delegation)), nil
}

func retryableStreamError(ctx context.Context, err error) error {
	if ctx.Err() != nil {
		return ctx.Err()
	}
	if errors.Is(err, io.EOF) {
		return retry.RetryableError(err)
	}
	switch status.Code(err) {
	case codes.Unavailable, codes.DeadlineExceeded, codes.ResourceExhausted, codes.Canceled:
		return retry.RetryableError(err)
	default:
		return err
	}
}
