// Package environmentroute reads the Environment UID that a method's `environment_route` option names in
// its request (agentplane/proto/routing.proto), and refuses requests for another Environment.
package environmentroute

import (
	"context"
	"fmt"
	"strings"
	"sync"

	"github.com/agentydragon/ducktape/agentplane/proto/routingpb"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/reflect/protoregistry"
)

// route is a method's resolved option. A method without the option has a nil path. incarnation is nil
// when the option names no expected incarnation field.
type route struct {
	input       protoreflect.MessageDescriptor
	path        []protoreflect.FieldDescriptor
	incarnation []protoreflect.FieldDescriptor
}

var routes sync.Map // full method name -> route

// EnvironmentUID returns the Environment UID that fullMethod ("/package.Service/Method") routes request
// by. routed is false for a method without the option. The UID is empty when the field, or a message on
// its path, is unset.
func EnvironmentUID(fullMethod string, request proto.Message) (uid string, routed bool, err error) {
	r, err := lookup(fullMethod)
	if err != nil || r.path == nil {
		return "", false, err
	}
	uid, err = r.read(fullMethod, request, r.path)
	return uid, true, err
}

// ExpectedIncarnationUID returns the Runtime incarnation UID that request expects, from the field that
// fullMethod's environment_route option names in expected_incarnation_field. It is empty when the
// option names no such field or the request leaves it unset.
func ExpectedIncarnationUID(fullMethod string, request proto.Message) (string, error) {
	r, err := lookup(fullMethod)
	if err != nil || r.incarnation == nil {
		return "", err
	}
	return r.read(fullMethod, request, r.incarnation)
}

func (r route) read(fullMethod string, request proto.Message, path []protoreflect.FieldDescriptor) (string, error) {
	message := request.ProtoReflect()
	if message.Descriptor().FullName() != r.input.FullName() {
		return "", fmt.Errorf("%s takes %s, got %s", fullMethod, r.input.FullName(), message.Descriptor().FullName())
	}
	for _, field := range path[:len(path)-1] {
		if !message.Has(field) {
			return "", nil
		}
		message = message.Get(field).Message()
	}
	return message.Get(path[len(path)-1]).String(), nil
}

func lookup(fullMethod string) (route, error) {
	if cached, ok := routes.Load(fullMethod); ok {
		return cached.(route), nil
	}
	serviceName, methodName, ok := strings.Cut(strings.TrimPrefix(fullMethod, "/"), "/")
	if !ok {
		return route{}, fmt.Errorf("malformed gRPC method %q", fullMethod)
	}
	descriptor, err := protoregistry.GlobalFiles.FindDescriptorByName(protoreflect.FullName(serviceName))
	if err != nil {
		return route{}, fmt.Errorf("service of %s: %w", fullMethod, err)
	}
	service, ok := descriptor.(protoreflect.ServiceDescriptor)
	if !ok {
		return route{}, fmt.Errorf("%s names no service", fullMethod)
	}
	method := service.Methods().ByName(protoreflect.Name(methodName))
	if method == nil {
		return route{}, fmt.Errorf("service %s has no method %s", serviceName, methodName)
	}
	r := route{input: method.Input()}
	option := proto.GetExtension(method.Options(), routingpb.E_EnvironmentRoute).(*routingpb.EnvironmentRoute)
	if option.GetField() != "" {
		if r.path, err = resolve(method.Input(), option.GetField()); err != nil {
			return route{}, fmt.Errorf("environment_route of %s: %w", fullMethod, err)
		}
	}
	if option.GetExpectedIncarnationField() != "" {
		if r.path == nil {
			return route{}, fmt.Errorf("environment_route of %s names an expected incarnation field but no field", fullMethod)
		}
		if r.incarnation, err = resolve(method.Input(), option.GetExpectedIncarnationField()); err != nil {
			return route{}, fmt.Errorf("environment_route of %s: %w", fullMethod, err)
		}
	}
	routes.Store(fullMethod, r)
	return r, nil
}

// resolve requires a path of singular message fields ending at a singular string field.
func resolve(message protoreflect.MessageDescriptor, path string) ([]protoreflect.FieldDescriptor, error) {
	names := strings.Split(path, ".")
	fields := make([]protoreflect.FieldDescriptor, 0, len(names))
	for i, name := range names {
		field := message.Fields().ByName(protoreflect.Name(name))
		if field == nil || field.Cardinality() == protoreflect.Repeated {
			return nil, fmt.Errorf("%s has no singular field %q", message.FullName(), name)
		}
		fields = append(fields, field)
		if i == len(names)-1 {
			if field.Kind() != protoreflect.StringKind {
				return nil, fmt.Errorf("%s is not a string", field.FullName())
			}
			break
		}
		if field.Kind() != protoreflect.MessageKind {
			return nil, fmt.Errorf("%s is not a message", field.FullName())
		}
		message = field.Message()
	}
	return fields, nil
}

// UnaryServerInterceptor refuses a routed request whose Environment UID is set and is not environmentUID,
// and one that sets an expected incarnation without an Environment UID. A server that serves no
// Environment, such as the Central Sampler, passes "" and so refuses any set UID.
func UnaryServerInterceptor(environmentUID string) grpc.UnaryServerInterceptor {
	return func(ctx context.Context, request any, info *grpc.UnaryServerInfo, handler grpc.UnaryHandler) (any, error) {
		if err := check(info.FullMethod, request, environmentUID); err != nil {
			return nil, err
		}
		return handler(ctx, request)
	}
}

// StreamServerInterceptor applies the same check to a stream's first request.
func StreamServerInterceptor(environmentUID string) grpc.StreamServerInterceptor {
	return func(server any, stream grpc.ServerStream, info *grpc.StreamServerInfo, handler grpc.StreamHandler) error {
		return handler(server, &checkedStream{ServerStream: stream, method: info.FullMethod, environmentUID: environmentUID})
	}
}

type checkedStream struct {
	grpc.ServerStream
	method         string
	environmentUID string
	checked        bool
}

func (s *checkedStream) RecvMsg(m any) error {
	if err := s.ServerStream.RecvMsg(m); err != nil || s.checked {
		return err
	}
	s.checked = true
	return check(s.method, m, s.environmentUID)
}

func check(fullMethod string, request any, environmentUID string) error {
	message, ok := request.(proto.Message)
	if !ok {
		return status.Errorf(codes.Internal, "%s request is %T, not a protobuf message", fullMethod, request)
	}
	uid, _, err := EnvironmentUID(fullMethod, message)
	if err != nil {
		return status.Error(codes.Internal, err.Error())
	}
	if uid == "" {
		// Only proxies check the fence, and they need the Environment UID to reach this server.
		expected, err := ExpectedIncarnationUID(fullMethod, message)
		if err != nil {
			return status.Error(codes.Internal, err.Error())
		}
		if expected != "" {
			return status.Errorf(codes.InvalidArgument, "request expects a Runtime incarnation but names no Environment: expected=%q", expected)
		}
		return nil
	}
	if uid == environmentUID {
		return nil
	}
	if environmentUID == "" {
		return status.Errorf(codes.PermissionDenied, "this server serves no Environment, but the request names one: uid=%q", uid)
	}
	return status.Errorf(codes.PermissionDenied, "request names another Environment: uid=%q", uid)
}
