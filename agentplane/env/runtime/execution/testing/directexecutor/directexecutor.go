// Package directexecutor serves the native executor through the production typed proxy on an insecure
// loopback listener: the Sampler's insecure_localtest_direct_executor boundary.
package directexecutor

import (
	"context"
	"errors"
	"net"
	"time"

	"github.com/agentydragon/ducktape/agentplane/env/api/executorpb"
	"github.com/agentydragon/ducktape/agentplane/env/runtime/execution/native"
	"github.com/agentydragon/ducktape/agentplane/env/runtime/execution/testing/limitstest"
	"github.com/agentydragon/ducktape/agentplane/env/runtime/execution/typedbackend"
	"github.com/agentydragon/ducktape/agentplane/env/runtime/execution/typedproxy"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
)

// Serve answers Executor calls on listener until ctx ends. incarnationUID is the binding Environments
// would supply on a Session's first open. options configure the listener's server, such as a test's interceptors.
func Serve(ctx context.Context, listener net.Listener, incarnationUID string, options ...grpc.ServerOption) error {
	core, err := native.NewWithLimits(limitstest.Native())
	if err != nil {
		return err
	}
	defer core.Close()
	backendListener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return err
	}
	backend := grpc.NewServer()
	executorpb.RegisterExecutorServer(backend, typedbackend.New(core, &executorpb.ExecutionShell{Name: "bash", Path: "/bin/bash"}))
	go func() { _ = backend.Serve(backendListener) }()
	defer backend.Stop()
	connection, err := grpc.NewClient(backendListener.Addr().String(), grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		return err
	}
	defer connection.Close()
	proxy, err := typedproxy.New(ctx, executorpb.NewExecutorClient(connection), typedproxy.Limits{SendTimeout: 10 * time.Second, MaxOpenConnections: 32, MaxOutstandingCallsPerConnection: 64}, func(context.Context, *executorpb.ExecutionScope) error {
		return nil
	})
	if err != nil {
		return err
	}
	defer proxy.Close()
	server := grpc.NewServer(options...)
	executorpb.RegisterExecutorServer(server, &bindingExecutor{Proxy: proxy, incarnationUID: incarnationUID})
	stopped := make(chan struct{})
	go func() {
		defer close(stopped)
		<-ctx.Done()
		server.Stop()
	}()
	err = server.Serve(listener)
	<-stopped
	if errors.Is(err, grpc.ErrServerStopped) {
		return nil
	}
	return err
}

// bindingExecutor supplies the Environments first-open binding at the direct local-test boundary.
type bindingExecutor struct {
	*typedproxy.Proxy
	incarnationUID string
}

func (s *bindingExecutor) OpenSession(request *executorpb.OpenSessionRequest, stream grpc.ServerStreamingServer[executorpb.OpenSessionResponse]) error {
	request = proto.CloneOf(request)
	if request.GetScope() == nil {
		return status.Error(codes.InvalidArgument, "scope is required")
	}
	if request.Scope.ExpectedIncarnationUid == "" {
		if request.ResumeSessionId != nil {
			return status.Error(codes.InvalidArgument, "resuming requires an incarnation fence")
		}
		request.Scope.ExpectedIncarnationUid = s.incarnationUID
	}
	return s.Proxy.OpenSession(request, &bindingStream{ServerStreamingServer: stream, incarnationUID: request.Scope.ExpectedIncarnationUid})
}

type bindingStream struct {
	grpc.ServerStreamingServer[executorpb.OpenSessionResponse]
	incarnationUID string
}

func (s *bindingStream) Send(response *executorpb.OpenSessionResponse) error {
	if s.incarnationUID != "" {
		response = proto.CloneOf(response)
		response.IncarnationUid = s.incarnationUID
		s.incarnationUID = ""
	}
	return s.ServerStreamingServer.Send(response)
}
