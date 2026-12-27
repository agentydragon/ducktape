package serviceexec

import (
	"context"
	"encoding/json"
	"time"

	"github.com/agentydragon/ducktape/agentplane/action_service/api/action_servicepb"
	"github.com/agentydragon/ducktape/agentplane/action_service/internal/admission/catalog"
	"github.com/agentydragon/ducktape/agentplane/action_service/internal/store"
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
	return Binding[C]{
		Definition: func(budget time.Duration) (catalog.ActionDefinition, error) {
			return catalog.GeneratedInput(description, title, read, json.RawMessage(schema), budget)
		},
		Invoke: func(ctx context.Context, c C, raw json.RawMessage) (any, error) {
			req := Req(new(M))
			if protojson.Unmarshal(raw, req) != nil {
				return nil, catalog.ErrInvalidArguments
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
				return RPCReadResult(title, out, err)
			}
			return nil, worker.ErrOutcomeUnknown
		},
	}
}

// NewBound compiles the group's schemas once. The selector receives only the
// peers chosen for this request's admitted execution profile.
func NewBound[C any](delegated, service Peers, budget time.Duration, requirements func(string) ServicePeerRequirements, bindings map[string]Binding[C], client func(SelectedPeers) C) (*Executor, error) {
	defs := make(map[string]catalog.ActionDefinition, len(bindings))
	for name, b := range bindings {
		def, err := b.Definition(budget)
		if err != nil {
			return nil, err
		}
		defs[name] = def
	}
	dispatch := func(ctx context.Context, r store.ExecutionRequest, p SelectedPeers) (any, error) {
		name := r.Action.Name
		b, ok := bindings[name]
		if !ok {
			return nil, Refuse(action_servicepb.ExecutionErrorKind_EXECUTION_ERROR_KIND_UNKNOWN_ACTION, "unknown action %q", name)
		}
		c := client(p)
		if any(c) == nil {
			return nil, Refuse(action_servicepb.ExecutionErrorKind_EXECUTION_ERROR_KIND_SOURCE_UNAVAILABLE, "service unavailable")
		}
		if err := catalog.DecodeArguments(ctx, defs[name].Arguments, r.Arguments, nil); err != nil {
			return nil, err
		}
		return b.Invoke(ctx, c, r.Arguments)
	}
	return New(delegated, service, requirements, defs, dispatch), nil
}
