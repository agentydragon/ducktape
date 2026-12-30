package dispatcher

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/controlplane/session_dispatcher/dispatcherconfig"
	"github.com/agentydragon/ducktape/agentplane/policy/client/sessionaccess"
	testwakeups "github.com/agentydragon/ducktape/agentplane/testing/wakeups"

	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/client/access"
	dispatcherpb "github.com/agentydragon/ducktape/agentplane/controlplane/session_dispatcher/api/session_dispatcherpb"
	"github.com/agentydragon/ducktape/agentplane/controlplane/session_dispatcher/internal/store"
	"github.com/agentydragon/ducktape/agentplane/identity/auth"
	workloadgrpc "github.com/agentydragon/ducktape/agentplane/identity/auth/grpc"
	workloadauthtesting "github.com/agentydragon/ducktape/agentplane/identity/auth/testing"
	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	transporttesting "github.com/agentydragon/ducktape/agentplane/net/peertls/testing"
	"github.com/agentydragon/ducktape/agentplane/policy/api/policypb"
	resourcepb "github.com/agentydragon/ducktape/agentplane/policy/api/resourcev1"
	policyservicetesting "github.com/agentydragon/ducktape/agentplane/policy/testing/policyservice"
	delegationpb "github.com/agentydragon/ducktape/agentplane/proto/delegation"
	identitypb "github.com/agentydragon/ducktape/agentplane/proto/identity"
	sessionpb "github.com/agentydragon/ducktape/agentplane/proto/session"
	"github.com/agentydragon/ducktape/agentplane/testing/grpcserver"
	"github.com/agentydragon/ducktape/agentplane/testing/kubeapiserver"
	"github.com/google/uuid"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
	"k8s.io/apimachinery/pkg/util/sets"
)

// A platform component acting for an Identity, through the delegated client the Action Service
// uses, acts on exactly the Sessions recorded with that live Identity incarnation, as the
// Identity's own workload would, and opens none. The actor being a privileged Dispatcher caller
// widens nothing.
func TestDelegatedIdentityActsOnlyOnItsIdentitysSessions(t *testing.T) {
	api := kubeapiserver.StartForTest(t)
	const policyNamespace = "test-delegated-identity-policies"
	policy := policyservicetesting.New(t, policyNamespace, peertls.SessionDispatcherURI)
	owner := workloadauthtesting.NewWorkload(t, api, policy, caller.Namespace, "delegated-identity-owner")
	other := workloadauthtesting.NewWorkload(t, api, policy, caller.Namespace, "delegated-identity-other")
	ownerIdentity := &identitypb.Identity{Name: owner.Identity.Name, Uid: string(owner.Identity.UID)}
	otherIdentity := &identitypb.Identity{Name: other.Identity.Name, Uid: string(other.Identity.UID)}
	ownerEnvironment := EnvironmentSnapshot{Name: owner.Environment.Name, UID: string(owner.Environment.UID)}
	inventory := &authorityInventory{snapshot: ownerEnvironment, identity: ownerIdentity}
	sessionRules := sessionaccess.NewIndex()
	sessionRules.PutIdentity(other.Identity.UID)
	sessionRules.PutIdentity(owner.Identity.UID)
	rules := access.NewIndex()
	rules.PutIdentity(owner.Identity.UID)
	rules.PutIdentity(other.Identity.UID)
	var policyError error

	const actor = peertls.ActionsURI
	identities := policy.View()
	var delegated []string
	for method := range Methods(auth.Rule{}) {
		delegated = append(delegated, method)
	}
	rule, err := auth.Services([]string{actor})
	if err != nil {
		t.Fatal(err)
	}
	methods, err := Methods(rule).WithServiceDelegation(delegated, []auth.ServiceDelegator{{SPIFFEID: actor}}, identities)
	if err != nil {
		t.Fatal(err)
	}
	queueStore, databaseURL := testStoreWithURL(t, 10)
	hub := testwakeups.NewHub(t, databaseURL, store.NotifyChannel)
	ca := transporttesting.NewCA(t)
	serverTLS, err := ca.Issue(t, peertls.SessionDispatcherURI).WorkloadServerTLSConfigWithServices(peertls.SessionDispatcherURI, true)
	if err != nil {
		t.Fatal(err)
	}
	server := grpc.NewServer(append(methods.ServerOptions(time.Second), grpc.Creds(credentials.NewTLS(serverTLS)))...)
	dispatcherpb.RegisterSessionDispatcherServiceServer(server, &Service{
		MailboxLimits: store.MailboxLimits{MessageBodyBytes: 1024, UnacknowledgedMessagesPerSender: 4},
		IdentityNames: identities.LookupUID, EnvironmentNames: environmentNames(ownerEnvironment),
		Store: queueStore, DispatcherServices: sets.New(actor), Environments: inventory,
		SessionRules: sessionRules, EnvironmentRules: rules, PolicyReady: func() error { return policyError },
		Hub: hub, WatchLease: 10 * time.Second, CentralTarget: &dispatcherconfig.CentralSampler{Target: proto.String("sampler.example:8080")},
	})
	serverAddr := grpcserver.Serve(t, server)
	clientTLS := ca.IssueClientTLS(t, actor, peertls.SessionDispatcherURI)
	connection, err := workloadgrpc.DialDelegated(serverAddr, 10*time.Second, clientTLS, workloadgrpc.ClientInterceptors{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = connection.Close() })
	client := dispatcherpb.NewSessionDispatcherServiceClient(connection)
	requestID, executionID := uuid.NewString(), uuid.NewString()
	actingFor := func(identity *identitypb.Identity) context.Context {
		t.Helper()
		ctx, err := workloadgrpc.WithDelegation(t.Context(), &delegationpb.Delegation{
			EffectiveCaller: &delegationpb.Delegation_Identity{Identity: identity},
			Provenance:      &delegationpb.Delegation_Action{Action: &delegationpb.ActionProvenance{RequestId: requestID, ExecutionId: executionID}},
		})
		if err != nil {
			t.Fatal(err)
		}
		return ctx
	}

	seed := func(environment EnvironmentSnapshot, execution store.SessionExecution, creator store.Caller) string {
		t.Helper()
		sessionID, spec := uuid.NewString(), &sessionpb.SessionSpec{}
		if _, err := createSessionForCaller(queueStore, t.Context(), sessionID, environment.UID,
			spec, nil, execution.Identity, creator); err != nil {
			t.Fatalf("seed Session: %v", err)
		}
		return sessionID
	}
	owned := seed(ownerEnvironment, store.SessionExecution{Identity: ownerIdentity},
		store.IdentityCaller{Identity: ownerIdentity, Proof: store.IdentitySVID{}})
	otherEnvironment := EnvironmentSnapshot{Name: other.Environment.Name, UID: string(other.Environment.UID)}
	otherSession := seed(otherEnvironment, store.SessionExecution{Identity: otherIdentity},
		store.IdentityCaller{Identity: otherIdentity, Proof: store.IdentitySVID{}})
	platformSession := seed(ownerEnvironment, store.SessionExecution{Identity: otherIdentity}, testStoreCaller())

	t.Run("delegated mailbox sender", func(t *testing.T) {
		req := &dispatcherpb.AppendMailboxMessageRequest{SessionId: owned, Message: &dispatcherpb.MailboxMessage{Body: "ready", IdempotencyKey: "ready"}}
		if _, err := client.AppendMailboxMessage(actingFor(otherIdentity), req); status.Code(err) != codes.PermissionDenied {
			t.Fatalf("ungranted sender: %v", err)
		}
		req.Message.Sender = otherIdentity
		if _, err := client.AppendMailboxMessage(actingFor(ownerIdentity), req); status.Code(err) != codes.InvalidArgument {
			t.Fatalf("forged sender: %v", err)
		}
		req.Message.Sender = nil
		first, err := client.AppendMailboxMessage(actingFor(ownerIdentity), req)
		sent := first.GetEntry().GetMessage()
		if err != nil || !proto.Equal(sent.GetSender(), ownerIdentity) || sent.GetSenderEnvironmentName() != "" || sent.GetSenderEnvironmentUid() != "" {
			t.Fatalf("delegated sender: %v %v", first, err)
		}
		if again, err := client.AppendMailboxMessage(actingFor(ownerIdentity), req); err != nil || !proto.Equal(first, again) {
			t.Fatalf("replay: %v %v", again, err)
		}
		get := &dispatcherpb.GetMailboxMessageRequest{MessageId: sent.GetMessageId()}
		if _, err := client.GetMailboxMessage(actingFor(otherIdentity), get); status.Code(err) != codes.NotFound {
			t.Fatalf("foreign receipt: %v", err)
		}
		if receipt, err := client.GetMailboxMessage(actingFor(ownerIdentity), get); err != nil || receipt.GetMessage().GetSessionId() != owned {
			t.Fatalf("own receipt: %v %v", receipt, err)
		}
	})

	const command = "delegated-identity-input"
	wantCommand := input(command, "owned")
	if got, err := client.SubmitInput(actingFor(ownerIdentity), &dispatcherpb.SubmitInputRequest{
		CommandId: command, SessionId: owned, Text: "owned",
	}); err != nil || got.GetDispatch().GetCommandId() != command || got.GetDispatch().GetCommand() != nil {
		t.Fatalf("delegated Identity SubmitInput: %v, %v", got, err)
	}
	queued, err := queueStore.GetDispatch(t.Context(), command)
	if err != nil {
		t.Fatal(err)
	}
	recorded, ok := queued.Attribution.(*store.ServiceAttribution)
	if !ok || recorded.ActorSPIFFEID != actor || !store.SameIdentity(recorded.Identity, ownerIdentity) ||
		recorded.Action == nil || *recorded.Action != (store.ActionCorrelation{RequestID: requestID, ExecutionID: executionID}) {
		t.Fatalf("Dispatch attribution = %#v", queued.Attribution)
	}
	if got, err := client.GetSession(actingFor(ownerIdentity), &dispatcherpb.GetSessionRequest{SessionId: owned}); err != nil || got.GetSession().GetSessionId() != owned {
		t.Fatalf("delegated Identity GetSession: %v, %v", got, err)
	}
	if got, err := client.GetDispatch(actingFor(ownerIdentity), &dispatcherpb.GetDispatchRequest{CommandId: command}); err != nil || !proto.Equal(got.GetDispatch().GetCommand(), wantCommand) {
		t.Fatalf("delegated Identity GetDispatch: %v, %v", got, err)
	}
	if _, err := client.GetDispatch(actingFor(otherIdentity), &dispatcherpb.GetDispatchRequest{CommandId: command}); status.Code(err) != codes.NotFound {
		t.Fatalf("foreign GetDispatch: %v", err)
	}
	page := func(identity *identitypb.Identity) (*dispatcherpb.ListSessionDispatchesResponse, error) {
		return client.ListSessionDispatches(actingFor(identity), &dispatcherpb.ListSessionDispatchesRequest{SessionId: owned})
	}
	summarizes := func(page *dispatcherpb.ListSessionDispatchesResponse) bool {
		return slices.ContainsFunc(page.GetDispatches(), func(d *dispatcherpb.Dispatch) bool {
			return d.GetCommandId() == command && d.GetCommand() == nil
		})
	}
	if got, err := page(ownerIdentity); err != nil || !summarizes(got) {
		t.Fatalf("summary page: %v, %v", got, err)
	}
	if _, err := page(otherIdentity); status.Code(err) != codes.NotFound {
		t.Fatalf("foreign summaries: %v", err)
	}
	listed, err := client.ListSessions(actingFor(ownerIdentity), &dispatcherpb.ListSessionsRequest{})
	if err != nil || len(listed.GetSessions()) != 1 || listed.GetSessions()[0].GetSessionId() != owned {
		t.Fatalf("delegated Identity ListSessions = %v, %v; want only its Session", listed, err)
	}
	for _, foreign := range []string{otherSession, platformSession} {
		if _, err := client.GetSession(actingFor(ownerIdentity), &dispatcherpb.GetSessionRequest{SessionId: foreign}); status.Code(err) != codes.NotFound {
			t.Fatalf("delegated Identity read a Session it does not own: %v", err)
		}
		if _, err := client.SubmitInput(actingFor(ownerIdentity), &dispatcherpb.SubmitInputRequest{
			CommandId: uuid.NewString(), SessionId: foreign, Text: "foreign",
		}); status.Code(err) != codes.NotFound || status.Convert(err).Message() != "target Session or Environment may not exist, or you may lack permission to submit input; to reply to a Session inbox, use agentplane notifications send" {
			t.Fatalf("delegated input to another Identity's Session should be refused with an inbox hint: %v", err)
		}
	}
	if _, err := client.CancelDispatch(actingFor(otherIdentity), &dispatcherpb.CancelDispatchRequest{CommandId: command}); status.Code(err) != codes.NotFound {
		t.Fatalf("acting for another Identity cancelled the Session's command: %v", err)
	}
	if _, err := client.CreateSession(actingFor(ownerIdentity), nativeCreateRequest(uuid.NewString(), ownerEnvironment.UID, ownerIdentity)); status.Code(err) != codes.PermissionDenied {
		t.Fatalf("delegated Identity CreateSession on its own Environment: %v, want PermissionDenied", err)
	}

	sessionPolicySetUID := uuid.NewString()
	grant := func(op resourcepb.SessionAccess_Operation) {
		sessionRules.PutPolicySet(&policypb.PolicySet{Identity: &policypb.PolicyResourceIdentity{Name: "sessions", Uid: sessionPolicySetUID}, Spec: &resourcepb.PolicySetSpec{Grants: []*resourcepb.Grant{{Permission: &resourcepb.Grant_Session{Session: &resourcepb.SessionAccess{Operations: []resourcepb.SessionAccess_Operation{op}, TargetIdentity: &resourcepb.SessionIdentity{Uid: owner.Identity.UID}}}}}}})
	}
	bind := func() {
		sessionRules.PutBinding(&policypb.PolicyBinding{
			Identity: &policypb.PolicyResourceIdentity{Name: "sessions"},
			Spec: &resourcepb.PolicyBindingSpec{
				Subject:       &resourcepb.Subject{Selector: &resourcepb.Subject_Identity{Identity: &resourcepb.IdentityRef{Uid: otherIdentity.GetUid()}}},
				PolicySetRefs: []*resourcepb.SetReference{{Uid: sessionPolicySetUID}},
			},
		})
	}
	bind()
	grant(resourcepb.SessionAccess_OPERATION_READ)
	if got, err := page(otherIdentity); err != nil || !summarizes(got) {
		t.Fatalf("read grant did not expose the dispatch: %v, %v", got, err)
	}
	if _, err := client.CancelDispatch(actingFor(otherIdentity), &dispatcherpb.CancelDispatchRequest{CommandId: command}); status.Code(err) != codes.NotFound {
		t.Fatalf("read-only cancellation: %v, want NotFound", err)
	}
	req := &dispatcherpb.SubmitInputRequest{SessionId: owned, CommandId: uuid.NewString(), Text: "shared"}
	if _, err := client.SubmitInput(actingFor(otherIdentity), req); status.Code(err) != codes.NotFound {
		t.Fatalf("read-only input: %v", err)
	}
	grant(resourcepb.SessionAccess_OPERATION_CONTROL)
	if _, err := client.SubmitInput(actingFor(otherIdentity), req); err != nil {
		t.Fatal(err)
	}
	shared, err := queueStore.GetDispatch(t.Context(), req.CommandId)
	if err != nil {
		t.Fatal(err)
	}
	if a, ok := shared.Attribution.(*store.ServiceAttribution); !ok || !store.SameIdentity(a.Identity, otherIdentity) {
		t.Fatalf("shared attribution: %#v", shared.Attribution)
	}
	lease, err := queueStore.AcquireSessionLease(t.Context(), owned)
	if err != nil || lease == nil {
		t.Fatalf("lease: %v", err)
	}
	worker := &DeliveryWorker{Store: queueStore, SessionRules: sessionRules, PolicyReady: func() error { return nil }}
	session, err := queueStore.GetSession(t.Context(), owned)
	if err != nil {
		t.Fatal(err)
	}
	if allowed, err := worker.checkControl(t.Context(), shared, *lease, session); err != nil || !allowed {
		t.Fatalf("control: %v, %v", allowed, err)
	}
	sessionRules.DeleteBinding("sessions")
	if _, err := page(otherIdentity); status.Code(err) != codes.NotFound {
		t.Fatalf("revoked reader still sees dispatch: %v", err)
	}
	if allowed, err := worker.checkControl(t.Context(), shared, *lease, session); err != nil || allowed {
		t.Fatalf("revoked control: %v, %v", allowed, err)
	}
	shared, err = queueStore.GetDispatch(t.Context(), req.CommandId)
	if err != nil || shared.State != store.FailedState {
		t.Fatalf("revoked dispatch: %v, %v", shared, err)
	}
	// A different Identity can create on this Environment only under a grant naming its bound Identity.
	bindSessionPolicySetUID := uuid.NewString()
	rules.PutPolicySet(&policypb.PolicySet{
		Identity: &policypb.PolicyResourceIdentity{Name: "delegated-bind-session", Uid: bindSessionPolicySetUID},
		Spec: &resourcepb.PolicySetSpec{Grants: []*resourcepb.Grant{{Permission: &resourcepb.Grant_Environment{Environment: &resourcepb.EnvironmentAccess{Operations: []resourcepb.EnvironmentAccess_Operation{resourcepb.EnvironmentAccess_OPERATION_BIND_SESSION}, Environments: []*resourcepb.EnvironmentSelector{{
			BoundIdentity: &resourcepb.BoundIdentitySelector{Name: ownerIdentity.GetName(), Uid: ownerIdentity.GetUid()},
		}}}}}}},
	})
	rules.PutBinding(&policypb.PolicyBinding{
		Identity: &policypb.PolicyResourceIdentity{Name: "delegated-bind-session"},
		Spec: &resourcepb.PolicyBindingSpec{
			Subject:       &resourcepb.Subject{Selector: &resourcepb.Subject_Identity{Identity: &resourcepb.IdentityRef{Uid: otherIdentity.GetUid()}}},
			PolicySetRefs: []*resourcepb.SetReference{{Uid: bindSessionPolicySetUID}},
		},
	})
	createdID := uuid.NewString()
	createAsOther := nativeCreateRequest(createdID, ownerEnvironment.UID, ownerIdentity)
	bind()
	if _, err := client.CreateSession(actingFor(otherIdentity), createAsOther); status.Code(err) != codes.NotFound {
		t.Fatalf("placement plus control without create: %v", err)
	}
	grant(resourcepb.SessionAccess_OPERATION_CREATE)
	created, err := client.CreateSession(actingFor(otherIdentity), createAsOther)
	if err != nil || created.GetSession().GetIdentity().GetName() != ownerIdentity.GetName() {
		t.Fatalf("delegated named bind_session create = %v, %v", created, err)
	}
	createdRow, err := queueStore.GetSession(t.Context(), createdID)
	if err != nil || !store.SameIdentity(createdRow.ExecutionIdentity, ownerIdentity) {
		t.Fatalf("delegated created Session executes as %v, %v", createdRow, err)
	}
	creator, ok := createdRow.Attribution.(*store.ServiceAttribution)
	if !ok || !store.SameIdentity(creator.Identity, otherIdentity) || creator.ActorSPIFFEID != actor || creator.Action == nil ||
		creator.Action.RequestID != requestID || creator.Action.ExecutionID != executionID {
		t.Fatalf("delegated creator provenance = %#v", createdRow.Attribution)
	}
	if _, err := client.CreateSession(actingFor(ownerIdentity), createAsOther); status.Code(err) != codes.NotFound {
		t.Fatalf("non-creator recovered another Identity's CreateSession receipt: %v", err)
	}
	altered := proto.CloneOf(createAsOther)
	changedSetup := "different setup"
	altered.SetupScript = &changedSetup
	if _, err := client.CreateSession(actingFor(otherIdentity), altered); status.Code(err) != codes.AlreadyExists {
		t.Fatalf("creator altered the retained CreateSession request: %v", err)
	}
	renamed := proto.CloneOf(createAsOther)
	renamed.Identity = &identitypb.Identity{Name: ownerIdentity.GetName(), Uid: uuid.NewString()}
	if _, err := client.CreateSession(actingFor(otherIdentity), renamed); status.Code(err) != codes.AlreadyExists {
		t.Fatalf("creator retried the CreateSession receipt naming another Identity: %v", err)
	}
	if _, err := client.GetSession(actingFor(otherIdentity), &dispatcherpb.GetSessionRequest{SessionId: createdID}); status.Code(err) != codes.NotFound {
		t.Fatalf("creator received Session ownership from receipt authority: %v", err)
	}
	central := &dispatcherpb.CreateSessionRequest{
		SessionId: uuid.NewString(), Identity: ownerIdentity,
		Spec: sessionSpecFor(sessionpb.Harness_HARNESS_CENTRAL_SAMPLER, ownerEnvironment.UID),
	}
	centralCreated, err := client.CreateSession(actingFor(otherIdentity), central)
	if err != nil || !proto.Equal(centralCreated.GetSession().GetIdentity(), ownerIdentity) {
		t.Fatalf("delegated cross-Identity central create = %v, %v", centralCreated, err)
	}
	if _, err := client.GetSession(actingFor(ownerIdentity), &dispatcherpb.GetSessionRequest{SessionId: central.SessionId}); err != nil {
		t.Fatalf("execution Identity cannot read central Session: %v", err)
	}
	if _, err := client.GetSession(actingFor(otherIdentity), &dispatcherpb.GetSessionRequest{SessionId: central.SessionId}); status.Code(err) != codes.NotFound {
		t.Fatalf("central Session creator gained execution ownership: %v", err)
	}
	rules.DeleteBinding("delegated-bind-session")
	ungranted := proto.CloneOf(central)
	ungranted.SessionId = uuid.NewString()
	if _, err := client.CreateSession(actingFor(otherIdentity), ungranted); status.Code(err) != codes.NotFound {
		t.Fatalf("cross-Identity central create without grant = %v, want NotFound", err)
	}
	policyError = errors.New("environment rule watch unavailable")
	inventory.mu.Lock()
	inventory.snapshot = EnvironmentSnapshot{Name: "replacement-environment", UID: uuid.NewString()}
	inventory.mu.Unlock()
	if _, err := client.CreateSession(actingFor(otherIdentity), createAsOther); err != nil {
		t.Fatalf("exact creator receipt retry after revocation and target loss: %v", err)
	}
	inventory.mu.Lock()
	inventory.snapshot = ownerEnvironment
	inventory.mu.Unlock()
	if _, err := client.CancelDispatch(actingFor(ownerIdentity), &dispatcherpb.CancelDispatchRequest{CommandId: command}); err != nil {
		t.Fatalf("delegated Identity CancelDispatch of its own command: %v", err)
	}

	// A same-named successor is another Identity: the recorded incarnation's delegation is refused.
	successor := policy.ReplaceIdentityAndWait(t, owner.Identity)
	if _, err := client.GetSession(actingFor(ownerIdentity), &dispatcherpb.GetSessionRequest{SessionId: owned}); status.Code(err) != codes.PermissionDenied {
		t.Fatalf("delegation naming a replaced Identity incarnation: %v, want PermissionDenied", err)
	}
	if _, err := client.GetSession(actingFor(&identitypb.Identity{Name: successor.Name, Uid: successor.UID}),
		&dispatcherpb.GetSessionRequest{SessionId: owned}); status.Code(err) != codes.NotFound {
		t.Fatalf("the successor read its predecessor's Session: %v, want NotFound", err)
	}
}
