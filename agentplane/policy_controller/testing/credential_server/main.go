// Command credential_server exposes the real PolicyService write handler to provider tests.
package main

import (
	"context"
	"fmt"
	"net"
	"os"

	policypb "github.com/agentydragon/ducktape/agentplane/policy/v1"
	"github.com/agentydragon/ducktape/agentplane/policy_controller/internal/rpc"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// Get needs a database. The provider's invalid-create test needs only an absent record;
// Create is the production handler and rejects before accessing a database.
type service struct{ *rpc.Service }

func (service) GetEgressCredential(context.Context, *policypb.GetEgressCredentialRequest) (*policypb.GetEgressCredentialResponse, error) {
	return nil, status.Error(codes.NotFound, "not found")
}

func main() {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		panic(err)
	}
	server := grpc.NewServer()
	policypb.RegisterPolicyServiceServer(server, service{Service: &rpc.Service{}})
	fmt.Fprintln(os.Stdout, listener.Addr())
	if err := server.Serve(listener); err != nil {
		panic(err)
	}
}
