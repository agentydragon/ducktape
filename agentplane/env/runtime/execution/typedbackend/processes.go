package typedbackend

import (
	"context"
	"errors"
	"maps"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	api "github.com/agentydragon/ducktape/agentplane/controlplane/environments/api/processpb"
	"github.com/agentydragon/ducktape/agentplane/env/api/executorpb"
	pb "github.com/agentydragon/ducktape/agentplane/env/api/processbackendpb"
	"github.com/agentydragon/ducktape/agentplane/env/runtime/execution/native"
	"google.golang.org/genproto/googleapis/rpc/errdetails"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/durationpb"
	"google.golang.org/protobuf/types/known/timestamppb"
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
	var limit *native.LimitError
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
	case errors.As(err, &limit):
		st, detailErr := status.New(codes.InvalidArgument, err.Error()).WithDetails(&errdetails.BadRequest{
			FieldViolations: []*errdetails.BadRequest_FieldViolation{{Field: limit.Field, Description: "maximum: " + limit.Maximum}},
		})
		if detailErr != nil {
			return detailErr
		}
		return st.Err()
	case errors.Is(err, native.ErrInvalidRequest):
		return status.Error(codes.InvalidArgument, err.Error())
	case errors.Is(err, native.ErrStartRefused), errors.Is(err, native.ErrStdinClosed), errors.Is(err, native.ErrProcessesDisabled), errors.Is(err, native.ErrProcessRunning):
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

func exitReason(reason native.ExitReason) api.ProcessExitReason {
	switch reason {
	case native.ExitNormal:
		return api.ProcessExitReason_PROCESS_EXIT_REASON_EXITED
	case native.ExitSignal:
		return api.ProcessExitReason_PROCESS_EXIT_REASON_SIGNAL
	case native.ExitIdleTimeout:
		return api.ProcessExitReason_PROCESS_EXIT_REASON_IDLE_TIMEOUT
	case native.ExitTerminated:
		return api.ProcessExitReason_PROCESS_EXIT_REASON_TERMINATED
	default:
		return api.ProcessExitReason_PROCESS_EXIT_REASON_UNSPECIFIED
	}
}

func partialRune(b []byte) int {
	for n := 1; n <= min(len(b), utf8.UTFMax); n++ {
		suffix := b[len(b)-n:]
		if utf8.RuneStart(suffix[0]) {
			if !utf8.FullRune(suffix) {
				return n
			}
			break
		}
	}
	return 0
}

// Replace each malformed sequence once, including a truncated prefix.
// Adjacent invalid leading bytes are separate errors.
func outputText(data []byte) string {
	if utf8.Valid(data) {
		return string(data)
	}
	var text strings.Builder
	text.Grow(len(data))
	for len(data) > 0 {
		r, n := utf8.DecodeRune(data)
		if r == utf8.RuneError && n == 1 {
			for n < len(data) && !utf8.FullRune(data[:n+1]) {
				n++
			}
		}
		text.WriteRune(r)
		data = data[n:]
	}
	return text.String()
}

// Split streams only here. The cursor spans both, so if a partial rune
// straddles chunks, later bytes on the other stream must wait with it.
func processOutput(p native.OutputPage) *api.ProcessOutput {
	var stdout, stderr []byte
	var safeOut, safeErr int
	for _, chunk := range p.Chunks {
		switch chunk.Stream {
		case "stdout":
			stdout = append(stdout, chunk.Data...)
		case "stderr":
			stderr = append(stderr, chunk.Data...)
		}
		outTail, errTail := partialRune(stdout), partialRune(stderr)
		switch {
		case outTail == 0 && errTail == 0:
			safeOut, safeErr = len(stdout), len(stderr)
		case chunk.Stream == "stdout" && errTail == 0 && outTail <= len(chunk.Data):
			safeOut, safeErr = len(stdout)-outTail, len(stderr)
		case chunk.Stream == "stderr" && outTail == 0 && errTail <= len(chunk.Data):
			safeOut, safeErr = len(stdout), len(stderr)-errTail
		}
	}
	held := len(stdout) + len(stderr) - safeOut - safeErr
	// Only the final page can classify an incomplete suffix as malformed.
	if held > 0 && (p.More || !p.Closed) {
		stdout, stderr = stdout[:safeOut], stderr[:safeErr]
		p.NextOffset -= uint64(held)
		p.More = true
	}
	o := &api.ProcessOutput{NextOffset: int64(p.NextOffset), SkippedBytes: int64(p.SkippedBytes), More: p.More, Exited: p.Exited, ExitCode: exitCode(p.ExitCode), ExitReason: exitReason(p.ExitReason), Closed: p.Closed, Failure: p.Failure}
	o.StdoutData = &api.ProcessOutput_Stdout{Stdout: outputText(stdout)}
	o.StderrData = &api.ProcessOutput_Stderr{Stderr: outputText(stderr)}
	return o
}

func (s *ProcessServer) StartProcess(ctx context.Context, in *pb.StartProcessRequest) (*pb.StartProcessResponse, error) {
	r, err := s.caller(in.GetScope())
	if err != nil {
		return nil, err
	}
	env := make([]string, 0, len(in.Environment))
	for _, name := range slices.Sorted(maps.Keys(in.Environment)) {
		env = append(env, name+"="+in.Environment[name])
	}
	req := in.GetRequest()
	id, page, err := r.Start(ctx, native.StartRequest{
		Argv: req.Argv, Cwd: req.Cwd, PipeStdin: req.PipeStdin, Environment: env,
	}, req.IdleTimeout.AsDuration(), pageRequest(0, req.MaxBytes, req.Wait))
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
	output, err := readOutput(ctx, r.Read, req.ProcessId, pageRequest(req.Offset, req.MaxBytes, req.Wait))
	if err != nil {
		return nil, processError(err)
	}
	return &pb.ReadProcessResponse{Response: &api.ReadProcessResponse{Output: output}}, nil
}

func readOutput(ctx context.Context, read func(context.Context, string, native.OutputRequest) (native.OutputPage, error), id string, req native.OutputRequest) (*api.ProcessOutput, error) {
	deadline := time.Now()
	if req.Wait != nil {
		deadline = deadline.Add(*req.Wait)
	}
	for {
		page, err := read(ctx, id, req)
		if err != nil {
			return nil, err
		}
		output := processOutput(page)
		remaining := time.Until(deadline)
		if uint64(output.NextOffset) != req.Offset || !output.More || page.Full || page.Closed || page.Failure != nil || remaining <= 0 {
			return output, nil
		}
		// Wait for another byte, not the partial rune we just saw. The
		// next byte could complete it, invalidate it, or be on another stream.
		req.MinBytes = int(page.NextOffset-req.Offset) + 1
		req.Wait = &remaining
	}
}

func (s *ProcessServer) ListProcesses(ctx context.Context, in *pb.ListProcessesRequest) (*pb.ListProcessesResponse, error) {
	r, err := s.caller(in.GetScope())
	if err != nil {
		return nil, err
	}
	out := &api.ListProcessesResponse{}
	for _, p := range r.List() {
		out.Processes = append(out.Processes, &api.ProcessSummary{ProcessId: p.ID, Argv: p.Argv, StartedAt: timestamppb.New(p.StartedAt), Exited: p.Exited, ExitCode: exitCode(p.ExitCode), ExitReason: exitReason(p.ExitReason), Closed: p.Closed})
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
