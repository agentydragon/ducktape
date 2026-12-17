package rpc

import (
	"context"
	"testing"

	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	pb "github.com/agentydragon/ducktape/agentplane/notification_service/api/notifications/notificationspb"
	"github.com/agentydragon/ducktape/agentplane/testing/grpcmethods"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
)

func TestAppServiceSVIDCanWatchSubscriptionsWithoutBecomingAnIdentity(t *testing.T) {
	s := newServer(t)
	s.subscribe(t, "app-svid-reader")

	watch := func(client pb.NotificationsClient, ctx context.Context) error {
		ctx, cancel := context.WithCancel(ctx)
		defer cancel()
		stream, err := client.WatchSubscriptions(ctx, &pb.WatchSubscriptionsRequest{SessionId: testSession})
		if err != nil {
			return err
		}
		frame, err := stream.Recv()
		if err == nil && len(frame.GetSnapshot().GetSubscriptions()) != 1 {
			t.Errorf("service SVID snapshot = %v, want the Session's subscription", frame)
		}
		return err
	}
	requireCode(t, watch(s.operator, callContext(t)), codes.OK)
	anonymous := pb.NewNotificationsClient(grpcmethods.AsCaller(s.routes, ""))
	requireCode(t, watch(anonymous, metadata.AppendToOutgoingContext(callContext(t), "authorization", "Bearer "+operatorToken)), codes.Unauthenticated)
	requireCode(t, watch(s.newClient(t, peertls.ActionsURI), callContext(t)), codes.PermissionDenied)
}
