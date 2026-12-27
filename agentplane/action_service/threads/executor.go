// Package threads exposes authored messages under the admitted caller Identity.
package threads

import (
	"time"

	"github.com/agentydragon/ducktape/agentplane/action_service/internal/serviceexec"
	pb "github.com/agentydragon/ducktape/agentplane/thread_service/api/threadspb"
)

func RequiredServicePeers(action string) serviceexec.ServicePeerRequirements {
	_, ok := bindings[action]
	return serviceexec.ServicePeerRequirements{Threads: ok}
}

func NewExecutor(delegated, service serviceexec.Peers, budget time.Duration) (*serviceexec.Executor, error) {
	return serviceexec.NewBound(delegated, service, budget, RequiredServicePeers, bindings, func(p serviceexec.SelectedPeers) pb.ThreadServiceClient { return p.Threads })
}
