package cli

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/agentydragon/ducktape/agentplane/cli/internal/invocation"
	dispatcherpb "github.com/agentydragon/ducktape/agentplane/controlplane/session_dispatcher/api/session_dispatcherpb"
	"github.com/agentydragon/ducktape/agentplane/grpc/discovery"
	sessionpb "github.com/agentydragon/ducktape/agentplane/proto/session"
	"github.com/agentydragon/ducktape/agentplane/testing/grpcserver"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/types/descriptorpb"
)

type sessionListFixture struct {
	dispatcherpb.UnimplementedSessionDispatcherServiceServer
	unaryLog
}

func (f *sessionListFixture) ListSessions(_ context.Context, _ *dispatcherpb.ListSessionsRequest) (*dispatcherpb.ListSessionsResponse, error) {
	return &dispatcherpb.ListSessionsResponse{
		Sessions: []*dispatcherpb.Session{{
			SessionId: "58cae82c-453d-4de7-ae5b-17a8f7596077",
			Placement: &sessionpb.SessionPlacement{Kind: &sessionpb.SessionPlacement_CentralSamplerV1{CentralSamplerV1: &sessionpb.CentralSamplerV1Placement{}}},
			Status:    &dispatcherpb.SessionStatus{Materialization: dispatcherpb.SessionStatus_MATERIALIZATION_WAITING},
		}},
		NextPageToken: "next-page",
	}, nil
}

func TestReflectedDispatcher(t *testing.T) {
	fixture := &sessionListFixture{}
	server := fixture.newServer()
	dispatcherpb.RegisterSessionDispatcherServiceServer(server, fixture)
	if err := discovery.Register(server, &dispatcherpb.SessionDispatcherService_ServiceDesc); err != nil {
		t.Fatal(err)
	}
	env := listService(map[string]string{}, "sessions", "http://"+grpcserver.Serve(t, server))
	for _, args := range [][]string{{"WatchSessions", "{}"}, {"ListSessions", `{"unknown":1}`}} {
		code, out, _ := invoke(env, append([]string{"rpc", "sessions"}, args...)...)
		if code != invocation.ExitUsage || out != "" {
			t.Fatalf("invalid call %q: %d %s", args, code, out)
		}
	}
	code, out, errout := invoke(env, "rpc", "sessions")
	var svc descriptorpb.ServiceDescriptorProto
	if err := protojson.Unmarshal([]byte(out), &svc); code != 0 || err != nil || svc.GetName() != "SessionDispatcherService" {
		t.Fatalf("service descriptor: %d %v %s", code, err, errout)
	}
	var watch bool
	for _, method := range svc.GetMethod() {
		if method.GetName() == "WatchSessions" {
			watch = method.GetServerStreaming()
		}
	}
	if !watch {
		t.Fatal("missing streaming method in service descriptor")
	}
	code, out, errout = invoke(env, "rpc", "sessions", "--type", ".agentplane.proto.SessionSpec")
	var spec descriptorpb.DescriptorProto
	if err := protojson.Unmarshal([]byte(out), &spec); code != 0 || err != nil || spec.GetName() != "SessionSpec" || len(spec.Field) == 0 {
		t.Fatalf("imported type descriptor: %d %v %s", code, err, errout)
	}
	code, out, errout = invoke(env, "rpc", "sessions", "GetDispatch")
	var info struct {
		Method struct {
			Name    string
			Options map[string]json.RawMessage
		}
		Input  struct{ Field []struct{ JSONName string } }
		Output struct{ Name string }
	}
	if err := json.Unmarshal([]byte(out), &info); code != 0 || err != nil || info.Method.Name != "GetDispatch" ||
		info.Method.Options["[agentplane.proto.action]"] == nil || len(info.Input.Field) != 1 ||
		info.Input.Field[0].JSONName != "commandId" || info.Output.Name != "GetDispatchResponse" {
		t.Fatalf("method descriptors: %d %v %s %s", code, err, out, errout)
	}
	code, out, errout = invoke(env, "rpc", "sessions", "ListSessions", `{"limit":3,"pageToken":"abc"}`)
	if code != 0 {
		t.Fatalf("call: %d %s %s", code, out, errout)
	}
	got := new(dispatcherpb.ListSessionsResponse)
	if err := protojson.Unmarshal([]byte(out), got); err != nil || got.GetNextPageToken() != "next-page" || len(got.GetSessions()) != 1 {
		t.Fatalf("response %q: %v", out, err)
	}
	central := got.GetSessions()[0].GetPlacement().GetCentralSamplerV1()
	if central == nil || central.ExecutorEnvironmentUid != nil || strings.Contains(out, "executorEnvironmentUid") {
		t.Fatalf("response lost central placement or invented an Environment: %s", out)
	}
	if req := onlyRequest[*dispatcherpb.ListSessionsRequest](t, &fixture.unaryLog); req.GetLimit() != 3 || req.GetPageToken() != "abc" {
		t.Fatalf("request: %v", req)
	}
}

func TestDispatcherReflectionExcludesUnrelatedAPIs(t *testing.T) {
	server := new(sessionListFixture).newServer()
	if err := discovery.Register(server, &dispatcherpb.SessionDispatcherService_ServiceDesc); err != nil {
		t.Fatal(err)
	}
	conn := grpcserver.ConnectInMemory(t, server)
	if _, err := discovery.Service(t.Context(), conn, "grpc.reflection.v1.ServerReflection"); status.Code(err) != codes.NotFound {
		t.Fatalf("reflected unrelated file: %v", err)
	}
}
