// Package rpcerror answers a gRPC call whose unexpected failure cause stays in the server log.
package rpcerror

import (
	"context"
	"log/slog"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// Withhold logs cause and returns a status with only code and message, for an unexpected failure
// whose cause the caller may not see (agentplane/docs/grpc_services.md § Errors). It logs nothing
// once ctx has ended: the caller is gone, and the cause is usually that cancellation.
//
// Never pass a cause whose text can hold a credential or a message body.
func Withhold(ctx context.Context, code codes.Code, message string, cause error) error {
	if ctx.Err() == nil {
		level := slog.LevelWarn
		if code == codes.Internal || code == codes.DataLoss {
			level = slog.LevelError
		}
		attrs := []any{"grpc_code", code.String(), "error", cause}
		if method, ok := grpc.Method(ctx); ok {
			attrs = append(attrs, "rpc", method)
		}
		slog.Log(ctx, level, message, attrs...)
	}
	return status.Error(code, message)
}
