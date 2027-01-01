package coordinator

import (
	"context"

	"github.com/agentydragon/ducktape/agentplane/env/api/executorpb"
	pb "github.com/agentydragon/ducktape/agentplane/env/api/processbackendpb"
	"github.com/agentydragon/ducktape/agentplane/env/runtime/execution/service"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

type processProxy struct {
	pb.UnimplementedProcessBackendServiceServer
	runtime *Runtime
}

func forwardProcess[Request interface {
	GetScope() *executorpb.ExecutionScope
}, Response any](
	ctx context.Context, p *processProxy, req Request, call func(pb.ProcessBackendServiceClient, context.Context, Request, ...grpc.CallOption) (*Response, error),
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

func (p *processProxy) GetExecutor(ctx context.Context, req *pb.GetExecutorRequest) (*pb.GetExecutorResponse, error) {
	return forwardProcess(ctx, p, req, pb.ProcessBackendServiceClient.GetExecutor)
}

func (p *processProxy) StartProcess(ctx context.Context, req *pb.StartProcessRequest) (*pb.StartProcessResponse, error) {
	// Only the Runtime supplies the environment, even if the upstream peer filled this field.
	start := &pb.StartProcessRequest{Scope: req.Scope, Request: req.Request, Environment: p.runtime.config.ProcessEnvironment}
	return forwardProcess(ctx, p, start, pb.ProcessBackendServiceClient.StartProcess)
}

func (p *processProxy) ReadProcess(ctx context.Context, req *pb.ReadProcessRequest) (*pb.ReadProcessResponse, error) {
	return forwardProcess(ctx, p, req, pb.ProcessBackendServiceClient.ReadProcess)
}

func (p *processProxy) WriteProcess(ctx context.Context, req *pb.WriteProcessRequest) (*pb.WriteProcessResponse, error) {
	return forwardProcess(ctx, p, req, pb.ProcessBackendServiceClient.WriteProcess)
}

func (p *processProxy) SignalProcess(ctx context.Context, req *pb.SignalProcessRequest) (*pb.SignalProcessResponse, error) {
	return forwardProcess(ctx, p, req, pb.ProcessBackendServiceClient.SignalProcess)
}

func (p *processProxy) TerminateProcess(ctx context.Context, req *pb.TerminateProcessRequest) (*pb.TerminateProcessResponse, error) {
	return forwardProcess(ctx, p, req, pb.ProcessBackendServiceClient.TerminateProcess)
}

func (p *processProxy) ListProcesses(ctx context.Context, req *pb.ListProcessesRequest) (*pb.ListProcessesResponse, error) {
	return forwardProcess(ctx, p, req, pb.ProcessBackendServiceClient.ListProcesses)
}

func (p *processProxy) ReleaseProcess(ctx context.Context, req *pb.ReleaseProcessRequest) (*pb.ReleaseProcessResponse, error) {
	return forwardProcess(ctx, p, req, pb.ProcessBackendServiceClient.ReleaseProcess)
}
