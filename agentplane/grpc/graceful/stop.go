// Package graceful stops gRPC servers, letting the calls in flight finish first.
package graceful

import (
	"context"
	"net/http"
	"time"

	"google.golang.org/grpc"
)

// Wait returns the first reported listener or worker failure, or the cancellation
// that started shutdown. Callers drain their own health and admission gates next.
func Wait(ctx context.Context, failed <-chan error) error {
	select {
	case err := <-failed:
		return err
	case <-ctx.Done():
		return ctx.Err()
	}
}

// DrainContext gives in-flight calls five seconds to finish, even when
// cancellation of the service context triggered shutdown.
func DrainContext(ctx context.Context) (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
}

// StopAfterHTTP lets in-flight HTTP handlers finish their RPCs before stopping
// gRPC. Both servers share the same deadline, even when HTTP exhausts it.
func StopAfterHTTP(ctx context.Context, httpServer *http.Server, server *grpc.Server) error {
	err := httpServer.Shutdown(ctx)
	if err != nil {
		_ = httpServer.Close()
	}
	Stop(ctx, server)
	return err
}

// Stop stops server accepting connections and calls, and waits for the calls in flight to finish until ctx ends;
// then it closes those still open. It returns once server has stopped.
func Stop(ctx context.Context, server *grpc.Server) {
	stopped := make(chan struct{})
	go func() { server.GracefulStop(); close(stopped) }()
	select {
	case <-stopped:
	case <-ctx.Done():
		server.Stop()
		<-stopped
	}
}
