package dispatcher

import (
	"context"
	"maps"
	"testing"
	"time"

	dispatcherpb "github.com/agentydragon/ducktape/agentplane/controlplane/session_dispatcher/api/session_dispatcherpb"
	"github.com/agentydragon/ducktape/agentplane/identity/auth"
	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	"github.com/agentydragon/ducktape/agentplane/testing/grpcmethods"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
)

func registerStandIn(server *grpc.Server) {
	dispatcherpb.RegisterSessionDispatcherServiceServer(server, dispatcherpb.UnimplementedSessionDispatcherServiceServer{})
}

func TestEveryRPCAdmitsOnlyConfiguredServiceSVIDs(t *testing.T) {
	rule, err := auth.Services([]string{peertls.AppURI, peertls.GitHubObserverURI})
	if err != nil {
		t.Fatal(err)
	}
	appOnly, err := auth.Services([]string{peertls.AppURI})
	if err != nil {
		t.Fatal(err)
	}
	notificationsOnly, err := auth.Services([]string{peertls.GitHubObserverURI})
	if err != nil {
		t.Fatal(err)
	}
	providers := ProviderMethods(notificationsOnly)
	methods := Methods(rule)
	maps.Copy(methods, providers)
	admission := AdmissionMethods(appOnly, appOnly)
	maps.Copy(methods, admission)
	sampling, err := SamplingOptionMethods()
	if err != nil {
		t.Fatal(err)
	}
	maps.Copy(methods, sampling)
	serve := func(methods auth.Methods) *grpcmethods.TLSServer {
		t.Helper()
		return grpcmethods.ServeTLSWithTimeout(t, 0, peertls.SessionDispatcherURI, methods, registerStandIn,
			peertls.AppURI, peertls.GitHubObserverURI, peertls.ActionsURI, peertls.CentralSamplerURI)
	}
	connection := serve(methods)
	app := grpcmethods.AsCaller(connection, peertls.AppURI)
	notifications := grpcmethods.AsCaller(connection, peertls.GitHubObserverURI)
	stranger := grpcmethods.AsCaller(connection, peertls.ActionsURI)
	sampler := grpcmethods.AsCaller(connection, peertls.CentralSamplerURI)
	anonymous := grpcmethods.AsCaller(connection, "")
	for _, method := range grpcmethods.Of(dispatcherpb.SessionDispatcherService_ServiceDesc) {
		t.Run(method.Name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			bearer := metadata.AppendToOutgoingContext(ctx, "authorization", "Bearer retired-token")
			appWant := codes.Unimplemented
			if _, restricted := providers[method.Name]; restricted {
				appWant = codes.PermissionDenied
			}
			notificationsWant := codes.Unimplemented
			if _, restricted := admission[method.Name]; restricted {
				notificationsWant = codes.PermissionDenied
			}
			samplerWant := codes.PermissionDenied
			if _, internal := sampling[method.Name]; internal {
				appWant, notificationsWant, samplerWant = codes.PermissionDenied, codes.PermissionDenied, codes.Unimplemented
			}
			// The stand-in answers Unimplemented only after admission succeeds.
			for _, test := range []struct {
				name string
				ctx  context.Context
				conn grpc.ClientConnInterface
				want codes.Code
			}{
				{"app", ctx, app, appWant},
				{"notifications", ctx, notifications, notificationsWant},
				{"central Sampler", ctx, sampler, samplerWant},
				{"unlisted service", ctx, stranger, codes.PermissionDenied},
				{"no certificate", ctx, anonymous, codes.Unauthenticated},
				{"bearer only", bearer, anonymous, codes.Unauthenticated},
				{"certificate and bearer", bearer, app, codes.Unauthenticated},
			} {
				if got := status.Code(method.Call(test.ctx, test.conn)); got != test.want {
					t.Errorf("%s: %v, want %v", test.name, got, test.want)
				}
			}
			unlisted := maps.Clone(methods)
			delete(unlisted, method.Name)
			if got := status.Code(method.Call(ctx, grpcmethods.AsCaller(serve(unlisted), peertls.AppURI))); got != codes.PermissionDenied {
				t.Errorf("unlisted method, configured service got %v", got)
			}
		})
	}
}
