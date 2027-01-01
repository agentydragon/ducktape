package coordinator

import (
	"context"

	api "github.com/agentydragon/ducktape/agentplane/controlplane/environments/api/processpb"
	"github.com/agentydragon/ducktape/agentplane/env/api/executorpb"
	pb "github.com/agentydragon/ducktape/agentplane/env/api/processbackendpb"
	"github.com/agentydragon/ducktape/agentplane/env/runtime/execution/service"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

type processProxy struct {
	pb.UnimplementedProcessBackendServer
	runtime *Runtime
}

func forwardProcess[Request interface {
	GetScope() *executorpb.ExecutionScope
}, Response any](
	ctx context.Context, p *processProxy, req Request, call func(pb.ProcessBackendClient, context.Context, Request, ...grpc.CallOption) (*Response, error),
) (*Response, error) {
	scope := req.GetScope()
	if scope.GetIdentityUid() == "" || scope.GetExpectedIncarnationUid() != "" {
		return nil, status.Error(codes.InvalidArgument, "caller-owned processes require the admitted Identity")
	}
	client, outgoing, finish, err := p.runtime.admitExecutionCall(ctx, scope, true)
	if err != nil {
		return nil, err
	}
	defer finish()
	backend, ok := client.(*service.API)
	if !ok || backend.Processes == nil {
		return nil, status.Error(codes.FailedPrecondition, "caller-owned processes are unavailable")
	}
	return call(backend.Processes, outgoing, req)
}

func (p *processProxy) GetExecutor(ctx context.Context, req *pb.GetExecutorRequest) (*api.GetExecutorResponse, error) {
	return forwardProcess(ctx, p, req, pb.ProcessBackendClient.GetExecutor)
}

func (p *processProxy) StartProcess(ctx context.Context, req *pb.StartProcessRequest) (*api.StartProcessResponse, error) {
	return forwardProcess(ctx, p, req, pb.ProcessBackendClient.StartProcess)
}

func (p *processProxy) ReadProcess(ctx context.Context, req *pb.ReadProcessRequest) (*api.ReadProcessResponse, error) {
	return forwardProcess(ctx, p, req, pb.ProcessBackendClient.ReadProcess)
}

func (p *processProxy) WriteProcess(ctx context.Context, req *pb.WriteProcessRequest) (*api.WriteProcessResponse, error) {
	return forwardProcess(ctx, p, req, pb.ProcessBackendClient.WriteProcess)
}

func (p *processProxy) SignalProcess(ctx context.Context, req *pb.SignalProcessRequest) (*api.SignalProcessResponse, error) {
	return forwardProcess(ctx, p, req, pb.ProcessBackendClient.SignalProcess)
}

func (p *processProxy) TerminateProcess(ctx context.Context, req *pb.TerminateProcessRequest) (*api.TerminateProcessResponse, error) {
	return forwardProcess(ctx, p, req, pb.ProcessBackendClient.TerminateProcess)
}

func (p *processProxy) ListProcesses(ctx context.Context, req *pb.ListProcessesRequest) (*api.ListProcessesResponse, error) {
	return forwardProcess(ctx, p, req, pb.ProcessBackendClient.ListProcesses)
}

func (p *processProxy) ReleaseProcess(ctx context.Context, req *pb.ReleaseProcessRequest) (*api.ReleaseProcessResponse, error) {
	return forwardProcess(ctx, p, req, pb.ProcessBackendClient.ReleaseProcess)
}
