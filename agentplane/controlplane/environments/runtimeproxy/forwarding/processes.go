package forwarding

import (
	"context"

	api "github.com/agentydragon/ducktape/agentplane/controlplane/environments/api/processpb"
	"github.com/agentydragon/ducktape/agentplane/env/api/executorpb"
	pb "github.com/agentydragon/ducktape/agentplane/env/api/processbackendpb"
	"github.com/agentydragon/ducktape/agentplane/identity/auth"
	"google.golang.org/protobuf/proto"
)

func ProcessRules(rule auth.Rule) auth.Methods {
	return auth.Methods{
		api.ProcessService_GetExecutor_FullMethodName:      rule,
		api.ProcessService_StartProcess_FullMethodName:     rule,
		api.ProcessService_ReadProcess_FullMethodName:      rule,
		api.ProcessService_WriteProcess_FullMethodName:     rule,
		api.ProcessService_SignalProcess_FullMethodName:    rule,
		api.ProcessService_TerminateProcess_FullMethodName: rule,
		api.ProcessService_ListProcesses_FullMethodName:    rule,
		api.ProcessService_ReleaseProcess_FullMethodName:   rule,
	}
}

type processServer struct {
	api.UnimplementedProcessServiceServer
	executor *executorServer
}

// Resolve binding and assignment afresh for every call, including release.
// The scope is constructed here, never decoded from the caller's request.
func (s *processServer) route(ctx context.Context, req proto.Message) (pb.ProcessBackendServiceClient, *executorpb.ExecutionScope, error) {
	uid, _, err := ResolveRoute(ctx, req)
	if err != nil {
		return nil, nil, err
	}
	scope := &executorpb.ExecutionScope{}
	conn, err := s.executor.resolve(ctx, uid, scope, false)
	if err != nil {
		return nil, nil, executionEnvironmentStatus(err)
	}
	return pb.NewProcessBackendServiceClient(conn.direct), scope, nil
}

// unwrap returns the public response the backend carried.
func unwrap[T proto.Message](backend interface{ GetResponse() T }, err error) (T, error) {
	if err != nil {
		var zero T
		return zero, err
	}
	return backend.GetResponse(), nil
}

func (s *processServer) GetExecutor(ctx context.Context, req *api.GetExecutorRequest) (*api.GetExecutorResponse, error) {
	client, scope, err := s.route(ctx, req)
	if err != nil {
		return nil, err
	}
	return unwrap(client.GetExecutor(ctx, &pb.GetExecutorRequest{Scope: scope, Request: req}))
}

func (s *processServer) StartProcess(ctx context.Context, req *api.StartProcessRequest) (*api.StartProcessResponse, error) {
	client, scope, err := s.route(ctx, req)
	if err != nil {
		return nil, err
	}
	return unwrap(client.StartProcess(ctx, &pb.StartProcessRequest{Scope: scope, Request: req}))
}

func (s *processServer) ReadProcess(ctx context.Context, req *api.ReadProcessRequest) (*api.ReadProcessResponse, error) {
	client, scope, err := s.route(ctx, req)
	if err != nil {
		return nil, err
	}
	return unwrap(client.ReadProcess(ctx, &pb.ReadProcessRequest{Scope: scope, Request: req}))
}

func (s *processServer) WriteProcess(ctx context.Context, req *api.WriteProcessRequest) (*api.WriteProcessResponse, error) {
	client, scope, err := s.route(ctx, req)
	if err != nil {
		return nil, err
	}
	return unwrap(client.WriteProcess(ctx, &pb.WriteProcessRequest{Scope: scope, Request: req}))
}

func (s *processServer) SignalProcess(ctx context.Context, req *api.SignalProcessRequest) (*api.SignalProcessResponse, error) {
	client, scope, err := s.route(ctx, req)
	if err != nil {
		return nil, err
	}
	return unwrap(client.SignalProcess(ctx, &pb.SignalProcessRequest{Scope: scope, Request: req}))
}

func (s *processServer) TerminateProcess(ctx context.Context, req *api.TerminateProcessRequest) (*api.TerminateProcessResponse, error) {
	client, scope, err := s.route(ctx, req)
	if err != nil {
		return nil, err
	}
	return unwrap(client.TerminateProcess(ctx, &pb.TerminateProcessRequest{Scope: scope, Request: req}))
}

func (s *processServer) ListProcesses(ctx context.Context, req *api.ListProcessesRequest) (*api.ListProcessesResponse, error) {
	client, scope, err := s.route(ctx, req)
	if err != nil {
		return nil, err
	}
	return unwrap(client.ListProcesses(ctx, &pb.ListProcessesRequest{Scope: scope, Request: req}))
}

func (s *processServer) ReleaseProcess(ctx context.Context, req *api.ReleaseProcessRequest) (*api.ReleaseProcessResponse, error) {
	client, scope, err := s.route(ctx, req)
	if err != nil {
		return nil, err
	}
	return unwrap(client.ReleaseProcess(ctx, &pb.ReleaseProcessRequest{Scope: scope, Request: req}))
}
