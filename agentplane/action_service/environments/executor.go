package environments

import (
	"time"

	"github.com/agentydragon/ducktape/agentplane/action_service/internal/serviceexec"
	pb "github.com/agentydragon/ducktape/agentplane/controlplane/environments/api/environmentpb"
)

func RequiredServicePeers(action string) serviceexec.ServicePeerRequirements {
	_, ok := bindings[action]
	return serviceexec.ServicePeerRequirements{Environment: ok}
}

func NewExecutor(delegated, service serviceexec.Peers, budget time.Duration) (*serviceexec.Executor, error) {
	return serviceexec.NewBound(delegated, service, budget, RequiredServicePeers, bindings, func(p serviceexec.SelectedPeers) pb.EnvironmentServiceClient { return p.Environment })
}
