package session

import (
	"context"
	"encoding/json"
	"fmt"
	"reflect"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	runtimetesting "github.com/agentydragon/ducktape/agentplane/sampler/internal/residentruntime/testing"
	"github.com/agentydragon/ducktape/agentplane/testing/channeltest"

	pb "github.com/agentydragon/ducktape/agentplane/action_service/api/action_servicepb"
	"github.com/agentydragon/ducktape/agentplane/identity/auth"
	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	peertlstesting "github.com/agentydragon/ducktape/agentplane/net/peertls/testing"
	delegationpb "github.com/agentydragon/ducktape/agentplane/proto/delegation"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/actions"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/codemode"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/sessionstore"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/storetest"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/testsupport"
	"github.com/agentydragon/ducktape/agentplane/sampler/protocol"
	"github.com/agentydragon/ducktape/agentplane/testing/eventually"
	"github.com/agentydragon/ducktape/agentplane/testing/grpcserver"
	"github.com/google/uuid"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/emptypb"
	"google.golang.org/protobuf/types/known/structpb"
)

const actionFixtureRequestID = "018f4e32-6632-7e7f-83dd-7f90ccf84f69"

type codeModeActionService struct {
	pb.UnimplementedActionServiceServer

	mu                 sync.Mutex
	requests           map[string]*pb.ActionRequest
	submissions        []*pb.SubmitActionRequestRequest
	recoveryKeys       []string
	profiles           []*pb.ExecutionProfile
	profileMode        pb.ActionProfileMode
	reflected          bool
	allowedProfileIDs  []string
	catalogReady       chan struct{}
	duplicate          bool
	delegations        []*delegationpb.Delegation
	loseSubmitResponse bool
	recoveryErr        error
	terminalState      pb.ActionState
	watchStarted       chan struct{}
	releaseWatch       chan struct{}
}

func (s *codeModeActionService) recordPeer(ctx context.Context) error {
	identity, err := peertls.PeerIdentity(ctx)
	if err != nil {
		return err
	}
	if identity != peertls.CentralSamplerURI {
		return status.Errorf(codes.Unauthenticated, "unexpected peer SVID %q", identity)
	}
	md, _ := metadata.FromIncomingContext(ctx)
	if len(md.Get("authorization")) != 0 {
		return status.Error(codes.Unauthenticated, "unexpected authorization metadata")
	}
	values := md.Get(auth.DelegationMetadataKey)
	if len(values) != 1 {
		return status.Errorf(codes.Unauthenticated, "got %d delegation envelopes", len(values))
	}
	envelope := new(delegationpb.Delegation)
	if err := proto.Unmarshal([]byte(values[0]), envelope); err != nil {
		return status.Error(codes.Unauthenticated, "invalid delegation envelope")
	}
	s.mu.Lock()
	s.delegations = append(s.delegations, proto.CloneOf(envelope))
	s.mu.Unlock()
	return nil
}

func (s *codeModeActionService) WatchActionGroups(_ *pb.WatchActionGroupsRequest, stream grpc.ServerStreamingServer[pb.WatchActionGroupsResponse]) error {
	select {
	case <-s.catalogReady:
	case <-stream.Context().Done():
		return stream.Context().Err()
	}
	schema, err := structpb.NewStruct(map[string]any{
		"type":       "object",
		"properties": map[string]any{"value": map[string]any{"type": "string"}},
	})
	if err != nil {
		return err
	}
	group := &pb.ActionGroup{
		Key: "fixture", ExecutorKind: pb.ExecutorKind_EXECUTOR_KIND_POD, Available: true,
		Actions: []*pb.Action{{
			Group: "fixture", Name: "echo", Description: "Fixture Action", InputSchema: schema,
			ProfileMode: s.profileMode, AllowedProfileIds: append([]string(nil), s.allowedProfileIDs...),
		}},
	}
	if s.reflected {
		group.ExecutorKind = pb.ExecutorKind_EXECUTOR_KIND_GRPC
		group.Actions[0].RpcMethod = "/test.fixture.Service/Echo"
	}
	if s.duplicate {
		group.Actions = append(group.Actions, group.Actions[0])
	}
	if err := stream.Send(&pb.WatchActionGroupsResponse{Frame: &pb.WatchActionGroupsResponse_Upsert{Upsert: group}}); err != nil {
		return err
	}
	if err := stream.Send(&pb.WatchActionGroupsResponse{Frame: &pb.WatchActionGroupsResponse_CaughtUp{CaughtUp: &emptypb.Empty{}}}); err != nil {
		return err
	}
	<-stream.Context().Done()
	return stream.Context().Err()
}

func (s *codeModeActionService) WatchExecutionProfiles(_ *pb.WatchExecutionProfilesRequest, stream grpc.ServerStreamingServer[pb.WatchExecutionProfilesResponse]) error {
	select {
	case <-s.catalogReady:
	case <-stream.Context().Done():
		return stream.Context().Err()
	}
	if err := stream.Send(&pb.WatchExecutionProfilesResponse{Frame: &pb.WatchExecutionProfilesResponse_Snapshot{
		Snapshot: &pb.ListExecutionProfilesResponse{ExecutionProfiles: s.profiles},
	}}); err != nil {
		return err
	}
	<-stream.Context().Done()
	return stream.Context().Err()
}

func (s *codeModeActionService) SubmitActionRequest(ctx context.Context, request *pb.SubmitActionRequestRequest) (*pb.SubmitActionRequestResponse, error) {
	if err := s.recordPeer(ctx); err != nil {
		return nil, err
	}
	copyRequest := proto.CloneOf(request)
	receipt := &pb.ActionRequest{
		Id: actionFixtureRequestID, IdempotencyKey: request.GetIdempotencyKey(),
		Action:    proto.CloneOf(request.GetAction()),
		Arguments: proto.CloneOf(request.GetArguments()),
		Title:     request.GetTitle(), State: pb.ActionState_ACTION_STATE_DECISION_PENDING,
	}
	s.mu.Lock()
	s.submissions = append(s.submissions, copyRequest)
	if request.GetExecutionProfileId() != "" {
		for _, profile := range s.profiles {
			if profile.GetId() == request.GetExecutionProfileId() {
				receipt.ExecutionProfile = proto.CloneOf(profile)
				break
			}
		}
	}
	s.requests[receipt.GetIdempotencyKey()] = proto.CloneOf(receipt)
	loseResponse := s.loseSubmitResponse
	s.mu.Unlock()
	if loseResponse {
		return nil, status.Error(codes.Unavailable, "Submit response lost after admission")
	}
	return &pb.SubmitActionRequestResponse{ActionRequest: receipt}, nil
}

func (s *codeModeActionService) GetActionRequest(ctx context.Context, request *pb.GetActionRequestRequest) (*pb.GetActionRequestResponse, error) {
	if err := s.recordPeer(ctx); err != nil {
		return nil, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, receipt := range s.requests {
		if receipt.GetId() == request.GetRequestId() {
			return &pb.GetActionRequestResponse{ActionRequest: proto.CloneOf(receipt)}, nil
		}
	}
	return nil, status.Error(codes.NotFound, "unknown request")
}

func (s *codeModeActionService) QueryActionRequests(ctx context.Context, request *pb.QueryActionRequestsRequest) (*pb.QueryActionRequestsResponse, error) {
	if err := s.recordPeer(ctx); err != nil {
		return nil, err
	}
	key := request.GetIdempotencyKey()
	s.mu.Lock()
	defer s.mu.Unlock()
	s.recoveryKeys = append(s.recoveryKeys, key)
	if s.recoveryErr != nil {
		return nil, s.recoveryErr
	}
	receipt := proto.CloneOf(s.requests[key])
	if receipt == nil {
		return &pb.QueryActionRequestsResponse{}, nil
	}
	return &pb.QueryActionRequestsResponse{ActionRequests: []*pb.ActionRequest{receipt}}, nil
}

func (s *codeModeActionService) WatchActionRequest(request *pb.WatchActionRequestRequest, stream grpc.ServerStreamingServer[pb.WatchActionRequestResponse]) error {
	if err := s.recordPeer(stream.Context()); err != nil {
		return err
	}
	s.mu.Lock()
	var receipt *pb.ActionRequest
	for _, submitted := range s.requests {
		if submitted.GetId() == request.GetRequestId() {
			receipt = proto.CloneOf(submitted)
			break
		}
	}
	terminalState := s.terminalState
	watchStarted := s.watchStarted
	releaseWatch := s.releaseWatch
	s.mu.Unlock()
	if receipt == nil {
		return status.Error(codes.NotFound, "request not found")
	}
	if err := stream.Send(&pb.WatchActionRequestResponse{ActionRequest: receipt}); err != nil {
		return err
	}
	if watchStarted != nil {
		select {
		case watchStarted <- struct{}{}:
		default:
		}
	}
	if releaseWatch != nil {
		select {
		case <-releaseWatch:
		case <-stream.Context().Done():
			return stream.Context().Err()
		}
	}
	receipt.State = terminalState
	switch terminalState {
	case pb.ActionState_ACTION_STATE_SUCCEEDED:
		result, err := structpb.NewStruct(map[string]any{"answer": "fixture result"})
		if err != nil {
			return err
		}
		receipt.Execution = &pb.Execution{
			Id: uuid.NewString(), State: pb.ExecutionState_EXECUTION_STATE_SUCCEEDED,
			Result: structpb.NewStructValue(result),
		}
	case pb.ActionState_ACTION_STATE_FAILED:
		receipt.Execution = &pb.Execution{
			Id: uuid.NewString(), State: pb.ExecutionState_EXECUTION_STATE_FAILED,
			Error: &pb.ExecutionError{Kind: pb.ExecutionErrorKind_EXECUTION_ERROR_KIND_INTERNAL, Message: "fixture failure"},
		}
	default:
		return fmt.Errorf("unsupported fixture terminal Action state %s", terminalState)
	}
	return stream.Send(&pb.WatchActionRequestResponse{ActionRequest: receipt})
}

func newCodeModeActionService(t *testing.T, terminal pb.ActionState, loseSubmitResponse bool, waitForWatch bool) (*codeModeActionService, *actions.Client) {
	t.Helper()
	service := &codeModeActionService{
		catalogReady: make(chan struct{}), requests: make(map[string]*pb.ActionRequest), loseSubmitResponse: loseSubmitResponse,
		terminalState: terminal, profileMode: pb.ActionProfileMode_ACTION_PROFILE_MODE_UNSPECIFIED,
	}
	if waitForWatch {
		service.watchStarted = make(chan struct{}, 1)
		service.releaseWatch = make(chan struct{})
	}
	ca := peertlstesting.NewCA(t)
	serverTLS := ca.Issue(t, peertls.ActionsURI)
	serverCredentials, err := (peertls.Security{Mode: peertls.MutualTLS, TLS: &serverTLS}).ServerCredentials(peertls.CentralSamplerURI)
	if err != nil {
		t.Fatal(err)
	}
	server := grpc.NewServer(grpc.Creds(serverCredentials))
	pb.RegisterActionServiceServer(server, service)
	target := grpcserver.Serve(t, server)
	clientTLS := ca.Issue(t, peertls.CentralSamplerURI)
	client, err := actions.Dial(t.Context(), target, clientTLS, 2*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = client.Close() })
	return service, client
}

func (s *codeModeActionService) publish(t *testing.T, code *CodeMode) {
	t.Helper()
	close(s.catalogReady)
	eventually.Within(t, 5*time.Second, func() (bool, string) {
		catalog := code.actions.Catalog()
		return catalog.Groups != nil && catalog.Profiles != nil, "catalog snapshot did not arrive"
	})
}

type actionTurn struct {
	store   *sessionstore.Store
	owner   sessionstore.Owner
	session *sessionstore.Session
	code    *CodeMode
	peer    *runtimetesting.CodeModePeer
}

func (s *codeModeActionService) openTurn(t *testing.T, client *actions.Client, commandID string) actionTurn {
	t.Helper()
	store, owner := storetest.ClaimedExecutorStore(t, integrationDatabase)
	session, err := store.GetSessionForConversation(t.Context(), owner)
	if err != nil {
		t.Fatal(err)
	}
	startTurnForStore(t, store, session, owner, commandID)
	manager, peers := newFakeCodeModeManager(t)
	manager.store, manager.actions = store, client
	code, err := manager.OpenSession(t.Context(), session.ConversationID, owner, nil)
	if err != nil {
		t.Fatal(err)
	}
	if code.invokeTool != nil {
		t.Fatal("Action-capable Code Mode unexpectedly has an attached environment executor")
	}
	s.publish(t, code)
	return actionTurn{store: store, owner: owner, session: session, code: code, peer: peers()[0]}
}

func TestCodeModeActionsRunWithoutExecutorAndPersistTerminalReceipts(t *testing.T) {
	for _, terminal := range []pb.ActionState{
		pb.ActionState_ACTION_STATE_SUCCEEDED,
		pb.ActionState_ACTION_STATE_FAILED,
	} {
		t.Run(terminal.String(), func(t *testing.T) {
			service, client := newCodeModeActionService(t, terminal, false, false)
			turn := service.openTurn(t, client, "action-turn")
			if err := turn.peer.Send(actionDelegateFrame(1, turn.code.ID())); err != nil {
				t.Fatal(err)
			}
			assertActionDelegateOutcome(t, turn.peer, 1, terminal)
			assertActionReceiptEvents(t, turn.store, turn.session.ID, terminal)
			storetest.AssertNoUnresolvedNestedIntents(t, turn.store, turn.owner)
			assertActionAttribution(t, service, turn.session)

			service.mu.Lock()
			submissions := len(service.submissions)
			peerCount := len(service.delegations)
			service.mu.Unlock()
			if submissions != 1 {
				t.Fatalf("Action submissions=%d, want one", submissions)
			}
			if peerCount < 2 {
				t.Fatalf("authenticated Action RPCs=%d, want Submit and Watch", peerCount)
			}
			service.mu.Lock()
			lastSubmission := proto.CloneOf(service.submissions[0])
			service.mu.Unlock()
			if lastSubmission.ExecutionProfileId != nil || lastSubmission.GetArguments().GetFields()["value"].GetStringValue() != "fixture input" {
				t.Fatalf("legacy Action input changed during discovery/submission: %v", lastSubmission)
			}
		})
	}
}

func TestActionSubmissionPreservesUnprofiledInputAndStrictlyParsesProfileEnvelope(t *testing.T) {
	arguments := json.RawMessage(`{"value":"preserved"}`)
	unprofiled, selected, _, err := actionSubmission(&pb.Action{}, arguments)
	if err != nil || selected != nil || unprofiled.AsMap()["value"] != "preserved" {
		t.Fatalf("unprofiled submission = %v, profile=%v, err=%v", unprofiled, selected, err)
	}

	implicit, selected, _, err := actionSubmission(&pb.Action{AllowedProfileIds: []string{"caller"}}, json.RawMessage(`{"arguments":{"value":"selected"}}`))
	if err != nil || selected != nil || implicit.AsMap()["value"] != "selected" {
		t.Fatalf("single-profile submission = %v, profile=%v, err=%v", implicit, selected, err)
	}
	multiple, selected, _, err := actionSubmission(&pb.Action{AllowedProfileIds: []string{"caller", "service"}}, json.RawMessage(`{"arguments":{}}`))
	if err != nil || selected != nil || len(multiple.AsMap()) != 0 {
		t.Fatalf("unselected profiled submission = %v, profile=%v, err=%v", multiple, selected, err)
	}

	chosen, profileID, _, err := actionSubmission(&pb.Action{AllowedProfileIds: []string{"caller", "service"}}, json.RawMessage(`{"arguments":{"value":"chosen"},"execution_profile_id":"unlisted"}`))
	if err != nil || profileID == nil || *profileID != "unlisted" || chosen.AsMap()["value"] != "chosen" {
		t.Fatalf("selected profiled submission = %v, profile=%v, err=%v", chosen, profileID, err)
	}
	for _, invalid := range []string{
		`{"arguments":{},"unexpected":true}`,
		`{"arguments":{},"execution_profile_id":null}`,
		`{"arguments":{}} {}`,
	} {
		if _, _, _, err := actionSubmission(&pb.Action{AllowedProfileIds: []string{"caller", "service"}}, json.RawMessage(invalid)); err == nil {
			t.Errorf("profiled submission accepted invalid envelope %s", invalid)
		}
	}
}

func TestDirectToolKeepsArgumentsEnvelopeBeforeProfilesArrive(t *testing.T) {
	action := &pb.Action{Group: "fixture", Name: "echo", RpcMethod: "/test.fixture.Service/Echo"}
	input := json.RawMessage(`{"arguments":{"value":"test payload"}}`)
	for _, profiles := range [][]string{nil, {"caller"}} {
		action.AllowedProfileIds = profiles
		definition, err := toolDefinition("fixture", action, nil, true)
		if err != nil {
			t.Fatal(err)
		}
		var schema protocol.JSONSchema
		if definition.Action == nil || !definition.Action.Direct || json.Unmarshal(definition.Action.InputSchema, &schema) != nil {
			t.Fatalf("missing direct invocation or schema in selected contract: %+v", definition.Action)
		}
		if !slices.Equal(schema.Required, []string{"arguments"}) {
			t.Fatalf("direct tool does not require the arguments envelope with profiles %v: %v", profiles, schema)
		}
		if _, advertised := schema.Properties["execution_profile_id"]; advertised != (len(profiles) != 0) {
			t.Fatalf("direct tool profile field = %v with profiles %v", advertised, profiles)
		}
		args, profile, runAs, err := actionSubmission(action, input)
		if err != nil || profile != nil || runAs != nil || args.GetFields()["value"].GetStringValue() != "test payload" {
			t.Fatalf("direct input changed with profiles %v: args=%v profile=%v runAs=%v err=%v", profiles, args, profile, runAs, err)
		}
	}
}

func TestProfiledActionSchemaKeepsRootDefinitionsForReferences(t *testing.T) {
	target := map[string]any{
		"type": "object", "required": []any{"uid"}, "additionalProperties": false,
		"properties": map[string]any{"uid": map[string]any{"type": "string", "pattern": "^[a-z]+$"}},
	}
	actionSchema, err := structpb.NewStruct(map[string]any{
		"type":       "object",
		"$defs":      map[string]any{"TargetRef": target},
		"properties": map[string]any{"target": map[string]any{"$ref": "#/$defs/TargetRef"}},
	})
	if err != nil {
		t.Fatal(err)
	}
	definition, err := toolDefinition("fixture", &pb.Action{
		Name: "echo", InputSchema: actionSchema, AllowedProfileIds: []string{"caller", "service"},
	}, nil, false)
	if err != nil {
		t.Fatal(err)
	}
	var wrapped map[string]any
	if err := json.Unmarshal(definition.Action.InputSchema, &wrapped); err != nil {
		t.Fatal(err)
	}
	definitions := wrapped["$defs"].(map[string]any)
	if !reflect.DeepEqual(definitions["TargetRef"], target) {
		t.Fatalf("selected schema lost nested constraints: %v", wrapped)
	}
	properties := wrapped["properties"].(map[string]any)
	arguments := properties["arguments"].(map[string]any)
	argumentProperties := arguments["properties"].(map[string]any)
	if ref := argumentProperties["target"].(map[string]any)["$ref"]; ref != "#/$defs/TargetRef" {
		t.Fatalf("wrapped target reference=%q, want #/$defs/TargetRef", ref)
	}
}

func TestCodeModeProfiledActionUsesLiveAllowlistAndRecoversSelectedProfile(t *testing.T) {
	service, client := newCodeModeActionService(t, pb.ActionState_ACTION_STATE_SUCCEEDED, true, false)
	service.profileMode = pb.ActionProfileMode_ACTION_PROFILE_MODE_PROFILED
	service.allowedProfileIDs = []string{"caller", "service"}
	service.profiles = []*pb.ExecutionProfile{
		{
			Id: "caller", Description: "Use the Session's Identity for the operation.",
			Mode: pb.ExecutionProfileMode_EXECUTION_PROFILE_MODE_CALLER_IDENTITY,
		},
		{
			Id: "service", Description: "Use the Action Service authority for the operation.",
			Mode: pb.ExecutionProfileMode_EXECUTION_PROFILE_MODE_ACTION_SERVICE,
		},
		{
			Id: "not-allowed", Description: "This profile must not appear for this Action.",
			Mode: pb.ExecutionProfileMode_EXECUTION_PROFILE_MODE_CALLER_IDENTITY,
		},
	}
	turn := service.openTurn(t, client, "profiled-action-turn")
	definitions, err := turn.code.hostTools()
	if err != nil {
		t.Fatal(err)
	}
	definition := oneActionDefinition(t, definitions, "fixture", "echo")
	if definition.Action == nil || definition.Action.Direct {
		t.Fatalf("selected contract for a profiled non-RPC Action: %+v", definition.Action)
	}
	var schema protocol.JSONSchema
	if err := json.Unmarshal(definition.Action.InputSchema, &schema); err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(schema.Properties["execution_profile_id"].Enum, service.allowedProfileIDs) ||
		!slices.Equal(schema.Required, []string{"arguments", "execution_profile_id"}) {
		t.Fatalf("selected contract has the wrong profile choices or requirements: %+v", schema)
	}

	input := json.RawMessage(`{"arguments":{"value":"fixture input"},"execution_profile_id":"service"}`)
	if err := turn.peer.Send(actionDelegateFrameWithInput(30, turn.code.ID(), input)); err != nil {
		t.Fatal(err)
	}
	assertActionDelegateOutcome(t, turn.peer, 30, pb.ActionState_ACTION_STATE_SUCCEEDED)
	assertActionAttribution(t, service, turn.session)
	assertActionReceiptProfile(t, turn.store, turn.session.ID, "service", pb.ExecutionProfileMode_EXECUTION_PROFILE_MODE_ACTION_SERVICE)

	submission := service.recoveredSubmission(t)
	if submission.ExecutionProfileId == nil || *submission.ExecutionProfileId != "service" ||
		submission.GetArguments().GetFields()["value"].GetStringValue() != "fixture input" {
		t.Fatalf("profiled Submit changed selection or Action arguments: %v", submission)
	}
}

func TestCodeModeReflectedActionOnlySubmitsExplicitNamedIdentity(t *testing.T) {
	const operatorUID = "11111111-1111-4111-8111-111111111111"
	service, client := newCodeModeActionService(t, pb.ActionState_ACTION_STATE_SUCCEEDED, true, false)
	service.reflected = true
	service.profileMode = pb.ActionProfileMode_ACTION_PROFILE_MODE_PROFILED
	service.allowedProfileIDs = []string{"caller", "caller-without-named"}
	service.profiles = []*pb.ExecutionProfile{
		{Id: "caller", Mode: pb.ExecutionProfileMode_EXECUTION_PROFILE_MODE_CALLER_IDENTITY, AllowNamedIdentity: true},
		{Id: "caller-without-named", Mode: pb.ExecutionProfileMode_EXECUTION_PROFILE_MODE_CALLER_IDENTITY},
	}
	turn := service.openTurn(t, client, "named-reflected-action-turn")
	for i, tc := range []struct{ input, message string }{
		{`{"arguments":{}}`, "Direct RPC is unavailable"},
		{`{"arguments":{},"execution_profile_id":"caller"}`, "Direct RPC is unavailable"},
		{`{"arguments":{},"execution_profile_id":"caller-without-named","run_as_identity_uid":"` + operatorUID + `"}`, "requires an explicit caller profile that permits named approval"},
	} {
		id := int64(30 + i)
		if err := turn.peer.Send(actionDelegateFrameWithInput(id, turn.code.ID(), json.RawMessage(tc.input))); err != nil {
			t.Fatal(err)
		}
		failure := runtimetesting.ReceiveDelegateResponse(t, turn.peer, id, "error")
		if !strings.Contains(failure.Message, tc.message) {
			t.Fatalf("reflected input %s produced %q, want %q", tc.input, failure.Message, tc.message)
		}
	}
	input := json.RawMessage(`{"arguments":{"value":"test payload"},"execution_profile_id":"caller","run_as_identity_uid":"` + operatorUID + `"}`)
	if err := turn.peer.Send(actionDelegateFrameWithInput(33, turn.code.ID(), input)); err != nil {
		t.Fatal(err)
	}
	assertActionDelegateOutcome(t, turn.peer, 33, pb.ActionState_ACTION_STATE_SUCCEEDED)
	request := service.recoveredSubmission(t)
	if request.GetRunAsIdentityUid() != operatorUID || request.GetExecutionProfileId() != "caller" || request.GetDecidedOnly() {
		t.Fatalf("unexpected submission envelope: %v", request)
	}
	if args := request.GetArguments().GetFields(); len(args) != 1 || args["value"].GetStringValue() != "test payload" {
		t.Fatalf("unexpected Action arguments: %v", args)
	}
}

func TestCodeModePendingActionWatchDoesNotBlockCellNotification(t *testing.T) {
	service, client := newCodeModeActionService(t, pb.ActionState_ACTION_STATE_SUCCEEDED, false, true)
	turn := service.openTurn(t, client, "pending-action-turn")
	if err := turn.peer.Send(actionDelegateFrame(10, turn.code.ID())); err != nil {
		t.Fatal(err)
	}
	channeltest.ReceiveWithin(t, 3*time.Second, service.watchStarted, "pending Action watch")
	if err := turn.peer.SendNotification(11, turn.code.ID(), "unrelated-cell", "still running"); err != nil {
		t.Fatal(err)
	}
	runtimetesting.ReceiveDelegateResponse(t, turn.peer, 11, "ok")
	if count := queuedNotifications(t, turn.store, turn.session.ConversationID); count != 1 {
		t.Fatalf("pending Action prevented durable cell notification: queued=%d", count)
	}
	close(service.releaseWatch)
	assertActionDelegateOutcome(t, turn.peer, 10, pb.ActionState_ACTION_STATE_SUCCEEDED)
	assertActionAttribution(t, service, turn.session)
	storetest.AssertNoUnresolvedNestedIntents(t, turn.store, turn.owner)
}

func TestCodeModeUncertainSubmitRecoversExactIdempotencyKey(t *testing.T) {
	service, client := newCodeModeActionService(t, pb.ActionState_ACTION_STATE_SUCCEEDED, true, false)
	turn := service.openTurn(t, client, "uncertain-action-turn")
	if err := turn.peer.Send(actionDelegateFrame(20, turn.code.ID())); err != nil {
		t.Fatal(err)
	}
	assertActionDelegateOutcome(t, turn.peer, 20, pb.ActionState_ACTION_STATE_SUCCEEDED)
	assertActionAttribution(t, service, turn.session)
	service.recoveredSubmission(t)
	storetest.AssertNoUnresolvedNestedIntents(t, turn.store, turn.owner)
}

func TestCodeModeUnconfirmedActionRejectsOnlyTheToolCall(t *testing.T) {
	service, client := newCodeModeActionService(t, pb.ActionState_ACTION_STATE_SUCCEEDED, true, false)
	service.recoveryErr = status.Error(codes.Unavailable, "lookup unavailable")
	turn := service.openTurn(t, client, "unconfirmed-action-turn")
	if err := turn.peer.Send(actionDelegateFrame(20, turn.code.ID())); err != nil {
		t.Fatal(err)
	}
	reply := runtimetesting.ReceiveDelegateResponse(t, turn.peer, 20, "error")
	key := service.recoveredSubmission(t).GetIdempotencyKey()
	for _, want := range []string{key, "outcome unknown", "Submit response lost", "lookup unavailable"} {
		if !strings.Contains(reply.Message, want) {
			t.Fatalf("delegate error %q lacks %q", reply.Message, want)
		}
	}
	// The Service is reachable again, but the original decision is still pending.
	service.mu.Lock()
	service.recoveryErr = nil
	service.mu.Unlock()
	for i, input := range []map[string]string{
		{"idempotency_key": key},
		{"request_id": actionFixtureRequestID},
		{},
		{"idempotency_key": key, "request_id": actionFixtureRequestID},
		{"idempotency_key": "missing"},
	} {
		id := int64(21 + i)
		args, err := json.Marshal(input)
		if err != nil {
			t.Fatal(err)
		}
		frame := actionDelegateFrameWithInput(id, turn.code.ID(), args)
		frame.Request.Invocation.ToolName = codemode.ToolName{Name: receiptTool}
		frame.Request.Invocation.RuntimeToolCallID = fmt.Sprintf("lookup-%d", id)
		if err := turn.peer.Send(frame); err != nil {
			t.Fatal(err)
		}
		if i >= 2 {
			runtimetesting.ReceiveDelegateResponse(t, turn.peer, id, "error")
			continue
		}
		reply := runtimetesting.ReceiveDelegateResponse(t, turn.peer, id, "ok")
		receipt := new(pb.ActionRequest)
		if err := protojson.Unmarshal(reply.Value.Result, receipt); err != nil || receipt.GetId() != actionFixtureRequestID ||
			receipt.GetIdempotencyKey() != key || receipt.GetState() != pb.ActionState_ACTION_STATE_DECISION_PENDING {
			t.Fatalf("recovered receipt: %v %v", receipt, err)
		}
	}
	assertActionAttribution(t, service, turn.session)
	service.mu.Lock()
	count := len(service.submissions)
	service.mu.Unlock()
	if count != 1 {
		t.Fatalf("got %d submissions after receipt lookups", count)
	}
	storetest.AssertNoUnresolvedNestedIntents(t, turn.store, turn.owner)
}

func (s *codeModeActionService) recoveredSubmission(t *testing.T) *pb.SubmitActionRequestRequest {
	t.Helper()
	s.mu.Lock()
	defer s.mu.Unlock()
	if len(s.submissions) != 1 {
		t.Fatalf("Submit RPC count=%d, want one after uncertain response", len(s.submissions))
	}
	submitKey := s.submissions[0].GetIdempotencyKey()
	if len(s.recoveryKeys) != 1 || s.recoveryKeys[0] != submitKey {
		t.Fatalf("recovery keys=%q, want exactly Submit key %q", s.recoveryKeys, submitKey)
	}
	if submitKey == "" {
		t.Fatal("uncertain Submit used an empty idempotency key")
	}
	return proto.CloneOf(s.submissions[0])
}

func actionDelegateFrame(id int64, sessionID string) codemode.Frame {
	return actionDelegateFrameWithInput(id, sessionID, json.RawMessage(`{"value":"fixture input"}`))
}

func actionDelegateFrameWithInput(id int64, sessionID string, input json.RawMessage) codemode.Frame {
	namespace := "fixture"
	return codemode.Frame{
		Type: codemode.DelegateRequest, ID: &id, SessionID: sessionID,
		Request: &codemode.Delegate{
			Type: "tool/invoke",
			Invocation: codemode.ToolInvocation{
				CellID: "action-cell", RuntimeToolCallID: "runtime-action-call", ToolName: codemode.ToolName{Name: "echo", Namespace: &namespace},
				ToolKind: "function", Input: input,
			},
		},
	}
}

func oneActionDefinition(t *testing.T, definitions []protocol.CodeToolDefinition, group, action string) protocol.CodeToolDefinition {
	t.Helper()
	for _, definition := range definitions {
		if definition.ToolName.Namespace != nil && *definition.ToolName.Namespace == group && definition.ToolName.Name == action {
			return definition
		}
	}
	t.Fatalf("host tools do not contain Action %s/%s", group, action)
	return protocol.CodeToolDefinition{}
}

func assertActionReceiptProfile(t *testing.T, store *sessionstore.Store, sessionID, profileID string, mode pb.ExecutionProfileMode) {
	t.Helper()
	for _, receipt := range actionReceipts(t, store, sessionID) {
		if receipt.GetExecutionProfile().GetId() == profileID {
			if receipt.GetExecutionProfile().GetMode() != mode {
				t.Fatalf("durable receipt profile mode=%s, want %s", receipt.GetExecutionProfile().GetMode(), mode)
			}
			return
		}
	}
	t.Fatalf("durable Action receipts do not contain profile %q", profileID)
}

func assertActionDelegateOutcome(t *testing.T, peer *runtimetesting.CodeModePeer, wantID int64, state pb.ActionState) {
	t.Helper()
	response := runtimetesting.ReceiveDelegateResponse(t, peer, wantID, "ok")
	if response.Value == nil || response.Value.Type != "tool/result" {
		t.Fatalf("Action delegate response=%+v, want a tool/result for id=%d", response, wantID)
	}
	var result struct {
		IsError           bool `json:"isError"`
		StructuredContent struct {
			Answer string `json:"answer"`
			State  string `json:"state"`
		} `json:"structuredContent"`
	}
	if err := json.Unmarshal(response.Value.Result, &result); err != nil {
		t.Fatalf("decode Action tool result %s: %v", response.Value.Result, err)
	}
	switch state {
	case pb.ActionState_ACTION_STATE_SUCCEEDED:
		if result.IsError || result.StructuredContent.Answer != "fixture result" {
			t.Fatalf("successful Action produced tool result %+v", result)
		}
	case pb.ActionState_ACTION_STATE_FAILED:
		if !result.IsError || result.StructuredContent.State != "failed" {
			t.Fatalf("failed Action did not produce a typed tool error: %+v", result)
		}
	default:
		t.Fatalf("unsupported expected Action state %s", state)
	}
}

func assertActionAttribution(t *testing.T, service *codeModeActionService, session *sessionstore.Session) {
	t.Helper()
	wantIdentity, err := session.ExecutionIdentity()
	if err != nil {
		t.Fatal(err)
	}
	service.mu.Lock()
	delegations := append([]*delegationpb.Delegation(nil), service.delegations...)
	service.mu.Unlock()
	if len(delegations) == 0 {
		t.Fatal("Action Service received no delegated RPCs")
	}
	for index, envelope := range delegations {
		if envelope.GetIdentity().GetUid() != wantIdentity.GetUid() || envelope.GetIdentity().GetName() != "" {
			t.Errorf("Action RPC %d delegated identity=%v, want retained Session identity %v", index, envelope.GetIdentity(), wantIdentity)
		}
		if got := envelope.GetSession().GetSessionId(); got != session.ID {
			t.Errorf("Action RPC %d provenance Session=%q, want retained Session %q", index, got, session.ID)
		}
	}
}

func actionReceipts(t *testing.T, store *sessionstore.Store, sessionID string) []*pb.ActionRequest {
	t.Helper()
	entries, err := store.Events(t.Context(), sessionID, 0, 4096)
	if err != nil {
		t.Fatal(err)
	}
	var receipts []*pb.ActionRequest
	for _, entry := range entries {
		boundary := entry.GetEvent().GetBoundaryRecord()
		// The tool intent's own dispatch record is its binary request; receipts are JSON.
		if boundary == nil || boundary.GetBoundary() != "tool" || boundary.GetDirection() != "dispatch" || boundary.GetMediaType() != "application/json" {
			continue
		}
		var evidence struct {
			ActionReceipt json.RawMessage `json:"action_receipt"`
		}
		if err := json.Unmarshal(boundary.GetPayload(), &evidence); err != nil {
			t.Fatal(err)
		}
		if len(evidence.ActionReceipt) == 0 {
			continue
		}
		receipt := new(pb.ActionRequest)
		if err := protojson.Unmarshal(evidence.ActionReceipt, receipt); err != nil {
			t.Fatal(err)
		}
		receipts = append(receipts, receipt)
	}
	return receipts
}

func assertActionReceiptEvents(t *testing.T, store *sessionstore.Store, sessionID string, terminal pb.ActionState) {
	t.Helper()
	receipts := actionReceipts(t, store, sessionID)
	if len(receipts) < 2 {
		t.Fatalf("durable Action receipt evidence count=%d, want initial and terminal receipts", len(receipts))
	}
	key := receipts[0].GetIdempotencyKey()
	if key == "" {
		t.Fatal("durable receipt omitted its idempotency key")
	}
	foundTerminal := false
	for _, receipt := range receipts {
		if receipt.GetIdempotencyKey() != key || receipt.GetId() != actionFixtureRequestID {
			t.Fatalf("receipt evidence changed identity: key=%q id=%q", receipt.GetIdempotencyKey(), receipt.GetId())
		}
		if receipt.GetState() == terminal {
			foundTerminal = true
		}
	}
	if !foundTerminal {
		t.Fatalf("durable Action receipts never recorded terminal state %s", terminal)
	}
}

func TestDuplicateToolFinishesCellWithoutHostDispatch(t *testing.T) {
	call := protocol.ToolInvocation{Encoding: protocol.ExecEncodingJSON, Name: "exec", CallID: "catalog-outage", Input: `{"code":"text(1)"}`}
	store, owner, runtime, live, code, _ := newCodeModeAdvanceFixture(t, call)
	session, err := store.GetSessionForConversation(t.Context(), owner)
	if err != nil {
		t.Fatal(err)
	}
	service, client := newCodeModeActionService(t, pb.ActionState_ACTION_STATE_SUCCEEDED, false, false)
	service.duplicate = true
	identity, err := session.ExecutionIdentity()
	if err != nil {
		t.Fatal(err)
	}
	code.actions, err = client.Bind(session.ID, identity)
	if err != nil {
		t.Fatal(err)
	}

	// Before the first snapshot, native tools must remain available.
	if tools, err := code.hostTools(); err != nil || len(tools) == 0 {
		t.Fatalf("cold catalog tools=%v error=%v", tools, err)
	}
	service.publish(t, code)
	// No fake host response. Preparation must finish the intent on its own.
	result, err := advanceFixture(t, runtime, owner, live, session)
	if err != nil || result != sessionstore.TurnCell {
		t.Fatalf("advance = (%q, %v), want model-visible tool failure", result, err)
	}
	assertToolResultSucceeded(t, store, owner, call.CallID, false)
	conversation, err := store.Read(t.Context(), owner)
	if err != nil {
		t.Fatal(err)
	}
	items := testsupport.ResponsesItems(t, conversation.Transcript)
	if conversation.Pending != nil || len(items) < 2 {
		t.Fatalf("pending=%+v items=%+v", conversation.Pending, items)
	}
	output := items[len(items)-1]
	if !output.IsToolOutput() || output.CallID != call.CallID || len(output.Output) != 1 ||
		!strings.Contains(output.Output[0].Text, "not executed") || !strings.Contains(output.Output[0].Text, "duplicate tool identifier") {
		t.Fatalf("unexpected tool output: %+v", output)
	}
}
