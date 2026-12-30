package serviceexec

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"github.com/agentydragon/ducktape/agentplane/action_service/internal/admission/catalog"
	"github.com/agentydragon/ducktape/agentplane/action_service/internal/worker"
	"github.com/agentydragon/ducktape/agentplane/grpc/rpctool"
	"google.golang.org/grpc"
	"google.golang.org/protobuf/reflect/protoreflect"
)

// AddUnaryMethods registers just the annotated unary RPCs of a reflected service.
func (g *Group) AddUnaryMethods(svc protoreflect.ServiceDescriptor, budget time.Duration) error {
	methods, err := rpctool.Methods(svc)
	if err != nil {
		return err
	}
	for _, m := range methods {
		def, err := catalog.GeneratedInput(m.Description, m.Name, m.Read, m.Schema, budget)
		if err != nil {
			return err
		}
		def.RPCMethod = m.Path
		def.ValidateRPC = func(raw json.RawMessage) error {
			err := m.Validate(raw)
			if errors.Is(err, rpctool.ErrInvalidArguments) {
				return catalog.ErrInvalidArguments
			}
			return err
		}
		run := func(ctx context.Context, c grpc.ClientConnInterface, raw json.RawMessage) (any, error) {
			result, err := m.Invoke(ctx, c, raw)
			switch {
			case err == nil:
				return result, nil
			case errors.Is(err, rpctool.ErrInvalidArguments):
				return nil, catalog.ErrInvalidArguments
			case m.Read:
				return nil, rpcReadFailure(m.Name, err)
			default:
				return nil, worker.ErrOutcomeUnknown
			}
		}
		if err := g.Register(m.Name, def, run); err != nil {
			return err
		}
	}
	return nil
}
