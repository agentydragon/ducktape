package typedbackend

import (
	"context"
	"errors"
	"unicode/utf8"

	api "github.com/agentydragon/ducktape/agentplane/controlplane/environments/api/processpb"
	"github.com/agentydragon/ducktape/agentplane/env/api/executorpb"
	pb "github.com/agentydragon/ducktape/agentplane/env/api/processbackendpb"
	"github.com/agentydragon/ducktape/agentplane/env/runtime/execution/native"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/durationpb"
)

type ProcessServer struct {
	pb.UnimplementedProcessBackendServiceServer
	Native *native.Server
	Shell  *executorpb.ExecutionShell
}

func (s *ProcessServer) caller(scope *executorpb.ExecutionScope) (*native.Processes, error) {
	r, err := s.Native.Processes(attribution(scope))
	return r, processError(err)
}

func (s *ProcessServer) GetExecutor(_ context.Context, req *pb.GetExecutorRequest) (*pb.GetExecutorResponse, error) {
	processes, err := s.caller(req.GetScope())
	if err != nil {
		return nil, err
	}
	limits := processes.Limits()
	return &pb.GetExecutorResponse{Response: &api.GetExecutorResponse{
		ShellName: s.Shell.GetName(), ShellPath: s.Shell.GetPath(),
		StartWait: limits.GetStartWait(), MaxWait: limits.GetMaxWait(),
		MaxIdleTimeout: limits.GetMaxIdleTimeout(), MaxOutputBytes: limits.GetMaxOutputBytes(),
	}}, nil
}

func processError(err error) error {
	switch {
	case err == nil:
		return nil
	case errors.Is(err, native.ErrExecutorRestarted):
		st, detailErr := status.New(codes.FailedPrecondition, err.Error()).WithDetails(&api.ExecutorRestarted{})
		if detailErr != nil {
			return detailErr
		}
		return st.Err()
	case errors.Is(err, native.ErrUnknownProcess):
		return status.Error(codes.NotFound, "process not found")
	case errors.Is(err, native.ErrInvalidRequest):
		return status.Error(codes.InvalidArgument, err.Error())
	case errors.Is(err, native.ErrStdinClosed), errors.Is(err, native.ErrProcessesDisabled), errors.Is(err, native.ErrProcessRunning):
		return status.Error(codes.FailedPrecondition, err.Error())
	case errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded):
		return status.FromContextError(err).Err()
	default:
		return status.Error(codes.Unknown, "native process operation failed")
	}
}

func pageRequest(offset int64, maxBytes *int32, wait *durationpb.Duration) native.OutputRequest {
	req := native.OutputRequest{Offset: uint64(offset), MaxBytes: maxBytes}
	if wait != nil {
		req.Wait = new(wait.AsDuration())
	}
	return req
}

func exitCode(code *int) *int32 {
	if code == nil {
		return nil
	}
	return new(int32(*code))
}

func processOutput(p native.OutputPage) *api.ProcessOutput {
	o := &api.ProcessOutput{NextOffset: int64(p.NextOffset), SkippedBytes: int64(p.SkippedBytes), More: p.More, Exited: p.Exited, ExitCode: exitCode(p.ExitCode), Closed: p.Closed, Failure: p.Failure}
	if utf8.Valid(p.Stdout) {
		o.StdoutData = &api.ProcessOutput_Stdout{Stdout: string(p.Stdout)}
	} else {
		o.StdoutData = &api.ProcessOutput_StdoutNonUtf8{StdoutNonUtf8: p.Stdout}
	}
	if utf8.Valid(p.Stderr) {
		o.StderrData = &api.ProcessOutput_Stderr{Stderr: string(p.Stderr)}
	} else {
		o.StderrData = &api.ProcessOutput_StderrNonUtf8{StderrNonUtf8: p.Stderr}
	}
	return o
}

func (s *ProcessServer) StartProcess(ctx context.Context, in *pb.StartProcessRequest) (*pb.StartProcessResponse, error) {
	r, err := s.caller(in.GetScope())
	if err != nil {
		return nil, err
	}
	req := in.GetRequest()
	id, page, err := r.Start(ctx, native.StartRequest{Argv: req.Argv, Cwd: req.Cwd, PipeStdin: req.PipeStdin}, req.IdleTimeout.AsDuration(), pageRequest(0, req.MaxBytes, req.Wait))
	if err != nil {
		return nil, processError(err)
	}
	return &pb.StartProcessResponse{Response: &api.StartProcessResponse{ProcessId: id, Output: processOutput(page)}}, nil
}

func (s *ProcessServer) ReadProcess(ctx context.Context, in *pb.ReadProcessRequest) (*pb.ReadProcessResponse, error) {
	r, err := s.caller(in.GetScope())
	if err != nil {
		return nil, err
	}
	req := in.GetRequest()
	page, err := r.Read(ctx, req.ProcessId, pageRequest(req.Offset, req.MaxBytes, req.Wait))
	if err != nil {
		return nil, processError(err)
	}
	return &pb.ReadProcessResponse{Response: &api.ReadProcessResponse{Output: processOutput(page)}}, nil
}

func (s *ProcessServer) ListProcesses(ctx context.Context, in *pb.ListProcessesRequest) (*pb.ListProcessesResponse, error) {
	r, err := s.caller(in.GetScope())
	if err != nil {
		return nil, err
	}
	if in.GetRequest().GetPageToken() != "" {
		return nil, status.Error(codes.InvalidArgument, "unexpected process page token")
	}
	out := &api.ListProcessesResponse{}
	for _, p := range r.List() {
		out.Processes = append(out.Processes, &api.ProcessSummary{ProcessId: p.ID, Exited: p.Exited, ExitCode: exitCode(p.ExitCode), Closed: p.Closed})
	}
	return &pb.ListProcessesResponse{Response: out}, nil
}

func (s *ProcessServer) WriteProcess(ctx context.Context, in *pb.WriteProcessRequest) (*pb.WriteProcessResponse, error) {
	r, err := s.caller(in.GetScope())
	if err != nil {
		return nil, err
	}
	id := in.GetRequest().GetProcessId()
	err = r.Write(ctx, id, []byte(in.GetRequest().GetText()), in.GetRequest().GetCloseStdin())
	if err != nil {
		return nil, processError(err)
	}
	return &pb.WriteProcessResponse{Response: &api.WriteProcessResponse{}}, nil
}

func (s *ProcessServer) SignalProcess(ctx context.Context, in *pb.SignalProcessRequest) (*pb.SignalProcessResponse, error) {
	r, err := s.caller(in.GetScope())
	if err != nil {
		return nil, err
	}
	id := in.GetRequest().GetProcessId()
	err = r.Signal(id)
	if err != nil {
		return nil, processError(err)
	}
	return &pb.SignalProcessResponse{Response: &api.SignalProcessResponse{}}, nil
}

func (s *ProcessServer) TerminateProcess(ctx context.Context, in *pb.TerminateProcessRequest) (*pb.TerminateProcessResponse, error) {
	r, err := s.caller(in.GetScope())
	if err != nil {
		return nil, err
	}
	id := in.GetRequest().GetProcessId()
	running, err := r.Terminate(id)
	if err != nil {
		return nil, processError(err)
	}
	return &pb.TerminateProcessResponse{Response: &api.TerminateProcessResponse{WasRunning: running}}, nil
}

func (s *ProcessServer) ReleaseProcess(ctx context.Context, in *pb.ReleaseProcessRequest) (*pb.ReleaseProcessResponse, error) {
	r, err := s.caller(in.GetScope())
	if err != nil {
		return nil, err
	}
	id := in.GetRequest().GetProcessId()
	err = r.Release(id)
	if err != nil {
		return nil, processError(err)
	}
	return &pb.ReleaseProcessResponse{Response: &api.ReleaseProcessResponse{}}, nil
}
