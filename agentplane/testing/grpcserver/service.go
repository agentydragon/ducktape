package grpcserver

import (
	"context"
	"errors"
	"testing"
	"time"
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
