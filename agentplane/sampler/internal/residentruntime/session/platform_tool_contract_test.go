package session

import (
	"os"
	"regexp"
	"testing"

	actionpb "github.com/agentydragon/ducktape/agentplane/action_service/api/action_servicepb"
	environmentpb "github.com/agentydragon/ducktape/agentplane/controlplane/environments/api/environmentpb"
	dispatcherpb "github.com/agentydragon/ducktape/agentplane/controlplane/session_dispatcher/api/session_dispatcherpb"
	docspb "github.com/agentydragon/ducktape/agentplane/docs/api/docspb"
	egresspb "github.com/agentydragon/ducktape/agentplane/egress/api/egress_rulespb"
	"github.com/agentydragon/ducktape/agentplane/grpc/rpctool"
	"github.com/bazelbuild/rules_go/go/runfiles"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/reflect/protoregistry"
	"google.golang.org/protobuf/types/known/structpb"
)

func TestPlatformGuideNamesExistingDirectTools(t *testing.T) {
	path, err := runfiles.Rlocation("_main/agentplane/session_instructions/platform_instructions.j2")
	if err != nil {
		t.Fatal(err)
	}
	guide, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	groups := map[string]string{
		"actions":      actionpb.ActionService_ServiceDesc.ServiceName,
		"docs":         docspb.DocsService_ServiceDesc.ServiceName,
		"egress_rules": egresspb.EgressRulesService_ServiceDesc.ServiceName,
		"environments": environmentpb.EnvironmentService_ServiceDesc.ServiceName,
		"sessions":     dispatcherpb.SessionDispatcherService_ServiceDesc.ServiceName,
	}
	references := regexp.MustCompile(`\b([a-z][a-z0-9_]*?)__[A-Z][A-Za-z0-9_]*\b`).FindAllSubmatch(guide, -1)
	if len(references) == 0 {
		t.Fatal("the platform guide has no direct tool references to check")
	}
	namesByGroup := map[string]map[string]bool{}
	for _, reference := range references {
		name, group := string(reference[0]), string(reference[1])
		service, ok := groups[group]
		if !ok {
			t.Errorf("the platform guide references a tool in an unknown group: %s", name)
			continue
		}
		if namesByGroup[group] == nil {
			namesByGroup[group] = platformToolNames(t, group, service)
		}
		if !namesByGroup[group][name] {
			t.Errorf("the platform guide references an unavailable direct tool: %s", name)
		}
	}
}

func platformToolNames(t *testing.T, group, service string) map[string]bool {
	t.Helper()
	desc, err := protoregistry.GlobalFiles.FindDescriptorByName(protoreflect.FullName(service))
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
	return names
}
