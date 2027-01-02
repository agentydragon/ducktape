package session

import (
	"os"
	"regexp"
	"testing"

	actionpb "github.com/agentydragon/ducktape/agentplane/action_service/api/action_servicepb"
	dispatcherpb "github.com/agentydragon/ducktape/agentplane/controlplane/session_dispatcher/api/session_dispatcherpb"
	"github.com/agentydragon/ducktape/agentplane/grpc/rpctool"
	"github.com/bazelbuild/rules_go/go/runfiles"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/reflect/protoregistry"
	"google.golang.org/protobuf/types/known/structpb"
)

func TestPlatformGuideNamesExistingDirectDispatcherTools(t *testing.T) {
	const group = "sessions"
	path, err := runfiles.Rlocation("_main/agentplane/session_instructions/platform_instructions.j2")
	if err != nil {
		t.Fatal(err)
	}
	guide, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	desc, err := protoregistry.GlobalFiles.FindDescriptorByName(protoreflect.FullName(dispatcherpb.SessionDispatcherService_ServiceDesc.ServiceName))
	if err != nil {
		t.Fatal(err)
	}
	methods, err := rpctool.Methods(desc.(protoreflect.ServiceDescriptor))
	if err != nil {
		t.Fatal(err)
	}
	names := make(map[string]bool, len(methods))
	for _, method := range methods {
		schema := new(structpb.Struct)
		if err := protojson.Unmarshal(method.Schema, schema); err != nil {
			t.Fatal(err)
		}
		tool, err := toolDefinition(group, &actionpb.Action{
			Group: group, Name: method.Name, RpcMethod: method.Path, Description: method.Description, InputSchema: schema,
		}, nil, true)
		if err != nil {
			t.Fatal(err)
		}
		names[tool.Name] = true
	}
	references := regexp.MustCompile("\\bsessions__[A-Za-z][A-Za-z0-9_]*\\b").FindAll(guide, -1)
	if len(references) == 0 {
		t.Fatal("the platform guide has no direct Dispatcher tool references to check")
	}
	for _, name := range references {
		if !names[string(name)] {
			t.Errorf("the platform guide references an unavailable direct Dispatcher tool: %s", name)
		}
	}
}
