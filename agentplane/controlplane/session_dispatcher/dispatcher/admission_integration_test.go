package dispatcher

import (
	"context"
	"errors"
	"log/slog"
	"maps"
	"sync"
	"testing"
	"time"

	dispatcherpb "github.com/agentydragon/ducktape/agentplane/controlplane/session_dispatcher/api/session_dispatcherpb"
	"github.com/agentydragon/ducktape/agentplane/controlplane/session_dispatcher/dispatcherconfig"
	"github.com/agentydragon/ducktape/agentplane/controlplane/session_dispatcher/internal/placement"
	"github.com/agentydragon/ducktape/agentplane/controlplane/session_dispatcher/internal/store"
	harnesshostpb "github.com/agentydragon/ducktape/agentplane/harness_host/harnesshostpb"
	"github.com/agentydragon/ducktape/agentplane/identity/auth"
	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	"github.com/agentydragon/ducktape/agentplane/policy/api/policypb"
	resourcepb "github.com/agentydragon/ducktape/agentplane/policy/api/resourcev1"
	"github.com/agentydragon/ducktape/agentplane/policy/client/adminaccess"
	"github.com/agentydragon/ducktape/agentplane/policy/client/reader"
	"github.com/agentydragon/ducktape/agentplane/policy/testing/policyservice"
	commandpb "github.com/agentydragon/ducktape/agentplane/proto/command"
	environmentpb "github.com/agentydragon/ducktape/agentplane/proto/environmentlifecyclepb"
	eventlogpb "github.com/agentydragon/ducktape/agentplane/proto/event_log"
	identitypb "github.com/agentydragon/ducktape/agentplane/proto/identity"
	sessionpb "github.com/agentydragon/ducktape/agentplane/proto/session"
	"github.com/agentydragon/ducktape/agentplane/subscriptions/api/notificationspb"
	"github.com/agentydragon/ducktape/agentplane/testing/grpcmethods"
	"github.com/agentydragon/ducktape/agentplane/testing/postgres"
	testwakeups "github.com/agentydragon/ducktape/agentplane/testing/wakeups"
	"github.com/agentydragon/ducktape/agentplane/watchhealth"
	"github.com/google/uuid"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/fieldmaskpb"
	"google.golang.org/protobuf/types/known/timestamppb"
	"k8s.io/apimachinery/pkg/util/sets"
)

func TestDispatcherAdminDelegationControlsOtherIdentitiesSessions(t *testing.T) {
	queueStore, databaseURL := testStoreWithURL(t, 5)
	hub := testwakeups.NewHub(t, databaseURL, store.MailboxNotifyChannel)
	sessionID := uuid.NewString()
	if _, err := createSession(queueStore, admitted(t), sessionID, environmentUID, centralActivitySpec(environmentUID), nil); err != nil {
		t.Fatal(err)
	}
	policy := policyservice.New(t, "test-dispatcher-admin-policies", peertls.SessionsURI)
	minted, err := policy.Policy().CreateIdentity(t.Context(), &policypb.CreateIdentityRequest{
		Name: "test-dispatcher-admin", Description: "test admin login",
		OidcLogin: &resourcepb.OidcLogin{Issuer: "https://login.test.example", Subject: "test-admin"},
	})
	if err != nil {
		t.Fatal(err)
	}
	view := policy.View()
	login, err := view.WaitForUID(t.Context(), minted.GetIdentity().GetIdentity().GetUid())
	if err != nil {
		t.Fatal(err)
	}
	const setName, bindingName = "test-dispatcher-admin", "test-dispatcher-admin-binding"
	spec := func(kind resourcepb.AdminAccess_Service) *resourcepb.PolicySetSpec {
		return &resourcepb.PolicySetSpec{Grants: []*resourcepb.Grant{
			{Permission: &resourcepb.Grant_Admin{Admin: &resourcepb.AdminAccess{Services: []resourcepb.AdminAccess_Service{kind}}}},
		}}
	}
	manager := policy.Manager()
	created, err := manager.CreatePolicySet(t.Context(), &policypb.CreatePolicySetRequest{
		Name: setName, Spec: spec(resourcepb.AdminAccess_SERVICE_HISTORY),
	})
	if err != nil {
		t.Fatal(err)
	}
	setUID := created.GetPolicySet().GetIdentity().GetUid()
	binding, err := manager.CreatePolicyBinding(t.Context(), &policypb.CreatePolicyBindingRequest{
		Name: bindingName,
		Spec: &resourcepb.PolicyBindingSpec{
			Subject:       &resourcepb.Subject{Selector: &resourcepb.Subject_Identity{Identity: &resourcepb.IdentityRef{Uid: login.UID}}},
			PolicySetRefs: []*resourcepb.SetReference{{Uid: setUID}},
		},
	})
	if err != nil {
		t.Fatal(err)
	}

	health := watchhealth.New()
	watches := reader.NewWatches(health)
	feeds, err := reader.WatchPolicy(watches, policy.Policy(), policy.Namespace(), view)
	if err != nil {
		t.Fatal(err)
	}
	admins := adminaccess.NewIndex()
	reader.WatchRules(feeds, admins)
	watchCtx, stop := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() { defer close(done); watches.Run(watchCtx) }()
	t.Cleanup(func() { stop(); <-done })
	admin := reader.Identity{UID: login.UID}
	waitForGrant := func(kind resourcepb.AdminAccess_Service, want bool) {
		t.Helper()
		ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
		defer cancel()
		for {
			changed, healthChanged := admins.Changed(), health.Changed()
			if health.Available() && adminaccess.Granted(admins, admin, kind) == want {
				return
			}
			select {
			case <-changed:
			case <-healthChanged:
			case <-ctx.Done():
				t.Fatalf("watch did not converge: admin %s = %v: %v", kind, want, ctx.Err())
			}
		}
	}
	waitForGrant(resourcepb.AdminAccess_SERVICE_HISTORY, true)
	service := &Service{
		Store: queueStore, IdentityNames: identityNames(testExecutionIdentity()),
		Hub: hub, WatchLease: time.Minute, DispatcherServices: sets.New(peertls.ActionsURI),
		AdminRules:                  admins,
		CheckSamplerMidRequestInput: func(context.Context) error { return nil },
		PolicyReady: func() error {
			if !health.Available() {
				return errors.New("test policy watches are unavailable")
			}
			return nil
		},
		SubscriptionLimits: &dispatcherconfig.SubscriptionLimits{ActivePerSession: new(int32(1)), SessionsPerIdentity: new(int32(1))},
	}
	direct, err := auth.Services([]string{peertls.ActionsURI})
	if err != nil {
		t.Fatal(err)
	}
	methods := Methods(direct)
	maps.Copy(methods, AdmissionMethods(direct, direct))
	methods, err = methods.WithServiceDelegation(
		[]string{
			dispatcherpb.SessionDispatcherService_UpdateSessionOptions_FullMethodName,
			dispatcherpb.SessionDispatcherService_CloseSession_FullMethodName,
			dispatcherpb.SessionDispatcherService_ReopenSession_FullMethodName,
			dispatcherpb.SessionDispatcherService_CreateSubscription_FullMethodName,
			dispatcherpb.SessionDispatcherService_GetSubscription_FullMethodName,
		},
		[]auth.ServiceDelegator{{SPIFFEID: peertls.ActionsURI}}, policy.View(),
	)
	if err != nil {
		t.Fatal(err)
	}
	server := grpcmethods.ServeTLS(t, peertls.SessionDispatcherURI, methods, func(server *grpc.Server) {
		dispatcherpb.RegisterSessionDispatcherServiceServer(server, service)
	}, peertls.ActionsURI)
	client := dispatcherpb.NewSessionDispatcherServiceClient(grpcmethods.AsCaller(server, peertls.ActionsURI))
	action := grpcmethods.WithActionDelegation(t, t.Context(), login)
	close := &dispatcherpb.CloseSessionRequest{SessionId: sessionID}
	reopen := &dispatcherpb.ReopenSessionRequest{SessionId: sessionID}
	update := &dispatcherpb.UpdateSessionOptionsRequest{
		SessionId:  sessionID,
		Options:    &dispatcherpb.SessionOptions{MidRequestInput: dispatcherpb.SessionOptions_MID_REQUEST_INPUT_CUT},
		UpdateMask: &fieldmaskpb.FieldMask{Paths: []string{"mid_request_input"}},
	}
	subscribe := &notificationspb.CreateSubscriptionRequest{
		SessionId: sessionID, IdempotencyKey: "test-watch",
		Source: &notificationspb.Source{Provider: &notificationspb.Source_Actions{
			Actions: &notificationspb.ActionsSource{RequestId: uuid.NewString()},
		}},
	}
	ownedSub, err := service.createSubscription(t.Context(), subscribe, testStoreCaller())
	if err != nil {
		t.Fatal(err)
	}
	getSub := &dispatcherpb.GetSubscriptionRequest{SessionId: sessionID, SubscriptionId: ownedSub.GetSubscriptionId()}
	if _, err := client.GetSubscription(action, getSub); status.Code(err) != codes.NotFound {
		t.Fatalf("ordinary delegated caller read another Identity's subscription: %v", err)
	}
	if _, err := client.CloseSession(action, close); status.Code(err) != codes.NotFound {
		t.Fatalf("other service's admin grant crosses Session ownership: %v", err)
	}
	if _, err := client.UpdateSessionOptions(action, update); status.Code(err) != codes.PermissionDenied {
		t.Fatalf("wrong service admin grant updated options: %v", err)
	}
	if _, err := client.UpdateSessionOptions(t.Context(), update); status.Code(err) != codes.PermissionDenied {
		t.Fatalf("bare Action Service updated options: %v", err)
	}
	if _, err := manager.UpdatePolicySet(t.Context(), &policypb.UpdatePolicySetRequest{
		Name: setName, RecordUid: setUID, Spec: spec(resourcepb.AdminAccess_SERVICE_SESSIONS),
	}); err != nil {
		t.Fatal(err)
	}
	waitForGrant(resourcepb.AdminAccess_SERVICE_SESSIONS, true)
	updated, err := client.UpdateSessionOptions(action, update)
	if err != nil || updated.GetSession().GetOptions().GetMidRequestInput() != dispatcherpb.SessionOptions_MID_REQUEST_INPUT_CUT {
		t.Fatalf("approved Sessions admin Action did not apply CUT: %v, %v", updated, err)
	}
	if stored, err := queueStore.ReadSessionOptions(t.Context(), sessionID); err != nil || stored.GetMidRequestInput() != dispatcherpb.SessionOptions_MID_REQUEST_INPUT_CUT {
		t.Fatalf("CUT was not persisted: %v, %v", stored, err)
	}
	got, err := client.GetSubscription(action, getSub)
	if err != nil || got.GetSubscription().GetSubscriptionId() != ownedSub.GetSubscriptionId() {
		t.Fatalf("Dispatcher admin read another Identity's subscription: got %v, err %v", got, err)
	}
	if _, err := client.CreateSubscription(action, subscribe); status.Code(err) != codes.NotFound {
		t.Fatalf("Dispatcher admin created a subscription in another Identity's mailbox: %v", err)
	}
	if _, err := client.CloseSession(action, close); err != nil {
		t.Fatalf("Dispatcher admin close: %v", err)
	}
	if _, err := manager.DeletePolicyBinding(t.Context(), &policypb.DeletePolicyBindingRequest{
		RecordUid: binding.GetBinding().GetIdentity().GetUid(),
	}); err != nil {
		t.Fatal(err)
	}
	waitForGrant(resourcepb.AdminAccess_SERVICE_SESSIONS, false)
	update.Options.MidRequestInput = dispatcherpb.SessionOptions_MID_REQUEST_INPUT_WAIT
	if _, err := client.UpdateSessionOptions(action, update); status.Code(err) != codes.PermissionDenied {
		t.Fatalf("revoked Sessions admin grant updated options: %v", err)
	}
	if _, err := client.ReopenSession(action, reopen); status.Code(err) != codes.NotFound {
		t.Fatalf("revoked Dispatcher admin grant reopens a Session: %v", err)
	}
	if _, err := client.ReopenSession(t.Context(), reopen); err != nil {
		t.Fatalf("existing direct Action Service caller: %v", err)
	}
}

func TestAppControlsAdmissionAndNotificationsCannot(t *testing.T) {
	queueStore, databaseURL := testStoreWithURL(t, 5)
	hub := testwakeups.NewHub(t, databaseURL, store.MailboxNotifyChannel)
	const session = "test-admission-session"
	if _, err := createSession(queueStore, admitted(t), session, environmentUID, &sessionpb.SessionSpec{}, nil); err != nil {
		t.Fatal(err)
	}
	service := &Service{IdentityNames: identityNames(testExecutionIdentity()), Store: queueStore, Hub: hub, WatchLease: time.Minute, DispatcherServices: sets.New(peertls.AppURI, peertls.GitHubObserverURI)}
	rule, err := auth.Services([]string{peertls.AppURI, peertls.GitHubObserverURI})
	if err != nil {
		t.Fatal(err)
	}
	appOnly, err := auth.Services([]string{peertls.AppURI})
	if err != nil {
		t.Fatal(err)
	}
	methods := Methods(rule)
	maps.Copy(methods, AdmissionMethods(appOnly, appOnly))
	connection := grpcmethods.ServeTLSWithTimeout(t, 0, peertls.SessionDispatcherURI, methods, func(server *grpc.Server) {
		dispatcherpb.RegisterSessionDispatcherServiceServer(server, service)
	}, peertls.AppURI, peertls.GitHubObserverURI)
	app := dispatcherpb.NewSessionDispatcherServiceClient(grpcmethods.AsCaller(connection, peertls.AppURI))
	notifications := dispatcherpb.NewSessionDispatcherServiceClient(grpcmethods.AsCaller(connection, peertls.GitHubObserverURI))
	ctx := t.Context()
	event := &dispatcherpb.AppendMailboxEventRequest{SessionId: session, Event: &dispatcherpb.MailboxEvent{Provider: "github", SourceEventKey: "delivery-1", Payload: []byte("p")}}

	if _, err := notifications.CloseSession(ctx, &dispatcherpb.CloseSessionRequest{SessionId: session}); status.Code(err) != codes.PermissionDenied {
		t.Fatalf("another service closes admission: %v", err)
	}
	if _, err := notifications.ReopenSession(ctx, &dispatcherpb.ReopenSessionRequest{SessionId: session}); status.Code(err) != codes.PermissionDenied {
		t.Fatalf("another service reopens admission: %v", err)
	}
	if _, err := notifications.ArchiveSession(ctx, &dispatcherpb.ArchiveSessionRequest{SessionId: session}); status.Code(err) != codes.PermissionDenied {
		t.Fatalf("another service archives Session: %v", err)
	}
	archived, err := app.ArchiveSession(ctx, &dispatcherpb.ArchiveSessionRequest{SessionId: session})
	if err != nil || !archived.GetSession().GetStatus().GetArchived() || archived.GetSession().GetStatus().GetAdmission() != dispatcherpb.SessionStatus_ADMISSION_CLOSED {
		t.Fatalf("archive: %v %v", archived, err)
	}
	if _, err := app.ReopenSession(ctx, &dispatcherpb.ReopenSessionRequest{SessionId: session}); status.Code(err) != codes.FailedPrecondition {
		t.Fatalf("reopen archived Session: %v", err)
	}
	unarchived, err := app.UnarchiveSession(ctx, &dispatcherpb.UnarchiveSessionRequest{SessionId: session})
	if err != nil || unarchived.GetSession().GetStatus().GetArchived() || unarchived.GetSession().GetStatus().GetAdmission() != dispatcherpb.SessionStatus_ADMISSION_CLOSED {
		t.Fatalf("unarchive: %v %v", unarchived, err)
	}
	closed, err := app.CloseSession(ctx, &dispatcherpb.CloseSessionRequest{SessionId: session})
	if err != nil || closed.GetSession().GetStatus().GetAdmission() != dispatcherpb.SessionStatus_ADMISSION_CLOSED {
		t.Fatalf("close: %v %v", closed, err)
	}
	if got, err := notifications.GetSession(ctx, &dispatcherpb.GetSessionRequest{SessionId: session}); err != nil || got.GetSession().GetStatus().GetAdmission() != dispatcherpb.SessionStatus_ADMISSION_CLOSED {
		t.Fatalf("get closed Session: %v %v", got, err)
	}
	_, err = notifications.AppendMailboxEvent(ctx, event)
	if status.Code(err) != codes.FailedPrecondition {
		t.Fatalf("append to a closed Session: %v", err)
	}
	details := status.Convert(err).Details()
	if len(details) != 1 {
		t.Fatalf("closed Session details = %v", details)
	}
	refusal, ok := details[0].(*dispatcherpb.MailboxAppendRefusal)
	if !ok || refusal.GetReason() != dispatcherpb.MailboxAppendRefusal_REASON_SESSION_CLOSED {
		t.Fatalf("closed Session refusal = %v", details)
	}
	if _, err := app.AcknowledgeMailbox(ctx, &dispatcherpb.AcknowledgeMailboxRequest{SessionId: session, ThroughCursor: 0}); status.Code(err) != codes.FailedPrecondition {
		t.Fatalf("acknowledge on a closed Session: %v", err)
	}
	if _, err := app.ReadMailbox(ctx, &dispatcherpb.ReadMailboxRequest{SessionId: session}); err != nil {
		t.Fatalf("read of a closed mailbox: %v", err)
	}
	reopened, err := app.ReopenSession(ctx, &dispatcherpb.ReopenSessionRequest{SessionId: session})
	if err != nil || reopened.GetSession().GetStatus().GetAdmission() != dispatcherpb.SessionStatus_ADMISSION_OPEN {
		t.Fatalf("reopen: %v %v", reopened, err)
	}
	if _, err := notifications.AppendMailboxEvent(ctx, event); err != nil {
		t.Fatalf("append after reopen: %v", err)
	}
	if _, err := app.CloseSession(ctx, &dispatcherpb.CloseSessionRequest{SessionId: "test-no-such-session"}); status.Code(err) != codes.NotFound {
		t.Fatalf("close of a missing Session: %v", err)
	}
	if _, err := app.CloseSession(ctx, &dispatcherpb.CloseSessionRequest{SessionId: session}); err != nil {
		t.Fatal(err)
	}
	if err := queueStore.EndEnvironment(ctx, environmentUID); err != nil {
		t.Fatal(err)
	}
	if _, err := app.ReopenSession(ctx, &dispatcherpb.ReopenSessionRequest{SessionId: session}); status.Code(err) != codes.FailedPrecondition {
		t.Fatalf("reopen after required Environment deletion: %v", err)
	}
}

type recordingDelivery struct {
	mu       sync.Mutex
	commands []*commandpb.Command
	err      error
}

func (d *recordingDelivery) Deliver(_ context.Context, _ EnvironmentSnapshot, _ string, command *commandpb.Command) (*eventlogpb.EventEntry, error) {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.commands = append(d.commands, command)
	return nil, d.err
}

func (d *recordingDelivery) CreateSession(context.Context, EnvironmentSnapshot, string, *sessionpb.SessionSpec, *string, store.SessionExecution) error {
	return nil
}

func TestCloseBetweenCommandClaimAndForwardingReturnsTheCommandToTheQueue(t *testing.T) {
	for _, previous := range []struct {
		name      string
		attempted bool
	}{{"first attempt", false}, {"earlier attempt", true}} {
		t.Run(previous.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			queueStore, databaseURL := testStoreWithURL(t, 3)
			const sessionID, commandID = "close-delivering-session", "close-delivering-command"
			environment := EnvironmentSnapshot{Name: "environment-m", UID: environmentUID}
			head, err := enqueueWithSession(t, queueStore, ctx, sessionID, environment.UID, input(commandID, "hello"))
			if err != nil {
				t.Fatal(err)
			}
			session, err := queueStore.GetSession(ctx, sessionID)
			if err != nil {
				t.Fatal(err)
			}
			owner := claimSessionOwner(t, queueStore, sessionID)
			if previous.attempted {
				if claimed, err := queueStore.Settle(ctx, commandID, owner, []dispatcherpb.DeliveryState{store.QueueState}, store.DeliveringState, "", nil); err != nil || claimed == nil {
					t.Fatalf("claim command for earlier attempt: %+v, %v", claimed, err)
				}
				if marked, err := queueStore.MarkDeliveryAttempt(ctx, commandID, owner); err != nil || !marked {
					t.Fatalf("mark earlier attempt: %t, %v", marked, err)
				}
				head, err = queueStore.Settle(ctx, commandID, owner, []dispatcherpb.DeliveryState{store.DeliveringState}, store.QueueState, "uncertain response", nil)
				if err != nil || head == nil {
					t.Fatalf("requeue earlier attempt: %+v, %v", head, err)
				}
			}
			deliveryDB := postgres.Open(t, databaseURL)
			deliveryDB.SetMaxOpenConns(1)
			deliveryPID := postgres.BackendPID(t, ctx, deliveryDB)
			closeDB := postgres.Open(t, databaseURL)
			closeDB.SetMaxOpenConns(1)
			closePID := postgres.BackendPID(t, ctx, closeDB)
			closer := store.NewIsolatedStoreForTest(closeDB, 3)
			host := &recordingDelivery{}
			worker := &DeliveryWorker{Store: store.NewIsolatedStoreForTest(deliveryDB, 3), Catalog: testCatalog{environment: environment}, Delivery: host}
			worker.init()
			defer worker.queue.ShutDown()

			gate, err := queueStore.DB.BeginTx(ctx, nil)
			if err != nil {
				t.Fatal(err)
			}
			defer gate.Rollback()
			var gatePID int
			if err := gate.QueryRowContext(ctx, "SELECT pg_backend_pid() FROM dispatch_record WHERE command_id=$1 FOR UPDATE", commandID).Scan(&gatePID); err != nil {
				t.Fatal(err)
			}
			delivered := make(chan bool, 1)
			go func() { delivered <- worker.deliverCommand(ctx, head, environment, owner, session) }()
			postgres.WaitForBlocker(t, ctx, queueStore.DB, deliveryPID, gatePID)
			// The worker is claiming the dispatch under the Session lock. Queue close
			// behind that claim so it acquires the lock before the worker can mark.
			closed := make(chan error, 1)
			go func() {
				_, err := closer.CloseSession(ctx, sessionID, testStoreCaller())
				closed <- err
			}()
			postgres.WaitForBlocker(t, ctx, queueStore.DB, closePID, deliveryPID)
			if err := gate.Commit(); err != nil {
				t.Fatal(err)
			}
			if err := <-closed; err != nil {
				t.Fatal(err)
			}
			if continued := <-delivered; continued || len(host.commands) != 0 {
				t.Fatalf("closed command continued=%t, host calls=%d", continued, len(host.commands))
			}
			held, err := queueStore.GetDispatch(ctx, commandID)
			if err != nil || held.State != store.QueueState || held.DeliveryAttempted != previous.attempted ||
				held.DeliveryBlocker.GetKind() != environmentpb.DeliveryBlockerKind_DELIVERY_BLOCKER_KIND_SESSION_CLOSED {
				t.Fatalf("held command: %+v, %v", held, err)
			}
			if _, err := closer.ReopenSession(ctx, sessionID, testStoreCaller()); err != nil {
				t.Fatal(err)
			}
			// Read the head before any recovery pass takes the lease.
			_, head, err = queueStore.SessionHead(ctx, sessionID)
			if err != nil || head == nil || head.CommandID != commandID || head.DeliveryBlocker != nil {
				t.Fatalf("head after reopen: %+v, %v", head, err)
			}
			if continued := worker.deliverCommand(ctx, head, environment, owner, session); !continued || len(host.commands) != 1 {
				t.Fatalf("reopened command continued=%t, host calls=%d", continued, len(host.commands))
			}
		})
	}
}

type gatedIdentityCatalog struct {
	testCatalog
	lookups        int
	entered        chan struct{}
	continueLookup chan struct{}
}

func (c *gatedIdentityCatalog) GetExecutionIdentity(ctx context.Context, environment EnvironmentSnapshot) (*identitypb.Identity, bool, error) {
	c.lookups++
	if c.lookups == 2 {
		close(c.entered)
		select {
		case <-c.continueLookup:
		case <-ctx.Done():
			return nil, false, ctx.Err()
		}
	}
	return c.testCatalog.GetExecutionIdentity(ctx, environment)
}

func TestCloseDuringFinalIdentityLookupHoldsMaterializationUntilReopen(t *testing.T) {
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	const sessionID = "closing-materialization-session"
	queueStore := testStore(t, 3)
	environment := EnvironmentSnapshot{Name: "environment-materialization", UID: environmentUID}
	if _, err := createSession(queueStore, ctx, sessionID, environment.UID, &sessionpb.SessionSpec{}, nil); err != nil {
		t.Fatal(err)
	}
	catalog := &gatedIdentityCatalog{
		testCatalog: testCatalog{environment: environment}, entered: make(chan struct{}), continueLookup: make(chan struct{}),
	}
	host := &placingRuntime{placed: make(chan store.SessionExecution, 2)}
	worker := &DeliveryWorker{Store: queueStore, Catalog: catalog, Delivery: host}
	worker.init()
	defer worker.queue.ShutDown()
	result := make(chan error, 1)
	go func() { result <- worker.processSession(ctx, sessionID) }()
	select {
	case <-catalog.entered:
	case err := <-result:
		t.Fatalf("delivery exited before the final Identity lookup: %v", err)
	case <-ctx.Done():
		t.Fatal(ctx.Err())
	}
	if _, err := queueStore.CloseSession(ctx, sessionID, testStoreCaller()); err != nil {
		t.Fatal(err)
	}
	close(catalog.continueLookup)
	if err := <-result; err != nil {
		t.Fatal(err)
	}
	if row, err := queueStore.GetSession(ctx, sessionID); err != nil || row.State != store.SessionWaitingState {
		t.Fatalf("held materialization: %+v, %v", row, err)
	}
	if len(host.placed) != 0 {
		t.Fatal("closed Session reached the host")
	}
	if _, err := queueStore.ReopenSession(ctx, sessionID, testStoreCaller()); err != nil {
		t.Fatal(err)
	}
	if err := worker.processSession(ctx, sessionID); err != nil {
		t.Fatal(err)
	}
	if row, err := queueStore.GetSession(ctx, sessionID); err != nil || row.State != store.SessionAcceptedState || len(host.placed) != 1 {
		t.Fatalf("resumed materialization: %+v, %v, host calls=%d", row, err, len(host.placed))
	}
}

func TestClosedSessionTurnIsInterruptedOnceEnvironmentIsReady(t *testing.T) {
	const sessionID = "closed-turn-session"
	activity, err := store.Wire(&dispatcherpb.SessionActivity{
		RecordedAt: timestamppb.Now(),
		Kind: &dispatcherpb.SessionActivity_Observed{Observed: &harnesshostpb.Session{
			SessionId: sessionID, ActiveTurnId: "turn-7",
			Host: &harnesshostpb.Session_EnvironmentHosted{EnvironmentHosted: &harnesshostpb.EnvironmentHostedSession{}},
		}},
	})
	if err != nil {
		t.Fatal(err)
	}
	session := &store.Session{SessionID: sessionID, Placement: placement.EnvironmentHosted, Activity: activity, ActivityLive: true}
	for _, test := range []struct {
		name        string
		session     *store.Session
		environment EnvironmentSnapshot
		deliver     error
		want        []string
	}{
		{"running turn", session, EnvironmentSnapshot{}, nil, []string{"turn-7"}},
		{"Environment not ready, no wake", session, EnvironmentSnapshot{Blocker: "suspended"}, nil, nil},
		{"no activity", &store.Session{SessionID: sessionID, Placement: placement.EnvironmentHosted}, EnvironmentSnapshot{}, nil, nil},
		{"delivery fails and retries", session, EnvironmentSnapshot{}, errors.New("runner down"), []string{"turn-7"}},
	} {
		t.Run(test.name, func(t *testing.T) {
			delivery := &recordingDelivery{err: test.deliver}
			worker := &DeliveryWorker{Delivery: delivery, Logger: slog.Default()}
			worker.init()
			if err := worker.abortClosedTurn(t.Context(), test.session, test.environment); err != nil {
				t.Fatal(err)
			}
			var got []string
			for _, command := range delivery.commands {
				got = append(got, command.GetInterruptTurn().GetTurnId())
			}
			if len(got) != len(test.want) || (len(got) == 1 && got[0] != test.want[0]) {
				t.Fatalf("interrupted turns %v, want %v", got, test.want)
			}
			if len(got) == 1 && delivery.commands[0].GetCommandId() != "close-abort:"+sessionID+":turn-7" {
				t.Fatalf("command ID %q does not name the Session and turn", delivery.commands[0].GetCommandId())
			}
		})
	}
}
