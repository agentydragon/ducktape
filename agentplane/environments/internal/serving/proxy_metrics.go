package serving

import (
	"context"
	"sync"

	executorpb "github.com/agentydragon/ducktape/agentplane/env/runtime/execution/executorpb"
	harnesshostpb "github.com/agentydragon/ducktape/agentplane/harness_host/harnesshostpb"
	"github.com/prometheus/client_golang/prometheus"
	"google.golang.org/grpc"
	ctrlmetrics "sigs.k8s.io/controller-runtime/pkg/metrics"
)

// Scrape target labels identify the replica. Count handlers, including streams
// on reused channels, without recording Environment or Session identities.
type proxyCalls map[string]prometheus.Gauge

var proxyMetrics = sync.OnceValue(func() proxyCalls { return registerProxyCalls(ctrlmetrics.Registry) })

func registerProxyCalls(reg prometheus.Registerer) proxyCalls {
	active := prometheus.NewGaugeVec(prometheus.GaugeOpts{
		Name: "agentplane_runtime_proxy_active_calls",
		Help: "Runtime proxy calls currently executing, including streams until handler return.",
	}, []string{"service", "method", "kind"})
	reg.MustRegister(active)
	calls := make(proxyCalls)
	register := func(service string, desc *grpc.ServiceDesc) {
		prefix := "/" + desc.ServiceName + "/"
		for _, m := range desc.Methods {
			calls[prefix+m.MethodName] = active.WithLabelValues(service, m.MethodName, "unary")
		}
		for _, m := range desc.Streams {
			calls[prefix+m.StreamName] = active.WithLabelValues(service, m.StreamName, "stream")
		}
	}
	register("harness_host", &harnesshostpb.HarnessHost_ServiceDesc)
	register("executor", &executorpb.Executor_ServiceDesc)
	return calls
}

func (m proxyCalls) begin(method string) func() {
	gauge := m[method]
	if gauge == nil {
		return func() {}
	}
	gauge.Inc()
	return gauge.Dec
}

func (m proxyCalls) unary(ctx context.Context, req any, info *grpc.UnaryServerInfo, handler grpc.UnaryHandler) (any, error) {
	defer m.begin(info.FullMethod)()
	return handler(ctx, req)
}

func (m proxyCalls) stream(server any, stream grpc.ServerStream, info *grpc.StreamServerInfo, handler grpc.StreamHandler) error {
	defer m.begin(info.FullMethod)()
	return handler(server, stream)
}
