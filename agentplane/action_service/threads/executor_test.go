package threads_test

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/grpc/discovery"
	"github.com/agentydragon/ducktape/agentplane/proto/actionpb"
	"google.golang.org/grpc/reflection"
	v1 "google.golang.org/grpc/reflection/grpc_reflection_v1"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protodesc"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/reflect/protoregistry"

	"github.com/agentydragon/ducktape/agentplane/action_service/internal/worker"
	"github.com/agentydragon/ducktape/agentplane/grpc/actionstatus"
	"github.com/agentydragon/ducktape/agentplane/testing/grpcserver"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"

	"github.com/agentydragon/ducktape/agentplane/action_service/client/executionprofile"
	"github.com/agentydragon/ducktape/agentplane/action_service/internal/store"
	test "github.com/agentydragon/ducktape/agentplane/action_service/testing/serviceexec"
	"github.com/agentydragon/ducktape/agentplane/action_service/threads"
	pb "github.com/agentydragon/ducktape/agentplane/thread_service/api/threadspb"
	"github.com/google/uuid"
	"google.golang.org/grpc"
)

type recorder struct {
	pb.UnimplementedThreadServiceServer
	keys []string
}

func (r *recorder) PostThreadMessage(_ context.Context, req *pb.PostThreadMessageRequest) (*pb.PostThreadMessageResponse, error) {
	r.keys = append(r.keys, req.IdempotencyKey)
	return &pb.PostThreadMessageResponse{Message: &pb.Message{Body: req.Body}}, nil
}

func connect(t *testing.T, b pb.ThreadServiceServer) *grpc.ClientConn {
	s := grpc.NewServer()
	pb.RegisterThreadServiceServer(s, b)
	return grpcserver.ConnectInMemory(t, s)
}

func TestRetryAsOriginalCaller(t *testing.T) {
	r := new(recorder)
	executor, err := threads.NewExecutor(test.Peers{Threads: connect(t, r)}, test.Peers{Threads: connect(t, new(recorder))}, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	for action := range executor.Actions() {
		if executor.SupportsExecutionProfile(action, executionprofile.ActionService) || !executor.SupportsExecutionProfile(action, executionprofile.CallerIdentity) {
			t.Fatalf("invalid authority for %s", action)
		}
	}
	req := test.RequestForGroup("threads", "post_message", map[string]any{"thread_id": uuid.NewString(), "body": "hello", "idempotency_key": "post-key"})
	for range 2 {
		req.ExecutionID = uuid.New()
		out, err := executor.Attempt(t.Context(), req)
		if err != nil || out.State != store.ExecutionSucceeded {
			t.Fatalf("post: %+v, %v", out, err)
		}
	}
	if len(r.keys) != 2 || r.keys[0] != "post-key" || r.keys[1] != r.keys[0] {
		t.Fatalf("retry keys: %v", r.keys)
	}
}

type backend struct {
	pb.UnimplementedThreadServiceServer
}

func (backend) ReadThread(_ context.Context, r *pb.ReadThreadRequest) (*pb.ReadThreadResponse, error) {
	if _, ok := r.Cursor.(*pb.ReadThreadRequest_AfterChange); !ok || r.GetAfterChange() != 0 {
		return nil, status.Error(codes.InvalidArgument, "lost zero cursor")
	}
	return &pb.ReadThreadResponse{Thread: &pb.Thread{ThreadId: r.ThreadId}}, nil
}

func (backend) PostThreadMessage(_ context.Context, req *pb.PostThreadMessageRequest) (*pb.PostThreadMessageResponse, error) {
	if len(req.Body) > 32768 {
		return nil, status.Error(codes.InvalidArgument, "body exceeds 32768 bytes")
	}
	return nil, status.Error(codes.Unavailable, "try again later")
}

func TestReflectedActions(t *testing.T) {
	server := grpc.NewServer(grpc.ChainUnaryInterceptor(actionstatus.Mark))
	pb.RegisterThreadServiceServer(server, backend{})
	client := grpcserver.ConnectInMemory(t, server)
	ex, err := threads.NewExecutor(test.Peers{Threads: client}, test.Peers{}, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defs := ex.Actions()
	if len(defs) != 4 {
		t.Fatalf("unexpected catalog %v", defs)
	}
	id := uuid.NewString()
	for name, args := range map[string]map[string]any{
		"read_thread":  {"thread_id": id, "after_change": "0"},
		"read_message": {"thread_id": id, "message_id": id, "revision": "2"},
		"post_message": {"thread_id": id, "idempotency_key": "a", "body": "hello"},
		"edit_message": {"thread_id": id, "message_id": id, "expected_revision": "1", "idempotency_key": "b", "body": "edited"},
	} {
		if err := defs[name].CheckArguments(t.Context(), args); err != nil {
			t.Errorf("%s: %v", name, err)
		}
	}
	read := defs["read_thread"]
	var schema struct {
		Properties map[string]struct {
			Description      string
			Minimum, Maximum *int
		}
	}
	if err := json.Unmarshal(defs["post_message"].InputSchema, &schema); err != nil {
		t.Fatal(err)
	}
	guidance, encoded, ok := strings.Cut(schema.Properties["idempotency_key"].Description, "Protovalidate: ")
	var rules struct {
		String map[string]string
	}
	if !ok || !strings.Contains(guidance, "retries") || json.Unmarshal([]byte(encoded), &rules) != nil ||
		rules.String["min_bytes"] != "1" || rules.String["max_bytes"] != "200" {
		t.Fatalf("missing retry guidance or byte rules: %s", schema.Properties["idempotency_key"].Description)
	}
	if err := json.Unmarshal(read.InputSchema, &schema); err != nil {
		t.Fatal(err)
	}
	limit := schema.Properties["limit"]
	if limit.Minimum == nil || *limit.Minimum != 0 || limit.Maximum == nil || *limit.Maximum != 100 || strings.Contains(limit.Description, "Protovalidate:") {
		t.Fatalf("expected limit bounds only in JSON Schema: %+v", limit)
	}
	if !strings.Contains(read.Description, "newest first") || !strings.Contains(string(read.InputSchema), "last returned change") {
		t.Errorf("missing explicit method or field guidance: %+v", read)
	}
	for _, args := range []map[string]any{
		{"thread_id": id, "after_change": 0},
		{"thread_id": id, "afterChange": "1"},
		{"thread_id": id, "after_change": "1", "before_position": "2"},
	} {
		if read.CheckArguments(t.Context(), args) == nil {
			t.Errorf("admitted %v", args)
		}
	}
	post := map[string]any{"thread_id": id, "idempotency_key": "k", "body": strings.Repeat("é", 16385)}
	if err := defs["post_message"].CheckArguments(t.Context(), post); err == nil {
		t.Fatal("admitted body exceeding the protovalidate byte limit")
	}
	out, err := ex.Attempt(t.Context(), test.RequestForGroup("threads", "read_thread", map[string]any{"thread_id": id, "after_change": "0"}))
	if err != nil || out.State != store.ExecutionSucceeded || !strings.Contains(string(out.Result), id) {
		t.Fatalf("read: %+v, %v", out, err)
	}
	out, err = ex.Attempt(t.Context(), test.RequestForGroup("threads", "post_message", post))
	if err != nil || out.State != store.ExecutionSucceeded || string(out.Result) != `{"rpc_error":{"code":"INVALID_ARGUMENT","message":"body exceeds 32768 bytes"}}` {
		t.Fatalf("recipient validation: %s, %+v, %v", out.Result, out, err)
	}
	post["body"] = "test"
	req := test.RequestForGroup("threads", "post_message", post)
	out, err = ex.Attempt(t.Context(), req)
	if err != nil || out.State != store.ExecutionSucceeded || string(out.Result) != `{"rpc_error":{"code":"UNAVAILABLE","message":"try again later"}}` {
		t.Fatalf("reply: %s, %+v, %v", out.Result, out, err)
	}
}

type lostReply struct {
	pb.UnimplementedThreadServiceServer
}

func (lostReply) PostThreadMessage(context.Context, *pb.PostThreadMessageRequest) (*pb.PostThreadMessageResponse, error) {
	return nil, status.Error(codes.Unavailable, "connection lost")
}

func TestUnconfirmedWrite(t *testing.T) {
	ex, err := threads.NewExecutor(test.Peers{Threads: connect(t, lostReply{})}, test.Peers{}, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	req := test.RequestForGroup("threads", "post_message", map[string]any{"thread_id": uuid.NewString(), "body": "hello", "idempotency_key": "k"})
	if _, err := ex.Attempt(t.Context(), req); !errors.Is(err, worker.ErrOutcomeUnknown) {
		t.Fatalf("unexpected outcome: %v", err)
	}
}

func TestMethodAddedByPeer(t *testing.T) {
	// Serve a renamed ReadThread that does not exist in the linked API.
	api := pb.ThreadService_ServiceDesc
	api.Methods = append([]grpc.MethodDesc(nil), api.Methods...)
	for i, m := range api.Methods {
		if m.MethodName == "ReadThread" {
			api.Methods[i].MethodName = "FetchThread"
		}
	}
	file := protodesc.ToFileDescriptorProto((&pb.ReadThreadRequest{}).ProtoReflect().Descriptor().ParentFile())
	for _, m := range file.GetService()[0].GetMethod() {
		if m.GetName() == "ReadThread" {
			m.Name = proto.String("FetchThread")
		}
	}
	fd, err := protodesc.NewFile(file, protoregistry.GlobalFiles)
	if err != nil {
		t.Fatal(err)
	}
	files := new(protoregistry.Files)
	if err := files.RegisterFile(fd); err != nil {
		t.Fatal(err)
	}
	server := grpc.NewServer()
	server.RegisterService(&api, backend{})
	v1.RegisterServerReflectionServer(server, reflection.NewServerV1(reflection.ServerOptions{Services: server, DescriptorResolver: files}))
	conn := grpcserver.ConnectInMemory(t, server)
	name := protoreflect.FullName(api.ServiceName)
	remote, err := discovery.Service(t.Context(), conn, name)
	if err != nil {
		t.Fatal(err)
	}
	peers := test.Peers{Threads: conn, Descriptors: map[protoreflect.FullName]protoreflect.ServiceDescriptor{name: remote}}
	ex, err := threads.NewExecutor(peers, test.Peers{}, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	id := uuid.NewString()
	req := test.RequestForGroup("threads", "fetch_thread", map[string]any{"thread_id": id, "after_change": "0"})
	out, err := ex.Attempt(t.Context(), req)
	if err != nil || !strings.Contains(string(out.Result), id) {
		t.Fatalf("server-only method: %s, %v", out.Result, err)
	}
	invalid := protodesc.ToFileDescriptorProto(remote.ParentFile())
	opts := invalid.GetService()[0].GetMethod()[remote.Methods().ByName("FetchThread").Index()].GetOptions()
	proto.SetExtension(opts, actionpb.E_Action, &actionpb.Action{Effect: actionpb.Action_EFFECT_READ})
	badFile, err := protodesc.NewFile(invalid, protoregistry.GlobalFiles)
	if err != nil {
		t.Fatal(err)
	}
	peers.Descriptors[name] = badFile.Services().ByName(remote.Name())
	if _, err := threads.NewExecutor(peers, test.Peers{}, time.Second); err == nil || !strings.Contains(err.Error(), "missing action.description") {
		t.Fatalf("missing description: %v", err)
	}
}
