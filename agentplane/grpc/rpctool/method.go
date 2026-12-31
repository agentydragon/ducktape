// Package rpctool projects reflected unary RPCs into agent tools.
package rpctool

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"buf.build/go/protovalidate"
	"github.com/agentydragon/ducktape/agentplane/grpc/actionstatus"
	"github.com/agentydragon/ducktape/agentplane/proto/actionpb"
	"google.golang.org/grpc"
	"google.golang.org/grpc/metadata"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/types/dynamicpb"
)

// ErrInvalidArguments wraps why arguments were refused before any call.
var ErrInvalidArguments = errors.New("invalid RPC arguments")

// Method holds the schema and codec from a single descriptor snapshot.
type Method struct {
	Name, Path, Description string
	Read                    bool
	Schema                  json.RawMessage
	descriptor              protoreflect.MethodDescriptor
	validator               protovalidate.Validator
}

func Methods(svc protoreflect.ServiceDescriptor) ([]*Method, error) {
	// Keep the validator's descriptor cache scoped to this service snapshot.
	validator, err := protovalidate.New()
	if err != nil {
		return nil, err
	}
	var methods []*Method
	for i := 0; i < svc.Methods().Len(); i++ {
		m := svc.Methods().Get(i)
		a := proto.GetExtension(m.Options(), actionpb.E_Action).(*actionpb.Action)
		if a == nil {
			continue
		}
		if m.IsStreamingClient() || m.IsStreamingServer() || (a.GetEffect() != actionpb.Action_EFFECT_READ && a.GetEffect() != actionpb.Action_EFFECT_WRITE) {
			return nil, fmt.Errorf("%s: expected unary READ or WRITE", string(m.Name()))
		}
		name := string(m.Name())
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
		methods = append(methods, &Method{
			Name: name, Path: "/" + string(svc.FullName()) + "/" + name,
			Description: description, Schema: document, Read: a.GetEffect() == actionpb.Action_EFFECT_READ,
			descriptor: m, validator: validator,
		})
	}
	return methods, nil
}

func (m *Method) Validate(raw json.RawMessage) error {
	req := dynamicpb.NewMessage(m.descriptor.Input())
	if err := protojson.Unmarshal(raw, req); err != nil {
		return fmt.Errorf("%w: %w", ErrInvalidArguments, err)
	}
	err := m.validator.Validate(req)
	var invalid *protovalidate.ValidationError
	if errors.As(err, &invalid) {
		return fmt.Errorf("%w: %w", ErrInvalidArguments, err)
	}
	return err
}

// Invoke dispatches validated input. A marked application error is a reply;
// transport failures are returned for the host to classify by effect.
func (m *Method) Invoke(ctx context.Context, c grpc.ClientConnInterface, raw json.RawMessage) (any, error) {
	req := dynamicpb.NewMessage(m.descriptor.Input())
	if err := protojson.Unmarshal(raw, req); err != nil {
		return nil, fmt.Errorf("%w: %w", ErrInvalidArguments, err)
	}
	var trailers metadata.MD
	out := dynamicpb.NewMessage(m.descriptor.Output())
	err := c.Invoke(ctx, m.Path, req, out, grpc.Trailer(&trailers))
	if err == nil {
		encoded, err := protojson.MarshalOptions{UseProtoNames: true}.Marshal(out)
		return json.RawMessage(encoded), err
	}
	if result, ok := actionstatus.Reply(trailers, err); ok {
		return result, nil
	}
	return nil, err
}
