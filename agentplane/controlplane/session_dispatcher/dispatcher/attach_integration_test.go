package dispatcher

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	journalpb "github.com/agentydragon/ducktape/agentplane/controlplane/session_dispatcher/api/journalauthorizationpb"
	dispatcherpb "github.com/agentydragon/ducktape/agentplane/controlplane/session_dispatcher/api/session_dispatcherpb"
	"github.com/agentydragon/ducktape/agentplane/controlplane/session_dispatcher/internal/store"
	harnesshostpb "github.com/agentydragon/ducktape/agentplane/harness_host/harnesshostpb"
	ingress "github.com/agentydragon/ducktape/agentplane/history_service/api/session_ingresspb"
	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	transporttesting "github.com/agentydragon/ducktape/agentplane/net/peertls/testing"
	sessionpb "github.com/agentydragon/ducktape/agentplane/proto/session"
	"github.com/agentydragon/ducktape/agentplane/testing/grpcserver"
	"github.com/google/uuid"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
	"k8s.io/apimachinery/pkg/util/sets"
)

type handoffPeer struct {
	harnesshostpb.UnimplementedHarnessHostServer
	inspect                          *harnesshostpb.InspectHandoffRequest
	seal                             *sessionpb.Sealed
	inspections, transfers, restores atomic.Int32
}

func (p *handoffPeer) InspectHandoff(_ context.Context, req *harnesshostpb.InspectHandoffRequest) (*harnesshostpb.InspectHandoffResponse, error) {
	if p.inspections.Add(1) != 1 || !proto.Equal(req, p.inspect) {
		return nil, status.Error(codes.InvalidArgument, "unexpected inspection")
	}
	return &harnesshostpb.InspectHandoffResponse{Seal: p.seal}, nil
}

func (p *handoffPeer) TransferSealed(_ context.Context, req *ingress.TransferSealedRequest, _ ...grpc.CallOption) (*ingress.TransferSealedResponse, error) {
	want := &ingress.TransferSealedRequest{SessionId: p.inspect.SessionId, PreviousEnvironmentUid: p.inspect.Previous.EnvironmentUid, DestinationEnvironmentUid: p.inspect.DestinationEnvironmentUid, ExecutionIdentity: p.inspect.ExecutionIdentity, Seal: p.seal}
	if p.transfers.Add(1) != 1 || !proto.Equal(req, want) {
		return nil, status.Error(codes.InvalidArgument, "unexpected transfer")
	}
	return &ingress.TransferSealedResponse{}, nil
}

func (p *handoffPeer) RestoreHandoff(_ context.Context, req *harnesshostpb.RestoreHandoffRequest) (*harnesshostpb.RestoreHandoffResponse, error) {
	if !proto.Equal(req.Handoff, p.inspect) || !proto.Equal(req.Seal, p.seal) || req.LocalClosure {
		return nil, status.Error(codes.InvalidArgument, "unexpected restore")
	}
	if p.restores.Add(1) == 1 {
		return nil, status.Error(codes.Unavailable, "lost restore reply")
	}
	return &harnesshostpb.RestoreHandoffResponse{PlacementGeneration: p.inspect.Previous.PlacementGeneration + 1}, nil
}

func TestJournalExporterIdentityPin(t *testing.T) {
	ctx := admitted(t)
	queue := testStore(t, 3)
	id := uuid.NewString()
	if _, err := createSession(queue, ctx, id, "host", environmentUID, &sessionpb.SessionSpec{}, nil); err != nil {
		t.Fatal(err)
	}
	pin := &harnesshostpb.NativeContinuation{HarnessStoreUid: uuid.NewString(), Harness: sessionpb.Harness_HARNESS_CODEX, NativeSessionId: "conversation"}
	data, err := store.Wire(pin)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := queue.DB.ExecContext(ctx, "UPDATE session_record SET native_continuation=$2, harness_store_uid=$3, state_value=$4 WHERE session_id=$1", id, data, pin.HarnessStoreUid, store.SessionAcceptedState); err != nil {
		t.Fatal(err)
	}
	auth := JournalAuthorization{Store: queue}
	idOnly := testExecutionIdentity()
	idOnly.Name = ""
	req := &journalpb.CheckJournalExporterRequest{
		SessionId: id, ExecutionIdentity: idOnly, EnvironmentUid: environmentUID,
		HarnessStoreUid: pin.HarnessStoreUid, PlacementGeneration: 1,
	}
	if _, err := auth.CheckJournalExporter(ctx, req); err != nil {
		t.Fatal(err)
	}
	req.ExecutionIdentity.Name = "stale"
	if _, err := auth.CheckJournalExporter(ctx, req); err != nil {
		t.Fatalf("stale name: %v", err)
	}
	req.ExecutionIdentity.Name = ""
	req.ExecutionIdentity.Uid = uuid.NewString()
	if _, err := auth.CheckJournalExporter(ctx, req); status.Code(err) != codes.PermissionDenied {
		t.Fatalf("wrong UID: %v", err)
	}
}

func TestAttachRetryKeepsDestinationAndGeneration(t *testing.T) {
	ctx := admitted(t)
	queue := testStore(t, 3)
	id := uuid.NewString()
	if _, err := createSession(queue, ctx, id, "host", environmentUID, &sessionpb.SessionSpec{}, nil); err != nil {
		t.Fatal(err)
	}
	attachWithRestoreRetry(t, ctx, queue, id)
}

func attachWithRestoreRetry(t *testing.T, ctx context.Context, queue *store.Store, id string) *dispatcherpb.Session {
	t.Helper()
	pin := &harnesshostpb.NativeContinuation{HarnessStoreUid: uuid.NewString(), Harness: sessionpb.Harness_HARNESS_CODEX, NativeSessionId: "conversation"}
	data, err := store.Wire(pin)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := queue.DB.ExecContext(ctx, "UPDATE session_record SET native_continuation=$2, harness_store_uid=$3, state_value=$4 WHERE session_id=$1", id, data, pin.HarnessStoreUid, store.SessionAcceptedState); err != nil {
		t.Fatal(err)
	}
	if err := queue.EndEnvironment(ctx, environmentUID); err != nil {
		t.Fatal(err)
	}
	destination := EnvironmentSnapshot{Name: "host", UID: uuid.NewString()}
	peer := &handoffPeer{inspect: &harnesshostpb.InspectHandoffRequest{
		SessionId: id, ExecutionIdentity: testExecutionIdentity(), DestinationEnvironmentUid: destination.UID,
		Previous: &harnesshostpb.DeliveryGuard{EnvironmentUid: environmentUID, PlacementGeneration: 1, Continuation: pin},
	}, seal: &sessionpb.Sealed{Cursor: 17, IncarnationUid: proto.String(uuid.NewString())}}
	ca := transporttesting.NewCA(t)
	tls, err := ca.Issue(t, peertls.RuntimeProxyURI).WorkloadServerTLSConfigWithServices(peertls.RuntimeProxyURI, true)
	if err != nil {
		t.Fatal(err)
	}
	server := grpc.NewServer(grpc.Creds(credentials.NewTLS(tls)))
	harnesshostpb.RegisterHarnessHostServer(server, peer)
	service := &Service{
		Store: queue, DispatcherServices: sets.New(peertls.AppURI), Environments: &authorityInventory{snapshot: destination, identity: testExecutionIdentity()}, History: peer,
		Host: &HarnessHostClient{GatewayTarget: grpcserver.Serve(t, server), GatewayTLS: ca.IssueClientTLS(t, peertls.SessionsURI, peertls.RuntimeProxyURI), Timeout: 5 * time.Second},
	}
	req := &dispatcherpb.AttachSessionRequest{SessionId: id, ExpectedGeneration: 1, EnvironmentUid: destination.UID}
	if _, err := service.AttachSession(ctx, req); status.Code(err) != codes.Unavailable {
		t.Fatalf("first restore: %v", err)
	}
	redirect := proto.CloneOf(req)
	redirect.EnvironmentUid = uuid.NewString()
	if _, err := service.AttachSession(ctx, redirect); status.Code(err) != codes.FailedPrecondition {
		t.Fatalf("redirected pending transfer: %v", err)
	}
	var attached *dispatcherpb.Session
	for range 2 {
		result, err := service.AttachSession(ctx, req)
		if err != nil || result.GetSession().GetPlacementGeneration() != 2 || result.GetSession().GetPlacement().GetEnvironmentHosted().GetEnvironmentUid() != destination.UID {
			t.Fatalf("retry: %v, %v", result, err)
		}
		attached = result.GetSession()
	}
	if peer.inspections.Load() != 1 || peer.transfers.Load() != 1 || peer.restores.Load() != 2 {
		t.Fatal("retry replayed completed handoff steps")
	}
	return attached
}
