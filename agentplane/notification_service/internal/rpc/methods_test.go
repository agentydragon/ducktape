package rpc

import (
	"maps"
	"testing"

	"github.com/agentydragon/ducktape/agentplane/identity/auth"
	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	"github.com/agentydragon/ducktape/agentplane/notification_service/api/notifications/notificationspb"
	"github.com/agentydragon/ducktape/agentplane/testing/grpcmethods"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
)

func TestEveryRPCAdmitsOnlyItsCallers(t *testing.T) {
	fixture := newServer(t)
	methods := fixture.methods
	serve := func(t *testing.T, methods auth.Methods) *grpcmethods.TLSServer {
		t.Helper()
		return fixture.serve(t, methods, callDeadline, notificationspb.UnimplementedNotificationsServer{})
	}
	connection := serve(t, methods)
	for _, method := range grpcmethods.Of(notificationspb.Notifications_ServiceDesc) {
		t.Run(method.Name, func(t *testing.T) {
			for _, uri := range []string{fixture.workload.URI, fixture.otherWorkload.URI, peertls.AppURI, ""} {
				want := codes.Unimplemented
				providerStatus := method.Name == notificationspb.Notifications_WatchProviderSubscriptionStatus_FullMethodName
				if uri == "" {
					want = codes.Unauthenticated
				} else if uri == peertls.AppURI && method.Name != notificationspb.Notifications_WatchSubscriptions_FullMethodName && !providerStatus {
					want = codes.PermissionDenied
				} else if uri != peertls.AppURI && providerStatus {
					// A service-only rule refuses a workload SVID as unauthenticated.
					want = codes.Unauthenticated
				}
				if got := status.Code(method.Call(callContext(t), grpcmethods.AsCaller(connection, uri))); got != want {
					t.Errorf("caller %q got %v, want %v", uri, got, want)
				}
			}
			for name, token := range map[string]string{
				"sandbox": sandboxToken, "other sandbox": otherSandboxToken, "operator": operatorToken,
				"outsider": outsiderToken, "unknown": "unknown",
			} {
				ctx := metadata.AppendToOutgoingContext(callContext(t), "authorization", "Bearer "+token)
				if got := status.Code(method.Call(ctx, connection)); got != codes.Unauthenticated {
					t.Errorf("%s bearer got %v, want Unauthenticated", name, got)
				}
			}
			unlisted := maps.Clone(methods)
			delete(unlisted, method.Name)
			if got := status.Code(method.Call(callContext(t), grpcmethods.AsCaller(serve(t, unlisted), fixture.workload.URI))); got != codes.PermissionDenied {
				t.Errorf("unlisted method got %v", got)
			}
		})
	}
}
