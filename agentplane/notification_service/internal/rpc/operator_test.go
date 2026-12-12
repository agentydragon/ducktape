package rpc

import (
	"context"
	"testing"

	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	pb "github.com/agentydragon/ducktape/agentplane/notification_service/api/notifications/notificationspb"
	"google.golang.org/grpc/codes"
)

func TestAppServiceSVIDCanWatchSubscriptionsWithoutBecomingAnIdentity(t *testing.T) {
	s := newServer(t)
	s.subscribe(t, "app-svid-reader")

	watch := func(client pb.NotificationsClient, token string) error {
		ctx, cancel := context.WithCancel(bearing(t, token))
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
	requireCode(t, watch(s.client, operatorCaller), codes.OK)
	requireCode(t, watch(s.client, operatorToken), codes.Unauthenticated)

	wrongConnection := s.connect(t, s.routes.address, peertls.ActionsURI)
	requireCode(t, watch(pb.NewNotificationsClient(wrongConnection), ""), codes.PermissionDenied)
}
