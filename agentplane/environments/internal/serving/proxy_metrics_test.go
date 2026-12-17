package serving

import (
	"context"
	"testing"

	executorpb "github.com/agentydragon/ducktape/agentplane/env/runtime/execution/executorpb"
	harnesshostpb "github.com/agentydragon/ducktape/agentplane/harness_host/harnesshostpb"
	"github.com/prometheus/client_golang/prometheus"
	"google.golang.org/grpc"
)

func TestProxyMetricsDuringWatch(t *testing.T) {
	reg := prometheus.NewRegistry()
	calls := registerProxyCalls(reg)
	check := func(watches, reads float64) {
		t.Helper()
		families, err := reg.Gather()
		if err != nil {
			t.Fatal(err)
		}
		if len(families) != 1 || len(families[0].Metric) != len(calls) {
			t.Fatalf("expected one active call gauge per method: %v", families)
		}
		want := map[string]float64{"harness_host/WatchSessions/stream": watches, "executor/ReadProcess/unary": reads, "executor/WriteProcess/unary": 0}
		for _, m := range families[0].Metric {
			labels := map[string]string{}
			for _, p := range m.Label {
				labels[p.GetName()] = p.GetValue()
			}
			key := labels["service"] + "/" + labels["method"] + "/" + labels["kind"]
			if got := m.GetGauge().GetValue(); got != want[key] {
				t.Fatalf("%s: got %v want %v", key, got, want[key])
			}
			delete(want, key)
		}
		if len(want) != 0 {
			t.Fatalf("missing gauges: %v", want)
		}
	}
	check(0, 0)
	watch := &grpc.StreamServerInfo{FullMethod: harnesshostpb.HarnessHost_WatchSessions_FullMethodName}
	err := calls.stream(nil, nil, watch, func(any, grpc.ServerStream) error {
		check(1, 0)
		read := &grpc.UnaryServerInfo{FullMethod: executorpb.Executor_ReadProcess_FullMethodName}
		_, err := calls.unary(t.Context(), nil, read, func(context.Context, any) (any, error) {
			check(1, 1)
			return nil, context.DeadlineExceeded
		})
		if err != context.DeadlineExceeded {
			t.Fatalf("read: %v", err)
		}
		check(1, 0)
		return context.Canceled
	})
	if err != context.Canceled {
		t.Fatalf("watch: %v", err)
	}
	check(0, 0)
}
