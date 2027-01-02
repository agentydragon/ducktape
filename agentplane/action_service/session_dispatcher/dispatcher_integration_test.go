package sessions

import (
	"context"
	"encoding/json"
	"slices"
	"strconv"
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/action_service/internal/store"
	"github.com/agentydragon/ducktape/agentplane/action_service/testing/serviceexec"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/api/environmentpb"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/client/access"
	dispatcherpb "github.com/agentydragon/ducktape/agentplane/controlplane/session_dispatcher/api/session_dispatcherpb"
	"github.com/agentydragon/ducktape/agentplane/controlplane/session_dispatcher/dispatcher"
	"github.com/agentydragon/ducktape/agentplane/controlplane/session_dispatcher/dispatcherconfig"
	"github.com/agentydragon/ducktape/agentplane/grpc/actionstatus"
	"github.com/agentydragon/ducktape/agentplane/grpc/svidclient"
	"github.com/agentydragon/ducktape/agentplane/identity/auth"
	workloadgrpc "github.com/agentydragon/ducktape/agentplane/identity/auth/grpc"
	workloadauthtesting "github.com/agentydragon/ducktape/agentplane/identity/auth/testing"
	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	transporttesting "github.com/agentydragon/ducktape/agentplane/net/peertls/testing"
	policyservicetesting "github.com/agentydragon/ducktape/agentplane/policy/testing/policyservice"
	identitypb "github.com/agentydragon/ducktape/agentplane/proto/identity"
	sessionpb "github.com/agentydragon/ducktape/agentplane/proto/session"
	"github.com/agentydragon/ducktape/agentplane/testing/grpcserver"
	"github.com/agentydragon/ducktape/agentplane/testing/kubeapiserver"
	"github.com/agentydragon/ducktape/agentplane/testing/postgres"
	"github.com/google/uuid"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials"
	grpcstatus "google.golang.org/grpc/status"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
	"k8s.io/apimachinery/pkg/util/sets"
)

const integrationNamespace = "test-delegation-environments"

// identityEnvironment is one live Environment naming an Identity.
type identityEnvironment struct {
	snapshot    dispatcher.EnvironmentSnapshot
	environment *environmentpb.EnvironmentDescriptor
	identity    *identitypb.Identity
}

type identityEnvironments map[string]identityEnvironment

func (s identityEnvironments) GetEnvironmentSnapshot(_ context.Context, uid string) (dispatcher.EnvironmentSnapshot, bool, error) {
	for _, item := range s {
		if item.snapshot.UID == uid {
			return item.snapshot, true, nil
		}
	}
	return dispatcher.EnvironmentSnapshot{}, false, nil
}

func (s identityEnvironments) GetEnvironment(_ context.Context, target dispatcher.EnvironmentSnapshot) (*environmentpb.EnvironmentDescriptor, bool, error) {
	item, found := s[target.Name]
	if !found || target.Name != item.snapshot.Name || target.UID != item.snapshot.UID {
		return nil, false, nil
	}
	return item.environment, item.environment != nil, nil
}

func (s identityEnvironments) GetExecutionIdentity(_ context.Context, target dispatcher.EnvironmentSnapshot) (*identitypb.Identity, bool, error) {
	item, found := s[target.Name]
	if !found || target.UID != item.snapshot.UID {
		return nil, false, nil
	}
	return item.identity, true, nil
}

// recordingDispatcher observes the authenticated boundary, after the shared middleware has
// verified the service credential and decoded the executor's Identity and Action metadata.
type recordingDispatcher struct {
	*dispatcher.Service
	submissions chan auth.Admission
}

func (s *recordingDispatcher) SubmitInput(ctx context.Context, request *dispatcherpb.SubmitInputRequest) (*dispatcherpb.SubmitInputResponse, error) {
	admitted, err := auth.Admitted(ctx)
	if err != nil {
		return nil, err
	}
	s.submissions <- admitted
	return s.Service.SubmitInput(ctx, request)
}

// An Identity's Session-delegation Actions run through this executor against a real Dispatcher,
// which authorizes them as that Identity: its own Session's input is queued, recorded as the
// Action Service acting for it, and cancellable; another Identity's Session and opening a
// Session are refused.
func TestAnIdentitysSessionActionsSucceedAgainstTheDispatcher(t *testing.T) {
	api := kubeapiserver.StartForTest(t)
	const policyNamespace = "test-delegation-policies"
	policy := policyservicetesting.New(t, policyNamespace, peertls.ActionsURI)
	owner := workloadauthtesting.NewWorkload(t, api, policy, integrationNamespace, "test-delegating-identity")
	ownerIdentity := &identitypb.Identity{Name: owner.Identity.Name, Uid: string(owner.Identity.UID)}
	other := workloadauthtesting.NewWorkload(t, api, policy, integrationNamespace, "test-other-identity")
	inventory := identityEnvironments{}
	environmentRules := access.NewIndex()
	for _, workload := range []workloadauthtesting.Workload{owner, other} {
		snapshot := dispatcher.EnvironmentSnapshot{Name: workload.Environment.Name, UID: string(workload.Environment.UID)}
		identity := &identitypb.Identity{Name: workload.Identity.Name, Uid: string(workload.Identity.UID)}
		environment := &environmentpb.EnvironmentDescriptor{
			Name: snapshot.Name, Uid: snapshot.UID,
			IdentityUid:   proto.String(identity.GetUid()),
			Configuration: &environmentpb.EnvironmentConfiguration{Running: true},
		}
		inventory[snapshot.Name] = identityEnvironment{snapshot: snapshot, environment: environment, identity: identity}
		environmentRules.PutIdentity(workload.Identity.UID)
	}
	snapshot := inventory[owner.Environment.Name].snapshot
	foreignEnvironment := inventory[other.Environment.Name].snapshot
	identities := policy.View()
	var methods []string
	for method := range dispatcher.Methods(auth.Rule{}) {
		methods = append(methods, method)
	}
	rule, err := auth.Services([]string{peertls.ActionsURI, peertls.AppURI})
	if err != nil {
		t.Fatal(err)
	}
	served, err := dispatcher.Methods(rule).WithServiceDelegation(methods, []auth.ServiceDelegator{{SPIFFEID: peertls.ActionsURI}}, identities)
	if err != nil {
		t.Fatal(err)
	}
	appOnly, err := auth.Services([]string{peertls.AppURI})
	if err != nil {
		t.Fatal(err)
	}
	served[dispatcherpb.SessionDispatcherService_SetupThreadSubscription_FullMethodName] = appOnly
	service := dispatcher.NewIsolatedServiceForTest(postgres.Open(t, dispatcherDatabase.Clone(t)), 10, identities.LookupUID)
	service.DispatcherServices = sets.New(peertls.ActionsURI, peertls.AppURI)
	service.WatchLease = 10 * time.Second
	service.MailboxNoticeDebounce.MaxWait = time.Minute
	service.MailboxNoticeDebounce.BatchableMaxWait = time.Minute
	service.SubscriptionLimits = &dispatcherconfig.SubscriptionLimits{ActivePerSession: proto.Int32(2), SessionsPerIdentity: proto.Int32(1)}
	service.Environments = inventory
	service.EnvironmentRules = environmentRules
	service.PolicyReady = func() error { return nil }
	recording := &recordingDispatcher{Service: service, submissions: make(chan auth.Admission, 2)}
	ca := transporttesting.NewCA(t)
	serverTLS, err := ca.Issue(t, peertls.SessionDispatcherURI).WorkloadServerTLSConfigWithServices(peertls.SessionDispatcherURI, true)
	if err != nil {
		t.Fatal(err)
	}
	server := grpc.NewServer(append(served.ServerOptions(time.Second), grpc.Creds(credentials.NewTLS(serverTLS)), grpc.ChainUnaryInterceptor(actionstatus.Mark))...)
	dispatcherpb.RegisterSessionDispatcherServiceServer(server, recording)
	serverAddr := grpcserver.Serve(t, server)
	actionsTLS := ca.IssueClientTLS(t, peertls.ActionsURI, peertls.SessionDispatcherURI)
	connection, err := workloadgrpc.DialDelegated(serverAddr, 10*time.Second, actionsTLS, workloadgrpc.ClientInterceptors{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = connection.Close() })
	appTLS := ca.IssueClientTLS(t, peertls.AppURI, peertls.SessionDispatcherURI)
	appConnection, err := svidclient.Dial(serverAddr, 10*time.Second, appTLS)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = appConnection.Close() })
	app := dispatcherpb.NewSessionDispatcherServiceClient(appConnection)
	executor, err := serviceexectest.Compile(&dispatcherpb.SessionDispatcherService_ServiceDesc, connection)
	if err != nil {
		t.Fatal(err)
	}

	seed := func(target dispatcher.EnvironmentSnapshot) string {
		t.Helper()
		sessionID := uuid.NewString()
		spec := &sessionpb.SessionSpec{Placement: &sessionpb.SessionPlacement{Kind: &sessionpb.SessionPlacement_EnvironmentHosted{EnvironmentHosted: &sessionpb.EnvironmentHostedPlacement{
			EnvironmentUid: target.UID, Harness: sessionpb.Harness_HARNESS_CODEX,
		}}}}
		created, err := app.CreateSession(t.Context(), &dispatcherpb.CreateSessionRequest{SessionId: sessionID, Spec: spec, IdentityUid: new(inventory[target.Name].identity.GetUid())})
		if err != nil {
			t.Fatalf("seed Session through Dispatcher: %v", err)
		}
		if created.GetSession().GetIdentity().GetUid() != inventory[target.Name].identity.GetUid() {
			t.Fatalf("seed Session executed as %v", created.GetSession().GetIdentity())
		}
		return sessionID
	}
	owned := seed(snapshot)
	foreign := seed(foreignEnvironment)

	caller := store.IdentityCaller{Identity: store.Identity{Name: ownerIdentity.GetName(), UID: ownerIdentity.GetUid()}}
	run := func(action string, args map[string]any) (store.ExecutionOutcome, store.ExecutionRequest) {
		t.Helper()
		encoded, err := json.Marshal(args)
		if err != nil {
			t.Fatal(err)
		}
		request := store.ExecutionRequest{
			RequestID: uuid.New(), ExecutionID: uuid.New(), Arguments: encoded, Caller: caller,
			Action: store.ActionIdentity{Group: "sessions", Name: action},
		}
		outcome, err := executor.Attempt(t.Context(), request)
		if err != nil {
			t.Fatalf("%s: %v", action, err)
		}
		return outcome, request
	}
	command := uuid.NewString()

	submitted, request := run("SubmitInput", map[string]any{
		"session_id": owned, "command_id": command, "text": "Do the requested work.",
	})
	if submitted.State != store.ExecutionSucceeded {
		t.Fatalf("SubmitInput for the Identity's Session: %+v", submitted)
	}
	received, ok := (<-recording.submissions).(auth.DelegatedServiceIdentityAdmission)
	if !ok || received.Actor.SPIFFEID != peertls.ActionsURI || received.EffectiveCaller.Name != ownerIdentity.GetName() || received.EffectiveCaller.UID != ownerIdentity.GetUid() ||
		received.Provenance.GetAction().GetRequestId() != request.RequestID.String() || received.Provenance.GetAction().GetExecutionId() != request.ExecutionID.String() {
		t.Fatalf("Dispatcher received admission %#v, want Actions acting for %v in request %v execution %v", received, ownerIdentity, request.RequestID, request.ExecutionID)
	}
	queued, err := app.GetDispatch(t.Context(), &dispatcherpb.GetDispatchRequest{CommandId: command})
	if err != nil || queued.GetDispatch().GetSessionId() != owned || queued.GetDispatch().GetState() != dispatcherpb.DeliveryState_DELIVERY_STATE_QUEUED_IN_DISPATCHER {
		t.Fatalf("queued input receipt: %v %v", queued, err)
	}

	read := func(action string, args map[string]any, response proto.Message) {
		t.Helper()
		outcome, _ := run(action, args)
		if outcome.State != store.ExecutionSucceeded {
			t.Fatalf("%s: %+v", action, outcome)
		}
		if err := protojson.Unmarshal(outcome.Result, response); err != nil {
			t.Fatalf("%s returned an invalid Dispatcher response: %v", action, err)
		}
	}
	record := &dispatcherpb.GetSessionResponse{}
	read("GetSession", map[string]any{"session_id": owned}, record)
	if record.GetSession().GetSessionId() != owned || record.GetSession().GetStatus() == nil {
		t.Fatalf("Dispatcher Session record = %v", record)
	}
	notFound := func(out store.ExecutionOutcome) bool {
		var result actionstatus.Result
		return out.State == store.ExecutionSucceeded && json.Unmarshal(out.Result, &result) == nil && result.RPCError.Code == "NOT_FOUND"
	}
	if hidden, _ := run("GetSession", map[string]any{"session_id": foreign}); !notFound(hidden) {
		t.Fatalf("foreign Session lookup = %+v", hidden)
	}
	event := &dispatcherpb.MailboxEvent{Provider: "threads", SourceEventKey: "change-1", Payload: []byte("payload")}
	if _, err := app.AppendMailboxEvent(t.Context(), &dispatcherpb.AppendMailboxEventRequest{SessionId: owned, Event: event}); err != nil {
		t.Fatal(err)
	}
	inbox := &dispatcherpb.ReadMailboxResponse{}
	read("ReadMailbox", map[string]any{"session_id": owned, "after_cursor": "0"}, inbox)
	if len(inbox.Entries) != 1 || !proto.Equal(inbox.Entries[0].GetEvent(), event) || inbox.GetMailbox().GetAcknowledged() != 0 {
		t.Fatalf("ReadMailbox = %v", inbox)
	}
	ack := &dispatcherpb.AcknowledgeMailboxResponse{}
	read("AcknowledgeMailbox", map[string]any{"session_id": owned, "through_cursor": "1"}, ack)
	status := &dispatcherpb.GetMailboxStatusResponse{}
	read("GetMailboxStatus", map[string]any{"session_id": owned}, status)
	if ack.GetMailbox().GetAcknowledged() != 1 || status.GetStatus().GetMailbox().GetAcknowledged() != 1 {
		t.Fatalf("acknowledgement = %v, status = %v", ack, status)
	}
	for _, action := range []string{"ReadMailbox", "GetMailboxStatus", "AcknowledgeMailbox"} {
		args := map[string]any{"session_id": foreign}
		if action == "AcknowledgeMailbox" {
			args["through_cursor"] = "1"
		}
		if hidden, _ := run(action, args); !notFound(hidden) {
			t.Fatalf("%s for another Identity's mailbox = %+v", action, hidden)
		}
	}
	watch := func(sessionID, ownerUID string) *dispatcherpb.MailboxSubscription {
		t.Helper()
		result, err := app.SetupThreadSubscription(t.Context(), &dispatcherpb.SetupThreadSubscriptionRequest{
			SessionId: sessionID, ExpectedIdentityUid: ownerUID, ThreadId: uuid.NewString(),
		})
		if err != nil {
			t.Fatal(err)
		}
		return result.Subscription
	}
	second := seed(snapshot)
	const turnEnded = "SESSION_EVENT_NAME_TURN_ENDED"
	createWatch := func(inbox, target string) map[string]any {
		return map[string]any{
			"session_id": inbox, "idempotency_key": "watch-" + target,
			"source": map[string]any{"session": map[string]any{
				"session_id": target, "events": []string{turnEnded},
			}},
		}
	}
	if hidden, _ := run("CreateSubscription", createWatch(owned, foreign)); !notFound(hidden) {
		t.Fatalf("watch inaccessible Session from own inbox = %+v", hidden)
	}
	firstWatch := watch(owned, ownerIdentity.Uid)
	create := createWatch(owned, second)
	created := &dispatcherpb.CreateSubscriptionResponse{}
	read("CreateSubscription", create, created)
	nextWatch := created.Subscription
	source := nextWatch.GetSource().GetSession()
	events := source.GetEvents()
	if source.GetSessionId() != second || len(events) != 1 || events[0].String() != turnEnded || nextWatch.Accepted != nil {
		t.Fatalf("expected pending Session watch, got %v", nextWatch)
	}
	retry := &dispatcherpb.CreateSubscriptionResponse{}
	read("CreateSubscription", create, retry)
	if !proto.Equal(created, retry) {
		t.Fatalf("create retry = %v, want %v", retry, created)
	}
	page := &dispatcherpb.ListSubscriptionsResponse{}
	read("ListSubscriptions", map[string]any{"session_id": owned, "after_version": strconv.FormatInt(firstWatch.Version, 10)}, page)
	if len(page.Subscriptions) != 1 || !proto.Equal(page.Subscriptions[0], nextWatch) {
		t.Fatalf("subscriptions after version %d = %v, want only %v", firstWatch.Version, page, nextWatch)
	}
	detail := &dispatcherpb.GetSubscriptionResponse{}
	read("GetSubscription", map[string]any{"session_id": owned, "subscription_id": page.Subscriptions[0].SubscriptionId}, detail)
	if !proto.Equal(detail.Subscription, nextWatch) {
		t.Fatalf("GetSubscription = %v, want %v", detail, nextWatch)
	}
	ref := func(sub *dispatcherpb.MailboxSubscription) map[string]any {
		return map[string]any{"session_id": sub.SessionId, "subscription_id": sub.SubscriptionId}
	}
	renew := func(sub *dispatcherpb.MailboxSubscription) map[string]any {
		return map[string]any{"subscription": ref(sub), "version": strconv.FormatInt(sub.Version, 10), "lifetime_days": 14}
	}
	renewed := &dispatcherpb.RenewSubscriptionResponse{}
	read("RenewSubscription", renew(detail.Subscription), renewed)
	if renewed.GetSubscription().GetVersion() <= nextWatch.Version || !renewed.Subscription.ExpiresAt.AsTime().After(nextWatch.ExpiresAt.AsTime()) {
		t.Fatalf("renewed watch = %v, previous = %v", renewed, nextWatch)
	}
	stale, _ := run("RenewSubscription", renew(nextWatch))
	var failure actionstatus.Result
	if stale.State != store.ExecutionSucceeded || json.Unmarshal(stale.Result, &failure) != nil || failure.RPCError.Code != "ABORTED" {
		t.Fatalf("renewal with stale version = %+v", stale)
	}
	stopped := &dispatcherpb.CancelSubscriptionResponse{}
	read("CancelSubscription", ref(nextWatch), stopped)
	read("GetSubscription", ref(firstWatch), detail)
	if !stopped.GetSubscription().GetCancelled() || !proto.Equal(firstWatch, detail.Subscription) {
		t.Fatalf("cancelled watch = %v, unrelated watch = %v", stopped, detail)
	}
	foreignWatch := watch(foreign, string(other.Identity.UID))
	direct, err := svidclient.Dial(serverAddr, 10*time.Second, actionsTLS)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = direct.Close() })
	actions := dispatcherpb.NewSessionDispatcherServiceClient(direct)
	unkeyed := proto.CloneOf(foreignWatch)
	unkeyed.IdempotencyKey = ""
	listed, err := actions.ListSubscriptions(t.Context(), &dispatcherpb.ListSubscriptionsRequest{SessionId: foreign})
	if err != nil || len(listed.Subscriptions) != 1 || !proto.Equal(listed.Subscriptions[0], unkeyed) {
		t.Fatalf("list as Actions service = %v, %v; want only %v", listed, err, unkeyed)
	}
	if _, err := actions.GetSubscription(t.Context(), &dispatcherpb.GetSubscriptionRequest{SessionId: foreign, SubscriptionId: foreignWatch.SubscriptionId}); grpcstatus.Code(err) != codes.PermissionDenied {
		t.Fatalf("get as Actions service: %v", err)
	}
	if hidden, _ := run("ListSubscriptions", map[string]any{"session_id": foreign}); !notFound(hidden) {
		t.Fatalf("another Identity's subscriptions = %+v", hidden)
	}
	for action, args := range map[string]map[string]any{
		"GetSubscription":    ref(foreignWatch),
		"CreateSubscription": createWatch(foreign, second),
		"RenewSubscription":  renew(foreignWatch),
		"CancelSubscription": ref(foreignWatch),
	} {
		if hidden, _ := run(action, args); !notFound(hidden) {
			t.Fatalf("%s for another Identity's inbox = %+v", action, hidden)
		}
	}
	dispatch := &dispatcherpb.GetDispatchResponse{}
	read("GetDispatch", map[string]any{"command_id": command}, dispatch)
	if !proto.Equal(queued, dispatch) {
		t.Fatalf("Action returned %v, want Dispatcher response %v", dispatch, queued)
	}
	var visible []string
	args := map[string]any{"limit": 1}
	for range 2 {
		page := &dispatcherpb.ListSessionsResponse{}
		read("ListSessions", args, page)
		if len(page.Sessions) != 1 {
			t.Fatalf("Dispatcher page = %v", page)
		}
		visible = append(visible, page.Sessions[0].GetSessionId())
		args["page_token"] = page.NextPageToken
	}
	wantIDs := []string{owned, second}
	slices.Sort(wantIDs)
	if !slices.Equal(visible, wantIDs) || args["page_token"] != "" {
		t.Fatalf("visible Session IDs = %v, final token = %v", visible, args["page_token"])
	}

	if refused, _ := run("SubmitInput", map[string]any{"session_id": foreign, "command_id": uuid.NewString(), "text": "foreign"}); !notFound(refused) {
		t.Fatalf("SubmitInput for another Identity's Session: %+v", refused)
	}
	foreignCommand := uuid.NewString()
	if _, err := app.ChangeModel(t.Context(), &dispatcherpb.ChangeModelRequest{
		SessionId: foreign, CommandId: foreignCommand, Model: "test-model",
	}); err != nil {
		t.Fatal(err)
	}
	if refused, _ := run("CancelDispatch", map[string]any{"command_id": foreignCommand}); !notFound(refused) {
		t.Fatalf("CancelDispatch for another Identity's command: %+v", refused)
	}
	if receipt, err := app.GetDispatch(t.Context(), &dispatcherpb.GetDispatchRequest{CommandId: foreignCommand}); err != nil || receipt.GetDispatch().GetState() != dispatcherpb.DeliveryState_DELIVERY_STATE_QUEUED_IN_DISPATCHER {
		t.Fatalf("foreign command after denied cancellation: %v %v", receipt, err)
	}
	cancelled := &dispatcherpb.CancelDispatchResponse{}
	read("CancelDispatch", map[string]any{"command_id": command}, cancelled)
	if cancelled.GetDispatch().GetState() != dispatcherpb.DeliveryState_DELIVERY_STATE_CANCELLED_IN_DISPATCHER {
		t.Fatalf("CancelDispatch of the Identity's own command: %v", cancelled)
	}
}
