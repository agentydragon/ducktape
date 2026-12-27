package migrations

import (
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/api/environmentpb"
	"github.com/agentydragon/ducktape/agentplane/controlplane/session_dispatcher/api/session_dispatcherpb"
	"github.com/agentydragon/ducktape/agentplane/github_observer/api/readspb"
	"github.com/agentydragon/ducktape/agentplane/history_service/api/history_servicepb"
	"github.com/agentydragon/ducktape/agentplane/thread_service/api/threadspb"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protodesc"
	"google.golang.org/protobuf/reflect/protoreflect"
	pb "google.golang.org/protobuf/types/descriptorpb"
	"google.golang.org/protobuf/types/dynamicpb"
)

// Rebuild the response files and their transitive imports together so even
// deeply nested placements use the restored descriptors. Never register the
// retired fields in the serving process's global registry.
func historicalTypes() (*dynamicpb.Types, error) {
	set := new(pb.FileDescriptorSet)
	seen := make(map[string]bool)
	var visit func(protoreflect.FileDescriptor)
	visit = func(file protoreflect.FileDescriptor) {
		if seen[file.Path()] {
			return
		}
		seen[file.Path()] = true
		for i := 0; i < file.Imports().Len(); i++ {
			visit(file.Imports().Get(i).FileDescriptor)
		}
		f := protodesc.ToFileDescriptorProto(file)
		restoreFields(f)
		set.File = append(set.File, f)
	}
	for _, root := range []proto.Message{
		&environmentpb.EnvironmentDescriptor{}, &session_dispatcherpb.Session{},
		&readspb.PullRequestSnapshot{}, &history_servicepb.SessionSummary{}, &threadspb.ReadThreadResponse{},
	} {
		visit(root.ProtoReflect().Descriptor().ParentFile())
	}
	files, err := protodesc.NewFiles(set)
	if err != nil {
		return nil, err
	}
	return dynamicpb.NewTypes(files), nil
}

func restoreFields(file *pb.FileDescriptorProto) {
	str := func(name string, number int32) *pb.FieldDescriptorProto {
		return &pb.FieldDescriptorProto{
			Name: &name, Number: &number, Label: pb.FieldDescriptorProto_LABEL_OPTIONAL.Enum(),
			Type: pb.FieldDescriptorProto_TYPE_STRING.Enum(),
		}
	}
	restore := func(m *pb.DescriptorProto, name string, number int32, target string) {
		m.ReservedRange = nil
		m.ReservedName = nil
		m.Field = append(m.Field, &pb.FieldDescriptorProto{
			Name: &name, Number: &number, Label: pb.FieldDescriptorProto_LABEL_OPTIONAL.Enum(),
			Type: pb.FieldDescriptorProto_TYPE_MESSAGE.Enum(), TypeName: &target,
		})
	}
	for _, m := range file.MessageType {
		switch file.GetPackage() + "." + m.GetName() {
		case "agentplane.proto.EnvironmentHostedPlacement":
			file.MessageType = append(file.MessageType, &pb.DescriptorProto{
				Name: proto.String("ExactEnvironment"), Field: []*pb.FieldDescriptorProto{str("name", 1), str("uid", 2)},
			})
			restore(m, "environment", 1, ".agentplane.proto.ExactEnvironment")
		case "agentplane.proto.CentralSamplerV1Placement":
			restore(m, "executor_environment", 1, ".agentplane.proto.ExactEnvironment")
		case "agentplane.environments.v1.EnvironmentConfiguration":
			file.MessageType = append(file.MessageType, &pb.DescriptorProto{
				Name: proto.String("EnvironmentBinding"), Field: []*pb.FieldDescriptorProto{str("bootstrap", 2)},
			})
			restore(m, "binding", 6, ".agentplane.environments.v1.EnvironmentBinding")
		case "agentplane.environments.v1.KubernetesDiagnostics":
			restore(m, "record_status", 1, ".google.protobuf.Struct")
		}
	}
}
