package executor

import (
	"context"
	"time"

	workloadgrpc "github.com/agentydragon/ducktape/agentplane/identity/auth/grpc"
	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	delegationpb "github.com/agentydragon/ducktape/agentplane/proto/delegation"
	identitypb "github.com/agentydragon/ducktape/agentplane/proto/identity"
	"google.golang.org/grpc"
)

func dialIdentityExecutor(target string, timeout time.Duration, tls *peertls.ClientTLS, identityUID, sessionID string) (*grpc.ClientConn, error) {
	envelope := &delegationpb.Delegation{
		EffectiveCaller: &delegationpb.Delegation_Identity{Identity: &identitypb.Identity{Uid: identityUID}},
		Provenance:      &delegationpb.Delegation_Session{Session: &delegationpb.SessionProvenance{SessionId: sessionID}},
	}
	return workloadgrpc.DialDelegated(target, timeout, tls, workloadgrpc.ClientInterceptors{
		Unary: func(ctx context.Context, method string, req, reply any, cc *grpc.ClientConn, invoke grpc.UnaryInvoker, opts ...grpc.CallOption) error {
			ctx, err := workloadgrpc.WithDelegation(ctx, envelope)
			if err != nil {
				return err
			}
			return invoke(ctx, method, req, reply, cc, opts...)
		},
		Stream: func(ctx context.Context, desc *grpc.StreamDesc, cc *grpc.ClientConn, method string, stream grpc.Streamer, opts ...grpc.CallOption) (grpc.ClientStream, error) {
			ctx, err := workloadgrpc.WithDelegation(ctx, envelope)
			if err != nil {
				return nil, err
			}
			return stream(ctx, desc, cc, method, opts...)
		},
	})
}
