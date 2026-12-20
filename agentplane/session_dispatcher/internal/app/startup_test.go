package app

import (
	"testing"

	environmentpb "github.com/agentydragon/ducktape/agentplane/environments/v1"
	dispatcherpb "github.com/agentydragon/ducktape/agentplane/session_dispatcher/dispatcher/api/session/session_dispatcherpb"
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
	dispatcherpb.RegisterSessionDispatcherServer(server, &dispatcherpb.UnimplementedSessionDispatcherServer{})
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
	check(dispatcherpb.SessionDispatcher_ServiceDesc, codes.Unavailable)
	close(ready)
	check(dispatcherpb.SessionDispatcher_ServiceDesc, codes.Unimplemented)
}
