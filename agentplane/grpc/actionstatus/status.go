// Package actionstatus identifies application replies independently of transport errors.
package actionstatus

import (
	"context"
	"encoding/json"

	"google.golang.org/protobuf/encoding/protojson"

	"google.golang.org/genproto/googleapis/rpc/code"
	"google.golang.org/grpc"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
)

const key = "agentplane-action-status"

// Mark runs inside authentication and marks the errors of completed handlers.
// Handler status messages are caller-facing and become part of the durable Action result.
func Mark(ctx context.Context, req any, info *grpc.UnaryServerInfo, handler grpc.UnaryHandler) (any, error) {
	out, err := handler(ctx, req)
	if err != nil {
		MarkError(ctx, err)
	}
	return out, err
}

// MarkError marks err as the server's reply: either a completed handler returned it, or the server
// refused the call before any handler ran, as admission does.
func MarkError(ctx context.Context, err error) {
	grpc.SetTrailer(ctx, metadata.Pairs(key, code.Code(status.Code(err)).String()))
}

type (
	Error struct {
		Code    string            `json:"code"`
		Message string            `json:"message"`
		Details []json.RawMessage `json:"details,omitempty"`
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
	s := status.Convert(err)
	reply := Error{Code: name, Message: s.Message()}
	for _, detail := range s.Proto().GetDetails() {
		// Unknown detail types must not turn a confirmed reply into a lost write.
		if raw, err := (protojson.MarshalOptions{UseProtoNames: true}).Marshal(detail); err == nil {
			reply.Details = append(reply.Details, raw)
		}
	}
	return Result{RPCError: reply}, true
}
