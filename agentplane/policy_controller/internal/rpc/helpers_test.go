package rpc

import (
	"context"
	"testing"
	"time"

	"google.golang.org/genproto/googleapis/rpc/errdetails"
	"google.golang.org/grpc/status"
)

func testContext(t *testing.T) context.Context {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	t.Cleanup(cancel)
	return ctx
}

// startInformers runs service's Watch informers for the rest of the test.
func startInformers(t *testing.T, service *Service) {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	stopped := make(chan struct{})
	go func() { _ = service.Start(ctx); close(stopped) }()
	t.Cleanup(func() { cancel(); <-stopped })
}

func refusalViolations(err error) []string {
	var named []string
	for _, detail := range status.Convert(err).Details() {
		if failure, ok := detail.(*errdetails.PreconditionFailure); ok {
			for _, violation := range failure.GetViolations() {
				named = append(named, violation.GetType()+"/"+violation.GetSubject())
			}
		}
	}
	return named
}
