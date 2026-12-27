// Package discovery provides gRPC v1 reflection for configured Agentplane services.
package discovery

import (
	"google.golang.org/grpc"
	"google.golang.org/grpc/reflection"
	v1 "google.golang.org/grpc/reflection/grpc_reflection_v1"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/reflect/protoregistry"
	"google.golang.org/protobuf/types/dynamicpb"
)

// Method must be admitted by the server's stream interceptor.
const Method = v1.ServerReflection_ServerReflectionInfo_FullMethodName

type services map[string]grpc.ServiceInfo

func (s services) GetServiceInfo() map[string]grpc.ServiceInfo { return s }

// Register exposes only the selected API files and their imports. Other files
// linked into the binary (including internal settings) stay out of reflection.
// As with all file descriptors, sibling services in a selected file are visible.
func Register(server *grpc.Server, apis ...*grpc.ServiceDesc) error {
	files := new(protoregistry.Files)
	types := new(protoregistry.Types)
	var add func(protoreflect.FileDescriptor) error
	add = func(f protoreflect.FileDescriptor) error {
		if _, err := files.FindFileByPath(f.Path()); err == nil {
			return nil
		}
		if err := files.RegisterFile(f); err != nil {
			return err
		}
		for i := 0; i < f.Extensions().Len(); i++ {
			if err := types.RegisterExtension(dynamicpb.NewExtensionType(f.Extensions().Get(i))); err != nil {
				return err
			}
		}
		for i := 0; i < f.Imports().Len(); i++ {
			if err := add(f.Imports().Get(i).FileDescriptor); err != nil {
				return err
			}
		}
		return nil
	}
	listed := services{}
	for _, api := range apis {
		desc, err := protoregistry.GlobalFiles.FindDescriptorByName(protoreflect.FullName(api.ServiceName))
		if err != nil {
			return err
		}
		if err := add(desc.ParentFile()); err != nil {
			return err
		}
		listed[api.ServiceName] = grpc.ServiceInfo{}
	}
	v1.RegisterServerReflectionServer(server, reflection.NewServerV1(reflection.ServerOptions{
		Services: listed, DescriptorResolver: files, ExtensionResolver: types,
	}))
	return nil
}
