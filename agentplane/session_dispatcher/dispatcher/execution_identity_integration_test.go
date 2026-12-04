package dispatcher

import (
	"context"
	"crypto/x509"
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/policy_controller/testing/policyservice"

	"github.com/agentydragon/ducktape/agentplane/environments/access"
	"github.com/agentydragon/ducktape/agentplane/identity/auth"
	"github.com/agentydragon/ducktape/agentplane/identity/auth/listener"
	workloadauthtesting "github.com/agentydragon/ducktape/agentplane/identity/auth/testing"
	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	transporttesting "github.com/agentydragon/ducktape/agentplane/net/peertls/testing"
	"github.com/agentydragon/ducktape/agentplane/policy/reader"
	identitypb "github.com/agentydragon/ducktape/agentplane/proto/identity"
	sessionpb "github.com/agentydragon/ducktape/agentplane/proto/session"
	dispatcherpb "github.com/agentydragon/ducktape/agentplane/session_dispatcher/dispatcher/api/session/session_dispatcherpb"
	"github.com/agentydragon/ducktape/agentplane/session_dispatcher/internal/store"
	"github.com/agentydragon/ducktape/agentplane/testing/grpcserver"
	"github.com/agentydragon/ducktape/agentplane/testing/kubeapiserver"
	"github.com/google/uuid"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"

	"sigs.k8s.io/controller-runtime/pkg/client"
)

const identitySandboxUID = "00000000-0000-4000-8000-000000009021"

// identityCatalog is a live Sandbox view whose named Identity a test sets.
type identityCatalog struct {
	testCatalog
	identity *identitypb.Identity
}

func (c *identityCatalog) GetExecutionIdentity(context.Context, SandboxSnapshot) (*identitypb.Identity, bool, error) {
	return c.identity, true, nil
}

// placingRuntime records who each placed Session executes as.
type placingRuntime struct {
	acceptingRuntime
	placed chan store.SessionExecution
}

func (r *placingRuntime) CreateSession(_ context.Context, _ SandboxSnapshot, _ string, _ *sessionpb.SessionSpec, _ *string, execution store.SessionExecution) error {
	r.placed <- execution
	return nil
}

// serveIdentitySVIDs serves a Dispatcher over inventory that admits workload SVIDs, resolving
// Identity subjects through policy, and returns its store and a client presenting a certificate
// for a workload URI.
func serveIdentitySVIDs(t *testing.T, objects client.WithWatch, policy *policyservice.Fixture, inventory *authorityInventory) (*store.Store, func(uri string) dispatcherpb.SessionDispatcherClient) {
	return serveIdentitySVIDsWithPolicy(t, objects, policy, inventory, access.NewIndex(), func() error { return nil })
}

func serveIdentitySVIDsWithPolicy(
	t *testing.T,
	objects client.WithWatch,
	policy *policyservice.Fixture,
	inventory *authorityInventory,
	rules *reader.Index[access.Rule],
	policyReady func() error,
	configure ...func(*Service),
) (*store.Store, func(uri string) dispatcherpb.SessionDispatcherClient) {
	t.Helper()
	svids, err := auth.NewSVIDResolver(objects, []string{caller.Namespace}, policy.View())
	if err != nil {
		t.Fatal(err)
	}
	ca := transporttesting.NewCA(t)
	serverCredential := ca.IssueWithUsage(t, peertls.SessionDispatcherURI, x509.ExtKeyUsageServerAuth)
	listenerConfig := listener.Config{
		ListenAddress: ":8080",
		TLS:           &listener.TLS{CertFile: serverCredential.CertFile, KeyFile: serverCredential.KeyFile},
		Auth:          []*listener.SPIFFEAuth{{CAFile: ca.RootFile}},
	}
	serverTLS, err := listenerConfig.TLSConfig(peertls.SessionDispatcherURI)
	if err != nil {
		t.Fatal(err)
	}
	serverTLS.NextProtos = []string{"h2"}
	queueStore := testStore(t, 10)
	hub := testWatchHub(t, queueStore)
	service := &Service{
		Store:     queueStore,
		Sandboxes: inventory, EnvironmentRules: rules, PolicyReady: policyReady, Hub: hub, WatchLease: 10 * time.Second,
	}
	for _, change := range configure {
		change(service)
	}
	server := grpc.NewServer(append(Methods(auth.AnySubject(svids)).ServerOptions(time.Second),
		grpc.Creds(credentials.NewTLS(serverTLS)))...)
	dispatcherpb.RegisterSessionDispatcherServer(server, service)
	serverAddr := grpcserver.Serve(t, server)
	dial := func(uri string) dispatcherpb.SessionDispatcherClient {
		clientTLS, err := ca.Issue(t, uri).ClientTLSConfig(peertls.SessionDispatcherURI)
		if err != nil {
			t.Fatal(err)
		}
		connection, err := grpc.NewClient(serverAddr, grpc.WithTransportCredentials(credentials.NewTLS(clientTLS)), grpc.WithNoProxy())
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = connection.Close() })
		return dispatcherpb.NewSessionDispatcherClient(connection)
	}
	return queueStore, dial
}

func TestSessionExecutesAsTheIdentityItsSandboxNamedAtCreation(t *testing.T) {
	ctx := context.Background()
	queueStore := testStore(t, 10)
	named := &identitypb.Identity{Name: "named-identity", Uid: "00000000-0000-4000-8000-0000000090a1"}
	snapshot := SandboxSnapshot{Name: caller.Name, Namespace: caller.Namespace, UID: identitySandboxUID}
	inventory := &authorityInventory{sandbox: snapshot, identity: named}
	hub := testWatchHub(t, queueStore)
	client := authorityClients(t, queueStore, inventory, hub).component
	open := func() string {
		sessionID := uuid.NewString()
		if _, err := client.CreateSession(authoritySVIDContext(t), &dispatcherpb.CreateSessionRequest{
			SessionId: sessionID, Identity: named, Spec: &sessionpb.SessionSpec{Placement: &sessionpb.SessionPlacement{Kind: &sessionpb.SessionPlacement_EnvironmentHosted{EnvironmentHosted: &sessionpb.EnvironmentHostedPlacement{Environment: &sessionpb.ExactEnvironment{Name: snapshot.Name, Uid: snapshot.UID}, Harness: sessionpb.Harness_HARNESS_CODEX}}}},
		}); err != nil {
			t.Fatalf("CreateSession: %v", err)
		}
		return sessionID
	}
	placed, stranded := open(), open()
	stored, err := queueStore.GetSession(ctx, placed)
	if err != nil || !proto.Equal(stored.ExecutionIdentity, named) {
		t.Fatalf("stored Session executes as %v (%v), want %v", stored.ExecutionIdentity, err, named)
	}
	read, err := client.GetSession(authoritySVIDContext(t), &dispatcherpb.GetSessionRequest{SessionId: placed})
	if err != nil || !proto.Equal(read.GetSession().GetIdentity(), named) {
		t.Fatalf("GetSession reads the Session as executing as %v (%v), want %v", read.GetSession().GetIdentity(), err, named)
	}

	catalog := &identityCatalog{testCatalog: testCatalog{sandbox: snapshot}, identity: named}
	runtime := &placingRuntime{placed: make(chan store.SessionExecution, 2)}
	worker := &DeliveryWorker{Store: queueStore, Catalog: catalog, Delivery: runtime}
	worker.init()
	defer worker.queue.ShutDown()
	if err := worker.processSession(ctx, placed); err != nil {
		t.Fatalf("place Session: %v", err)
	}
	select {
	case execution := <-runtime.placed:
		if !proto.Equal(execution.Identity, named) {
			t.Fatalf("placed Session executes as %v, want %v", execution.Identity, named)
		}
	default:
		t.Fatal("Session was not placed")
	}

	// The Sandbox now names another Identity: the Session created under the first is not placed.
	catalog.identity = &identitypb.Identity{Name: "named-identity", Uid: "00000000-0000-4000-8000-0000000090a2"}
	if err := worker.processSession(ctx, stranded); err != nil {
		t.Fatalf("process stranded Session: %v", err)
	}
	refused, err := queueStore.GetSession(ctx, stranded)
	if err != nil || refused.State != store.SessionFailedState || refused.Reason != "execution_identity_changed" {
		t.Fatalf("Session under a replaced Identity: %#v %v, want failed execution_identity_changed", refused, err)
	}
	select {
	case execution := <-runtime.placed:
		t.Fatalf("Session under a replaced Identity was placed as %v", execution)
	default:
	}
}

// An Identity SVID caller acts on the Sessions whose execution identity is its exact Identity
// incarnation, and on no other: not another Identity's, nor one its own Sandbox's ServiceAccount owns.
// It creates none, even on a Sandbox acting as it.
func TestIdentitySVIDCallerActsOnlyOnItsIdentitysSessions(t *testing.T) {
	api := kubeapiserver.StartForTest(t)
	const policyNamespace = "test-identity-policies"
	policy := policyservice.NewFromConfig(t, api.Config, policyNamespace, peertls.SessionDispatcherURI)
	owner := workloadauthtesting.NewIdentityWorkload(t, api, policy, caller.Namespace, "identity-owner")
	other := workloadauthtesting.NewIdentityWorkload(t, api, policy, caller.Namespace, "identity-other")
	ownerIdentity := &identitypb.Identity{Name: owner.Identity.Name, Uid: string(owner.Identity.UID)}
	otherIdentity := &identitypb.Identity{Name: other.Identity.Name, Uid: string(other.Identity.UID)}
	ownerSandbox := SandboxSnapshot{Name: owner.Sandbox.Name, Namespace: owner.Sandbox.Namespace, UID: string(owner.Sandbox.UID)}
	inventory := &authorityInventory{sandbox: ownerSandbox, identity: ownerIdentity}

	queueStore, client := serveIdentitySVIDs(t, owner.Objects, policy, inventory)
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	createRequest := func(sessionID string) *dispatcherpb.CreateSessionRequest {
		return &dispatcherpb.CreateSessionRequest{
			SessionId: sessionID, Identity: ownerIdentity, Spec: &sessionpb.SessionSpec{Placement: &sessionpb.SessionPlacement{Kind: &sessionpb.SessionPlacement_EnvironmentHosted{EnvironmentHosted: &sessionpb.EnvironmentHostedPlacement{Environment: &sessionpb.ExactEnvironment{Name: ownerSandbox.Name, Uid: ownerSandbox.UID}, Harness: sessionpb.Harness_HARNESS_CODEX}}}},
		}
	}

	ownerClient := client(owner.URI)
	if _, err := ownerClient.CreateSession(ctx, createRequest(uuid.NewString())); status.Code(err) != codes.PermissionDenied {
		t.Fatalf("Identity caller CreateSession on a Sandbox acting as it: %v, want PermissionDenied", err)
	}
	owned, ownedSpec := uuid.NewString(), &sessionpb.SessionSpec{}
	if _, err := createSessionForCaller(queueStore, ctx, owned, ownerSandbox.Name, ownerSandbox.UID,
		ownedSpec, nil,
		ownerIdentity, store.IdentityCaller{Identity: ownerIdentity, Proof: store.IdentitySVID{}}); err != nil {
		t.Fatalf("seed the Identity's Session: %v", err)
	}
	ownerAttribution := &store.IdentityAttribution{Identity: ownerIdentity, Pod: &store.PodIdentity{Name: owner.Principal.PodName, UID: owner.Principal.PodUID}}
	if _, err := ownerClient.SubmitInput(ctx, &dispatcherpb.SubmitInputRequest{
		CommandId: "identity-owned-input", SessionId: owned, ExpectedSandboxUid: ownerSandbox.UID, Text: "owned",
	}); err != nil {
		t.Fatalf("Identity caller SubmitInput: %v", err)
	}
	queued, err := queueStore.GetDispatch(ctx, "identity-owned-input")
	if recorded, ok := queued.Attribution.(*store.IdentityAttribution); err != nil || !ok || !proto.Equal(recorded.Identity, ownerIdentity) {
		t.Fatalf("Dispatch admitted for %#v (%v), want %#v", queued.Attribution, err, ownerAttribution)
	}
	if got, err := ownerClient.GetSession(ctx, &dispatcherpb.GetSessionRequest{SessionId: owned}); err != nil || got.GetSession().GetSessionId() != owned {
		t.Fatalf("Identity caller GetSession: %v, %v", got, err)
	}
	if got, err := ownerClient.GetDispatch(ctx, &dispatcherpb.GetDispatchRequest{CommandId: "identity-owned-input"}); err != nil || got.GetDispatch().GetCommandId() != "identity-owned-input" {
		t.Fatalf("Identity caller GetDispatch: %v, %v", got, err)
	}

	// Another Identity's Session and a Session a privileged component created for another Identity.
	otherSandbox := SandboxSnapshot{Name: other.Sandbox.Name, Namespace: other.Sandbox.Namespace, UID: string(other.Sandbox.UID)}
	otherSession, otherSpec := uuid.NewString(), &sessionpb.SessionSpec{}
	if _, err := createSessionForCaller(queueStore, ctx, otherSession, otherSandbox.Name, otherSandbox.UID,
		otherSpec, nil,
		otherIdentity,
		store.IdentityCaller{Identity: otherIdentity, Proof: store.IdentitySVID{}}); err != nil {
		t.Fatalf("seed another Identity's Session: %v", err)
	}
	platformSession := uuid.NewString()
	if _, err := createSessionForCaller(queueStore, ctx, platformSession, ownerSandbox.Name, ownerSandbox.UID, &sessionpb.SessionSpec{}, nil, otherIdentity,
		testStoreCaller()); err != nil {
		t.Fatalf("seed a platform-created Session for another Identity: %v", err)
	}
	for _, foreign := range []string{otherSession, platformSession} {
		if _, err := ownerClient.GetSession(ctx, &dispatcherpb.GetSessionRequest{SessionId: foreign}); status.Code(err) != codes.NotFound {
			t.Fatalf("Identity caller read a Session it does not own: %v", err)
		}
		if _, err := ownerClient.SubmitInput(ctx, &dispatcherpb.SubmitInputRequest{
			CommandId: uuid.NewString(), SessionId: foreign, ExpectedSandboxUid: ownerSandbox.UID, Text: "foreign",
		}); status.Code(err) != codes.NotFound {
			t.Fatalf("Identity caller wrote to a Session it does not own: %v", err)
		}
	}
	listed, err := ownerClient.ListSessions(ctx, &dispatcherpb.ListSessionsRequest{})
	if err != nil || len(listed.GetSessions()) != 1 || listed.GetSessions()[0].GetSessionId() != owned {
		t.Fatalf("Identity caller ListSessions = %v, %v; want only its Session", listed, err)
	}

	otherClient := client(other.URI)
	if _, err := otherClient.GetSession(ctx, &dispatcherpb.GetSessionRequest{SessionId: owned}); status.Code(err) != codes.NotFound {
		t.Fatalf("another Identity read the Session: %v", err)
	}
	if _, err := otherClient.CancelDispatch(ctx, &dispatcherpb.CancelDispatchRequest{CommandId: "identity-owned-input"}); status.Code(err) != codes.NotFound {
		t.Fatalf("another Identity cancelled the Session's command: %v", err)
	}
	if _, err := ownerClient.CancelDispatch(ctx, &dispatcherpb.CancelDispatchRequest{CommandId: "identity-owned-input"}); err != nil {
		t.Fatalf("Identity caller CancelDispatch of its own command: %v", err)
	}
}

// A Sandbox naming an Identity whose managed ServiceAccount is absent runs its Sessions as that
// Identity alone: its Identity writes to them, the Dispatcher places and delivers them
// recording no ServiceAccount, and strands them once the Sandbox names another Identity.
func TestAnIdentityRunSandboxNeedsNoManagedServiceAccount(t *testing.T) {
	api := kubeapiserver.StartForTest(t)
	const policyNamespace = "test-identity-run-policies"
	policy := policyservice.NewFromConfig(t, api.Config, policyNamespace, peertls.SessionDispatcherURI)
	owner := workloadauthtesting.NewIdentityWorkload(t, api, policy, caller.Namespace, "identity-run")
	named := &identitypb.Identity{Name: owner.Identity.Name, Uid: string(owner.Identity.UID)}
	sandbox := SandboxSnapshot{Name: owner.Sandbox.Name, Namespace: owner.Sandbox.Namespace, UID: string(owner.Sandbox.UID)}
	queueStore, client := serveIdentitySVIDs(t, owner.Objects, policy, &authorityInventory{sandbox: sandbox, identity: named})
	ownerClient := client(owner.URI)
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()

	sessionID, spec := uuid.NewString(), &sessionpb.SessionSpec{}
	if _, err := createSessionForCaller(queueStore, ctx, sessionID, sandbox.Name, sandbox.UID,
		spec, nil, named, store.IdentityCaller{Identity: named, Proof: store.IdentitySVID{}}); err != nil {
		t.Fatalf("seed an Identity-run Session: %v", err)
	}
	for _, commandID := range []string{"identity-run-input", "identity-run-stranded"} {
		if _, err := ownerClient.SubmitInput(ctx, &dispatcherpb.SubmitInputRequest{
			CommandId: commandID, SessionId: sessionID, ExpectedSandboxUid: sandbox.UID, Text: "input",
		}); err != nil {
			t.Fatalf("SubmitInput to an Identity-run Session: %v", err)
		}
	}

	catalog := &identityCatalog{testCatalog: testCatalog{sandbox: sandbox}, identity: named}
	runtime := &placingRuntime{acceptingRuntime: acceptingRuntime{calls: make(chan string, 2)}, placed: make(chan store.SessionExecution, 1)}
	worker := &DeliveryWorker{Store: queueStore, Catalog: catalog, Delivery: runtime}
	worker.init()
	defer worker.queue.ShutDown()
	if err := worker.processSession(ctx, sessionID); err != nil {
		t.Fatalf("place Session: %v", err)
	}
	select {
	case execution := <-runtime.placed:
		if !proto.Equal(execution.Identity, named) {
			t.Fatalf("placed Session executes as %v, want %v", execution.Identity, named)
		}
	default:
		t.Fatal("Session was not placed")
	}
	if err := worker.processSession(ctx, sessionID); err != nil {
		t.Fatalf("deliver input: %v", err)
	}
	if delivered, err := queueStore.GetDispatch(ctx, "identity-run-input"); err != nil || delivered.State != store.AdmittedState {
		t.Fatalf("input to an Identity-run Session: %#v %v, want admitted", delivered, err)
	}

	// The Sandbox now names a same-named successor: queued work is stranded, not delivered as it.
	catalog.identity = &identitypb.Identity{Name: named.Name, Uid: "00000000-0000-4000-8000-0000000090b2"}
	if err := worker.processSession(ctx, sessionID); err != nil {
		t.Fatalf("process stranded input: %v", err)
	}
	if stranded, err := queueStore.GetDispatch(ctx, "identity-run-stranded"); err != nil || stranded.State != store.FailedState || stranded.Reason != "execution_identity_changed" {
		t.Fatalf("input under a replaced Identity: %#v %v, want failed execution_identity_changed", stranded, err)
	}
}

func TestExistingSessionAdmitsItsNextInputAfterWorkloadRegistrationImport(t *testing.T) {
	api := kubeapiserver.StartForTest(t)
	const policyNamespace = "test-registration-cutover"
	policy := policyservice.NewFromConfig(t, api.Config, policyNamespace, peertls.SessionDispatcherURI)
	owner := workloadauthtesting.NewIdentityWorkload(t, api, policy, caller.Namespace, "registration-cutover-owner")
	revoked := workloadauthtesting.NewIdentityWorkload(t, api, policy, caller.Namespace, "registration-cutover-revoked")
	ownerIdentity := &identitypb.Identity{Name: owner.Identity.Name, Uid: string(owner.Identity.UID)}
	ownerSandbox := SandboxSnapshot{Name: owner.Sandbox.Name, Namespace: owner.Sandbox.Namespace, UID: string(owner.Sandbox.UID)}
	inventory := &authorityInventory{sandbox: ownerSandbox, identity: ownerIdentity}
	queueStore, dial := serveIdentitySVIDs(t, policy.MigratingWorkloads(owner.Objects), policy, inventory)
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	sessionID := uuid.NewString()
	actor := store.IdentityCaller{Identity: ownerIdentity, Proof: store.IdentitySVID{}}
	if _, err := createSessionForCaller(queueStore, ctx, sessionID, ownerSandbox.Name, ownerSandbox.UID,
		&sessionpb.SessionSpec{}, nil, ownerIdentity, actor); err != nil {
		t.Fatal(err)
	}
	client := dial(owner.URI)
	submit := func(id, text string) *dispatcherpb.SubmitInputResponse {
		t.Helper()
		response, err := client.SubmitInput(ctx, &dispatcherpb.SubmitInputRequest{
			CommandId: id, SessionId: sessionID, ExpectedSandboxUid: ownerSandbox.UID, Text: text,
		})
		if err != nil {
			t.Fatal(err)
		}
		return response
	}
	before, after := uuid.NewString(), uuid.NewString()
	submit(before, "before migration")
	policy.ImportWorkloads(t, owner.Record, revoked.Record)
	policy.RevokeMigratedWorkload(t, revoked.Record.Namespace, revoked.Record.Name)
	if response, err := client.GetSession(ctx, &dispatcherpb.GetSessionRequest{SessionId: sessionID}); err != nil ||
		response.GetSession().GetSessionId() != sessionID {
		t.Fatalf("existing Session was not accessible with its original certificate: %v, %v", response, err)
	}
	first := submit(after, "next turn")
	if retry := submit(after, "next turn"); !proto.Equal(first.GetDispatch(), retry.GetDispatch()) {
		t.Fatalf("retry did not recover the same accepted receipt: %v, %v", first, retry)
	}
	queued, err := queueStore.GetDispatch(ctx, after)
	if err != nil {
		t.Fatal(err)
	}
	attribution, ok := queued.Attribution.(*store.IdentityAttribution)
	if !ok || !proto.Equal(attribution.Identity, ownerIdentity) || attribution.Pod == nil ||
		attribution.Pod.UID != owner.Principal.PodUID {
		t.Fatalf("next input lost its existing Identity or Pod proof: %+v", queued.Attribution)
	}
	if _, err := dial(revoked.URI).GetSession(ctx, &dispatcherpb.GetSessionRequest{SessionId: sessionID}); status.Code(err) != codes.Unauthenticated {
		t.Fatalf("revoked certificate fell back to the native record: %v", err)
	}
}
