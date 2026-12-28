package environments

import (
	"time"

	"google.golang.org/grpc"

	"github.com/agentydragon/ducktape/agentplane/action_service/client/executionprofile"
	"github.com/agentydragon/ducktape/agentplane/action_service/internal/serviceexec"
	pb "github.com/agentydragon/ducktape/agentplane/controlplane/environments/api/environmentpb"
)

func RequiredServicePeers(action string) serviceexec.ServicePeerRequirements {
	switch action {
	case "create_volume", "get_volume", "list_volumes", "delete_volume":
		return serviceexec.ServicePeerRequirements{Environment: true, RequiredMode: executionprofile.ActionService}
	case "get_storage_pool", "list_storage_pools":
		return serviceexec.ServicePeerRequirements{RequiredMode: executionprofile.CallerIdentity}
	default:
		return serviceexec.ServicePeerRequirements{Environment: true}
	}
}

func NewExecutor(delegated, service serviceexec.Peers, budget time.Duration) (*serviceexec.Executor, error) {
	bindings, err := serviceexec.Bindings(delegated.Descriptor(&pb.EnvironmentService_ServiceDesc), "environments")
	if err != nil {
		return nil, err
	}
	return serviceexec.NewBound(delegated, service, budget, RequiredServicePeers, bindings, func(p serviceexec.SelectedPeers) grpc.ClientConnInterface { return p.Environment })
}
