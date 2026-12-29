// Package forwarding routes calls over authenticated Runtime connections. The standalone
// gateway learns its routes solely from controller-issued assignments.
package forwarding

import (
	"maps"
	"time"

	"github.com/agentydragon/ducktape/agentplane/env/api/environmentruntimepb"
	"github.com/agentydragon/ducktape/agentplane/env/api/executorpb"
	harnesshostpb "github.com/agentydragon/ducktape/agentplane/harness_host/harnesshostpb"
	"github.com/agentydragon/ducktape/agentplane/identity/auth"
	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	"google.golang.org/grpc"
)

// Gateway forwards calls only over connections admitted by the controller's assignments.
type Gateway struct {
	Authority environmentruntimepb.LifecycleAuthorityServiceClient
	observer  *AssignmentObserver
	timeout   time.Duration
}

func NewGatewayProxy(observer *AssignmentObserver) *Gateway {
	return &Gateway{observer: observer, timeout: observer.config.LivenessTimeout}
}

func (g *Gateway) Methods() (auth.Methods, error) {
	controller, err := auth.Services([]string{peertls.EnvironmentControllerURI, peertls.ControlPlaneObserverURI})
	if err != nil {
		return nil, err
	}
	dispatcher, err := auth.Services([]string{peertls.SessionsURI})
	if err != nil {
		return nil, err
	}
	executors, err := auth.Services([]string{peertls.CentralSamplerURI})
	if err != nil {
		return nil, err
	}
	methods := auth.Methods{
		environmentruntimepb.GatewayLifecycleService_Quiesce_FullMethodName: controller,
		environmentruntimepb.GatewayLifecycleService_Observe_FullMethodName: controller,
		harnesshostpb.HarnessHost_ListSessions_FullMethodName:               dispatcher,
		harnesshostpb.HarnessHost_RestoreHandoff_FullMethodName:             dispatcher,
		harnesshostpb.HarnessHost_InspectHandoff_FullMethodName:             dispatcher,
		harnesshostpb.HarnessHost_FenceSession_FullMethodName:               dispatcher,
		harnesshostpb.HarnessHost_CreateSession_FullMethodName:              dispatcher,
		harnesshostpb.HarnessHost_SubmitInput_FullMethodName:                dispatcher,
		harnesshostpb.HarnessHost_ChangeModel_FullMethodName:                dispatcher,
		harnesshostpb.HarnessHost_ChangeReasoningEffort_FullMethodName:      dispatcher,
		harnesshostpb.HarnessHost_InterruptTurn_FullMethodName:              dispatcher,
		harnesshostpb.HarnessHost_WatchSessions_FullMethodName:              dispatcher,
	}
	maps.Copy(methods, ExecutorRules(executors))
	return methods, nil
}

func ExecutorRules(executors auth.Rule) auth.Methods {
	return auth.Methods{
		executorpb.Executor_OpenSession_FullMethodName:      executors,
		executorpb.Executor_StartProcess_FullMethodName:     executors,
		executorpb.Executor_ReadProcess_FullMethodName:      executors,
		executorpb.Executor_WriteProcess_FullMethodName:     executors,
		executorpb.Executor_SignalProcess_FullMethodName:    executors,
		executorpb.Executor_TerminateProcess_FullMethodName: executors,
		executorpb.Executor_GetFileMetadata_FullMethodName:  executors,
		executorpb.Executor_OpenFile_FullMethodName:         executors,
		executorpb.Executor_ReadFile_FullMethodName:         executors,
		executorpb.Executor_CloseFile_FullMethodName:        executors,
	}
}

// RegisterGateway installs assignment-backed forwarding. Environments owns binding.
func (g *Gateway) RegisterGateway(server *grpc.Server) {
	environmentruntimepb.RegisterGatewayLifecycleServiceServer(server, &gatewayLifecycle{gateway: g})
	harnesshostpb.RegisterHarnessHostServer(server, &harnessHostProxy{server: g})
	executorpb.RegisterExecutorServer(server, &executorServer{route: g.executionRoute, timeout: g.timeout})
}
