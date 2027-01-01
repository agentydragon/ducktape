package component

import (
	"testing"

	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/api/environmentpb"
	dispatcherpb "github.com/agentydragon/ducktape/agentplane/controlplane/session_dispatcher/api/session_dispatcherpb"
	"github.com/agentydragon/ducktape/agentplane/controlplane/session_dispatcher/dispatcherconfig"
	"github.com/agentydragon/ducktape/agentplane/identity/auth"
	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	"github.com/agentydragon/ducktape/agentplane/testing/grpcmethods"
	"github.com/agentydragon/ducktape/agentplane/testing/grpcserver"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// The unimplemented handlers distinguish calls reaching the service from
// those stopped at the startup gate. Cover streams as well as unary calls.
func TestInventoryCanBootstrapBeforeDispatcherAdmission(t *testing.T) {
	ready := make(chan struct{})
	server := grpc.NewServer(startupOptions(ready)...)
	dispatcherpb.RegisterSessionDispatcherServiceServer(server, &dispatcherpb.UnimplementedSessionDispatcherServiceServer{})
	environmentpb.RegisterEnvironmentServiceServer(server, &environmentpb.UnimplementedEnvironmentServiceServer{})
	conn := grpcserver.ConnectInMemory(t, server)
	check := func(desc grpc.ServiceDesc, want codes.Code) {
		t.Helper()
		for _, m := range grpcmethods.Of(desc) {
			if got := status.Code(m.Call(t.Context(), conn)); got != want {
				t.Errorf("%s: %s, want %s", m.Name, got, want)
			}
		}
	}
	check(environmentpb.EnvironmentService_ServiceDesc, codes.Unimplemented)
	check(dispatcherpb.SessionDispatcherService_ServiceDesc, codes.Unavailable)
	close(ready)
	check(dispatcherpb.SessionDispatcherService_ServiceDesc, codes.Unimplemented)
}

func TestSharedListenerKeepsServiceGrantsSeparate(t *testing.T) {
	methods := auth.Methods{}
	for method, caller := range map[string]string{
		dispatcherpb.SessionDispatcherService_ListSubscriptions_FullMethodName: peertls.GitHubObserverURI,
		environmentpb.EnvironmentService_ListEnvironments_FullMethodName:       peertls.RuntimeProxyURI,
	} {
		rule, err := auth.Services([]string{caller})
		if err != nil {
			t.Fatal(err)
		}
		methods[method] = rule
	}
	server := grpcmethods.ServeTLS(t, peertls.SessionDispatcherURI, methods, func(s *grpc.Server) {
		dispatcherpb.RegisterSessionDispatcherServiceServer(s, &dispatcherpb.UnimplementedSessionDispatcherServiceServer{})
		environmentpb.RegisterEnvironmentServiceServer(s, &environmentpb.UnimplementedEnvironmentServiceServer{})
	}, peertls.GitHubObserverURI, peertls.RuntimeProxyURI)
	for _, caller := range []string{peertls.GitHubObserverURI, peertls.RuntimeProxyURI} {
		conn := grpcmethods.AsCaller(server, caller)
		for name := range methods {
			want := codes.PermissionDenied
			if (name == dispatcherpb.SessionDispatcherService_ListSubscriptions_FullMethodName) == (caller == peertls.GitHubObserverURI) {
				want = codes.Unimplemented // reached the handler
			}
			if got := status.Code((grpcmethods.Method{Name: name}).Call(t.Context(), conn)); got != want {
				t.Errorf("%s calling %s: %s, want %s", caller, name, got, want)
			}
		}
	}
}

func TestSessionAdmissionAllowsOnlyAppAndConfiguredActionsServices(t *testing.T) {
	for _, grantActions := range []bool{false, true} {
		control := []string{
			dispatcherpb.SessionDispatcherService_CloseSession_FullMethodName,
			dispatcherpb.SessionDispatcherService_ReopenSession_FullMethodName,
		}
		callers := map[string]*dispatcherconfig.ServiceCallerMethods_Grant{
			peertls.AppURI: {Methods: append(control[:len(control):len(control)],
				dispatcherpb.SessionDispatcherService_ArchiveSession_FullMethodName,
				dispatcherpb.SessionDispatcherService_UnarchiveSession_FullMethodName,
			)},
			peertls.GitHubObserverURI: {Methods: []string{dispatcherpb.SessionDispatcherService_ListSubscriptions_FullMethodName}},
		}
		if grantActions {
			callers[peertls.ActionsURI] = &dispatcherconfig.ServiceCallerMethods_Grant{Methods: control}
		}
		config := Config{settings: &dispatcherconfig.Settings{
			ServiceCallerMethods: &dispatcherconfig.ServiceCallerMethods{Callers: callers},
		}}
		methods, err := config.sessionMethods(&auth.SVIDResolver{})
		if err != nil {
			t.Fatal(err)
		}
		server := grpcmethods.ServeTLS(t, peertls.SessionDispatcherURI, methods, func(s *grpc.Server) {
			dispatcherpb.RegisterSessionDispatcherServiceServer(s, &dispatcherpb.UnimplementedSessionDispatcherServiceServer{})
		}, peertls.AppURI, peertls.ActionsURI, peertls.GitHubObserverURI)
		for _, caller := range []string{peertls.AppURI, peertls.ActionsURI, peertls.GitHubObserverURI} {
			conn := grpcmethods.AsCaller(server, caller)
			for _, method := range []string{
				dispatcherpb.SessionDispatcherService_CloseSession_FullMethodName,
				dispatcherpb.SessionDispatcherService_ReopenSession_FullMethodName,
				dispatcherpb.SessionDispatcherService_ArchiveSession_FullMethodName,
				dispatcherpb.SessionDispatcherService_UnarchiveSession_FullMethodName,
			} {
				want := codes.PermissionDenied
				switch method {
				case dispatcherpb.SessionDispatcherService_CloseSession_FullMethodName,
					dispatcherpb.SessionDispatcherService_ReopenSession_FullMethodName:
					if caller == peertls.AppURI || caller == peertls.ActionsURI && grantActions {
						want = codes.Unimplemented // reached the handler
					}
				default:
					if caller == peertls.AppURI {
						want = codes.Unimplemented
					}
				}
				if got := status.Code((grpcmethods.Method{Name: method}).Call(t.Context(), conn)); got != want {
					t.Errorf("%s calling %s with Actions configured=%t: %s, want %s", caller, method, grantActions, got, want)
				}
			}
		}
	}
}
