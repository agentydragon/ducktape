package admin

import (
	"errors"
	"time"

	egressadminpb "github.com/agentydragon/ducktape/agentplane/egress/api/admin/egress_adminpb"
	egressrulespb "github.com/agentydragon/ducktape/agentplane/egress/api/rules/egress_rulespb"
	"github.com/agentydragon/ducktape/agentplane/egress/internal/rules"
	"github.com/agentydragon/ducktape/agentplane/grpc/rpcerror"
	"github.com/agentydragon/ducktape/agentplane/grpc/streaming"
	"github.com/agentydragon/ducktape/agentplane/identity/auth"
	"github.com/agentydragon/ducktape/agentplane/policy/resolution"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/emptypb"
)

// WatchCredentials opens with an upsert of each redacted credential, then caught_up, then sends changes. It ends
// with reconnect_required when the service drains, and fails on loss of cache health or authorization; healthy
// streams have no fixed lease.
func (s *Service) WatchCredentials(_ *egressadminpb.WatchCredentialsRequest, stream grpc.ServerStreamingServer[egressadminpb.WatchCredentialsResponse]) error {
	ctx := stream.Context()
	if s.credentials == nil {
		return status.Error(codes.Unavailable, "credential inventory unavailable")
	}
	ticker := time.NewTicker(5 * time.Second)
	defer ticker.Stop()
	send := func(frame *egressadminpb.WatchCredentialsResponse) error {
		if err := auth.RevalidateStream(ctx); err != nil {
			return err
		}
		if !s.credentials.Health.Available() {
			return status.Error(codes.Unavailable, "credential inventory unavailable")
		}
		if err := streaming.SendWithin(ctx, watchWriteTimeout, stream.Send, frame); err != nil {
			if errors.Is(err, streaming.ErrSendTimeout) {
				return status.Error(codes.DeadlineExceeded, "credential watch write deadline exceeded")
			}
			return err
		}
		return nil
	}
	var last map[string]*egressrulespb.Credential
	for {
		changed := s.credentials.CredentialsChanged()
		healthChanged := s.credentials.Health.Changed()
		if !s.credentials.Health.Available() {
			return status.Error(codes.Unavailable, "credential inventory unavailable")
		}
		credentials := s.credentials.Credentials()
		next := make(map[string]*egressrulespb.Credential, len(credentials))
		items := make([]*egressrulespb.Credential, 0, len(credentials))
		for _, credential := range credentials {
			if credential.UID == "" || credential.UID == resolution.UnresolvedCredentialUID {
				return status.Error(codes.Unavailable, "credential identity unavailable")
			}
			item, err := rules.CredentialOf(credential)
			if err != nil {
				return rpcerror.Fail(ctx, codes.Internal, "credential metadata invalid", err)
			}
			next[item.Name] = item
			items = append(items, item)
		}
		if last == nil {
			for _, item := range items {
				if err := send(&egressadminpb.WatchCredentialsResponse{Frame: &egressadminpb.WatchCredentialsResponse_Upsert{Upsert: item}}); err != nil {
					return err
				}
			}
			if err := send(&egressadminpb.WatchCredentialsResponse{Frame: &egressadminpb.WatchCredentialsResponse_CaughtUp{CaughtUp: &emptypb.Empty{}}}); err != nil {
				return err
			}
		} else {
			for _, item := range items {
				if previous, ok := last[item.Name]; !ok || !proto.Equal(previous, item) {
					if err := send(&egressadminpb.WatchCredentialsResponse{Frame: &egressadminpb.WatchCredentialsResponse_Upsert{Upsert: item}}); err != nil {
						return err
					}
				}
			}
			for name, item := range last {
				if _, ok := next[name]; !ok {
					if err := send(&egressadminpb.WatchCredentialsResponse{Frame: &egressadminpb.WatchCredentialsResponse_Removed{Removed: &egressadminpb.CredentialRemoval{Name: name, Uid: item.Uid}}}); err != nil {
						return err
					}
				}
			}
		}
		last = next
		select {
		case <-ctx.Done():
			return status.FromContextError(ctx.Err()).Err()
		case <-s.draining.Done():
			return send(&egressadminpb.WatchCredentialsResponse{Frame: &egressadminpb.WatchCredentialsResponse_ReconnectRequired{ReconnectRequired: &emptypb.Empty{}}})
		case <-changed:
		case <-healthChanged:
		case <-ticker.C:
			if err := auth.RevalidateStream(ctx); err != nil {
				return err
			}
		}
	}
}
