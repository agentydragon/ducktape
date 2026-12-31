package service

import (
	"context"
	"testing"
	"time"

	pb "github.com/agentydragon/ducktape/agentplane/env/api/executorpb"
	"github.com/agentydragon/ducktape/agentplane/env/runtime/execution/native"
	"github.com/agentydragon/ducktape/agentplane/env/runtime/execution/testing/limitstest"
	"github.com/agentydragon/ducktape/agentplane/env/runtime/execution/typedbackend"
	"github.com/agentydragon/ducktape/agentplane/env/runtime/execution/typedproxy"
	"github.com/agentydragon/ducktape/agentplane/testing/channeltest"
	"github.com/agentydragon/ducktape/agentplane/testing/grpcserver"
	"github.com/agentydragon/ducktape/agentplane/testing/metrics"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

type connectionStream struct {
	pb.Executor_OpenSessionServer
	ctx    context.Context
	opened chan *pb.OpenSessionResponse
}

func (s connectionStream) Context() context.Context { return s.ctx }
func (s connectionStream) Send(r *pb.OpenSessionResponse) error {
	select {
	case s.opened <- r:
		return nil
	case <-s.ctx.Done():
		return s.ctx.Err()
	}
}

func TestConnectionMetrics(t *testing.T) {
	reader := metrics.Global(t)
	admit := func(ctx context.Context, scope *pb.ExecutionScope) error {
		if scope.GetSessionId() == "denied" {
			return status.Error(codes.ResourceExhausted, "unrelated quota")
		}
		return nil
	}
	core, err := native.NewWithLimits(limitstest.Native())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = core.Close() })
	g := grpc.NewServer()
	pb.RegisterExecutorServer(g, typedbackend.New(core, nil))
	server, err := typedproxy.New(t.Context(), pb.NewExecutorClient(grpcserver.ConnectInMemory(t, g)), typedproxy.Limits{SendTimeout: 10 * time.Second, MaxOpenConnections: 1, MaxOutstandingCallsPerConnection: 2}, admit)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := server.Close(); err != nil {
			t.Error(err)
		}
	})
	const prefix = "agentplane_executor_connections_"
	check := func(active int64) {
		t.Helper()
		data := metrics.Collect(t, reader)
		for name, want := range map[string]int64{"active": active, "limit": 1} {
			gauge, ok := data[prefix+name].Data.(metricdata.Gauge[int64])
			if !ok || len(gauge.DataPoints) != 1 {
				t.Fatalf("%s: %+v", name, data)
			}
			point := gauge.DataPoints[0]
			label, _ := point.Attributes.Value("implementation")
			if point.Attributes.Len() != 1 || label.AsString() != "native" || point.Value != want {
				t.Fatalf("%s: got %+v, want %d", name, point, want)
			}
		}
	}
	check(0)
	request := func(id string) *pb.OpenSessionRequest {
		return &pb.OpenSessionRequest{RequestId: id, Scope: &pb.ExecutionScope{ExpectedIncarnationUid: "incarnation", Attribution: &pb.ExecutionScope_SessionId{SessionId: id}}}
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	stream := connectionStream{ctx: ctx, opened: make(chan *pb.OpenSessionResponse)}
	done := make(chan error, 1)
	go func() { done <- server.OpenSession(request("holder"), stream) }()
	if response := channeltest.ReceiveWithin(t, 3*time.Second, stream.opened, "open connection"); response.GetExecutionSessionId() == "" {
		t.Fatalf("open: %v", response)
	}
	check(1)
	for _, id := range []string{"excess", "denied"} {
		attempt, stop := context.WithTimeout(t.Context(), time.Second)
		err := server.OpenSession(request(id), connectionStream{ctx: attempt})
		stop()
		if status.Code(err) != codes.ResourceExhausted {
			t.Fatalf("%s: %v", id, err)
		}
	}
	check(1)
	cancel()
	channeltest.ReceiveWithin(t, 3*time.Second, done, "release slot")
	check(0)
	if err := server.Close(); err != nil {
		t.Fatal(err)
	}
	data := metrics.Collect(t, reader)
	for _, name := range []string{"active", "limit"} {
		if _, ok := data[prefix+name]; ok {
			t.Errorf("%s gauge leaked after close", name)
		}
	}
	sum, ok := data[prefix+"rejections_total"].Data.(metricdata.Sum[int64])
	if !ok || !sum.IsMonotonic || len(sum.DataPoints) != 2 {
		t.Fatalf("rejections: %+v", data)
	}
	want := map[string]bool{"capacity": true, "admission": true}
	for _, p := range sum.DataPoints {
		label, _ := p.Attributes.Value("implementation")
		reason, _ := p.Attributes.Value("reason")
		if p.Attributes.Len() != 2 || label.AsString() != "native" || !want[reason.AsString()] || p.Value != 1 {
			t.Errorf("unexpected rejection: %+v", p)
		}
		delete(want, reason.AsString())
	}
}
