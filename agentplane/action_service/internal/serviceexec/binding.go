package serviceexec

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"

	"buf.build/go/protovalidate"
	"github.com/agentydragon/ducktape/agentplane/action_service/api/action_servicepb"
	"github.com/agentydragon/ducktape/agentplane/action_service/internal/admission/catalog"
	"github.com/agentydragon/ducktape/agentplane/action_service/internal/store"
	"github.com/agentydragon/ducktape/agentplane/action_service/internal/worker"
	"github.com/agentydragon/ducktape/agentplane/grpc/actionstatus"
	"github.com/agentydragon/ducktape/agentplane/proto/actionpb"
	"google.golang.org/grpc"
	"google.golang.org/grpc/metadata"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/reflect/protoregistry"
	"google.golang.org/protobuf/types/dynamicpb"
)

type Binding struct {
	Definition func(time.Duration) (catalog.ActionDefinition, error)
	Invoke     func(context.Context, grpc.ClientConnInterface, json.RawMessage) (any, error)
}

var boundary = regexp.MustCompile("([a-z0-9])([A-Z])")

// Local resolves a linked descriptor for offline validation and bootstrap.
func Local(api *grpc.ServiceDesc) protoreflect.ServiceDescriptor {
	d, err := protoregistry.GlobalFiles.FindDescriptorByName(protoreflect.FullName(api.ServiceName))
	if err != nil {
		panic(err)
	}
	return d.(protoreflect.ServiceDescriptor)
}

func (p Peers) Descriptor(api *grpc.ServiceDesc) protoreflect.ServiceDescriptor {
	if remote := p.Descriptors[protoreflect.FullName(api.ServiceName)]; remote != nil {
		return remote
	}
	return Local(api)
}

func Bindings(svc protoreflect.ServiceDescriptor, group string) (map[string]Binding, error) {
	if proto.GetExtension(svc.Options(), actionpb.E_ActionGroup).(string) != group {
		return nil, fmt.Errorf("%s: expected action_group %q", svc.FullName(), group)
	}
	// Keep the validator's descriptor cache scoped to this service snapshot.
	validator, err := protovalidate.New()
	if err != nil {
		return nil, err
	}
	bindings := map[string]Binding{}
	for i := 0; i < svc.Methods().Len(); i++ {
		m := svc.Methods().Get(i)
		a := proto.GetExtension(m.Options(), actionpb.E_Action).(*actionpb.Action)
		if a == nil {
			continue
		}
		if m.IsStreamingClient() || m.IsStreamingServer() || (a.GetEffect() != actionpb.Action_EFFECT_READ && a.GetEffect() != actionpb.Action_EFFECT_WRITE) {
			return nil, fmt.Errorf("%s: expected unary READ or WRITE", string(m.Name()))
		}
		name := a.GetName()
		if name == "" {
			name = strings.ToLower(boundary.ReplaceAllString(string(m.Name()), "${1}_${2}"))
		}
		if _, ok := bindings[name]; ok {
			return nil, fmt.Errorf("duplicate action %s", name)
		}

		description := a.GetDescription()
		if description == "" {
			return nil, fmt.Errorf("%s: missing action.description", m.FullName())
		}
		schema, err := inputSchema(m.Input(), 0)
		if err != nil {
			return nil, err
		}
		document, err := json.Marshal(schema)
		if err != nil {
			return nil, err
		}
		bindings[name] = bind(m, a, document, validator)
	}
	return bindings, nil
}

func bind(m protoreflect.MethodDescriptor, a *actionpb.Action, schema json.RawMessage, validator protovalidate.Validator) Binding {
	title := string(m.Name())
	read := a.GetEffect() == actionpb.Action_EFFECT_READ
	method := "/" + string(m.Parent().FullName()) + "/" + title
	return Binding{
		Definition: func(budget time.Duration) (catalog.ActionDefinition, error) {
			def, err := catalog.GeneratedInput(a.GetDescription(), title, read, schema, budget)
			if err != nil {
				return def, err
			}
			def.ValidateRPC = func(raw json.RawMessage) error {
				req := dynamicpb.NewMessage(m.Input())
				if err := protojson.Unmarshal(raw, req); err != nil {
					return catalog.ErrInvalidArguments
				}
				err := validator.Validate(req)
				var invalid *protovalidate.ValidationError
				if errors.As(err, &invalid) {
					return catalog.ErrInvalidArguments
				}
				return err
			}
			return def, nil
		},
		Invoke: func(ctx context.Context, c grpc.ClientConnInterface, raw json.RawMessage) (any, error) {
			req := dynamicpb.NewMessage(m.Input())
			if protojson.Unmarshal(raw, req) != nil {
				return nil, catalog.ErrInvalidArguments
			}
			var trailers metadata.MD
			out := dynamicpb.NewMessage(m.Output())
			err := c.Invoke(ctx, method, req, out, grpc.Trailer(&trailers))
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
func NewBound(delegated, service Peers, budget time.Duration, requirements func(string) ServicePeerRequirements, bindings map[string]Binding, client func(SelectedPeers) grpc.ClientConnInterface) (*Executor, error) {
	return AddBindings(New(delegated, service, requirements, make(map[string]catalog.ActionDefinition, len(bindings)), nil), budget, bindings, client)
}

// AddBindings combines direct RPCs with an executor's handwritten composite Actions at startup.
func AddBindings(e *Executor, budget time.Duration, bindings map[string]Binding, client func(SelectedPeers) grpc.ClientConnInterface) (*Executor, error) {
	defs, fallback := e.actions, e.dispatch
	for name, b := range bindings {
		if _, exists := defs[name]; exists {
			return nil, fmt.Errorf("duplicate action %q", name)
		}
		def, err := b.Definition(budget)
		if err != nil {
			return nil, err
		}
		defs[name] = def
	}
	e.dispatch = func(ctx context.Context, r store.ExecutionRequest, p SelectedPeers) (any, error) {
		name := r.Action.Name
		b, ok := bindings[name]
		if !ok {
			if fallback != nil {
				return fallback(ctx, r, p)
			}
			return nil, Refuse(action_servicepb.ExecutionErrorKind_EXECUTION_ERROR_KIND_UNKNOWN_ACTION, "unknown action %q", name)
		}
		c := client(p)
		if c == nil {
			return nil, Refuse(action_servicepb.ExecutionErrorKind_EXECUTION_ERROR_KIND_SOURCE_UNAVAILABLE, "service unavailable")
		}
		if err := catalog.DecodeArguments(ctx, defs[name].Arguments, r.Arguments, nil); err != nil {
			return nil, err
		}
		return b.Invoke(ctx, c, r.Arguments)
	}
	return e, nil
}
