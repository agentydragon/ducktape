package grpcserver

import (
	"context"
	"errors"
	"testing"
	"time"

	"google.golang.org/grpc"
	healthpb "google.golang.org/grpc/health/grpc_health_v1"
)

// Service runs a component's own server loop. The test supplies its listeners and clients.
type Service struct {
	cancel  context.CancelFunc
	timeout time.Duration
	done    chan struct{}
	err     error // Published by closing done. Every waiter sees the same exit result.
}

var errStopTimeout = errors.New("service did not stop before the test deadline")

// StartService runs serve until it exits, Stop is called or the test ends.
// Tests that expect a particular exit cause check the result of Wait or Stop.
func StartService(t testing.TB, timeout time.Duration, serve func(context.Context) error) *Service {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	s := &Service{cancel: cancel, timeout: timeout, done: make(chan struct{})}
	go func() {
		s.err = serve(ctx)
		close(s.done)
	}()
	t.Cleanup(func() {
		if err := s.Stop(); err == errStopTimeout {
			t.Error(err)
		}
	})
	return s
}

// Wait observes an independent exit, e.g. a worker failure, without initiating shutdown.
func (s *Service) Wait() error {
	select {
	case <-s.done:
		return s.err
	case <-time.After(s.timeout):
		return errStopTimeout
	}
}

// Stop requests shutdown and waits for serve to return.
func (s *Service) Stop() error {
	s.cancel()
	return s.Wait()
}

// WaitServing checks overall health over the caller's authenticated connection.
// Report an early exit even when the inherited listener still accepts connections.
func (s *Service) WaitServing(t testing.TB, conn grpc.ClientConnInterface) {
	t.Helper()
	client := healthpb.NewHealthClient(conn)
	ctx, cancel := context.WithTimeout(t.Context(), s.timeout)
	defer cancel()
	for {
		probe, stopProbe := context.WithTimeout(ctx, time.Second)
		response, err := client.Check(probe, &healthpb.HealthCheckRequest{})
		stopProbe()
		if err == nil && response.GetStatus() == healthpb.HealthCheckResponse_SERVING {
			return
		}
		select {
		case <-s.done:
			t.Fatalf("service exited before becoming ready: %v", s.err)
		case <-ctx.Done():
			t.Fatalf("service did not become ready: last health status %v, error %v", response.GetStatus(), err)
		case <-time.After(20 * time.Millisecond):
		}
	}
}
