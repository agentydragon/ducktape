package discovery

import (
	"context"
	"fmt"

	"google.golang.org/grpc/metadata"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	v1 "google.golang.org/grpc/reflection/grpc_reflection_v1"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protodesc"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/types/descriptorpb"
)

// RouteHeader selects an existing service prefix when several services
// share a sidecar listener. Reflection itself has the same path for all of them.
const RouteHeader = "agentplane-reflection-service"

// Service resolves an API and its transitive imports on a fresh stream.
// Keep the peer's definitions isolated from compiled-in descriptor versions.
func Service(ctx context.Context, cc grpc.ClientConnInterface, name protoreflect.FullName) (protoreflect.ServiceDescriptor, error) {
	set, err := Files(ctx, cc, name)
	if err != nil {
		return nil, err
	}
	return Resolve(set, name)
}

// ListServices names the services the peer's reflection lists, on a fresh stream. A sidecar relay routes reflection
// by RouteHeader, so it cannot route a listing: list a service's own listener.
func ListServices(ctx context.Context, cc grpc.ClientConnInterface) ([]protoreflect.FullName, error) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	stream, err := v1.NewServerReflectionClient(cc).ServerReflectionInfo(ctx)
	if err != nil {
		return nil, err
	}
	if err := stream.Send(&v1.ServerReflectionRequest{MessageRequest: &v1.ServerReflectionRequest_ListServices{ListServices: "*"}}); err != nil {
		return nil, err
	}
	response, err := stream.Recv()
	if err != nil {
		return nil, err
	}
	if failure := response.GetErrorResponse(); failure != nil {
		return nil, status.Error(codes.Code(failure.GetErrorCode()), failure.GetErrorMessage())
	}
	var names []protoreflect.FullName
	for _, service := range response.GetListServicesResponse().GetService() {
		names = append(names, protoreflect.FullName(service.GetName()))
	}
	return names, nil
}

// Files fetches the service descriptor and its imports without linking them.
func Files(ctx context.Context, cc grpc.ClientConnInterface, name protoreflect.FullName) (*descriptorpb.FileDescriptorSet, error) {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	ctx = metadata.AppendToOutgoingContext(ctx, RouteHeader, string(name))
	stream, err := v1.NewServerReflectionClient(cc).ServerReflectionInfo(ctx)
	if err != nil {
		return nil, err
	}
	if err := stream.Send(&v1.ServerReflectionRequest{MessageRequest: &v1.ServerReflectionRequest_FileContainingSymbol{FileContainingSymbol: string(name)}}); err != nil {
		return nil, err
	}
	response, err := stream.Recv()
	if err != nil {
		return nil, err
	}
	if failure := response.GetErrorResponse(); failure != nil {
		return nil, status.Error(codes.Code(failure.GetErrorCode()), failure.GetErrorMessage())
	}
	set := new(descriptorpb.FileDescriptorSet)
	for _, raw := range response.GetFileDescriptorResponse().GetFileDescriptorProto() {
		file := new(descriptorpb.FileDescriptorProto)
		if err := proto.Unmarshal(raw, file); err != nil {
			return nil, fmt.Errorf("decode reflected file: %w", err)
		}
		set.File = append(set.File, file)
	}
	return set, nil
}

// Resolve links the reflected files in an isolated registry.
func Resolve(set *descriptorpb.FileDescriptorSet, name protoreflect.FullName) (protoreflect.ServiceDescriptor, error) {
	files, err := protodesc.NewFiles(set)
	if err != nil {
		return nil, fmt.Errorf("resolve reflected files: %w", err)
	}
	desc, err := files.FindDescriptorByName(name)
	if err != nil {
		return nil, fmt.Errorf("resolve %s: %w", name, err)
	}
	svc, ok := desc.(protoreflect.ServiceDescriptor)
	if !ok {
		return nil, fmt.Errorf("%s is not a service", name)
	}
	return svc, nil
}
