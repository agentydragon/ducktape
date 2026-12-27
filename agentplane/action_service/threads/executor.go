// Package threads exposes authored messages under the admitted caller Identity.
package threads

import (
	"time"

	"google.golang.org/grpc"

	"github.com/agentydragon/ducktape/agentplane/action_service/internal/serviceexec"
	pb "github.com/agentydragon/ducktape/agentplane/thread_service/api/threadspb"
)

func RequiredServicePeers(action string) serviceexec.ServicePeerRequirements {
	return serviceexec.ServicePeerRequirements{Threads: true}
}

func NewExecutor(delegated, service serviceexec.Peers, budget time.Duration) (*serviceexec.Executor, error) {
	bindings, err := serviceexec.Bindings(delegated.Descriptor(&pb.ThreadService_ServiceDesc), "threads")
	if err != nil {
		return nil, err
	}
	return serviceexec.NewBound(delegated, service, budget, RequiredServicePeers, bindings, func(p serviceexec.SelectedPeers) grpc.ClientConnInterface { return p.Threads })
}
