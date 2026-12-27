package serviceexec

import (
	"context"
	"encoding/json"
	"time"

	"buf.build/go/protovalidate"
	"github.com/agentydragon/ducktape/agentplane/action_service/internal/admission/catalog"
	"github.com/agentydragon/ducktape/agentplane/action_service/internal/worker"
	"github.com/agentydragon/ducktape/agentplane/grpc/actionstatus"
	"google.golang.org/grpc"
	"google.golang.org/grpc/metadata"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
)

// Binding erases the request and response types after the compiler checks the RPC signature.
type Binding[C any] struct {
	Definition func(time.Duration) (catalog.ActionDefinition, error)
	Invoke     func(context.Context, C, json.RawMessage) (any, error)
}

func Bind[C, M any, Req interface {
	*M
	proto.Message
}, Resp proto.Message](title, description, schema string, read bool, call func(C, context.Context, Req, ...grpc.CallOption) (Resp, error)) Binding[C] {
	decode := func(raw json.RawMessage) (Req, error) {
		req := Req(new(M))
		if protojson.Unmarshal(raw, req) != nil || protovalidate.Validate(req) != nil {
			return nil, catalog.ErrInvalidArguments
		}
		return req, nil
	}
	return Binding[C]{
		Definition: func(budget time.Duration) (catalog.ActionDefinition, error) {
			return catalog.GeneratedInput(description, title, read, json.RawMessage(schema), budget, func(raw json.RawMessage) error {
				_, err := decode(raw)
				return err
			})
		},
		Invoke: func(ctx context.Context, c C, raw json.RawMessage) (any, error) {
			req, err := decode(raw)
			if err != nil {
				return nil, err
			}
			var trailers metadata.MD
			out, err := call(c, ctx, req, grpc.Trailer(&trailers))
			if err == nil {
				return ProtoResult(out)
			}
			if result, ok := actionstatus.Reply(trailers, err); ok {
				return result, nil
			}
			if read {
				return nil, ReadFailure(title, err)
			}
			return nil, worker.ErrOutcomeUnknown
		},
	}
}
