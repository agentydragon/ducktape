package actions

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/action_service/api/action_servicepb"
	"github.com/agentydragon/ducktape/agentplane/action_service/client/directtools"
	dispatcherpb "github.com/agentydragon/ducktape/agentplane/controlplane/session_dispatcher/api/session_dispatcherpb"
	"github.com/agentydragon/ducktape/agentplane/grpc/rpctool"
	"github.com/agentydragon/ducktape/agentplane/identity/auth"
	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	"github.com/agentydragon/ducktape/agentplane/net/peertls/peertlsconfig"
	peertlstesting "github.com/agentydragon/ducktape/agentplane/net/peertls/testing"
	delegationpb "github.com/agentydragon/ducktape/agentplane/proto/delegation"
	identitypb "github.com/agentydragon/ducktape/agentplane/proto/identity"
	"github.com/agentydragon/ducktape/agentplane/testing/channeltest"
	"github.com/agentydragon/ducktape/agentplane/testing/eventually"
	"github.com/agentydragon/ducktape/agentplane/testing/grpcserver"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/emptypb"
	"google.golang.org/protobuf/types/known/structpb"
)

const testSessionID = "018f4e32-6632-7e7f-83dd-7f90ccf84f68"

type callRecord struct {
	peer     string
	envelope *delegationpb.Delegation
}

type actionsService struct {
	action_servicepb.UnimplementedActionServiceServer

	mu             sync.Mutex
	records        []callRecord
	submissions    int
	submitted      *action_servicepb.SubmitActionRequestRequest
	streams        chan chan *action_servicepb.WatchActionGroupsResponse
	profileStreams chan chan *action_servicepb.WatchExecutionProfilesResponse
	queryKeys      []string
	watchCalls     int
	watch          func(int, grpc.ServerStreamingServer[action_servicepb.WatchActionRequestResponse]) error
	watchRetry     bool
	watchDeadline  chan bool
	releaseWatch   chan struct{}
	recoverWait    <-chan struct{}
	recoverEntered chan struct{}
	// streamReleased, when set, keeps the watch open after the terminal receipt and is closed once the client releases it.
	streamReleased chan struct{}
}

func (s *actionsService) record(ctx context.Context) error {
	peerIdentity, err := peertls.PeerIdentity(ctx)
	if err != nil {
		return err
	}
	md, _ := metadata.FromIncomingContext(ctx)
	values := md.Get(auth.DelegationMetadataKey)
	if len(values) != 1 {
		return status.Errorf(codes.Unauthenticated, "got %d delegation envelopes", len(values))
	}
	envelope := new(delegationpb.Delegation)
	if err := proto.Unmarshal([]byte(values[0]), envelope); err != nil {
		return status.Error(codes.Unauthenticated, "invalid delegation envelope")
	}
	if len(md.Get("authorization")) != 0 {
		return status.Error(codes.Unauthenticated, "unexpected authorization metadata")
	}
	s.mu.Lock()
	s.records = append(s.records, callRecord{peer: peerIdentity, envelope: envelope})
	s.mu.Unlock()
	return nil
}

func (s *actionsService) WatchActionGroups(request *action_servicepb.WatchActionGroupsRequest, stream grpc.ServerStreamingServer[action_servicepb.WatchActionGroupsResponse]) error {
	if len(request.GetFieldMask().GetPaths()) == 0 || len(request.ExecutorKinds) != 0 {
		return status.Error(codes.InvalidArgument, "expected masked watch of all groups")
	}
	return serveCatalogFrames(stream, s.streams)
}

func (s *actionsService) WatchExecutionProfiles(_ *action_servicepb.WatchExecutionProfilesRequest, stream grpc.ServerStreamingServer[action_servicepb.WatchExecutionProfilesResponse]) error {
	return serveCatalogFrames(stream, s.profileStreams)
}

func serveCatalogFrames[T any](stream grpc.ServerStreamingServer[T], streams chan chan *T) error {
	ctx := stream.Context()
	md, _ := metadata.FromIncomingContext(ctx)
	if len(md.Get(auth.DelegationMetadataKey))+len(md.Get("authorization")) != 0 {
		return status.Error(codes.Unauthenticated, "unexpected Session metadata")
	}
	frames := make(chan *T)
	select {
	case streams <- frames:
	case <-ctx.Done():
		return ctx.Err()
	}
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case frame, ok := <-frames:
			if !ok {
				return status.Error(codes.Unavailable, "roll")
			}
			if err := stream.Send(frame); err != nil {
				return err
			}
		}
	}
}

func (s *actionsService) SubmitActionRequest(ctx context.Context, request *action_servicepb.SubmitActionRequestRequest) (*action_servicepb.SubmitActionRequestResponse, error) {
	if err := s.record(ctx); err != nil {
		return nil, err
	}
	s.mu.Lock()
	s.submissions++
	s.submitted = proto.CloneOf(request)
	s.mu.Unlock()
	return &action_servicepb.SubmitActionRequestResponse{ActionRequest: &action_servicepb.ActionRequest{
		Id: "018f4e32-6632-7e7f-83dd-7f90ccf84f69", IdempotencyKey: request.GetIdempotencyKey(),
		Arguments: proto.CloneOf(request.GetArguments()), State: action_servicepb.ActionState_ACTION_STATE_DECISION_PENDING,
	}}, nil
}

func (s *actionsService) QueryActionRequests(ctx context.Context, request *action_servicepb.QueryActionRequestsRequest) (*action_servicepb.QueryActionRequestsResponse, error) {
	if err := s.record(ctx); err != nil {
		return nil, err
	}
	if s.recoverEntered != nil {
		select {
		case s.recoverEntered <- struct{}{}:
		default:
		}
	}
	if s.recoverWait != nil {
		select {
		case <-s.recoverWait:
		case <-ctx.Done():
			return nil, status.FromContextError(ctx.Err()).Err()
		}
	}
	key := request.GetIdempotencyKey()
	s.mu.Lock()
	s.queryKeys = append(s.queryKeys, key)
	s.mu.Unlock()
	return &action_servicepb.QueryActionRequestsResponse{ActionRequests: []*action_servicepb.ActionRequest{{
		Id: "018f4e32-6632-7e7f-83dd-7f90ccf84f69", IdempotencyKey: key,
		State: action_servicepb.ActionState_ACTION_STATE_DECISION_PENDING,
	}}}, nil
}

func (s *actionsService) WatchActionRequest(request *action_servicepb.WatchActionRequestRequest, stream grpc.ServerStreamingServer[action_servicepb.WatchActionRequestResponse]) error {
	if err := s.record(stream.Context()); err != nil {
		return err
	}
	if request.GetUntil() != action_servicepb.WatchUntil_WATCH_UNTIL_TERMINAL {
		return status.Error(codes.InvalidArgument, "watch must request terminal state")
	}
	s.mu.Lock()
	s.watchCalls++
	call := s.watchCalls
	s.mu.Unlock()
	if s.watch != nil {
		return s.watch(call, stream)
	}
	pending := &action_servicepb.ActionRequest{Id: request.GetRequestId(), State: action_servicepb.ActionState_ACTION_STATE_RUNNING}
	if err := stream.Send(&action_servicepb.WatchActionRequestResponse{ActionRequest: pending}); err != nil {
		return err
	}
	if s.watchRetry && call == 1 {
		return status.Error(codes.Unavailable, "transient watch interruption")
	}
	if s.watchDeadline != nil {
		_, hasDeadline := stream.Context().Deadline()
		select {
		case s.watchDeadline <- hasDeadline:
		default:
		}
	}
	if s.releaseWatch != nil {
		select {
		case <-s.releaseWatch:
		case <-stream.Context().Done():
			return stream.Context().Err()
		}
	}
	// An older Sampler can receive a state added by a newer Action Service.
	future := proto.CloneOf(pending)
	future.State = action_servicepb.ActionState(99)
	if err := stream.Send(&action_servicepb.WatchActionRequestResponse{ActionRequest: future}); err != nil {
		return err
	}
	terminal := proto.CloneOf(pending)
	terminal.State = action_servicepb.ActionState_ACTION_STATE_SUCCEEDED
	if err := stream.Send(&action_servicepb.WatchActionRequestResponse{ActionRequest: terminal}); err != nil {
		return err
	}
	if s.streamReleased != nil {
		<-stream.Context().Done()
		close(s.streamReleased)
	}
	return nil
}

func TestSessionBindsClonedIdentityAndRecoversWithoutResubmitting(t *testing.T) {
	service := &actionsService{}
	client := newTestClient(t, service, time.Second)
	defer client.Close()

	identity := &identitypb.Identity{Name: "sampler-user", Uid: "identity-incarnation-1"}
	session, err := client.Bind(testSessionID, identity)
	if err != nil {
		t.Fatal(err)
	}
	identity.Name = "mutated-after-bind"

	spoofed, err := structpb.NewStruct(map[string]any{
		"identity":   map[string]any{"name": "argument-cannot-rebind"},
		"session_id": "018f4e32-6632-7e7f-83dd-7f90ccf84f70",
	})
	if err != nil {
		t.Fatal(err)
	}
	submission := &action_servicepb.SubmitActionRequestRequest{
		IdempotencyKey: "fixed-key", Action: &action_servicepb.ActionIdentity{Group: "test-group", Name: "run"},
		Arguments: spoofed, Title: "run test action", ExecutionProfileId: proto.String("caller-profile"),
	}
	if _, err := session.Submit(metadata.AppendToOutgoingContext(context.Background(), "authorization", "Bearer forbidden"), submission); !errors.Is(err, ErrDelegationContext) {
		t.Fatalf("Submit accepted caller authorization metadata: %v", err)
	}
	if _, err := session.Recover(metadata.AppendToOutgoingContext(context.Background(), auth.DelegationMetadataKey, "forged"), "key"); !errors.Is(err, ErrDelegationContext) {
		t.Fatalf("Recover accepted caller delegation metadata: %v", err)
	}

	receipt, err := session.Submit(context.Background(), submission)
	if err != nil {
		t.Fatal(err)
	}
	if receipt.GetIdempotencyKey() != "fixed-key" || !proto.Equal(receipt.GetArguments(), spoofed) {
		t.Fatalf("Submit receipt = %v", receipt)
	}
	recovered, err := session.Recover(context.Background(), "fixed-key")
	if err != nil || recovered.GetIdempotencyKey() != "fixed-key" {
		t.Fatalf("Recover() = %v, %v", recovered, err)
	}

	service.mu.Lock()
	defer service.mu.Unlock()
	if service.submissions != 1 {
		t.Errorf("SubmitActionRequest calls = %d, want one", service.submissions)
	}
	if service.submitted == nil || service.submitted.GetExecutionProfileId() != "caller-profile" ||
		!proto.Equal(service.submitted.GetArguments(), spoofed) || service.submitted.GetAction().GetGroup() != "test-group" ||
		service.submitted.GetAction().GetName() != "run" {
		t.Errorf("profiled submission was not preserved with its arguments: %v", service.submitted)
	}
	if len(service.queryKeys) != 1 || service.queryKeys[0] != "fixed-key" {
		t.Errorf("recovery lookup keys = %v, want exactly fixed-key", service.queryKeys)
	}
	if len(service.records) != 2 {
		t.Fatalf("authenticated Action RPC count = %d, want Submit and Recover", len(service.records))
	}
	for i, record := range service.records {
		if record.peer != peertls.CentralSamplerURI {
			t.Errorf("RPC %d peer SVID = %q, want CentralSampler", i, record.peer)
		}
		delegation := record.envelope
		if got := delegation.GetIdentity().GetName(); got != "" {
			t.Errorf("RPC %d delegated Identity name = %q", i, got)
		}
		if got := delegation.GetIdentity().GetUid(); got != "identity-incarnation-1" {
			t.Errorf("RPC %d delegated Identity UID = %q", i, got)
		}
		if got := delegation.GetSession().GetSessionId(); got != testSessionID {
			t.Errorf("RPC %d delegated Session = %q", i, got)
		}
	}
}

func TestAwaitRetriesWatchAndDoesNotApplyUnaryTimeout(t *testing.T) {
	service := &actionsService{
		watchRetry:    true,
		watchDeadline: make(chan bool, 1),
		releaseWatch:  make(chan struct{}),
	}
	client := newTestClient(t, service, time.Second)
	client.awaitRetryDelay = time.Millisecond
	defer client.Close()
	session, err := client.Bind(testSessionID, &identitypb.Identity{Name: "sampler-user", Uid: "identity-incarnation-1"})
	if err != nil {
		t.Fatal(err)
	}

	type awaitResult struct {
		request *action_servicepb.ActionRequest
		err     error
	}
	awaited := make(chan awaitResult, 1)
	go func() {
		request, err := session.Await(context.Background(), "018f4e32-6632-7e7f-83dd-7f90ccf84f69")
		awaited <- awaitResult{request: request, err: err}
	}()
	if channeltest.ReceiveWithin(t, 3*time.Second, service.watchDeadline, "watch reconnect after transient failure") {
		t.Fatal("reconnected watch has a deadline despite the unbounded caller context")
	}
	// Keep the watch open until a Recover call completes on the same connection.
	if _, err := session.Recover(context.Background(), "key"); err != nil {
		t.Fatalf("Recover during a pending watch: %v", err)
	}
	close(service.releaseWatch)
	select {
	case result := <-awaited:
		if result.err != nil || result.request.GetState() != action_servicepb.ActionState_ACTION_STATE_SUCCEEDED {
			t.Fatalf("Await() = %v, %v", result.request, result.err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("Await did not return after the terminal receipt")
	}
	service.mu.Lock()
	watchCalls := service.watchCalls
	service.mu.Unlock()
	if watchCalls != 2 {
		t.Fatalf("WatchActionRequest calls = %d, want transient attempt plus reconnect", watchCalls)
	}
}

func TestAwaitKeepsReceiptsAcrossDisconnects(t *testing.T) {
	const id = "018f4e32-6632-7e7f-83dd-7f90ccf84f69"
	running := &action_servicepb.ActionRequest{Id: id, State: action_servicepb.ActionState_ACTION_STATE_RUNNING}
	denied := &action_servicepb.ActionRequest{Id: id, State: action_servicepb.ActionState_ACTION_STATE_DENIED}
	for _, tc := range []struct {
		name string
		drop codes.Code
		end  codes.Code
		want *action_servicepb.ActionRequest
	}{
		{"EOF then denied receipt", codes.OK, codes.OK, denied},
		{"server deadline then denied receipt", codes.DeadlineExceeded, codes.OK, denied},
		{"disconnect then permission revoked", codes.Unavailable, codes.PermissionDenied, running},
	} {
		t.Run(tc.name, func(t *testing.T) {
			service := &actionsService{watch: func(call int, stream grpc.ServerStreamingServer[action_servicepb.WatchActionRequestResponse]) error {
				switch call {
				case 1:
					if err := stream.Send(&action_servicepb.WatchActionRequestResponse{ActionRequest: running}); err != nil {
						return err
					}
					return status.Error(tc.drop, "first watch ended")
				case 2:
					if tc.end != codes.OK {
						return status.Error(tc.end, "access revoked")
					}
					return stream.Send(&action_servicepb.WatchActionRequestResponse{ActionRequest: denied})
				default:
					return status.Error(codes.Internal, "unexpected third watch")
				}
			}}
			client := newTestClient(t, service, time.Second)
			client.awaitRetryDelay = time.Millisecond
			defer client.Close()
			session, err := client.Bind(testSessionID, &identitypb.Identity{Uid: "test-identity"})
			if err != nil {
				t.Fatal(err)
			}
			ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
			defer cancel()
			got, err := session.Await(ctx, id)
			if status.Code(err) != tc.end || !proto.Equal(got, tc.want) {
				t.Fatalf("Await = %v, %v; want %v, %v", got, err, tc.want, tc.end)
			}
		})
	}
}

func TestAwaitRejectsMalformedWatchFrames(t *testing.T) {
	const id = "018f4e32-6632-7e7f-83dd-7f90ccf84f69"
	running := &action_servicepb.ActionRequest{Id: id, State: action_servicepb.ActionState_ACTION_STATE_RUNNING}
	other := &action_servicepb.ActionRequest{Id: "018f4e32-6632-7e7f-83dd-7f90ccf84f70", State: action_servicepb.ActionState_ACTION_STATE_SUCCEEDED}
	for _, tc := range []struct {
		name            string
		verified, frame *action_servicepb.ActionRequest
	}{
		{"empty", running, nil},
		{"different request", running, other},
		{"different request first", nil, other},
	} {
		t.Run(tc.name, func(t *testing.T) {
			service := &actionsService{watch: func(call int, stream grpc.ServerStreamingServer[action_servicepb.WatchActionRequestResponse]) error {
				if call != 1 {
					return status.Error(codes.Internal, "unexpected retry")
				}
				if tc.verified != nil {
					if err := stream.Send(&action_servicepb.WatchActionRequestResponse{ActionRequest: tc.verified}); err != nil {
						return err
					}
				}
				return stream.Send(&action_servicepb.WatchActionRequestResponse{ActionRequest: tc.frame})
			}}
			client := newTestClient(t, service, time.Second)
			defer client.Close()
			session, err := client.Bind(testSessionID, &identitypb.Identity{Uid: "test-identity"})
			if err != nil {
				t.Fatal(err)
			}
			got, err := session.Await(t.Context(), id)
			if err == nil || status.Code(err) != codes.Unknown || !proto.Equal(got, tc.verified) {
				t.Fatalf("Await = %v, %v; want %v and a receipt error", got, err, tc.verified)
			}
		})
	}
}

func TestAwaitReleasesWatchStreamAfterTerminalReceipt(t *testing.T) {
	service := &actionsService{streamReleased: make(chan struct{})}
	client := newTestClient(t, service, 150*time.Millisecond)
	defer client.Close()
	session, err := client.Bind(testSessionID, &identitypb.Identity{Name: "sampler-user", Uid: "identity-incarnation-1"})
	if err != nil {
		t.Fatal(err)
	}
	// The caller context outlives Await, as a delegate call's context does.
	request, err := session.Await(t.Context(), "018f4e32-6632-7e7f-83dd-7f90ccf84f69")
	if err != nil || request.GetState() != action_servicepb.ActionState_ACTION_STATE_SUCCEEDED {
		t.Fatalf("Await() = %v, %v", request, err)
	}
	channeltest.ClosedWithin(t, 3*time.Second, service.streamReleased, "watch release after Await")
}

func TestUnaryRPCUsesConfiguredTimeout(t *testing.T) {
	entered := make(chan struct{}, 1)
	release := make(chan struct{})
	service := &actionsService{recoverWait: release, recoverEntered: entered}
	client := newTestClient(t, service, 100*time.Millisecond)
	defer client.Close()
	session, err := client.Bind(testSessionID, &identitypb.Identity{Name: "sampler-user", Uid: "identity-incarnation-1"})
	if err != nil {
		t.Fatal(err)
	}
	_, err = session.Recover(context.Background(), "key")
	if status.Code(err) != codes.DeadlineExceeded {
		t.Fatalf("Recover error = %v, want DeadlineExceeded", err)
	}
	channeltest.ReceiveWithin(t, time.Second, entered, "Recover RPC")
	close(release)
}

func TestDispatcherStartupGateRequiresOneServicePeer(t *testing.T) {
	dispatcher := dispatcherpb.SessionDispatcherService_ServiceDesc.ServiceName
	renamed := &peertlsconfig.ToolPeer{Service: proto.String(dispatcher), Group: proto.String("fixture-inbox")}
	unrelated := &peertlsconfig.ToolPeer{Service: proto.String("fixture.Unrelated"), Group: proto.String("sessions")}
	if group, err := dispatcherToolGroup([]*peertlsconfig.ToolPeer{unrelated, renamed}); err != nil || group != "fixture-inbox" {
		t.Fatalf("dispatcher group = %q, %v; want renamed group", group, err)
	}
	client := &Client{}
	for _, tc := range []struct {
		name  string
		peers []*peertlsconfig.ToolPeer
	}{
		{"missing", []*peertlsconfig.ToolPeer{unrelated}},
		{"duplicate", []*peertlsconfig.ToolPeer{renamed, {Service: proto.String(dispatcher), Group: proto.String("fixture-other")}}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if err := client.WaitForDispatcherTools(t.Context(), tc.peers); err == nil {
				t.Fatal("startup gate accepted an invalid set of Dispatcher peers")
			}
		})
	}
}

func TestDialRequiresCentralSamplerSVIDAndMutualTLS(t *testing.T) {
	ca := peertlstesting.NewCA(t)
	other := ca.Issue(t, peertls.ActionsURI)
	if _, err := Dial(context.Background(), "127.0.0.1:1", other, time.Second); err == nil {
		t.Fatal("Dial accepted a non-Central-Sampler SVID")
	}
}

func newTestClient(t *testing.T, service *actionsService, rpcTimeout time.Duration) *Client {
	t.Helper()
	ca := peertlstesting.NewCA(t)
	serverTLS := ca.Issue(t, peertls.ActionsURI)
	serverCredentials, err := (peertls.Security{Mode: peertls.MutualTLS, TLS: &serverTLS}).ServerCredentials(peertls.CentralSamplerURI)
	if err != nil {
		t.Fatal(err)
	}
	server := grpc.NewServer(grpc.Creds(serverCredentials))
	action_servicepb.RegisterActionServiceServer(server, service)
	target := grpcserver.Serve(t, server)
	clientTLS := ca.Issue(t, peertls.CentralSamplerURI)
	client, err := Dial(context.Background(), target, clientTLS, rpcTimeout)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = client.Close() })
	return client
}

func nextStream[T any](t *testing.T, streams chan chan *T) chan *T {
	t.Helper()
	select {
	case stream := <-streams:
		return stream
	case <-time.After(5 * time.Second):
		t.Fatal("no catalog stream")
	}
	return nil
}

func publish[T any](t *testing.T, stream chan *T, frame *T) {
	t.Helper()
	select {
	case stream <- frame:
	case <-time.After(5 * time.Second):
		t.Fatal("watch stopped reading")
	}
}

func TestReplicaCatalogSurvivesReconnectAndReplacesWithdrawnTools(t *testing.T) {
	service := &actionsService{streams: make(chan chan *action_servicepb.WatchActionGroupsResponse), profileStreams: make(chan chan *action_servicepb.WatchExecutionProfilesResponse)}
	client := newTestClient(t, service, 5*time.Second)
	defer client.Close()
	bind := func(id, name string) *Session {
		t.Helper()
		session, err := client.Bind(id, &identitypb.Identity{Name: name, Uid: name + "-uid"})
		if err != nil {
			t.Fatal(err)
		}
		return session
	}
	first := bind(testSessionID, "one")
	second := bind("018f4e32-6632-7e7f-83dd-7f90ccf84f70", "two")
	wait := func(check func(Catalog) bool) {
		t.Helper()
		eventually.Within(t, 3*time.Second, func() (bool, string) {
			a, b := first.Catalog(), second.Catalog()
			if check(a) && check(b) {
				return true, ""
			}
			return false, fmt.Sprintf("Sessions did not observe expected catalog: first=%+v second=%+v", a, b)
		})
	}
	stream := nextStream(t, service.streams)
	profiles := nextStream(t, service.profileStreams)
	if first.Catalog().Groups != nil {
		t.Fatal("unexpected cold snapshot")
	}
	action := &action_servicepb.Action{Name: "tool", AllowedProfileIds: []string{"caller"}}
	opening := &action_servicepb.WatchActionGroupsResponse{Frame: &action_servicepb.WatchActionGroupsResponse_Upsert{
		Upsert: &action_servicepb.ActionGroup{Key: "builtin", Actions: []*action_servicepb.Action{action}},
	}}
	complete := &action_servicepb.WatchActionGroupsResponse{Frame: &action_servicepb.WatchActionGroupsResponse_CaughtUp{CaughtUp: &emptypb.Empty{}}}
	publish(t, stream, opening)
	publish(t, stream, complete)
	wait(func(c Catalog) bool {
		return c.Groups["builtin"] != nil && !c.Ready(action) && c.Ready(&action_servicepb.Action{})
	})
	publish(t, profiles, &action_servicepb.WatchExecutionProfilesResponse{Frame: &action_servicepb.WatchExecutionProfilesResponse_Snapshot{Snapshot: &action_servicepb.ListExecutionProfilesResponse{ExecutionProfiles: []*action_servicepb.ExecutionProfile{{Id: "caller"}}}}})
	wait(func(c Catalog) bool { return c.Ready(action) })
	publish(t, stream, &action_servicepb.WatchActionGroupsResponse{Frame: &action_servicepb.WatchActionGroupsResponse_Upsert{Upsert: &action_servicepb.ActionGroup{Key: "builtin"}}})
	wait(func(c Catalog) bool { return c.Groups["builtin"] != nil && len(c.Groups["builtin"].Actions) == 0 })
	close(stream)
	stream = nextStream(t, service.streams)
	publish(t, stream, opening)
	close(stream)
	stream = nextStream(t, service.streams)
	if group := second.Catalog().Groups["builtin"]; group == nil || len(group.Actions) != 0 {
		t.Fatal("incomplete opening replaced last complete catalog")
	}
	close(profiles)
	profiles = nextStream(t, service.profileStreams)
	if !first.Catalog().Ready(action) {
		t.Fatal("profile lost during reconnect")
	}
	publish(t, profiles, &action_servicepb.WatchExecutionProfilesResponse{Frame: &action_servicepb.WatchExecutionProfilesResponse_Snapshot{Snapshot: &action_servicepb.ListExecutionProfilesResponse{}}})
	wait(func(c Catalog) bool { return !c.Ready(action) })
	// A new stream's opening replaces the catalog at caught_up.
	publish(t, stream, &action_servicepb.WatchActionGroupsResponse{Frame: &action_servicepb.WatchActionGroupsResponse_Upsert{Upsert: &action_servicepb.ActionGroup{Key: "replacement"}}})
	publish(t, stream, complete)
	wait(func(c Catalog) bool { return len(c.Groups) == 1 && c.Groups["replacement"] != nil })
}

func TestReadCatalogBeforeAndAfterActionWatch(t *testing.T) {
	const path = "/test.Inventory/Read"
	read := &directtools.Binding{
		Tool:   &rpctool.Tool{Method: &rpctool.Method{Name: "Read", Path: path, Read: true}, Group: "inventory"},
		Action: &action_servicepb.Action{Group: "inventory", Name: "Read", RpcMethod: path},
	}
	bindings := []*directtools.Binding{read}
	cold := Catalog{}.withDirectTools(bindings)
	if cold.DirectTool("inventory", "Read") != read || !cold.Ready(read.Action) || len(cold.Groups["inventory"].Actions) != 1 {
		t.Fatal("caller read unavailable before Actions watch")
	}
	remote := proto.CloneOf(read.Action)
	remote.AllowedProfileIds = []string{"named", "retired"}
	watched := Catalog{Groups: map[string]*action_servicepb.ActionGroup{"inventory": {Key: "inventory", ExecutorKind: action_servicepb.ExecutorKind_EXECUTOR_KIND_GRPC, Actions: []*action_servicepb.Action{remote}}}, Profiles: map[string]*action_servicepb.ExecutionProfile{
		"named":   {Id: "named", Mode: action_servicepb.ExecutionProfileMode_EXECUTION_PROFILE_MODE_CALLER_IDENTITY, AllowNamedIdentity: true},
		"retired": {Id: "retired", Mode: action_servicepb.ExecutionProfileMode_EXECUTION_PROFILE_MODE_ACTION_SERVICE},
	}}
	joined := watched.withDirectTools(bindings)
	if got := joined.Groups["inventory"].Actions; len(got) != 1 || !slices.Equal(got[0].GetAllowedProfileIds(), []string{"named"}) || len(remote.AllowedProfileIds) != 2 || joined.DirectTool("inventory", "Read") != read {
		t.Fatalf("lost profile or duplicated tool on reconnect: %v", got)
	}
	remote.RpcMethod = "/test.Replacement/Read"
	if watched.withDirectTools(bindings).DirectTool("inventory", "Read") != nil {
		t.Fatal("routed a conflicting method")
	}
}
