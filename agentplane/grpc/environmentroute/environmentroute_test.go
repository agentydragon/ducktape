package environmentroute

import (
	"context"
	"testing"

	"github.com/agentydragon/ducktape/agentplane/env/api/environmentruntimepb"
	"github.com/agentydragon/ducktape/agentplane/env/api/executorpb"
	harnesshostpb "github.com/agentydragon/ducktape/agentplane/harness_host/harnesshostpb"
	sessionpb "github.com/agentydragon/ducktape/agentplane/proto/session"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	grpc_health_v1 "google.golang.org/grpc/health/grpc_health_v1"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"
)

func TestEnvironmentUIDReadsTheAnnotatedField(t *testing.T) {
	for _, tc := range []struct {
		name    string
		method  string
		request proto.Message
		uid     string
		routed  bool
	}{
		{
			"guard field", harnesshostpb.HarnessHost_SubmitInput_FullMethodName,
			&harnesshostpb.SubmitInputRequest{Guard: &harnesshostpb.DeliveryGuard{EnvironmentUid: "routed-environment"}}, "routed-environment", true,
		},
		{"unset message on the path", harnesshostpb.HarnessHost_SubmitInput_FullMethodName, &harnesshostpb.SubmitInputRequest{}, "", true},
		{
			"two levels deep", harnesshostpb.HarnessHost_RestoreHandoff_FullMethodName,
			&harnesshostpb.RestoreHandoffRequest{Handoff: &harnesshostpb.InspectHandoffRequest{DestinationEnvironmentUid: "routed-environment"}}, "routed-environment", true,
		},
		{"top-level field", executorpb.Executor_StartProcess_FullMethodName, &executorpb.StartProcessRequest{EnvironmentUid: "routed-environment"}, "routed-environment", true},
		{"lifecycle call", environmentruntimepb.EnvironmentRuntime_GetStatus_FullMethodName, &sessionpb.GetStatusRequest{EnvironmentUid: "routed-environment"}, "routed-environment", true},
		{"method without the option", grpc_health_v1.Health_Check_FullMethodName, &grpc_health_v1.HealthCheckRequest{}, "", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			uid, routed, err := EnvironmentUID(tc.method, tc.request)
			if err != nil || uid != tc.uid || routed != tc.routed {
				t.Fatalf("EnvironmentUID = %q, %v, %v; want %q, %v", uid, routed, err, tc.uid, tc.routed)
			}
		})
	}
}

func TestEnvironmentUIDRefusesAnotherMethodsRequest(t *testing.T) {
	if _, _, err := EnvironmentUID(harnesshostpb.HarnessHost_SubmitInput_FullMethodName, &executorpb.StartProcessRequest{}); err == nil {
		t.Fatal("EnvironmentUID accepted a request of another method's type")
	}
}

func TestExpectedIncarnationUIDReadsTheAnnotatedField(t *testing.T) {
	for _, tc := range []struct {
		name     string
		method   string
		request  proto.Message
		expected string
	}{
		{
			"session listing", harnesshostpb.HarnessHost_ListSessions_FullMethodName,
			&harnesshostpb.ListSessionsRequest{EnvironmentUid: "routed-environment", ExpectedIncarnationUid: "expected-incarnation"}, "expected-incarnation",
		},
		{
			"lifecycle call", environmentruntimepb.EnvironmentRuntime_GetStatus_FullMethodName,
			&sessionpb.GetStatusRequest{EnvironmentUid: "routed-environment", ExpectedIncarnationUid: "expected-incarnation"}, "expected-incarnation",
		},
		{"unset fence", environmentruntimepb.EnvironmentRuntime_GetStatus_FullMethodName, &sessionpb.GetStatusRequest{EnvironmentUid: "routed-environment"}, ""},
		{
			"method without a fence field", harnesshostpb.HarnessHost_SubmitInput_FullMethodName,
			&harnesshostpb.SubmitInputRequest{Guard: &harnesshostpb.DeliveryGuard{EnvironmentUid: "routed-environment"}}, "",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if expected, err := ExpectedIncarnationUID(tc.method, tc.request); err != nil || expected != tc.expected {
				t.Fatalf("ExpectedIncarnationUID = %q, %v; want %q", expected, err, tc.expected)
			}
		})
	}
}

// Proxies route every HarnessHost and Executor call by its field, so each method needs a route that resolves.
func TestEveryProxiedMethodHasAResolvableRoute(t *testing.T) {
	services := []protoreflect.ServiceDescriptor{
		harnesshostpb.File_agentplane_harness_host_harness_host_proto.Services().ByName("HarnessHost"),
		executorpb.File_agentplane_env_api_executor_proto.Services().ByName("Executor"),
	}
	for _, service := range services {
		for i := range service.Methods().Len() {
			method := service.Methods().Get(i)
			fullMethod := "/" + string(service.FullName()) + "/" + string(method.Name())
			r, err := lookup(fullMethod)
			if err != nil || r.path == nil {
				t.Errorf("%s: route %v, error %v; want a resolvable environment_route", fullMethod, r.path, err)
			}
		}
	}
	for _, method := range []string{environmentruntimepb.EnvironmentRuntime_GetStatus_FullMethodName, environmentruntimepb.EnvironmentRuntime_Quiesce_FullMethodName} {
		if r, err := lookup(method); err != nil || r.path == nil {
			t.Errorf("%s: route %v, error %v; want a resolvable environment_route", method, r.path, err)
		}
	}
}

func TestResolveRefusesPathsThatNameNoSingularString(t *testing.T) {
	input := (&harnesshostpb.SubmitInputRequest{}).ProtoReflect().Descriptor()
	for _, path := range []string{"missing", "guard", "guard.placement_generation", "session_id.environment_uid"} {
		if _, err := resolve(input, path); err == nil {
			t.Errorf("resolve(%q) succeeded", path)
		}
	}
}

func TestInterceptorsRefuseAnIncarnationFenceWithoutAnEnvironment(t *testing.T) {
	for _, served := range []string{"served-environment", ""} {
		called := false
		_, err := UnaryServerInterceptor(served)(context.Background(), &harnesshostpb.ListSessionsRequest{ExpectedIncarnationUid: "expected-incarnation"},
			&grpc.UnaryServerInfo{FullMethod: harnesshostpb.HarnessHost_ListSessions_FullMethodName},
			func(context.Context, any) (any, error) { called = true; return nil, nil })
		if status.Code(err) != codes.InvalidArgument || called {
			t.Errorf("served %q: error %v, handler called %v; want InvalidArgument", served, err, called)
		}
	}
}

func TestInterceptorsRefuseARequestForAnotherEnvironment(t *testing.T) {
	request := func(uid string) *harnesshostpb.ListSessionsRequest {
		return &harnesshostpb.ListSessionsRequest{EnvironmentUid: uid}
	}
	for _, tc := range []struct {
		name      string
		served    string
		requested string
		want      codes.Code
	}{
		{"own Environment", "served-environment", "served-environment", codes.OK},
		{"field left empty", "served-environment", "", codes.OK},
		{"another Environment", "served-environment", "other-environment", codes.PermissionDenied},
		{"server without an Environment, field empty", "", "", codes.OK},
		{"server without an Environment, field set", "", "other-environment", codes.PermissionDenied},
	} {
		t.Run(tc.name, func(t *testing.T) {
			called := false
			_, err := UnaryServerInterceptor(tc.served)(context.Background(), request(tc.requested),
				&grpc.UnaryServerInfo{FullMethod: harnesshostpb.HarnessHost_ListSessions_FullMethodName},
				func(context.Context, any) (any, error) { called = true; return nil, nil })
			if status.Code(err) != tc.want || called != (tc.want == codes.OK) {
				t.Fatalf("unary: error %v, handler called %v; want %v", err, called, tc.want)
			}
			err = StreamServerInterceptor(tc.served)(nil, receivingStream{request: &harnesshostpb.WatchSessionsRequest{EnvironmentUid: tc.requested}},
				&grpc.StreamServerInfo{FullMethod: harnesshostpb.HarnessHost_WatchSessions_FullMethodName, IsServerStream: true},
				func(_ any, stream grpc.ServerStream) error {
					return stream.RecvMsg(&harnesshostpb.WatchSessionsRequest{})
				})
			if status.Code(err) != tc.want {
				t.Fatalf("stream: error %v; want %v", err, tc.want)
			}
		})
	}
}

// receivingStream delivers request on RecvMsg; the interceptor uses no other stream method.
type receivingStream struct {
	grpc.ServerStream
	request proto.Message
}

func (s receivingStream) RecvMsg(m any) error {
	proto.Merge(m.(proto.Message), s.request)
	return nil
}
