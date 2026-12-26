// Command buildbuddy-queue-observer estimates KVM demand from read-only BuildBuddy RPCs.
package main

import (
	"context"
	"crypto/tls"
	"flag"
	"fmt"
	"log/slog"
	"net/http"
	"os"
	"os/signal"
	"sync"
	"syscall"
	"time"

	bb "github.com/buildbuddy-io/buildbuddy/proto/buildbuddy_service"
	"github.com/prometheus/client_golang/prometheus"
	"github.com/prometheus/client_golang/prometheus/promhttp"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
)

func main() {
	if err := run(); err != nil {
		slog.Error("observer stopped", "error", err)
		os.Exit(1)
	}
}

func run() error {
	listen := flag.String("listen", ":8080", "HTTP address for /metrics and /healthz")
	flag.Parse()
	key := os.Getenv("BUILDBUDDY_API_KEY")
	if key == "" {
		return fmt.Errorf("BUILDBUDDY_API_KEY is required")
	}
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, os.Interrupt)
	defer stop()
	ctx = metadata.AppendToOutgoingContext(ctx, "x-buildbuddy-api-key", key)
	registry := prometheus.NewRegistry()
	reg := prometheus.WrapRegistererWith(prometheus.Labels{"pool": pool}, registry)
	calls := prometheus.NewCounterVec(prometheus.CounterOpts{
		Name: "buildbuddy_observer_requests_total",
		Help: "BuildBuddy RPCs by method and gRPC status.",
	}, []string{"method", "code"})
	elapsed := prometheus.NewHistogram(prometheus.HistogramOpts{
		Name: "buildbuddy_observer_scan_duration_seconds",
		Help: "Wall time for live scans, including failed scans.",
	})
	reg.MustRegister(calls, elapsed)
	conn, err := grpc.NewClient("dns:///app.buildbuddy.io:443",
		grpc.WithTransportCredentials(credentials.NewTLS(&tls.Config{MinVersion: tls.VersionTLS12})),
		grpc.WithUnaryInterceptor(func(ctx context.Context, method string, req, resp any, cc *grpc.ClientConn, invoke grpc.UnaryInvoker, opts ...grpc.CallOption) error {
			err := invoke(ctx, method, req, resp, cc, opts...)
			calls.WithLabelValues(method, status.Code(err).String()).Inc()
			return err
		}))
	if err != nil {
		return err
	}
	defer conn.Close()
	src := source{client: bb.NewBuildBuddyServiceClient(conn)}
	o := newObserver(reg, time.Now())
	var mu sync.RWMutex
	metrics := promhttp.HandlerFor(registry, promhttp.HandlerOpts{})
	mux := http.NewServeMux()
	mux.HandleFunc("GET /metrics", func(w http.ResponseWriter, r *http.Request) {
		mu.RLock()
		defer mu.RUnlock()
		metrics.ServeHTTP(w, r)
	})
	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusOK) })
	server := &http.Server{Addr: *listen, Handler: mux, ReadHeaderTimeout: 5 * time.Second, WriteTimeout: 5 * time.Second}
	failed := make(chan error, 1)
	go func() { failed <- server.ListenAndServe() }()
	defer server.Close()
	tick := time.Now()
	ticker := time.NewTicker(15 * time.Second)
	defer ticker.Stop()
	var lastHistory time.Time
	for {
		start := time.Now()
		scan, cancel := context.WithTimeout(ctx, 12*time.Second)
		rows, err := src.live(scan, tick)
		cancel()
		elapsed.Observe(time.Since(start).Seconds())
		mu.Lock()
		o.commit(time.Now(), len(src.active), rows, err)
		mu.Unlock()
		if err != nil {
			slog.Warn("live scan failed", "code", status.Code(err))
		}
		if tick.Sub(lastHistory) >= 2*time.Minute {
			lastHistory = tick
			hist, cancel := context.WithTimeout(ctx, 10*time.Second)
			results, err := src.history(hist, start)
			cancel()
			if err != nil {
				slog.Warn("retrospective scan failed", "code", status.Code(err))
			} else {
				mu.Lock()
				o.audit(time.Now(), results)
				mu.Unlock()
			}
		}
		select {
		case <-ctx.Done():
			return nil
		case err := <-failed:
			return err
		case tick = <-ticker.C:
		}
	}
}
