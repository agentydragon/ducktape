// Package actionstatus identifies application replies independently of transport errors.
package actionstatus

import (
	"context"

	"google.golang.org/genproto/googleapis/rpc/code"
	"google.golang.org/grpc"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
)

const key = "agentplane-action-status"

// Mark runs inside authentication. Only a completed handler can mark an error.
// Handler status messages are caller-facing and become part of the durable Action result.
func Mark(ctx context.Context, req any, info *grpc.UnaryServerInfo, handler grpc.UnaryHandler) (any, error) {
	out, err := handler(ctx, req)
	if err != nil {
		grpc.SetTrailer(ctx, metadata.Pairs(key, code.Code(status.Code(err)).String()))
	}
	return out, err
}

type (
	Error struct {
		Code    string `json:"code"`
		Message string `json:"message"`
	}
	Result struct {
		RPCError Error `json:"rpc_error"`
	}
)

func Reply(md metadata.MD, err error) (Result, bool) {
	values := md.Get(key)
	name := code.Code(status.Code(err)).String()
	if err == nil || len(values) != 1 || values[0] != name {
		return Result{}, false
	}
	return Result{RPCError: Error{Code: name, Message: status.Convert(err).Message()}}, true
}
