// Package serviceexectest contains test-only recording peers for Action Service executors.
package serviceexectest

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/action_service/history"
	serviceexec "github.com/agentydragon/ducktape/agentplane/action_service/internal/serviceexec"
	"github.com/agentydragon/ducktape/agentplane/action_service/internal/store"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/api/environmentpb"
	dispatcherpb "github.com/agentydragon/ducktape/agentplane/controlplane/session_dispatcher/api/session_dispatcherpb"
	historypb "github.com/agentydragon/ducktape/agentplane/history_service/api/history_servicepb"
	"github.com/agentydragon/ducktape/agentplane/identity/auth"
	workloadgrpc "github.com/agentydragon/ducktape/agentplane/identity/auth/grpc"
	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	transporttesting "github.com/agentydragon/ducktape/agentplane/net/peertls/testing"
	commandpb "github.com/agentydragon/ducktape/agentplane/proto/command"
	delegationpb "github.com/agentydragon/ducktape/agentplane/proto/delegation"
	identitypb "github.com/agentydragon/ducktape/agentplane/proto/identity"
	"github.com/agentydragon/ducktape/agentplane/testing/grpcserver"
	"github.com/google/uuid"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/reflect/protoregistry"
)

// Local resolves a linked descriptor for executor tests.
func Local(api *grpc.ServiceDesc) protoreflect.ServiceDescriptor {
	d, err := protoregistry.GlobalFiles.FindDescriptorByName(protoreflect.FullName(api.ServiceName))
	if err != nil {
		panic(err)
	}
	return d.(protoreflect.ServiceDescriptor)
}

// Compile builds api's Actions from its local descriptor, as a grpc group builds them from its endpoint's reflection.
func Compile(api *grpc.ServiceDesc, delegated, service grpc.ClientConnInterface) (*serviceexec.Group, error) {
	handlers := serviceexec.NewGroup(serviceexec.Connections{Delegated: delegated, Service: service})
	return handlers, handlers.AddUnaryMethods(Local(api), time.Second)
}

// CompileWait builds a history_wait group's hand-written Actions.
func CompileWait(delegated, service grpc.ClientConnInterface) (*serviceexec.Group, error) {
	handlers := serviceexec.NewGroup(serviceexec.Connections{Delegated: delegated, Service: service})
	return handlers, history.RegisterWait(handlers, time.Second)
}

const (
	CallerNamespace = "test-namespace"
	CallerName      = "environment-one"
	CallerUID       = "caller-uid-1"
	SessionID       = "11111111-1111-4111-8111-111111111111"
	CommandID       = "22222222-2222-4222-8222-222222222222"
)

type RecordingBackend struct {
	environmentpb.UnimplementedEnvironmentServiceServer
	dispatcherpb.UnimplementedSessionDispatcherServiceServer
	historypb.UnimplementedHistoryServiceServer
	T      *testing.T
	Direct bool
	// identity, when set, is the Identity every call must be delegated for instead of the
	// test ServiceAccount.
	Identity       *identitypb.Identity
	GotOpen        *dispatcherpb.CreateSessionRequest
	GotAttach      *dispatcherpb.AttachSessionRequest
	OpenErr        error
	OpenCalls      int
	GotSubmit      *dispatcherpb.SubmitInputRequest
	SubmitCalls    int
	InterruptCalls int
	GotList        *environmentpb.ListEnvironmentsRequest
	GotGet         *environmentpb.GetEnvironmentRequest
	GotPool        *environmentpb.GetStoragePoolRequest
	GotCreate      *environmentpb.CreateEnvironmentRequest
	GotDelete      *environmentpb.DeleteEnvironmentRequest
	CreatedVolume  *environmentpb.CreateVolumeRequest
	GotResume      *environmentpb.ResumeEnvironmentRequest
	ResumeResponse *environmentpb.ResumeEnvironmentResponse
	ResumeErr      error
	ResumeCalls    int
	Lookup         *dispatcherpb.Dispatch
	LookupErr      error
	Cancels        int
	Opening        *dispatcherpb.Session
	Summary        *historypb.SessionSummary
	SummaryErr     error
	ReadEvents     func(*historypb.ReadSessionEventsRequest) (*historypb.ReadSessionEventsResponse, error)
	GotSummary     *historypb.GetSessionSummaryRequest
	GotReadEvents  *historypb.ReadSessionEventsRequest
	Turns          *historypb.ListSessionTurnsResponse
	GotListTurns   *historypb.ListSessionTurnsRequest
	Follow         func(*historypb.FollowSessionRequest, historypb.HistoryService_FollowSessionServer) error
}

func (b *RecordingBackend) ListEnvironments(ctx context.Context, request *environmentpb.ListEnvironmentsRequest) (*environmentpb.ListEnvironmentsResponse, error) {
	b.assertCaller(ctx)
	b.GotList = proto.CloneOf(request)
	return &environmentpb.ListEnvironmentsResponse{
		Items:         []*environmentpb.EnvironmentDescriptor{{Name: "environment-one", Uid: "environment-uid-1"}},
		NextPageToken: "next-page",
	}, nil
}

func (b *RecordingBackend) GetEnvironment(ctx context.Context, request *environmentpb.GetEnvironmentRequest) (*environmentpb.GetEnvironmentResponse, error) {
	b.assertCaller(ctx)
	b.GotGet = proto.CloneOf(request)
	// The Environment acts as the delegating Identity.
	descriptor := &environmentpb.EnvironmentDescriptor{Name: CallerName, Uid: request.GetEnvironmentUid()}
	if b.Identity != nil || !b.Direct {
		identity := b.recordedIdentity()
		if uid := identity.GetUid(); uid != "" {
			descriptor.IdentityUid = proto.String(uid)
		}
	}
	return &environmentpb.GetEnvironmentResponse{Environment: descriptor}, nil
}

func (b *RecordingBackend) CreateEnvironment(ctx context.Context, request *environmentpb.CreateEnvironmentRequest) (*environmentpb.CreateEnvironmentResponse, error) {
	b.assertCaller(ctx)
	b.GotCreate = proto.CloneOf(request)
	return &environmentpb.CreateEnvironmentResponse{Name: request.Name, Uid: CommandID}, nil
}

func (b *RecordingBackend) DeleteEnvironment(ctx context.Context, request *environmentpb.DeleteEnvironmentRequest) (*environmentpb.DeleteEnvironmentResponse, error) {
	b.assertCaller(ctx)
	b.GotDelete = proto.CloneOf(request)
	return &environmentpb.DeleteEnvironmentResponse{}, nil
}

func (b *RecordingBackend) GetStoragePool(ctx context.Context, request *environmentpb.GetStoragePoolRequest) (*environmentpb.GetStoragePoolResponse, error) {
	b.assertCaller(ctx)
	b.GotPool = proto.CloneOf(request)
	return &environmentpb.GetStoragePoolResponse{Pool: &environmentpb.StoragePool{Name: request.Name}}, nil
}

func (b *RecordingBackend) CreateVolume(ctx context.Context, request *environmentpb.CreateVolumeRequest) (*environmentpb.CreateVolumeResponse, error) {
	b.assertCaller(ctx)
	b.CreatedVolume = proto.CloneOf(request)
	return &environmentpb.CreateVolumeResponse{Volume: &environmentpb.Volume{
		Uid: request.Uid, Purpose: request.Purpose, Layout: request.Layout,
		CapacityBytes: request.CapacityBytes, PoolUid: request.PoolUid,
		Backing: &environmentpb.Volume_Kubernetes{Kubernetes: &environmentpb.KubernetesVolumeBacking{
			ClaimUid: "pinned", State: environmentpb.KubernetesVolumeState_KUBERNETES_VOLUME_STATE_PENDING,
		}},
	}}, nil
}

func (b *RecordingBackend) recordedIdentity() *identitypb.Identity {
	if b.Identity != nil {
		return b.Identity
	}
	return &identitypb.Identity{Name: "test-identity", Uid: "test-identity-uid"}
}

func (b *RecordingBackend) ResumeEnvironment(ctx context.Context, request *environmentpb.ResumeEnvironmentRequest) (*environmentpb.ResumeEnvironmentResponse, error) {
	b.assertCaller(ctx)
	b.ResumeCalls++
	b.GotResume = proto.CloneOf(request)
	if b.ResumeErr != nil {
		return nil, b.ResumeErr
	}
	if b.ResumeResponse != nil {
		return proto.CloneOf(b.ResumeResponse), nil
	}
	return &environmentpb.ResumeEnvironmentResponse{
		EnvironmentUid: request.GetEnvironmentUid(),
		Outcome:        environmentpb.ResumeOutcome_RESUME_OUTCOME_REQUESTED,
	}, nil
}

func (b *RecordingBackend) GetSession(ctx context.Context, request *dispatcherpb.GetSessionRequest) (*dispatcherpb.GetSessionResponse, error) {
	b.assertCaller(ctx)
	if b.Opening == nil {
		return nil, status.Error(codes.NotFound, "opening not found")
	}
	return &dispatcherpb.GetSessionResponse{Session: proto.CloneOf(b.Opening)}, nil
}

func (b *RecordingBackend) GetSessionSummary(ctx context.Context, request *historypb.GetSessionSummaryRequest) (*historypb.GetSessionSummaryResponse, error) {
	b.assertCaller(ctx)
	b.GotSummary = proto.CloneOf(request)
	if b.SummaryErr != nil {
		return nil, b.SummaryErr
	}
	if b.Summary == nil {
		return nil, status.Error(codes.NotFound, "summary not found")
	}
	return &historypb.GetSessionSummaryResponse{Summary: proto.CloneOf(b.Summary)}, nil
}

func (b *RecordingBackend) FollowSession(request *historypb.FollowSessionRequest, stream historypb.HistoryService_FollowSessionServer) error {
	if b.Follow == nil {
		return status.Error(codes.Unavailable, "private history detail")
	}
	return b.Follow(request, stream)
}

func (b *RecordingBackend) ReadSessionEvents(ctx context.Context, request *historypb.ReadSessionEventsRequest) (*historypb.ReadSessionEventsResponse, error) {
	b.assertCaller(ctx)
	b.GotReadEvents = proto.CloneOf(request)
	if b.ReadEvents == nil {
		return nil, status.Error(codes.NotFound, "history not found")
	}
	return b.ReadEvents(request)
}

func (b *RecordingBackend) ListSessionTurns(ctx context.Context, request *historypb.ListSessionTurnsRequest) (*historypb.ListSessionTurnsResponse, error) {
	b.assertCaller(ctx)
	b.GotListTurns = proto.CloneOf(request)
	if b.Turns == nil {
		return nil, status.Error(codes.NotFound, "history not found")
	}
	return proto.CloneOf(b.Turns), nil
}

func (b *RecordingBackend) assertCaller(ctx context.Context) {
	b.T.Helper()
	metadata, ok := metadata.FromIncomingContext(ctx)
	if b.Direct {
		if len(metadata.Get("authorization")) != 0 || len(metadata.Get(auth.DelegationMetadataKey)) != 0 {
			b.T.Error("direct service profile attached delegation metadata")
		}
		return
	}
	if !ok || len(metadata.Get("authorization")) != 0 {
		b.T.Fatalf("authorization metadata = %v, want none beside the Action Service SVID", metadata.Get("authorization"))
	}
	values := metadata.Get(auth.DelegationMetadataKey)
	if len(values) != 1 {
		b.T.Fatalf("delegation metadata values = %d", len(values))
	}
	var envelope delegationpb.Delegation
	if err := proto.Unmarshal([]byte(values[0]), &envelope); err != nil {
		b.T.Fatalf("unmarshal delegation envelope: %v", err)
	}
	if envelope.GetAction().GetRequestId() != requestID.String() || envelope.GetAction().GetExecutionId() != executionID.String() {
		b.T.Fatalf("delegation envelope = %v", &envelope)
	}
	wantIdentity := b.recordedIdentity()
	if envelope.GetIdentity().GetName() != "" || envelope.GetIdentity().GetUid() != wantIdentity.GetUid() {
		b.T.Fatalf("delegation envelope = %v, want it for Identity %v", &envelope, wantIdentity)
	}
}

func (b *RecordingBackend) CreateSession(ctx context.Context, request *dispatcherpb.CreateSessionRequest) (*dispatcherpb.CreateSessionResponse, error) {
	b.assertCaller(ctx)
	b.OpenCalls++
	if b.OpenErr != nil {
		return nil, b.OpenErr
	}
	b.GotOpen = proto.CloneOf(request)
	return &dispatcherpb.CreateSessionResponse{Session: &dispatcherpb.Session{
		SessionId: request.GetSessionId(), Placement: request.GetSpec().GetPlacement(),
		Status: &dispatcherpb.SessionStatus{Materialization: dispatcherpb.SessionStatus_MATERIALIZATION_WAITING},
	}}, nil
}

func (b *RecordingBackend) AttachSession(ctx context.Context, request *dispatcherpb.AttachSessionRequest) (*dispatcherpb.AttachSessionResponse, error) {
	b.assertCaller(ctx)
	b.GotAttach = proto.CloneOf(request)
	return &dispatcherpb.AttachSessionResponse{Session: &dispatcherpb.Session{SessionId: request.GetSessionId()}}, nil
}

func (b *RecordingBackend) SubmitInput(ctx context.Context, request *dispatcherpb.SubmitInputRequest) (*dispatcherpb.SubmitInputResponse, error) {
	b.assertCaller(ctx)
	b.SubmitCalls++
	b.GotSubmit = proto.CloneOf(request)
	return &dispatcherpb.SubmitInputResponse{Dispatch: &dispatcherpb.Dispatch{
		CommandId: request.GetCommandId(), SessionId: request.GetSessionId(),
		Operation: commandpb.Operation_OPERATION_SUBMIT_INPUT,
		State:     dispatcherpb.DeliveryState_DELIVERY_STATE_QUEUED_IN_DISPATCHER,
	}}, nil
}

func (b *RecordingBackend) GetDispatch(ctx context.Context, request *dispatcherpb.GetDispatchRequest) (*dispatcherpb.GetDispatchResponse, error) {
	b.assertCaller(ctx)
	if b.LookupErr != nil {
		return nil, b.LookupErr
	}
	if b.Lookup == nil || b.Lookup.GetCommandId() != request.GetCommandId() {
		return nil, status.Error(codes.NotFound, "dispatch not found")
	}
	return &dispatcherpb.GetDispatchResponse{Dispatch: proto.CloneOf(b.Lookup)}, nil
}

func (b *RecordingBackend) CancelDispatch(ctx context.Context, request *dispatcherpb.CancelDispatchRequest) (*dispatcherpb.CancelDispatchResponse, error) {
	b.assertCaller(ctx)
	b.Cancels++
	if request.GetCommandId() != CommandID {
		return nil, status.Error(codes.InvalidArgument, "wrong command")
	}
	return &dispatcherpb.CancelDispatchResponse{Dispatch: &dispatcherpb.Dispatch{
		CommandId: request.GetCommandId(), SessionId: SessionID,
		Operation: commandpb.Operation_OPERATION_SUBMIT_INPUT,
		State:     dispatcherpb.DeliveryState_DELIVERY_STATE_CANCELLED_IN_DISPATCHER,
	}}, nil
}

func (b *RecordingBackend) InterruptTurn(ctx context.Context, request *dispatcherpb.InterruptTurnRequest) (*dispatcherpb.InterruptTurnResponse, error) {
	b.assertCaller(ctx)
	b.InterruptCalls++
	return &dispatcherpb.InterruptTurnResponse{Dispatch: &dispatcherpb.Dispatch{CommandId: request.GetCommandId(), SessionId: request.GetSessionId(), Operation: commandpb.Operation_OPERATION_INTERRUPT_TURN, State: dispatcherpb.DeliveryState_DELIVERY_STATE_QUEUED_IN_DISPATCHER}}, nil
}

var (
	requestID   = uuid.MustParse("33333333-3333-4333-8333-333333333333")
	executionID = uuid.MustParse("44444444-4444-4444-8444-444444444444")
)

// NewDelegatedExecutor builds api's Actions on a caller-delegated connection to backend.
func NewDelegatedExecutor(t *testing.T, backend *RecordingBackend, api *grpc.ServiceDesc, opts ...grpc.ServerOption) *serviceexec.Group {
	t.Helper()
	return delegatedExecutor(t, backend, func(delegated grpc.ClientConnInterface) (*serviceexec.Group, error) {
		return Compile(api, delegated, nil)
	}, opts...)
}

// NewDelegatedWaitExecutor builds a history_wait group's Actions on a caller-delegated connection to backend.
func NewDelegatedWaitExecutor(t *testing.T, backend *RecordingBackend) *serviceexec.Group {
	t.Helper()
	return delegatedExecutor(t, backend, func(delegated grpc.ClientConnInterface) (*serviceexec.Group, error) {
		return CompileWait(delegated, nil)
	})
}

func delegatedExecutor(
	t *testing.T, backend *RecordingBackend, compile func(grpc.ClientConnInterface) (*serviceexec.Group, error), opts ...grpc.ServerOption,
) *serviceexec.Group {
	t.Helper()
	if backend.T == nil {
		backend.T = t
	}
	ca := transporttesting.NewCA(t)
	serverTLS, err := ca.Issue(t, peertls.SessionDispatcherURI).WorkloadServerTLSConfigWithServices(peertls.SessionDispatcherURI, true)
	if err != nil {
		t.Fatal(err)
	}
	server := grpc.NewServer(append(opts, grpc.Creds(credentials.NewTLS(serverTLS)))...)
	environmentpb.RegisterEnvironmentServiceServer(server, backend)
	dispatcherpb.RegisterSessionDispatcherServiceServer(server, backend)
	historypb.RegisterHistoryServiceServer(server, backend)
	serverAddr := grpcserver.Serve(t, server)
	actionsTLS := ca.IssueClientTLS(t, peertls.ActionsURI, peertls.SessionDispatcherURI)
	connection, err := workloadgrpc.DialDelegated(serverAddr, 2*time.Second, actionsTLS, workloadgrpc.ClientInterceptors{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = connection.Close() })
	executor, err := compile(connection)
	if err != nil {
		t.Fatal(err)
	}
	return executor
}

// NewServiceProfileExecutor builds api's Actions on an Action Service connection to backend.
func NewServiceProfileExecutor(t *testing.T, backend *RecordingBackend, api *grpc.ServiceDesc) *serviceexec.Group {
	t.Helper()
	if backend.T == nil {
		backend.T = t
	}
	backend.Direct = true
	server := grpc.NewServer()
	environmentpb.RegisterEnvironmentServiceServer(server, backend)
	dispatcherpb.RegisterSessionDispatcherServiceServer(server, backend)
	historypb.RegisterHistoryServiceServer(server, backend)
	conn := grpcserver.ConnectInMemory(t, server)
	executor, err := Compile(api, nil, conn)
	if err != nil {
		t.Fatal(err)
	}
	return executor
}

func RequestForGroup(group, action string, args any) store.ExecutionRequest {
	encoded, err := json.Marshal(args)
	if err != nil {
		panic(err)
	}
	return store.ExecutionRequest{
		RequestID: requestID, ExecutionID: executionID,
		Action: store.ActionIdentity{Group: group, Name: action}, Arguments: encoded,
		Caller: store.IdentityCaller{Identity: store.Identity{Name: "test-identity", UID: "test-identity-uid"}},
	}
}
