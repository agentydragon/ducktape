package rpc

import (
	"maps"
	"testing"

	"github.com/agentydragon/ducktape/agentplane/identity/auth"
	"github.com/agentydragon/ducktape/agentplane/notification_service/api/notifications/notificationspb"
	"github.com/agentydragon/ducktape/agentplane/testing/grpcmethods"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

func TestEveryRPCAdmitsOnlyItsCallers(t *testing.T) {
	fixture := newServer(t)
	methods := fixture.methods
	serve := func(t *testing.T, methods auth.Methods) *routedClientConn {
		t.Helper()
		return fixture.serve(t, methods, callDeadline, notificationspb.UnimplementedNotificationsServer{})
	}
	connection := serve(t, methods)
	for _, method := range grpcmethods.Of(notificationspb.Notifications_ServiceDesc) {
		t.Run(method.Name, func(t *testing.T) {
			for _, caller := range []string{identityCaller, otherIdentityCaller, operatorCaller, "", sandboxToken, otherSandboxToken, operatorToken, outsiderToken, "unknown"} {
				want := codes.Unauthenticated
				switch caller {
				case identityCaller, otherIdentityCaller:
					want = codes.Unimplemented
				case operatorCaller:
					want = codes.PermissionDenied
					if method.Name == notificationspb.Notifications_WatchSubscriptions_FullMethodName {
						want = codes.Unimplemented
					}
				}
				if got := status.Code(method.Call(bearing(t, caller), connection)); got != want {
					t.Errorf("caller %q got %v, want %v", caller, got, want)
				}
			}
			unlisted := maps.Clone(methods)
			delete(unlisted, method.Name)
			if got := status.Code(method.Call(bearing(t, identityCaller), serve(t, unlisted))); got != codes.PermissionDenied {
				t.Errorf("unlisted method got %v", got)
			}
		})
	}
}
