package journalauthorizationpb

import (
	"testing"

	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/reflect/protoregistry"
)

func TestJournalAuthorizationWireContract(t *testing.T) {
	const serviceName = "agentplane.runner_gateway.dispatcher.JournalAuthorizationService"
	if JournalAuthorizationService_ServiceDesc.ServiceName != serviceName {
		t.Fatalf("service name = %q, want %q", JournalAuthorizationService_ServiceDesc.ServiceName, serviceName)
	}

	descriptor, err := protoregistry.GlobalFiles.FindDescriptorByName(protoreflect.FullName(serviceName))
	if err != nil {
		t.Fatalf("find JournalAuthorizationService descriptor: %v", err)
	}
	service, ok := descriptor.(protoreflect.ServiceDescriptor)
	if !ok {
		t.Fatalf("descriptor %q has type %T, want ServiceDescriptor", serviceName, descriptor)
	}
	method := service.Methods().ByName("CheckJournalExporter")
	if method == nil || method.Input().FullName() != "agentplane.runner_gateway.dispatcher.CheckJournalExporterRequest" || method.Output().FullName() != "agentplane.runner_gateway.dispatcher.CheckJournalExporterResponse" {
		t.Fatalf("CheckJournalExporter descriptor = %v", method)
	}

	fields := method.Input().Fields()
	want := []struct {
		name   protoreflect.Name
		number protoreflect.FieldNumber
	}{
		{name: "session_id", number: 1},
		{name: "execution_identity", number: 2},
		{name: "environment_uid", number: 3},
		{name: "harness_store_uid", number: 4},
		{name: "placement_generation", number: 5},
	}
	if fields.Len() != len(want) {
		t.Fatalf("request has %d fields, want %d", fields.Len(), len(want))
	}
	for _, field := range want {
		got := fields.ByName(field.name)
		if got == nil || got.Number() != field.number {
			t.Errorf("field %q = %v, want number %d", field.name, got, field.number)
		}
	}
}
