package dispatcher

import (
	"context"
	"crypto/x509"
	"maps"
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/policy/testing/policyservice"
	testwakeups "github.com/agentydragon/ducktape/agentplane/testing/wakeups"

	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/client/access"
	dispatcherpb "github.com/agentydragon/ducktape/agentplane/controlplane/session_dispatcher/api/session_dispatcherpb"
	"github.com/agentydragon/ducktape/agentplane/controlplane/session_dispatcher/internal/store"
	"github.com/agentydragon/ducktape/agentplane/identity/auth"
	"github.com/agentydragon/ducktape/agentplane/identity/auth/listener"
	"github.com/agentydragon/ducktape/agentplane/identity/auth/listener/listenerconfig"
	workloadauthtesting "github.com/agentydragon/ducktape/agentplane/identity/auth/testing"
	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	transporttesting "github.com/agentydragon/ducktape/agentplane/net/peertls/testing"
	"github.com/agentydragon/ducktape/agentplane/policy/client/reader"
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
)

const identityEnvironmentUID = "00000000-0000-4000-8000-000000009021"

// identityCatalog is a live Environment view whose named Identity a test sets.
type identityCatalog struct {
	testCatalog
	identity *identitypb.Identity
}

func (c *identityCatalog) GetExecutionIdentity(context.Context, EnvironmentSnapshot) (*identitypb.Identity, bool, error) {
	return c.identity, true, nil
}

// placingRuntime records who each placed Session executes as.
type placingRuntime struct {
	acceptingRuntime
	placed chan store.SessionExecution
}

func (r *placingRuntime) CreateSession(_ context.Context, _ EnvironmentSnapshot, _ string, _ *sessionpb.SessionSpec, _ *string, execution store.SessionExecution) error {
	r.placed <- execution
	return nil
}

// serveIdentitySVIDs serves a Dispatcher over inventory that admits workload SVIDs, resolving
// Identity subjects through policy, and returns its store and a client presenting a certificate
// for a workload URI.
func serveIdentitySVIDs(t *testing.T, policy *policyservice.Fixture, inventory *authorityInventory) (*store.Store, func(uri string) dispatcherpb.SessionDispatcherServiceClient) {
	return serveIdentitySVIDsWithPolicy(t, policy, inventory, access.NewIndex(), func() error { return nil })
}

func serveIdentitySVIDsWithPolicy(
	t *testing.T,
	policy *policyservice.Fixture,
	inventory *authorityInventory,
	rules *reader.Index[access.Rule],
	policyReady func() error,
	configure ...func(*Service),
) (*store.Store, func(uri string) dispatcherpb.SessionDispatcherServiceClient) {
	t.Helper()
	svids, err := auth.NewSVIDResolverWithRecords(policy.WorkloadResolver(t, []string{caller.Namespace}, policy.View()))
	if err != nil {
		t.Fatal(err)
	}
	ca := transporttesting.NewCA(t)
	serverCredential := ca.IssueWithUsage(t, peertls.SessionDispatcherURI, x509.ExtKeyUsageServerAuth)
	listenerConfig := &listenerconfig.Listener{
		ListenAddress: new(":8080"),
		Tls:           &listenerconfig.TLS{CertFile: new(serverCredential.CertFile), KeyFile: new(serverCredential.KeyFile)},
		Spiffe:        &listenerconfig.SpiffeAuth{CaFile: new(ca.RootFile)},
	}
	serverTLS, err := listener.TLSConfig(listenerConfig, peertls.SessionDispatcherURI)
	if err != nil {
		t.Fatal(err)
	}
	serverTLS.NextProtos = []string{"h2"}
	queueStore, databaseURL := testStoreWithURL(t, 10)
	hub := testwakeups.NewHub(t, databaseURL, store.NotifyChannel)
	service := &Service{
		Store: queueStore, IdentityNames: policy.View().LookupUID,
		Environments: inventory, EnvironmentRules: rules, PolicyReady: policyReady, Hub: hub, WatchLease: 10 * time.Second,
	}
	for _, change := range configure {
		change(service)
	}
	appOnly, err := auth.Services([]string{peertls.AppURI})
	if err != nil {
		t.Fatal(err)
	}
	workload := auth.AnySubject(svids)
	methods := Methods(workload)
	maps.Copy(methods, AdmissionMethods(appOnly, workload))
	server := grpc.NewServer(append(methods.ServerOptions(time.Second),
		grpc.Creds(credentials.NewTLS(serverTLS)))...)
	dispatcherpb.RegisterSessionDispatcherServiceServer(server, service)
	serverAddr := grpcserver.Serve(t, server)
	dial := func(uri string) dispatcherpb.SessionDispatcherServiceClient {
		clientTLS, err := ca.Issue(t, uri).ClientTLSConfig(peertls.SessionDispatcherURI)
		if err != nil {
			t.Fatal(err)
		}
		connection := grpcserver.NewClient(t, serverAddr, grpc.WithTransportCredentials(credentials.NewTLS(clientTLS)), grpc.WithNoProxy())
		return dispatcherpb.NewSessionDispatcherServiceClient(connection)
	}
	return queueStore, dial
}

func TestSessionExecutesAsTheIdentityItsEnvironmentNamedAtCreation(t *testing.T) {
	ctx := context.Background()
	queueStore, databaseURL := testStoreWithURL(t, 10)
	named := &identitypb.Identity{Name: "named-identity", Uid: "00000000-0000-4000-8000-0000000090a1"}
	snapshot := EnvironmentSnapshot{Name: caller.Name, UID: identityEnvironmentUID}
	inventory := &authorityInventory{snapshot: snapshot, identity: named}
	hub := testwakeups.NewHub(t, databaseURL, store.NotifyChannel)
	client := authorityClients(t, queueStore, inventory, hub).component
	open := func() string {
		sessionID := uuid.NewString()
		if _, err := client.CreateSession(authoritySVIDContext(t), nativeCreateRequest(sessionID, snapshot.UID, named)); err != nil {
			t.Fatalf("CreateSession: %v", err)
		}
		return sessionID
	}
	placed, stranded := open(), open()
	stored, err := queueStore.GetSession(ctx, placed)
	if err != nil || !store.SameIdentity(stored.ExecutionIdentity, named) {
		t.Fatalf("stored Session executes as %v (%v), want %v", stored.ExecutionIdentity, err, named)
	}
	read, err := client.GetSession(authoritySVIDContext(t), &dispatcherpb.GetSessionRequest{SessionId: placed})
	if err != nil || !proto.Equal(read.GetSession().GetIdentity(), named) {
		t.Fatalf("GetSession reads the Session as executing as %v (%v), want %v", read.GetSession().GetIdentity(), err, named)
	}

	catalog := &identityCatalog{testCatalog: testCatalog{environment: snapshot}, identity: named}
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

	// The Environment now names another Identity: the Session created under the first is not placed.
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
// incarnation, and on no other: not another Identity's, nor one its own Environment's ServiceAccount owns.
// It creates none, even on an Environment acting as it.
func TestIdentitySVIDCallerActsOnlyOnItsIdentitysSessions(t *testing.T) {
	api := kubeapiserver.StartForTest(t)
	const policyNamespace = "test-identity-policies"
	policy := policyservice.New(t, policyNamespace, peertls.SessionDispatcherURI)
	owner := workloadauthtesting.NewWorkload(t, api, policy, caller.Namespace, "identity-owner")
	other := workloadauthtesting.NewWorkload(t, api, policy, caller.Namespace, "identity-other")
	ownerIdentity := &identitypb.Identity{Name: owner.Identity.Name, Uid: string(owner.Identity.UID)}
	otherIdentity := &identitypb.Identity{Name: other.Identity.Name, Uid: string(other.Identity.UID)}
	ownerEnvironment := EnvironmentSnapshot{Name: owner.Environment.Name, UID: string(owner.Environment.UID)}
	inventory := &authorityInventory{snapshot: ownerEnvironment, identity: ownerIdentity}

	queueStore, client := serveIdentitySVIDs(t, policy, inventory)
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	createRequest := func(sessionID string) *dispatcherpb.CreateSessionRequest {
		return nativeCreateRequest(sessionID, ownerEnvironment.UID, ownerIdentity)
	}

	ownerClient := client(owner.URI)
	if _, err := ownerClient.CreateSession(ctx, createRequest(uuid.NewString())); status.Code(err) != codes.PermissionDenied {
		t.Fatalf("Identity caller CreateSession on an Environment acting as it: %v, want PermissionDenied", err)
	}
	owned, ownedSpec := uuid.NewString(), &sessionpb.SessionSpec{}
	if _, err := createSessionForCaller(queueStore, ctx, owned, ownerEnvironment.UID,
		ownedSpec, nil,
		ownerIdentity, store.IdentityCaller{Identity: ownerIdentity, Proof: store.IdentitySVID{}}); err != nil {
		t.Fatalf("seed the Identity's Session: %v", err)
	}
	ownerAttribution := &store.IdentityAttribution{Identity: ownerIdentity, Pod: &store.PodIdentity{Name: owner.Principal.PodName, UID: owner.Principal.PodUID}}
	if _, err := ownerClient.SubmitInput(ctx, &dispatcherpb.SubmitInputRequest{
		CommandId: "identity-owned-input", SessionId: owned, Text: "owned",
	}); err != nil {
		t.Fatalf("Identity caller SubmitInput: %v", err)
	}
	queued, err := queueStore.GetDispatch(ctx, "identity-owned-input")
	if recorded, ok := queued.Attribution.(*store.IdentityAttribution); err != nil || !ok || !store.SameIdentity(recorded.Identity, ownerIdentity) {
		t.Fatalf("Dispatch admitted for %#v (%v), want %#v", queued.Attribution, err, ownerAttribution)
	}
	if got, err := ownerClient.GetSession(ctx, &dispatcherpb.GetSessionRequest{SessionId: owned}); err != nil || got.GetSession().GetSessionId() != owned {
		t.Fatalf("Identity caller GetSession: %v, %v", got, err)
	}
	if got, err := ownerClient.GetDispatch(ctx, &dispatcherpb.GetDispatchRequest{CommandId: "identity-owned-input"}); err != nil || got.GetDispatch().GetCommandId() != "identity-owned-input" {
		t.Fatalf("Identity caller GetDispatch: %v, %v", got, err)
	}

	// Another Identity's Session and a Session a privileged component created for another Identity.
	otherEnvironment := EnvironmentSnapshot{Name: other.Environment.Name, UID: string(other.Environment.UID)}
	otherSession, otherSpec := uuid.NewString(), &sessionpb.SessionSpec{}
	if _, err := createSessionForCaller(queueStore, ctx, otherSession, otherEnvironment.UID,
		otherSpec, nil,
		otherIdentity,
		store.IdentityCaller{Identity: otherIdentity, Proof: store.IdentitySVID{}}); err != nil {
		t.Fatalf("seed another Identity's Session: %v", err)
	}
	platformSession := uuid.NewString()
	if _, err := createSessionForCaller(queueStore, ctx, platformSession, ownerEnvironment.UID, &sessionpb.SessionSpec{}, nil, otherIdentity,
		testStoreCaller()); err != nil {
		t.Fatalf("seed a platform-created Session for another Identity: %v", err)
	}
	for _, foreign := range []string{otherSession, platformSession} {
		if _, err := ownerClient.GetSession(ctx, &dispatcherpb.GetSessionRequest{SessionId: foreign}); status.Code(err) != codes.NotFound {
			t.Fatalf("Identity caller read a Session it does not own: %v", err)
		}
		if _, err := ownerClient.SubmitInput(ctx, &dispatcherpb.SubmitInputRequest{
			CommandId: uuid.NewString(), SessionId: foreign, Text: "foreign",
		}); status.Code(err) != codes.NotFound {
			t.Fatalf("Identity caller wrote to a Session it does not own: %v", err)
		}
		if _, err := ownerClient.CloseSession(ctx, &dispatcherpb.CloseSessionRequest{SessionId: foreign}); status.Code(err) != codes.NotFound {
			t.Fatalf("closing another Identity's Session: %v, want NotFound", err)
		}
		if _, err := ownerClient.ReopenSession(ctx, &dispatcherpb.ReopenSessionRequest{SessionId: foreign}); status.Code(err) != codes.NotFound {
			t.Fatalf("reopening another Identity's Session: %v, want NotFound", err)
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
	closed, err := ownerClient.CloseSession(ctx, &dispatcherpb.CloseSessionRequest{SessionId: owned})
	if err != nil || closed.GetSession().GetStatus().GetAdmission() != dispatcherpb.SessionStatus_ADMISSION_CLOSED {
		t.Fatalf("Identity closing its own Session: %v, %v", closed, err)
	}
	reopened, err := ownerClient.ReopenSession(ctx, &dispatcherpb.ReopenSessionRequest{SessionId: owned})
	if err != nil || reopened.GetSession().GetStatus().GetAdmission() != dispatcherpb.SessionStatus_ADMISSION_OPEN {
		t.Fatalf("Identity reopening its own Session: %v, %v", reopened, err)
	}
	if _, err := ownerClient.ArchiveSession(ctx, &dispatcherpb.ArchiveSessionRequest{SessionId: owned}); status.Code(err) != codes.Unauthenticated {
		t.Fatalf("Identity archiving its own Session: %v, want service certificate required", err)
	}
	if _, err := ownerClient.UnarchiveSession(ctx, &dispatcherpb.UnarchiveSessionRequest{SessionId: owned}); status.Code(err) != codes.Unauthenticated {
		t.Fatalf("Identity unarchiving its own Session: %v, want service certificate required", err)
	}
}

// An Environment naming an Identity whose managed ServiceAccount is absent runs its Sessions as that
// Identity alone: its Identity writes to them, the Dispatcher places and delivers them
// recording no ServiceAccount, and strands them once the Environment names another Identity.
func TestAnIdentityRunEnvironmentNeedsNoManagedServiceAccount(t *testing.T) {
	api := kubeapiserver.StartForTest(t)
	const policyNamespace = "test-identity-run-policies"
	policy := policyservice.New(t, policyNamespace, peertls.SessionDispatcherURI)
	owner := workloadauthtesting.NewWorkload(t, api, policy, caller.Namespace, "identity-run")
	named := &identitypb.Identity{Name: owner.Identity.Name, Uid: string(owner.Identity.UID)}
	environment := EnvironmentSnapshot{Name: owner.Environment.Name, UID: string(owner.Environment.UID)}
	queueStore, client := serveIdentitySVIDs(t, policy, &authorityInventory{snapshot: environment, identity: named})
	ownerClient := client(owner.URI)
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()

	sessionID, spec := uuid.NewString(), &sessionpb.SessionSpec{}
	if _, err := createSessionForCaller(queueStore, ctx, sessionID, environment.UID,
		spec, nil, named, store.IdentityCaller{Identity: named, Proof: store.IdentitySVID{}}); err != nil {
		t.Fatalf("seed an Identity-run Session: %v", err)
	}
	for _, commandID := range []string{"identity-run-input", "identity-run-stranded"} {
		if _, err := ownerClient.SubmitInput(ctx, &dispatcherpb.SubmitInputRequest{
			CommandId: commandID, SessionId: sessionID, Text: "input",
		}); err != nil {
			t.Fatalf("SubmitInput to an Identity-run Session: %v", err)
		}
	}

	catalog := &identityCatalog{testCatalog: testCatalog{environment: environment}, identity: named}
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

	// The Environment now names a same-named successor: queued work is stranded, not delivered as it.
	catalog.identity = &identitypb.Identity{Name: named.Name, Uid: "00000000-0000-4000-8000-0000000090b2"}
	if err := worker.processSession(ctx, sessionID); err != nil {
		t.Fatalf("process stranded input: %v", err)
	}
	if stranded, err := queueStore.GetDispatch(ctx, "identity-run-stranded"); err != nil || stranded.State != store.FailedState || stranded.Reason != "execution_identity_changed" {
		t.Fatalf("input under a replaced Identity: %#v %v, want failed execution_identity_changed", stranded, err)
	}
}
