package runtimecontrol

import (
	"context"
	"crypto/x509"
	"errors"
	"net"
	"strconv"
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/environmentapi"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/internal/controller"
	"github.com/agentydragon/ducktape/agentplane/env/api/environmentruntimepb"
	"github.com/agentydragon/ducktape/agentplane/identity/credentials/workloadid"
	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	peertlstesting "github.com/agentydragon/ducktape/agentplane/net/peertls/testing"
	environmentruntimestatepb "github.com/agentydragon/ducktape/agentplane/proto/environmentruntimestatepb"
	"github.com/agentydragon/ducktape/agentplane/testing/grpcserver"
	"google.golang.org/grpc"
)

type passiveRuntime struct {
	environmentruntimepb.UnimplementedEnvironmentRuntimeServer
	requests chan *environmentruntimepb.WatchStateRequest
	deadline chan time.Time
	response *environmentruntimepb.WatchStateResponse
}

func (r *passiveRuntime) WatchState(
	request *environmentruntimepb.WatchStateRequest,
	stream grpc.ServerStreamingServer[environmentruntimepb.WatchStateResponse],
) error {
	deadline, _ := stream.Context().Deadline()
	r.deadline <- deadline
	r.requests <- request
	if err := stream.Send(r.response); err != nil {
		return err
	}
	<-stream.Context().Done()
	return stream.Context().Err()
}

type observationGateway struct {
	environmentruntimepb.UnimplementedGatewayLifecycleServiceServer
	binding chan *environmentruntimepb.GatewayLifecycleServiceObserveRequest
}

func (g *observationGateway) Observe(req *environmentruntimepb.GatewayLifecycleServiceObserveRequest, stream grpc.ServerStreamingServer[environmentruntimepb.GatewayLifecycleServiceObserveResponse]) error {
	g.binding <- req
	if err := stream.Send(&environmentruntimepb.GatewayLifecycleServiceObserveResponse{State: &environmentruntimepb.WatchStateResponse{
		EnvironmentUid: req.EnvironmentUid, IncarnationUid: req.IncarnationUid, EnvironmentRuntimeBootId: req.BootId,
		Facts: &environmentruntimestatepb.EnvironmentRuntimeFacts{}, Resources: &environmentruntimepb.RuntimeResources{},
	}}); err != nil {
		return err
	}
	<-stream.Context().Done()
	return stream.Context().Err()
}

func TestRuntimeWatcherBindsDirectlyAndForwardsOnlyGatewayFacts(t *testing.T) {
	const credentialID = "0123456789abcdef0123456789abcdef"
	uri, err := (workloadid.ID{Namespace: "agentplane", Name: "environment", CredentialID: credentialID}).URI()
	if err != nil {
		t.Fatal(err)
	}
	ca := peertlstesting.NewCA(t)
	runtimeTLS := ca.IssueWithUsage(t, uri, x509.ExtKeyUsageServerAuth)
	controllerTLS := ca.IssueWithUsage(t, peertls.EnvironmentControllerURI, x509.ExtKeyUsageClientAuth)
	serverCredentials, err := runtimeTLS.ServerCredentials(peertls.EnvironmentControllerURI)
	if err != nil {
		t.Fatal(err)
	}
	listener, err := net.Listen("tcp", net.JoinHostPort("127.0.0.1", strconv.Itoa(environmentapi.EnvironmentRuntimeServicePort)))
	if err != nil {
		t.Fatalf("listen on Runtime test port: %v", err)
	}
	server := grpc.NewServer(grpc.Creds(serverCredentials))
	runtime := &passiveRuntime{
		deadline: make(chan time.Time, 1),
		requests: make(chan *environmentruntimepb.WatchStateRequest, 1),
		response: &environmentruntimepb.WatchStateResponse{
			EnvironmentUid: "environment-uid", IncarnationUid: "pod-uid", EnvironmentRuntimeBootId: "runtime-boot",
			Facts: &environmentruntimestatepb.EnvironmentRuntimeFacts{},
		},
	}
	environmentruntimepb.RegisterEnvironmentRuntimeServer(server, runtime)
	go func() { _ = server.Serve(listener) }()
	t.Cleanup(func() {
		server.Stop()
		_ = listener.Close()
	})

	pin := controller.RuntimeTarget{Namespace: "agentplane", Name: "environment", EnvironmentUID: "environment-uid", IncarnationUID: "pod-uid", Address: "127.0.0.1", CredentialID: credentialID}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	responses := make(chan *environmentruntimepb.WatchStateResponse, 1)
	result := make(chan error, 1)
	gatewayCredentials, err := ca.Issue(t, peertls.RuntimeProxyURI).ServerCredentials(peertls.EnvironmentControllerURI)
	if err != nil {
		t.Fatal(err)
	}
	gateway := &observationGateway{binding: make(chan *environmentruntimepb.GatewayLifecycleServiceObserveRequest, 1)}
	proxy := grpc.NewServer(grpc.Creds(gatewayCredentials))
	environmentruntimepb.RegisterGatewayLifecycleServiceServer(proxy, gateway)
	client, err := NewLifecycleGateway(grpcserver.Serve(t, proxy), ca.IssueClientTLS(t, peertls.EnvironmentControllerURI, peertls.EnvironmentControllerURI), "owner", 7*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	watcher := RuntimeWatcher{
		Gateway: client, Security: peertls.Security{Mode: peertls.MutualTLS, TLS: &controllerTLS},
		HeartbeatTimeout: 2 * time.Second,
	}
	started := time.Now()
	go func() {
		result <- watcher.Watch(ctx, pin, func(response *environmentruntimepb.WatchStateResponse) error {
			responses <- response
			return nil
		})
	}()

	select {
	case request := <-runtime.requests:
		checkRPCDeadline(t, <-runtime.deadline, started, watcher.HeartbeatTimeout)
		if request.GetEnvironmentUid() != pin.EnvironmentUID || request.GetIncarnationUid() != pin.IncarnationUID ||
			!request.GetObserveOnly() {
			t.Fatalf("WatchState request = %v, want passive watch for this Environment incarnation", request)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("Runtime did not receive a direct mTLS WatchState request")
	}

	select {
	case response := <-responses:
		if response.GetEnvironmentRuntimeBootId() != "runtime-boot" || response.GetFacts() == nil || response.GetResources() == nil {
			t.Fatalf("forwarded Runtime state = %v", response)
		}
		req := <-gateway.binding
		if req.ExpectedPeerUri != uri || req.Host != pin.Address || req.EnvironmentUid != pin.EnvironmentUID || req.IncarnationUid != pin.IncarnationUID {
			t.Fatalf("wrong gateway binding: %v", req)
		}
	case err := <-result:
		t.Fatalf("watch failed: %v", err)
	case <-time.After(5 * time.Second):
		t.Fatal("RuntimeWatcher did not forward the state snapshot")
	}
	cancel()
	select {
	case err := <-result:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("Watch returned %v after cancellation, want context.Canceled", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("RuntimeWatcher did not stop after context cancellation")
	}

	// The gateway sends one frame and then stays silent.
	silentCtx, stop := context.WithTimeout(t.Context(), 5*time.Second)
	defer stop()
	watcher.HeartbeatTimeout = 500 * time.Millisecond
	var received bool
	err = watcher.Watch(silentCtx, pin, func(*environmentruntimepb.WatchStateResponse) error {
		received = true
		return nil
	})
	if !received || err == nil || err.Error() != "gateway Runtime observation timed out" {
		t.Fatalf("silent watch: received=%t, err=%v", received, err)
	}
}

func checkRPCDeadline(t *testing.T, deadline, started time.Time, timeout time.Duration) {
	t.Helper()
	// gRPC transmits a rounded remaining duration, not an absolute deadline.
	if deadline.Before(started.Add(timeout-time.Millisecond)) || deadline.After(time.Now().Add(timeout+time.Millisecond)) {
		t.Fatalf("RPC deadline %v, want %v from call start", deadline, timeout)
	}
}
