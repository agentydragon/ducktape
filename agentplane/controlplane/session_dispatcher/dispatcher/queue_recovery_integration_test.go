package dispatcher

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	dispatcherpb "github.com/agentydragon/ducktape/agentplane/controlplane/session_dispatcher/api/session_dispatcherpb"
	"github.com/agentydragon/ducktape/agentplane/controlplane/session_dispatcher/internal/store"
	"github.com/agentydragon/ducktape/agentplane/identity/auth"
	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	environmentlifecyclepb "github.com/agentydragon/ducktape/agentplane/proto/environmentlifecyclepb"
	"github.com/agentydragon/ducktape/agentplane/testing/channeltest"
	"github.com/agentydragon/ducktape/agentplane/testing/grpcmethods"
	"github.com/agentydragon/ducktape/agentplane/testing/postgres"
	testwakeups "github.com/agentydragon/ducktape/agentplane/testing/wakeups"
	"github.com/google/uuid"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
	"k8s.io/apimachinery/pkg/util/sets"
)

// queueRecoveryCatalog applies the Environment observations used by the delivery
// worker and publishes them through the same inventory callbacks as the live source.
type queueRecoveryCatalog struct{ activityCatalog }

func (c *queueRecoveryCatalog) GetEnvironmentSnapshot(_ context.Context, uid string) (EnvironmentSnapshot, bool, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	environment := c.environment
	switch c.down {
	case dispatcherpb.SessionActivity_EnvironmentDown_CAUSE_DELETED:
		return EnvironmentSnapshot{}, false, nil
	case dispatcherpb.SessionActivity_EnvironmentDown_CAUSE_SUSPENDED:
		environment.ManualStop = true
		environment.Blocker = "environment_suspended"
	default:
		environment.WakeGeneration = 1
		environment.Incarnation = "ready-runtime"
	}
	return environment, uid == environment.UID, nil
}

func (c *queueRecoveryCatalog) ListEnvironments(ctx context.Context) ([]EnvironmentSnapshot, error) {
	environment, live, err := c.GetEnvironmentSnapshot(ctx, c.environment.UID)
	if !live || err != nil {
		return nil, err
	}
	return []EnvironmentSnapshot{environment}, nil
}

func (c *queueRecoveryCatalog) CurrentEnvironmentUIDs(ctx context.Context) (map[string]struct{}, error) {
	_, live, err := c.GetEnvironmentSnapshot(ctx, c.environment.UID)
	uids := map[string]struct{}{}
	if live {
		uids[c.environment.UID] = struct{}{}
	}
	return uids, err
}

func (c *queueRecoveryCatalog) EnvironmentExists(ctx context.Context, key EnvironmentKey) (bool, error) {
	environment, live, err := c.GetEnvironmentSnapshot(ctx, key.UID)
	return live && environment.UID == key.UID, err
}

func startQueueRecoveryReplica(t *testing.T, databaseURL string, catalog EnvironmentCatalog, runtime SessionDelivery) (dispatcherpb.SessionDispatcherServiceClient, func()) {
	t.Helper()
	queue := store.NewIsolatedStoreForTest(postgres.Open(t, databaseURL), 5)
	hub := testwakeups.NewHub(t, databaseURL, store.NotifyChannel, store.SessionNotifyChannel)
	service := &Service{
		Store: queue, Environments: catalog, Hub: hub, WatchLease: time.Minute, IdentityNames: identityNames(testExecutionIdentity()),
		DispatcherServices: sets.New(peertls.AppURI),
	}
	worker := &DeliveryWorker{Store: queue, Catalog: catalog, Wake: testWake{}, Delivery: runtime, Hub: hub, Ready: make(chan struct{})}
	rule, err := auth.Services([]string{peertls.AppURI})
	if err != nil {
		t.Fatal(err)
	}
	var server *grpc.Server
	connections := grpcmethods.ServeTLSWithTimeout(t, 0, peertls.SessionDispatcherURI, Methods(rule), func(s *grpc.Server) {
		server = s
		dispatcherpb.RegisterSessionDispatcherServiceServer(s, service)
	}, peertls.AppURI)

	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() { done <- worker.Run(ctx) }()
	stop := sync.OnceFunc(func() {
		server.GracefulStop()
		cancel()
		if err := channeltest.ReceiveWithin(t, 10*time.Second, done, "Dispatcher worker shutdown"); !errors.Is(err, context.Canceled) {
			t.Errorf("Dispatcher worker shutdown: %v", err)
		}
	})
	t.Cleanup(stop)
	channeltest.ClosedWithin(t, 10*time.Second, worker.Ready, "Dispatcher worker ready")
	return dispatcherpb.NewSessionDispatcherServiceClient(grpcmethods.AsCaller(connections, peertls.AppURI)), stop
}

func TestQueuedCommandSurvivesGracefulDispatcherHandoff(t *testing.T) {
	_, databaseURL := testStoreWithURL(t, 5)
	environment := EnvironmentSnapshot{Name: "queued-recovery", UID: uuid.NewString(), WakeOnSend: true}
	catalog := &queueRecoveryCatalog{activityCatalog{
		testCatalog: testCatalog{environment: environment},
		down:        dispatcherpb.SessionActivity_EnvironmentDown_CAUSE_SUSPENDED,
	}}
	runtime := &acceptingRuntime{calls: make(chan string, 8)}
	original, stopOriginal := startQueueRecoveryReplica(t, databaseURL, catalog, runtime)
	ctx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()

	identity := testExecutionIdentity()
	sessionID, commandID := uuid.NewString(), uuid.NewString()
	create := func(client dispatcherpb.SessionDispatcherServiceClient, id string) *dispatcherpb.Session {
		t.Helper()
		opened, err := client.CreateSession(ctx, nativeCreateRequest(id, environment.UID, identity))
		if err != nil || opened.GetSession().GetStatus().GetMaterialization() != store.SessionWaitingState {
			t.Fatalf("create waiting Session: %v, %v", opened, err)
		}
		return opened.GetSession()
	}
	enqueue := func(client dispatcherpb.SessionDispatcherServiceClient, session, command string) *dispatcherpb.Dispatch {
		t.Helper()
		receipt, err := client.ChangeReasoningEffort(ctx, &dispatcherpb.ChangeReasoningEffortRequest{
			SessionId: session, CommandId: command, Effort: "low",
		})
		if err != nil || receipt.GetDispatch().GetState() != store.QueueState || receipt.GetDispatch().GetCreatedAt() == nil {
			t.Fatalf("enqueue reasoning change: %v, %v", receipt, err)
		}
		return receipt.GetDispatch()
	}
	watchSessionCtx, cancelSessionWatch := context.WithCancel(ctx)
	defer cancelSessionWatch()
	sessionWatch, err := original.WatchSessions(watchSessionCtx, &dispatcherpb.WatchSessionsRequest{})
	if err != nil {
		t.Fatal(err)
	}
	opened := create(original, sessionID)
	queued := enqueue(original, sessionID, commandID)
	for {
		frame, err := sessionWatch.Recv()
		if err != nil {
			t.Fatalf("observe manually stopped Environment: %v", err)
		}
		waiting := frame.GetSession().GetStatus()
		if waiting.GetReason() == "environment_operator_requested_stop" {
			if waiting.GetDeliveryBlocker().GetKind() != environmentlifecyclepb.DeliveryBlockerKind_DELIVERY_BLOCKER_KIND_OPERATOR_REQUESTED_STOP ||
				waiting.GetWakeAssessment().GetState() != environmentlifecyclepb.WakeState_WAKE_STATE_DENIED ||
				waiting.GetWakeAssessment().GetReason() != environmentlifecyclepb.WakeReason_WAKE_REASON_OPERATOR_REQUESTED_STOP ||
				waiting.GetWakeAssessment().GetTargetGeneration() != 0 {
				t.Fatalf("waiting Session did not expose the operator stop: %v", waiting)
			}
			break
		}
	}
	cancelSessionWatch()

	// Start the peer before draining the only replica that received the request.
	// Both the service and its delivery worker use independently opened connections.
	peer, _ := startQueueRecoveryReplica(t, databaseURL, catalog, runtime)
	stopOriginal()
	get := &dispatcherpb.GetDispatchRequest{CommandId: commandID}
	if _, err := original.GetDispatch(ctx, get); status.Code(err) != codes.Unavailable {
		t.Fatalf("drained replica still served the receipt: %v", err)
	}
	retained, err := peer.GetDispatch(ctx, get)
	if err != nil || retained.GetDispatch().GetState() != store.QueueState ||
		!proto.Equal(retained.GetDispatch().GetCreatedAt(), queued.GetCreatedAt()) {
		t.Fatalf("peer did not recover the queued receipt: %v, %v", retained, err)
	}
	select {
	case call := <-runtime.calls:
		t.Fatalf("manually stopped Environment received Runtime call %s", call)
	default:
	}

	admissionWatch := watchQueuedDispatch(t, ctx, peer, sessionID, commandID)
	catalog.setDown(dispatcherpb.SessionActivity_EnvironmentDown_CAUSE_UNSPECIFIED)
	admitted := watchDispatchState(t, admissionWatch, commandID, store.AdmittedState)
	if admitted.GetEnvironmentUid() != environment.UID || admitted.GetAdmission().GetCursor() != 1 ||
		!proto.Equal(admitted.GetCreatedAt(), queued.GetCreatedAt()) {
		t.Fatalf("peer admitted a different receipt: %v", admitted)
	}
	for _, want := range []string{"opening:" + sessionID, commandID} {
		if call := channeltest.Receive(t, ctx, runtime.calls, "recovered Runtime call"); call != want {
			t.Fatalf("Runtime call = %s, want %s", call, want)
		}
	}
	accepted, err := peer.GetSession(ctx, &dispatcherpb.GetSessionRequest{SessionId: sessionID})
	if err != nil || accepted.GetSession().GetStatus().GetMaterialization() != store.SessionAcceptedState ||
		accepted.GetSession().GetPlacementGeneration() != 1 || opened.GetPlacementGeneration() != 1 ||
		!proto.Equal(accepted.GetSession().GetPlacement(), opened.GetPlacement()) ||
		!proto.Equal(accepted.GetSession().GetIdentity(), identity) {
		t.Fatalf("peer changed the recovered Session: %v, %v", accepted, err)
	}

	catalog.setDown(dispatcherpb.SessionActivity_EnvironmentDown_CAUSE_SUSPENDED)
	deletionSession, deletionCommand := uuid.NewString(), uuid.NewString()
	create(peer, deletionSession)
	queuedForDeletion := enqueue(peer, deletionSession, deletionCommand)
	replacement, _ := startQueueRecoveryReplica(t, databaseURL, catalog, runtime)
	watches := []dispatcherpb.SessionDispatcherService_WatchDispatchesClient{
		watchQueuedDispatch(t, ctx, peer, deletionSession, deletionCommand),
		watchQueuedDispatch(t, ctx, replacement, deletionSession, deletionCommand),
	}
	// Both watches have already completed their queued snapshots. Each must wake
	// and see the terminal outcome on its own PostgreSQL listener.
	catalog.setDown(dispatcherpb.SessionActivity_EnvironmentDown_CAUSE_DELETED)
	failed := watchDispatchState(t, watches[0], deletionCommand, store.FailedState)
	if failed.GetReason() != "environment_deleted" || failed.GetAdmission() != nil || failed.GetEnvironmentUid() != environment.UID ||
		!proto.Equal(failed.GetCreatedAt(), queuedForDeletion.GetCreatedAt()) {
		t.Fatalf("unexpected deletion outcome: %v", failed)
	}
	if second := watchDispatchState(t, watches[1], deletionCommand, store.FailedState); !proto.Equal(second, failed) {
		t.Fatalf("replica watches disagreed on terminal receipt: %v, %v", failed, second)
	}
	retainedFailure, err := replacement.GetDispatch(ctx, &dispatcherpb.GetDispatchRequest{CommandId: deletionCommand})
	receipt := retainedFailure.GetDispatch()
	if err != nil || receipt.GetCommand().GetCommandId() != deletionCommand ||
		receipt.GetCommand().GetChangeReasoningEffort().GetEffort() != "low" {
		t.Fatalf("GetDispatch did not retain the original command: %v, %v", retainedFailure, err)
	}
	summary := proto.CloneOf(receipt)
	summary.Command = nil // WatchDispatches streams receipt summaries.
	if !proto.Equal(summary, failed) {
		t.Fatalf("stored terminal receipt differs from the watch: %v, %v", summary, failed)
	}
	listed, err := peer.ListDispatches(ctx, &dispatcherpb.ListDispatchesRequest{Filter: testSessionDispatchFilter(deletionSession)})
	if receipts := listed.GetDispatches(); err != nil || len(receipts) != 1 ||
		receipts[0].GetCommandId() != deletionCommand || receipts[0].GetState() != store.FailedState {
		t.Fatalf("list retained Session receipt: %v, %v", listed, err)
	}

	deleted, err := peer.GetSession(ctx, &dispatcherpb.GetSessionRequest{SessionId: sessionID})
	session := deleted.GetSession()
	if err != nil || !session.GetStatus().GetDetached() ||
		session.GetStatus().GetActivity().GetEnvironmentDown().GetCause() != dispatcherpb.SessionActivity_EnvironmentDown_CAUSE_DELETED ||
		session.GetStatus().HarnessReady != nil || session.GetPlacementGeneration() != accepted.GetSession().GetPlacementGeneration() ||
		!proto.Equal(session.GetIdentity(), identity) {
		t.Fatalf("deletion changed the retained Session identity or placement generation: %v, %v", deleted, err)
	}
	held := &dispatcherpb.SubmitInputRequest{SessionId: sessionID, CommandId: uuid.NewString(), Text: "Wait for attachment."}
	first, err := peer.SubmitInput(ctx, held)
	if err != nil || first.GetDispatch().GetState() != store.QueueState || first.GetDispatch().GetEnvironmentUid() != environment.UID {
		t.Fatalf("queue input for detached Session: %v, %v", first, err)
	}
	retry, err := replacement.SubmitInput(ctx, held)
	if err != nil || !proto.Equal(first.GetDispatch(), retry.GetDispatch()) {
		t.Fatalf("retry on the other replica changed the held input: %v, %v", retry, err)
	}
}

func watchQueuedDispatch(t *testing.T, ctx context.Context, client dispatcherpb.SessionDispatcherServiceClient, session, command string) dispatcherpb.SessionDispatcherService_WatchDispatchesClient {
	t.Helper()
	watch, err := client.WatchDispatches(ctx, &dispatcherpb.WatchDispatchesRequest{Filter: testSessionDispatchFilter(session, command)})
	if err != nil {
		t.Fatal(err)
	}
	frame, err := watch.Recv()
	if err != nil || frame.GetDispatch().GetCommandId() != command || frame.GetDispatch().GetState() != store.QueueState {
		t.Fatalf("expected initial queued receipt for %s: %v, %v", command, frame, err)
	}
	frame, err = watch.Recv()
	if err != nil || frame.GetCaughtUp() == nil {
		t.Fatalf("expected snapshot checkpoint: %v, %v", frame, err)
	}
	return watch
}

func watchDispatchState(t *testing.T, watch dispatcherpb.SessionDispatcherService_WatchDispatchesClient, command string, want dispatcherpb.DeliveryState) *dispatcherpb.Dispatch {
	t.Helper()
	for {
		frame, err := watch.Recv()
		if err != nil {
			t.Fatalf("watching %s for %s: %v", command, want, err)
		}
		if row := frame.GetDispatch(); row != nil {
			if row.GetCommandId() != command {
				t.Fatalf("watch returned unrelated Dispatch: %v", row)
			}
			switch row.GetState() {
			case want:
				return row
			case store.QueueState, store.DeliveringState:
			default:
				t.Fatalf("unexpected Dispatch outcome while waiting for %s: %v", want, row)
			}
		}
	}
}
