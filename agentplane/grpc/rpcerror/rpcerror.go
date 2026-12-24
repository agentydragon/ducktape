// Package rpcerror answers a gRPC call that failed unexpectedly, giving its cause to the caller and the server log.
package rpcerror

import (
	"context"
	"log/slog"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

// Fail logs cause and returns a status whose message names the failed operation and carries cause
// (agentplane/docs/grpc_services.md § Errors). It logs nothing once ctx has ended: the caller is gone, and the
// cause is usually that cancellation.
//
// Never pass a cause whose text can hold a credential, bearer data, a message body or attacker-controlled
// text: return a fixed message for it instead.
func Fail(ctx context.Context, code codes.Code, message string, cause error) error {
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
	return status.Errorf(code, "%s: %v", message, cause)
}
