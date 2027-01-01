// Package typedbackend exposes native execution to Runtime's local transport.
// Runtime remains responsible for external admission and incarnation checks.
package typedbackend

import (
	"context"
	"errors"
	"math"
	"time"

	pb "github.com/agentydragon/ducktape/agentplane/env/api/executorpb"
	"github.com/agentydragon/ducktape/agentplane/env/runtime/execution/envpolicy"
	"github.com/agentydragon/ducktape/agentplane/env/runtime/execution/native"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

type Server struct {
	pb.UnimplementedExecutorServer
	native *native.Server
	shell  *pb.ExecutionShell
}

// UnknownFileCode is the upstream code (JSON-RPC invalid params) of a rejection naming a file handle the
// execution session does not hold.
const UnknownFileCode int32 = -32602

func New(s *native.Server, shell *pb.ExecutionShell) *Server { return &Server{native: s, shell: shell} }

func completed() *pb.ExecutionStatus {
	return &pb.ExecutionStatus{Outcome: pb.ExecutionStatus_OUTCOME_COMPLETED}
}

func rejected(err error) *pb.ExecutionStatus {
	if err == nil {
		return completed()
	}
	response := &pb.ExecutionStatus{Outcome: pb.ExecutionStatus_OUTCOME_REJECTED, Message: err.Error()}
	if errors.Is(err, native.ErrUnknownFile) {
		code := UnknownFileCode
		response.UpstreamCode = &code
	}
	return response
}

// A native failure after invocation can follow a partial mutation. Do not claim
// that it had no effect merely because a local error was returned.
func uncertain(err error) *pb.ExecutionStatus {
	if err == nil {
		return completed()
	}
	return &pb.ExecutionStatus{Outcome: pb.ExecutionStatus_OUTCOME_UNKNOWN, Message: err.Error()}
}

func attribution(scope *pb.ExecutionScope) native.Attribution {
	return native.Attribution{SessionID: scope.GetSessionId(), IdentityUID: scope.GetIdentityUid()}
}

func (s *Server) session(scope *pb.ExecutionScope, id string) (*native.Session, error) {
	if id == "" {
		return nil, errors.New("execution session ID required")
	}
	owner := attribution(scope)
	if owner == (native.Attribution{}) {
		return nil, errors.New("execution attribution required")
	}
	return s.native.Session(owner, id)
}

func (s *Server) OpenSession(r *pb.OpenSessionRequest, stream pb.Executor_OpenSessionServer) error {
	if r.GetRequestId() == "" {
		return status.Error(codes.InvalidArgument, "request ID required")
	}
	sess, err := s.native.OpenAttributedSession(attribution(r.GetScope()), r.GetResumeSessionId())
	if errors.Is(err, native.ErrForeignSession) {
		return status.Error(codes.PermissionDenied, err.Error())
	}
	if err == nil {
		defer s.native.Detach(sess.ID())
	}
	response := &pb.OpenSessionResponse{Status: rejected(err)}
	if errors.Is(err, native.ErrUnknownSession) && r.GetResumeSessionId() != "" {
		code := int32(-32600)
		response.Status.Message = "unknown session id " + r.GetResumeSessionId()
		response.Status.UpstreamCode = &code
	}
	if err == nil {
		response.ExecutionSessionId = sess.ID()
		response.Shell = s.shell
	}
	var changed <-chan struct{}
	if sess != nil {
		changed = sess.Changes()
	}
	if err := stream.Send(response); err != nil {
		return err
	}
	if sess == nil {
		return nil
	}
	for {
		select {
		case <-stream.Context().Done():
			return nil
		case <-changed:
			changed = sess.Changes()
			if err := stream.Send(&pb.OpenSessionResponse{ExecutionSessionId: sess.ID(), ProcessChanged: true}); err != nil {
				return err
			}
		}
	}
}

func (s *Server) StartProcess(ctx context.Context, r *pb.StartProcessRequest) (*pb.StartProcessResponse, error) {
	sess, err := s.session(r.GetScope(), r.GetExecutionSessionId())
	if err != nil {
		return &pb.StartProcessResponse{Status: rejected(err)}, nil
	}
	env, err := envpolicy.FromProto(r.EnvironmentPolicy).Build(r.Environment, s.native.EnvironmentPolicy())
	if err != nil {
		return &pb.StartProcessResponse{Status: rejected(err)}, nil
	}
	err = sess.Start(native.StartRequest{ProcessID: r.ProcessId, Argv: r.Argv, Cwd: r.Cwd, Environment: env, TTY: r.Tty, PipeStdin: r.PipeStdin, Arg0: r.Arg0})

	res := &pb.StartProcessResponse{Status: uncertain(err)}
	if err == nil {
		res.ProcessId = r.ProcessId
	}
	return res, nil
}

func (s *Server) ReadProcess(ctx context.Context, r *pb.ReadProcessRequest) (*pb.ReadProcessResponse, error) {
	sess, err := s.session(r.GetScope(), r.GetExecutionSessionId())
	if err != nil {
		return &pb.ReadProcessResponse{Status: rejected(err)}, nil
	}
	v, err := sess.Read(ctx, r.ProcessId, r.AfterSeq, int(r.MaxBytes), time.Duration(r.WaitMs)*time.Millisecond)
	out := &pb.ReadProcessResponse{Status: rejected(err), NextSeq: v.NextSeq, Exited: v.Exited, Closed: v.Closed, Failure: v.Failure}
	if v.ExitCode != nil {
		code := int32(*v.ExitCode)
		out.ExitCode = &code
	}
	for _, c := range v.Chunks {
		out.Chunks = append(out.Chunks, &pb.ExecutionOutputChunk{Seq: c.Seq, Stream: c.Stream, Data: c.Data})
	}
	return out, nil
}

func (s *Server) WriteProcess(ctx context.Context, r *pb.WriteProcessRequest) (*pb.WriteProcessResponse, error) {
	sess, err := s.session(r.GetScope(), r.GetExecutionSessionId())
	if err != nil {
		return &pb.WriteProcessResponse{Status: rejected(err)}, nil
	}
	v, err := sess.WriteContext(ctx, r.ProcessId, r.WriteId, r.Data)
	return &pb.WriteProcessResponse{Status: uncertain(err), WriteStatus: v}, nil
}

func (s *Server) SignalProcess(ctx context.Context, r *pb.SignalProcessRequest) (*pb.SignalProcessResponse, error) {
	sess, err := s.session(r.GetScope(), r.GetExecutionSessionId())
	if err == nil {
		if r.Signal != "interrupt" {
			err = errors.New("unsupported signal")
		} else {
			err = sess.Signal(r.ProcessId)
		}
	}
	return &pb.SignalProcessResponse{Status: uncertain(err)}, nil
}

func (s *Server) TerminateProcess(ctx context.Context, r *pb.TerminateProcessRequest) (*pb.TerminateProcessResponse, error) {
	sess, err := s.session(r.GetScope(), r.GetExecutionSessionId())
	var running bool
	if err == nil {
		running, err = sess.Terminate(r.ProcessId)
	}
	return &pb.TerminateProcessResponse{Status: uncertain(err), Running: running}, nil
}

func (s *Server) GetFileMetadata(ctx context.Context, r *pb.GetFileMetadataRequest) (*pb.GetFileMetadataResponse, error) {
	sess, err := s.session(r.GetScope(), r.GetExecutionSessionId())
	if err != nil {
		return &pb.GetFileMetadataResponse{Status: rejected(err)}, nil
	}
	v, err := sess.Metadata(r.Path)
	return &pb.GetFileMetadataResponse{Status: rejected(err), IsDirectory: v.IsDirectory, IsFile: v.IsFile, IsSymlink: v.IsSymlink, Size: v.Size}, nil
}

func (s *Server) OpenFile(ctx context.Context, r *pb.OpenFileRequest) (*pb.OpenFileResponse, error) {
	sess, err := s.session(r.GetScope(), r.GetExecutionSessionId())
	if err == nil {
		err = sess.OpenFile(r.HandleId, r.Path)
	}
	out := &pb.OpenFileResponse{Status: rejected(err)}
	if err == nil {
		out.HandleId = r.HandleId
	}
	return out, nil
}

func (s *Server) ReadFile(ctx context.Context, r *pb.ReadFileRequest) (*pb.ReadFileResponse, error) {
	sess, err := s.session(r.GetScope(), r.GetExecutionSessionId())
	if err != nil {
		return &pb.ReadFileResponse{Status: rejected(err)}, nil
	}
	if r.Offset > math.MaxInt64 {
		return &pb.ReadFileResponse{Status: rejected(errors.New("offset out of range"))}, nil
	}
	data, eof, err := sess.ReadFile(r.HandleId, int64(r.Offset), int(r.Length))
	return &pb.ReadFileResponse{Status: rejected(err), Data: data, Eof: eof}, nil
}

func (s *Server) CloseFile(ctx context.Context, r *pb.CloseFileRequest) (*pb.CloseFileResponse, error) {
	sess, err := s.session(r.GetScope(), r.GetExecutionSessionId())
	if err != nil {
		return &pb.CloseFileResponse{Status: rejected(err)}, nil
	}
	err = sess.CloseFile(r.HandleId)
	if err != nil && !errors.Is(err, native.ErrUnknownFile) {
		// The handle is released; only closing its descriptor failed.
		return &pb.CloseFileResponse{Status: &pb.ExecutionStatus{Outcome: pb.ExecutionStatus_OUTCOME_COMPLETED, Message: err.Error()}}, nil
	}
	return &pb.CloseFileResponse{Status: rejected(err)}, nil
}
