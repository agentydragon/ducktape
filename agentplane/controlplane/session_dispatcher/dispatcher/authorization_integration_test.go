package dispatcher

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/policy/testing/policyservice"
	testwakeups "github.com/agentydragon/ducktape/agentplane/testing/wakeups"

	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/api/environmentpb"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/client/access"
	dispatcherpb "github.com/agentydragon/ducktape/agentplane/controlplane/session_dispatcher/api/session_dispatcherpb"
	"github.com/agentydragon/ducktape/agentplane/controlplane/session_dispatcher/dispatcherconfig"
	"github.com/agentydragon/ducktape/agentplane/controlplane/session_dispatcher/internal/store"
	"github.com/agentydragon/ducktape/agentplane/identity/auth"
	workloadauthtesting "github.com/agentydragon/ducktape/agentplane/identity/auth/testing"
	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	transporttesting "github.com/agentydragon/ducktape/agentplane/net/peertls/testing"
	"github.com/agentydragon/ducktape/agentplane/policy/client/reader"
	"github.com/agentydragon/ducktape/agentplane/postgres/wakeups"
	identitypb "github.com/agentydragon/ducktape/agentplane/proto/identity"
	sessionpb "github.com/agentydragon/ducktape/agentplane/proto/session"
	"github.com/agentydragon/ducktape/agentplane/testing/grpcserver"
	"github.com/agentydragon/ducktape/agentplane/testing/kubeapiserver"
	"github.com/google/uuid"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
	"k8s.io/apimachinery/pkg/util/sets"
)

const authorityEnvironmentUID = "00000000-0000-4000-8000-000000009013"

type authorityInventory struct {
	mu              sync.Mutex
	snapshot        EnvironmentSnapshot
	identity        *identitypb.Identity
	environment     *environmentpb.EnvironmentDescriptor
	identityMissing bool
	snapshotErr     error
}

func (i *authorityInventory) GetEnvironmentSnapshot(_ context.Context, uid string) (EnvironmentSnapshot, bool, error) {
	i.mu.Lock()
	defer i.mu.Unlock()
	if i.snapshotErr != nil {
		return EnvironmentSnapshot{}, false, i.snapshotErr
	}
	return i.snapshot, uid == i.snapshot.UID, nil
}

// boundIdentity is the Identity the Environment runs as. The caller holds mu.
func (i *authorityInventory) boundIdentity() *identitypb.Identity {
	if i.identity == nil {
		return &identitypb.Identity{Name: "authority-test-identity", Uid: "00000000-0000-4000-8000-00000000a001"}
	}
	return i.identity
}

// lookupUID names the Identity the Environment runs as, as the Identity view would.
func (i *authorityInventory) lookupUID(uid string) (auth.Identity, bool, error) {
	i.mu.Lock()
	defer i.mu.Unlock()
	if bound := i.boundIdentity(); bound.GetUid() == uid {
		return auth.Identity{Name: bound.GetName(), UID: uid}, true, nil
	}
	return auth.Identity{}, false, nil
}

func (i *authorityInventory) GetExecutionIdentity(_ context.Context, environment EnvironmentSnapshot) (*identitypb.Identity, bool, error) {
	i.mu.Lock()
	defer i.mu.Unlock()
	if environment.Name != i.snapshot.Name || environment.UID != i.snapshot.UID {
		return nil, false, nil
	}
	if i.identityMissing {
		return nil, true, nil
	}
	return i.boundIdentity(), true, nil
}

func (i *authorityInventory) GetEnvironment(_ context.Context, snapshot EnvironmentSnapshot) (*environmentpb.EnvironmentDescriptor, bool, error) {
	i.mu.Lock()
	defer i.mu.Unlock()
	if snapshot.Name != i.snapshot.Name || snapshot.UID != i.snapshot.UID {
		return nil, false, nil
	}
	if i.environment != nil {
		return proto.CloneOf(i.environment), true, nil
	}
	environment := &environmentpb.EnvironmentDescriptor{
		Name: i.snapshot.Name, Uid: i.snapshot.UID,
		Configuration: &environmentpb.EnvironmentConfiguration{Running: true},
	}
	identity := i.identity
	if identity == nil && !i.identityMissing {
		identity = &identitypb.Identity{Name: "authority-test-identity", Uid: "00000000-0000-4000-8000-00000000a001"}
	}
	if identity != nil {
		environment.IdentityUid = new(identity.GetUid())
	}
	return environment, true, nil
}

func (i *authorityInventory) failEnvironmentRead(err error) {
	i.mu.Lock()
	defer i.mu.Unlock()
	i.snapshotErr = err
}

type authorityPeers struct {
	service           *Service
	owner             *identitypb.Identity
	component         dispatcherpb.SessionDispatcherServiceClient
	sampler           dispatcherpb.SessionDispatcherServiceClient
	sameNamedIdentity dispatcherpb.SessionDispatcherServiceClient
	otherIdentity     dispatcherpb.SessionDispatcherServiceClient
}

// authorityClients exercises the live workload Identity rule and the independent component grant.
// Neither workload Identity inherits the component's authority from its ServiceAccount name.
func authorityClients(t *testing.T, queueStore *store.Store, inventory *authorityInventory, hub *wakeups.Hub) authorityPeers {
	t.Helper()
	api := kubeapiserver.StartForTest(t)
	policy := policyservice.New(t, caller.Namespace, peertls.SessionDispatcherURI)
	sameNamed := workloadauthtesting.NewWorkload(t, api, policy, caller.Namespace, caller.Name)
	other := workloadauthtesting.NewWorkload(t, api, policy, caller.Namespace, "test-stranger")
	svids := sameNamed.SVIDResolver(t, []string{caller.Namespace}, policy.View())
	rule, err := auth.AnySubject(svids).AllowServiceCallers([]string{peertls.AppURI})
	if err != nil {
		t.Fatal(err)
	}
	service := &Service{
		Store: queueStore, DispatcherServices: sets.New(peertls.AppURI), Environments: inventory,
		CentralTarget:               &dispatcherconfig.CentralSampler{Target: proto.String("fixture-sampler:8080")},
		CheckSamplerMidRequestInput: func(context.Context) error { return nil },
		// The Identity view holds the fixture's workload Identities and the one the Environment runs as.
		IdentityNames: func(uid string) (auth.Identity, bool, error) {
			if identity, found, err := policy.View().LookupUID(uid); err != nil || found {
				return identity, found, err
			}
			return inventory.lookupUID(uid)
		}, Hub: hub, WatchLease: 10 * time.Second,
		SubscriptionLimits: &dispatcherconfig.SubscriptionLimits{ActivePerSession: proto.Int32(1), SessionsPerIdentity: proto.Int32(1)},
		EnvironmentRules:   access.NewIndex(), PolicyReady: func() error { return nil },
	}
	ca := transporttesting.NewCA(t)
	serverTLS, err := ca.Issue(t, peertls.SessionDispatcherURI).WorkloadServerTLSConfigWithServices(peertls.SessionDispatcherURI, true)
	if err != nil {
		t.Fatal(err)
	}
	methods := Methods(rule)
	appOnly, err := auth.Services([]string{peertls.AppURI})
	if err != nil {
		t.Fatal(err)
	}
	methods[dispatcherpb.SessionDispatcherService_SetupThreadSubscription_FullMethodName] = appOnly
	methods[dispatcherpb.SessionDispatcherService_UpdateSessionOptions_FullMethodName] = appOnly
	samplerOnly, err := auth.Services([]string{peertls.CentralSamplerURI})
	if err != nil {
		t.Fatal(err)
	}
	methods[dispatcherpb.SessionDispatcherService_ReadSessionOptions_FullMethodName] = samplerOnly
	server := grpc.NewServer(append(methods.ServerOptions(time.Second), grpc.Creds(credentials.NewTLS(serverTLS)))...)
	dispatcherpb.RegisterSessionDispatcherServiceServer(server, service)
	serverAddr := grpcserver.Serve(t, server)
	dial := func(uri string) dispatcherpb.SessionDispatcherServiceClient {
		t.Helper()
		return authoritySVIDClient(t, serverAddr, uri, ca, ca.Issue(t, uri))
	}
	return authorityPeers{service: service, owner: &identitypb.Identity{Name: sameNamed.Identity.Name, Uid: sameNamed.Identity.UID}, component: dial(peertls.AppURI), sampler: dial(peertls.CentralSamplerURI), sameNamedIdentity: dial(sameNamed.URI), otherIdentity: dial(other.URI)}
}

func authoritySVIDContext(t *testing.T) context.Context {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
	t.Cleanup(cancel)
	return metadata.NewOutgoingContext(ctx, metadata.Pairs(
		"x-agentplane-subject", "attacker/forged",
	))
}

func authoritySVIDClient(
	t *testing.T,
	address, workloadURI string,
	ca *transporttesting.CA,
	presented peertls.Config,
) dispatcherpb.SessionDispatcherServiceClient {
	t.Helper()
	clientCredential := ca.Issue(t, workloadURI)
	clientTLS, err := clientCredential.ClientTLSConfig(peertls.SessionDispatcherURI)
	if err != nil {
		t.Fatal(err)
	}
	pair, err := tls.LoadX509KeyPair(presented.CertFile, presented.KeyFile)
	if err != nil {
		t.Fatal(err)
	}
	clientTLS.GetClientCertificate = func(*tls.CertificateRequestInfo) (*tls.Certificate, error) {
		return &pair, nil
	}
	connection := grpcserver.NewClient(t,
		address,
		grpc.WithTransportCredentials(credentials.NewTLS(clientTLS)),
		grpc.WithNoProxy(),
	)
	return dispatcherpb.NewSessionDispatcherServiceClient(connection)
}

type countingAuthorityDispatcher struct {
	dispatcherpb.SessionDispatcherServiceServer
	listCalls atomic.Int32
}

func (s *countingAuthorityDispatcher) ListSessions(
	ctx context.Context,
	request *dispatcherpb.ListSessionsRequest,
) (*dispatcherpb.ListSessionsResponse, error) {
	s.listCalls.Add(1)
	return s.SessionDispatcherServiceServer.ListSessions(ctx, request)
}

type authoritySVIDServer struct {
	queueStore *store.Store
	address    string
	ca         *transporttesting.CA
	counted    *countingAuthorityDispatcher
}

func serveAuthoritySVIDServer(
	t *testing.T,
	policy *policyservice.Fixture,
	inventory *authorityInventory,
	environmentRules *reader.Index[access.Rule],
) authoritySVIDServer {
	t.Helper()
	svids, err := auth.NewSVIDResolverWithRecords(policy.WorkloadResolver(t, []string{caller.Namespace}, policy.View()))
	if err != nil {
		t.Fatal(err)
	}
	queueStore, databaseURL := testStoreWithURL(t, 10)
	hub := testwakeups.NewHub(t, databaseURL, store.NotifyChannel)
	service := &Service{
		Store: queueStore, IdentityNames: policy.View().LookupUID,
		Environments: inventory, EnvironmentRules: environmentRules, PolicyReady: func() error { return nil },
		Hub: hub, WatchLease: 10 * time.Second,
	}
	counted := &countingAuthorityDispatcher{SessionDispatcherServiceServer: service}
	ca := transporttesting.NewCA(t)
	serverCredential := ca.Issue(t, peertls.SessionDispatcherURI)
	serverTLS, err := serverCredential.WorkloadServerTLSConfig(peertls.SessionDispatcherURI)
	if err != nil {
		t.Fatal(err)
	}
	serverTLS.NextProtos = []string{"h2", "http/1.1"}
	server := grpc.NewServer(append(Methods(auth.AnySubject(svids)).ServerOptions(time.Second), grpc.Creds(credentials.NewTLS(serverTLS)))...)
	dispatcherpb.RegisterSessionDispatcherServiceServer(server, counted)
	serverAddr := grpcserver.Serve(t, server)
	return authoritySVIDServer{queueStore: queueStore, address: serverAddr, ca: ca, counted: counted}
}

func (s authoritySVIDServer) client(t *testing.T, uri string, leaf peertls.Config) dispatcherpb.SessionDispatcherServiceClient {
	t.Helper()
	return authoritySVIDClient(t, s.address, uri, s.ca, leaf)
}

func requireRejectedLeavesAndMixedAuthentication(t *testing.T, server authoritySVIDServer, workloadURI string) {
	t.Helper()
	validOwner := server.client(t, workloadURI, server.ca.Issue(t, workloadURI))
	invalidLeaves := map[string]peertls.Config{
		"forged":  transporttesting.NewCA(t).Issue(t, workloadURI),
		"expired": server.ca.IssueWithValidity(t, workloadURI, time.Now().Add(-time.Hour), time.Now().Add(-time.Minute), x509.ExtKeyUsageClientAuth),
	}
	for name, leaf := range invalidLeaves {
		t.Run(name+"_leaf_rejected_before_dispatcher_handler", func(t *testing.T) {
			_, err := server.client(t, workloadURI, leaf).ListSessions(authoritySVIDContext(t), &dispatcherpb.ListSessionsRequest{})
			if err == nil {
				t.Fatal("invalid workload leaf reached a successful Dispatcher RPC")
			}
			if calls := server.counted.listCalls.Load(); calls != 0 {
				t.Fatalf("invalid workload leaf reached Dispatcher ListSessions handler %d times", calls)
			}
		})
	}
	mixed := metadata.AppendToOutgoingContext(authoritySVIDContext(t), "authorization", "Bearer foreign-bearer")
	if _, err := validOwner.ListSessions(mixed, &dispatcherpb.ListSessionsRequest{}); status.Code(err) != codes.Unauthenticated {
		t.Fatalf("certificate plus bearer = %v, want Unauthenticated", err)
	}
	if calls := server.counted.listCalls.Load(); calls != 0 {
		t.Fatalf("mixed credentials reached Dispatcher ListSessions handler %d times", calls)
	}
}

func TestDispatcherServiceAccountSVIDDoesNotOwnEnvironmentIdentitySessions(t *testing.T) {
	api := kubeapiserver.StartForTest(t)
	policy := policyservice.New(t, caller.Namespace, peertls.SessionDispatcherURI)
	owner := workloadauthtesting.NewWorkload(t, api, policy, caller.Namespace, caller.Name)
	foreign := workloadauthtesting.NewWorkload(t, api, policy, caller.Namespace, "test-foreign-caller")
	ownerEnvironment := EnvironmentSnapshot{Name: owner.Environment.Name, UID: string(owner.Environment.UID)}
	ownerIdentity := &identitypb.Identity{Name: owner.Identity.Name, Uid: string(owner.Identity.UID)}
	inventory := &authorityInventory{snapshot: ownerEnvironment, identity: ownerIdentity}
	environmentRules := access.NewIndex()
	environmentRules.PutIdentity(owner.Identity.UID)
	authority := serveAuthoritySVIDServer(t, policy, inventory, environmentRules)
	requireRejectedLeavesAndMixedAuthentication(t, authority, owner.URI)
	ownerClient := authority.client(t, owner.URI, authority.ca.Issue(t, owner.URI))
	sessionID := uuid.NewString()
	request := nativeCreateRequest(sessionID, ownerEnvironment.UID, ownerIdentity)
	if _, err := ownerClient.CreateSession(authoritySVIDContext(t), request); status.Code(err) != codes.PermissionDenied {
		t.Fatalf("ServiceAccount SVID created a Session: %v, want PermissionDenied", err)
	}
	identity := &identitypb.Identity{Name: "svid-session-owner", Uid: "00000000-0000-4000-8000-00000000a002"}
	if _, err := createSessionForCaller(authority.queueStore, t.Context(), sessionID, ownerEnvironment.UID,
		request.GetSpec(), nil,
		identity, store.IdentityCaller{Identity: identity, Proof: store.IdentitySVID{}}); err != nil {
		t.Fatalf("seed Identity-owned Session: %v", err)
	}
	if _, err := ownerClient.GetSession(authoritySVIDContext(t), &dispatcherpb.GetSessionRequest{SessionId: sessionID}); status.Code(err) != codes.NotFound {
		t.Fatalf("ServiceAccount SVID read an Identity-owned Session: %v, want NotFound", err)
	}

	foreignClient := authority.client(t, foreign.URI, authority.ca.Issue(t, foreign.URI))
	if _, err := foreignClient.GetSession(authoritySVIDContext(t), &dispatcherpb.GetSessionRequest{SessionId: sessionID}); status.Code(err) != codes.NotFound {
		t.Fatalf("foreign workload Identity SVID read an Identity-owned Session: %v, want NotFound", err)
	}
}

func TestDispatcherIdentitySVIDDoesNotInheritSameNamedAccountAuthority(t *testing.T) {
	api := kubeapiserver.StartForTest(t)
	policy := policyservice.New(t, caller.Namespace, peertls.SessionDispatcherURI)
	owner := workloadauthtesting.NewWorkload(t, api, policy, caller.Namespace, caller.Name)
	foreign := workloadauthtesting.NewWorkload(t, api, policy, caller.Namespace, "test-foreign-caller")
	ownerIdentity := &identitypb.Identity{Name: owner.Identity.Name, Uid: string(owner.Identity.UID)}
	ownerEnvironment := EnvironmentSnapshot{Name: owner.Environment.Name, UID: string(owner.Environment.UID)}
	inventory := &authorityInventory{snapshot: ownerEnvironment, identity: ownerIdentity}
	environmentRules := access.NewIndex()
	environmentRules.PutIdentity(owner.Identity.UID)
	authority := serveAuthoritySVIDServer(t, policy, inventory, environmentRules)
	requireRejectedLeavesAndMixedAuthentication(t, authority, owner.URI)
	ownerClient := authority.client(t, owner.URI, authority.ca.Issue(t, owner.URI))
	sessionID := uuid.NewString()
	_, err := ownerClient.CreateSession(authoritySVIDContext(t), nativeCreateRequest(sessionID, ownerEnvironment.UID, ownerIdentity))
	if status.Code(err) != codes.PermissionDenied {
		t.Fatalf("Identity SVID inherited its same-named ServiceAccount's CreateSession authority: %v", err)
	}
	listed, err := ownerClient.ListSessions(authoritySVIDContext(t), &dispatcherpb.ListSessionsRequest{})
	if err != nil || len(listed.GetSessions()) != 0 {
		t.Fatalf("Identity SVID listed a Session through its same-named ServiceAccount: %v, %v", listed, err)
	}
	if calls := authority.counted.listCalls.Load(); calls != 1 {
		t.Fatalf("valid owner ListSessions handler calls = %d, want 1", calls)
	}

	foreignClient := authority.client(t, foreign.URI, authority.ca.Issue(t, foreign.URI))
	if _, err := foreignClient.GetSession(authoritySVIDContext(t), &dispatcherpb.GetSessionRequest{SessionId: sessionID}); status.Code(err) != codes.NotFound {
		t.Fatalf("foreign Environment SVID GetSession = %v, want NotFound", err)
	}
}

func TestRPCIdentityOnlyOwnershipKeepsServiceBackendReads(t *testing.T) {
	queueStore, databaseURL := testStoreWithURL(t, 10)
	ownerIdentity := &identitypb.Identity{Name: "authority-owner", Uid: "00000000-0000-4000-8000-00000000a003"}
	inventory := &authorityInventory{
		snapshot: EnvironmentSnapshot{Name: caller.Name, UID: authorityEnvironmentUID},
		identity: ownerIdentity,
	}
	hub := testwakeups.NewHub(t, databaseURL, store.NotifyChannel)
	peers := authorityClients(t, queueStore, inventory, hub)
	client := peers.component

	request := nativeCreateRequest(uuid.NewString(), authorityEnvironmentUID, ownerIdentity)
	if _, err := peers.sameNamedIdentity.CreateSession(authoritySVIDContext(t), request); status.Code(err) != codes.NotFound {
		t.Fatalf("same-named workload Identity created a Session: %v, want NotFound", err)
	}
	opened, err := client.CreateSession(authoritySVIDContext(t), request)
	if err != nil || !proto.Equal(opened.GetSession().GetIdentity(), ownerIdentity) {
		t.Fatalf("configured service component CreateSession = %v, %v; want the exact Environment Identity", opened, err)
	}
	if _, err := peers.sameNamedIdentity.GetSession(authoritySVIDContext(t), &dispatcherpb.GetSessionRequest{SessionId: request.GetSessionId()}); status.Code(err) != codes.NotFound {
		t.Fatalf("same-named workload Identity read Session ownership: %v, want NotFound", err)
	}
	if _, err := peers.otherIdentity.GetSession(authoritySVIDContext(t), &dispatcherpb.GetSessionRequest{SessionId: request.GetSessionId()}); status.Code(err) != codes.NotFound {
		t.Fatalf("foreign workload Identity read Session: %v, want NotFound", err)
	}
	if _, err := client.GetSession(authoritySVIDContext(t), &dispatcherpb.GetSessionRequest{SessionId: request.GetSessionId()}); err != nil {
		t.Fatalf("configured service component could not read Session: %v", err)
	}
	listed, err := client.ListSessions(authoritySVIDContext(t), &dispatcherpb.ListSessionsRequest{})
	if err != nil || len(listed.GetSessions()) != 1 || listed.GetSessions()[0].GetSessionId() != request.GetSessionId() {
		t.Fatalf("configured service component ListSessions = %v, %v", listed, err)
	}
	ordinary, err := peers.sameNamedIdentity.ListSessions(authoritySVIDContext(t), &dispatcherpb.ListSessionsRequest{})
	if err != nil || len(ordinary.GetSessions()) != 0 {
		t.Fatalf("same-named workload Identity ListSessions = %v, %v; want no owned Sessions", ordinary, err)
	}
}

func TestCreateSessionRejectsMissingIdentityEvenWhenEnvironmentLookupSucceeds(t *testing.T) {
	queueStore := testStore(t, 3)
	inventory := &authorityInventory{
		snapshot:        EnvironmentSnapshot{Name: caller.Name, UID: authorityEnvironmentUID},
		identityMissing: true,
	}
	peers := authorityClients(t, queueStore, inventory, nil)
	client := peers.component
	request := nativeCreateRequest(uuid.NewString(), authorityEnvironmentUID, &identitypb.Identity{Name: "unbound-identity", Uid: uuid.NewString()})
	if _, err := client.CreateSession(authoritySVIDContext(t), request); status.Code(err) != codes.FailedPrecondition {
		t.Fatalf("CreateSession with a successful lookup but no Identity = %v, want FailedPrecondition", err)
	}
	if _, err := queueStore.GetSession(t.Context(), request.GetSessionId()); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("missing-Identity opening was persisted: %v", err)
	}
}

func TestSessionRetryReadsDurableReceiptWithoutOwnerInventory(t *testing.T) {
	queueStore := testStore(t, 3)
	identity := &identitypb.Identity{Name: "durable-retry-identity", Uid: "00000000-0000-4000-8000-00000000a005"}
	snapshot := EnvironmentSnapshot{Name: caller.Name, UID: uuid.NewString()}
	inventory := &authorityInventory{snapshot: snapshot, identity: identity}
	peers := authorityClients(t, queueStore, inventory, nil)
	client := peers.component
	setup := "echo retained"
	request := nativeCreateRequest(uuid.NewString(), snapshot.UID, identity)
	request.SetupScript = &setup
	if _, err := peers.sameNamedIdentity.CreateSession(authoritySVIDContext(t), request); status.Code(err) != codes.NotFound {
		t.Fatalf("same-named workload Identity created a Session: %v, want NotFound", err)
	}
	first, err := client.CreateSession(authoritySVIDContext(t), request)
	if err != nil || !proto.Equal(first.GetSession().GetIdentity(), identity) {
		t.Fatalf("backend CreateSession = %v, %v; want the retained Identity", first, err)
	}
	stored, err := queueStore.GetSession(t.Context(), request.GetSessionId())
	if err != nil {
		t.Fatal(err)
	}

	commandID := uuid.NewString()
	if _, err := client.SubmitInput(authoritySVIDContext(t), &dispatcherpb.SubmitInputRequest{
		SessionId: stored.SessionID, CommandId: commandID, Text: "test retained input",
	}); err != nil {
		t.Fatal(err)
	}

	// An accepted receipt retry does not need live inventory or rebind the execution Identity.
	inventory.failEnvironmentRead(errors.New("inventory unavailable after accepted opening"))
	again, err := client.CreateSession(authoritySVIDContext(t), request)
	if err != nil || !proto.Equal(first, again) {
		t.Fatalf("privileged receipt retry: %v %v", again, err)
	}
	for name, peer := range map[string]dispatcherpb.SessionDispatcherServiceClient{"same-named Identity": peers.sameNamedIdentity, "other Identity": peers.otherIdentity} {
		if _, err := peer.CreateSession(authoritySVIDContext(t), request); status.Code(err) != codes.NotFound {
			t.Fatalf("%s learned a retained receipt: %v", name, err)
		}
	}
	conflict := proto.CloneOf(request)
	conflict.GetSpec().GetPlacement().GetEnvironmentHosted().EnvironmentUid = uuid.NewString()
	if _, err := client.CreateSession(authoritySVIDContext(t), conflict); status.Code(err) != codes.AlreadyExists {
		t.Fatalf("backend request conflict = %v, want AlreadyExists", err)
	}

	// Reading failed or uncertain materialization never requeues it or changes its evidence.
	for _, state := range []dispatcherpb.SessionStatus_Materialization{store.SessionFailedState, store.SessionInProgressState} {
		if _, err := queueStore.DB.ExecContext(t.Context(), "UPDATE session_record SET state_value=$2,reason='retained outcome' WHERE session_id=$1", stored.SessionID, state); err != nil {
			t.Fatal(err)
		}
		if _, err := client.CreateSession(authoritySVIDContext(t), request); err != nil {
			t.Fatal(err)
		}
		after, err := queueStore.GetSession(t.Context(), stored.SessionID)
		if err != nil || after.State != state || after.Reason != "retained outcome" ||
			!after.UpdatedAt.Equal(stored.UpdatedAt) || !reflect.DeepEqual(after.Attribution, stored.Attribution) {
			t.Fatalf("receipt retry changed durable state: %+v %v", after, err)
		}
	}
	inventory.failEnvironmentRead(nil)
	if err := queueStore.EndEnvironment(t.Context(), snapshot.UID); err != nil {
		t.Fatal(err)
	}
	read := &dispatcherpb.GetDispatchRequest{CommandId: commandID}
	if got, err := client.GetDispatch(authoritySVIDContext(t), read); err != nil ||
		got.GetDispatch().GetState() != dispatcherpb.DeliveryState_DELIVERY_STATE_FAILED || got.GetDispatch().GetEnvironmentUid() != snapshot.UID {
		t.Fatalf("component read after Environment deletion: %v, %v", got, err)
	}
	if _, err := peers.otherIdentity.GetDispatch(authoritySVIDContext(t), read); status.Code(err) != codes.NotFound {
		t.Fatalf("other Identity could discover retained command: %v", err)
	}
	retained, err := client.CreateSession(authoritySVIDContext(t), request)
	if err != nil || retained.GetSession().GetStatus().GetRequiredEnvironment() != dispatcherpb.SessionStatus_REQUIRED_ENVIRONMENT_DELETED ||
		retained.GetSession().GetStatus().GetMaterialization() != dispatcherpb.SessionStatus_MATERIALIZATION_UNKNOWN {
		t.Fatalf("retained retry after deletion: %+v %v", retained, err)
	}
	if _, err := client.SubmitInput(authoritySVIDContext(t), &dispatcherpb.SubmitInputRequest{
		SessionId: stored.SessionID, CommandId: uuid.NewString(), Text: "must not send",
	}); status.Code(err) != codes.FailedPrecondition {
		t.Fatalf("retained Session accepted work for deleted UID: %v", err)
	}
	if row, err := queueStore.GetSession(t.Context(), stored.SessionID); err != nil || row.EnvironmentDeletedAt == nil || row.EnvironmentUID != snapshot.UID {
		t.Fatalf("retained Session lost its exact placement: %+v %v", row, err)
	}
	if _, err := peers.sameNamedIdentity.GetSession(authoritySVIDContext(t), &dispatcherpb.GetSessionRequest{SessionId: stored.SessionID}); status.Code(err) != codes.NotFound {
		t.Fatalf("same-named workload Identity inherited backend Session access: %v", err)
	}
	if got, err := client.GetSession(authoritySVIDContext(t), &dispatcherpb.GetSessionRequest{SessionId: stored.SessionID}); err != nil ||
		got.GetSession().GetStatus().GetRequiredEnvironment() != dispatcherpb.SessionStatus_REQUIRED_ENVIRONMENT_DELETED {
		t.Fatalf("backend could not inspect retained Session: %+v %v", got, err)
	}
}

func TestSessionDiscoveryUsesRetainedAuthorityAndStablePages(t *testing.T) {
	queueStore := testStore(t, 3)
	uid := uuid.NewString()
	const queuedID = "00000000-0000-4000-8000-000000000001"
	const foreignID = "00000000-0000-4000-8000-000000000002"
	const failedID = "00000000-0000-4000-8000-000000000003"
	// Insert out of order; ordering is the immutable public ID, never delivery state.
	for _, row := range []struct {
		id      string
		harness sessionpb.Harness
	}{
		{failedID, sessionpb.Harness_HARNESS_CLAUDE},
		{foreignID, sessionpb.Harness_HARNESS_CENTRAL_SAMPLER},
		{queuedID, sessionpb.Harness_HARNESS_CODEX},
	} {
		spec := sessionSpecFor(row.harness, uid)
		if _, err := createSession(queueStore, t.Context(), row.id, uid, spec, nil); err != nil {
			t.Fatal(err)
		}
	}
	deliveryOwner := claimSessionOwner(t, queueStore, failedID)
	if row, err := queueStore.SettleSession(t.Context(), failedID, deliveryOwner, []dispatcherpb.SessionStatus_Materialization{store.SessionWaitingState}, store.SessionFailedState, "runner_rejected"); err != nil || row == nil {
		t.Fatalf("reject opening: %+v %v", row, err)
	}
	inventory := &authorityInventory{snapshotErr: errors.New("environment inventory unavailable")}
	peers := authorityClients(t, queueStore, inventory, nil)
	client := peers.component
	first, err := client.ListSessions(authoritySVIDContext(t), &dispatcherpb.ListSessionsRequest{Limit: 1})
	if err != nil || len(first.GetSessions()) != 1 || first.GetSessions()[0].GetSessionId() != queuedID || first.GetNextPageToken() == "" {
		t.Fatalf("backend first page: %v %v", first, err)
	}
	if first.GetSessions()[0].GetStatus().GetMaterialization() != dispatcherpb.SessionStatus_MATERIALIZATION_WAITING ||
		first.GetSessions()[0].GetPlacement().GetEnvironmentHosted().GetEnvironmentUid() != uid ||
		first.GetSessions()[0].GetPlacement().GetEnvironmentHosted().GetHarness() != sessionpb.Harness_HARNESS_CODEX {
		t.Fatalf("queued opening placement/state: %v", first)
	}
	got, err := client.GetSession(authoritySVIDContext(t), &dispatcherpb.GetSessionRequest{SessionId: queuedID})
	if err != nil || got.GetSession().GetPlacement().GetEnvironmentHosted().GetHarness() != sessionpb.Harness_HARNESS_CODEX {
		t.Fatalf("backend opening harness: %v %v", got, err)
	}
	// The last row of a page can disappear between requests without invalidating its cursor.
	if _, err := queueStore.DB.ExecContext(t.Context(), "DELETE FROM session_record WHERE session_id=$1", queuedID); err != nil {
		t.Fatal(err)
	}
	second, err := client.ListSessions(authoritySVIDContext(t), &dispatcherpb.ListSessionsRequest{
		Limit: 1, PageToken: first.GetNextPageToken(),
	})
	if err != nil || len(second.GetSessions()) != 1 || second.GetSessions()[0].GetSessionId() != foreignID ||
		second.GetNextPageToken() == "" || second.GetSessions()[0].GetPlacement().GetCentralSamplerV1().GetExecutorEnvironmentUid() != uid {
		t.Fatalf("backend second page: %v %v", second, err)
	}
	third, err := client.ListSessions(authoritySVIDContext(t), &dispatcherpb.ListSessionsRequest{
		Limit: 1, PageToken: second.GetNextPageToken(),
	})
	if err != nil || len(third.GetSessions()) != 1 || third.GetSessions()[0].GetSessionId() != failedID ||
		third.GetNextPageToken() != "" || third.GetSessions()[0].GetStatus().GetMaterialization() != dispatcherpb.SessionStatus_MATERIALIZATION_FAILED ||
		third.GetSessions()[0].GetPlacement().GetEnvironmentHosted().GetHarness() != sessionpb.Harness_HARNESS_CLAUDE {
		t.Fatalf("backend third page: %v %v", third, err)
	}
	// A cursor is position only; workload Identities cannot use a backend cursor as authority.
	for name, peer := range map[string]dispatcherpb.SessionDispatcherServiceClient{"same-named Identity": peers.sameNamedIdentity, "other Identity": peers.otherIdentity} {
		page, err := peer.ListSessions(authoritySVIDContext(t), &dispatcherpb.ListSessionsRequest{PageToken: first.GetNextPageToken()})
		if err != nil || len(page.GetSessions()) != 0 || page.GetNextPageToken() != "" {
			t.Fatalf("%s gained backend scope from cursor: %v %v", name, page, err)
		}
	}
	for _, request := range []*dispatcherpb.ListSessionsRequest{
		{Limit: 101}, {PageToken: "not-a-page-token"}, {PageToken: string(make([]byte, 129))},
	} {
		if _, err := client.ListSessions(authoritySVIDContext(t), request); status.Code(err) != codes.InvalidArgument {
			t.Fatalf("invalid page request %v: %v", request, err)
		}
	}
}

func TestSessionDispatchPagesRespectReadAuthorityAndImmutableSubmissionOrder(t *testing.T) {
	ctx := t.Context()
	queueStore := testStore(t, 5)
	id, uid := uuid.NewString(), uuid.NewString()
	enqueue := func(command string) {
		t.Helper()
		if _, err := enqueueWithSession(t, queueStore, ctx, id, uid, input(command, "test retained text")); err != nil {
			t.Fatal(err)
		}
	}
	for _, command := range []string{"test-first", "test-second", "test-third"} {
		enqueue(command)
	}
	peers := authorityClients(t, queueStore, &authorityInventory{snapshotErr: errors.New("inventory unavailable")}, nil)
	page := func(token string, limit uint32) *dispatcherpb.ListSessionDispatchesResponse {
		t.Helper()
		result, err := peers.component.ListSessionDispatches(authoritySVIDContext(t), &dispatcherpb.ListSessionDispatchesRequest{SessionId: id, PageToken: token, Limit: limit})
		if err != nil {
			t.Fatal(err)
		}
		return result
	}
	first := page("", 1)
	if len(first.Dispatches) != 1 || first.Dispatches[0].GetCommandId() != "test-third" || first.NextPageToken == "" {
		t.Fatalf("first receipt page: %v", first)
	}
	if _, err := enqueueWithSession(t, queueStore, ctx, uuid.NewString(), uuid.NewString(), input("foreign", "private")); err != nil {
		t.Fatal(err)
	}
	batch := &dispatcherpb.BatchGetDispatchesRequest{SessionId: id, CommandIds: []string{"foreign", "test-first", "test-third"}}
	values, err := peers.component.BatchGetDispatches(authoritySVIDContext(t), batch)
	if err != nil || len(values.GetResults()) != 3 || values.Results[0].CommandId != "foreign" || values.Results[0].GetNotFound() == nil {
		t.Fatalf("partial batch: %v, %v", values, err)
	}
	for i, id := range batch.CommandIds[1:] {
		row := values.Results[i+1]
		if row.CommandId != id || row.GetDispatch().GetReceiptVersion() <= 0 || !proto.Equal(row.GetDispatch().GetCommand(), input(id, "test retained text")) {
			t.Fatalf("ordered batch command %s: %v", id, row)
		}
	}
	if _, err := peers.otherIdentity.BatchGetDispatches(authoritySVIDContext(t), batch); status.Code(err) != codes.NotFound {
		t.Fatalf("cross-owner lookup: %v", err)
	}
	for _, ids := range [][]string{nil, {""}, {"a", "a"}, make([]string, 17)} {
		if _, err := peers.component.BatchGetDispatches(authoritySVIDContext(t), &dispatcherpb.BatchGetDispatchesRequest{SessionId: id, CommandIds: ids}); status.Code(err) != codes.InvalidArgument {
			t.Fatalf("invalid batch: %v", err)
		}
	}
	for _, session := range []string{id, "test-no-such-session"} {
		_, err := peers.otherIdentity.ListSessionDispatches(authoritySVIDContext(t), &dispatcherpb.ListSessionDispatchesRequest{SessionId: session})
		if status.Code(err) != codes.NotFound {
			t.Fatalf("foreign Identity enumerated Session %q: %v", session, err)
		}
	}
	for _, req := range []*dispatcherpb.ListSessionDispatchesRequest{
		{SessionId: id, Limit: 101},
		{SessionId: id, PageToken: "invalid"},
		{SessionId: "other-session", PageToken: first.NextPageToken},
	} {
		if _, err := peers.component.ListSessionDispatches(authoritySVIDContext(t), req); status.Code(err) != codes.InvalidArgument {
			t.Fatalf("invalid page request %v: %v", req, err)
		}
	}
	initial := page("", 3)
	if len(initial.Dispatches) != 3 {
		t.Fatalf("initial receipt page: %v", initial)
	}
	oldVersion := initial.Dispatches[1].GetReceiptVersion()
	if oldVersion <= 0 || initial.Dispatches[1].GetCommandId() != "test-second" {
		t.Fatalf("initial receipt version: %v", initial)
	}
	point, err := peers.component.GetDispatch(authoritySVIDContext(t), &dispatcherpb.GetDispatchRequest{CommandId: "test-second"})
	if err != nil || point.GetDispatch() == nil || point.GetDispatch().ReceiptVersion != nil {
		t.Fatalf("point receipt version presence: %v, %v", point, err)
	}
	enqueue("test-later")
	reason := strings.Repeat("test-reason-", 100)
	if _, err := queueStore.Settle(ctx, "test-second", claimSessionOwner(t, queueStore, id), []dispatcherpb.DeliveryState{store.QueueState}, store.FailedState, reason, nil); err != nil {
		t.Fatal(err)
	}
	last := page(first.NextPageToken, 2)
	if len(last.Dispatches) != 2 || last.Dispatches[0].GetCommandId() != "test-second" || last.Dispatches[0].GetReason() != reason || last.Dispatches[0].GetReceiptVersion() <= oldVersion ||
		last.Dispatches[1].GetCommandId() != "test-first" || last.NextPageToken != "" || last.Coverage != dispatcherpb.ListSessionDispatchesResponse_COVERAGE_RETAINED_DISPATCH_ROWS {
		t.Fatalf("continued after admission and receipt update: %v", last)
	}
	fresh := page("", 0)
	if len(fresh.Dispatches) != 4 || fresh.Dispatches[0].GetCommandId() != "test-later" || fresh.NextPageToken != "" || fresh.Coverage != dispatcherpb.ListSessionDispatchesResponse_COVERAGE_RETAINED_DISPATCH_ROWS {
		t.Fatalf("fresh retained-row enumeration: %v", fresh)
	}
}

func TestBatchGetDispatchesRetainsOriginalsAcrossEnvironmentDeletionAndLimitsResponseBytes(t *testing.T) {
	ctx := t.Context()
	queueStore := testStore(t, 5)
	id, uid := uuid.NewString(), uuid.NewString()
	text := strings.Repeat("x", 2<<20)
	for _, cmd := range []string{"one", "two"} {
		if _, err := enqueueWithSession(t, queueStore, ctx, id, uid, input(cmd, text)); err != nil {
			t.Fatal(err)
		}
	}
	if err := queueStore.EndEnvironment(ctx, uid); err != nil {
		t.Fatal(err)
	}
	peers := authorityClients(t, queueStore, &authorityInventory{snapshotErr: errors.New("inventory down")}, nil)
	req := &dispatcherpb.BatchGetDispatchesRequest{SessionId: id, CommandIds: []string{"one", "two"}}
	if _, err := peers.component.BatchGetDispatches(authoritySVIDContext(t), req); status.Code(err) != codes.ResourceExhausted {
		t.Fatalf("batch byte limit: %v", err)
	}
	req.CommandIds = []string{"two"}
	result, err := peers.component.BatchGetDispatches(authoritySVIDContext(t), req)
	if err != nil || len(result.GetResults()) != 1 {
		t.Fatalf("retained command read: %v", err)
	}
	row := result.Results[0].GetDispatch()
	if row.GetSessionId() != id || row.GetEnvironmentUid() != uid || row.GetCommand().GetSubmitInput().GetText() != text || row.GetState() != dispatcherpb.DeliveryState_DELIVERY_STATE_QUEUED_IN_DISPATCHER {
		t.Fatal("did not recover the original and final delivery outcome")
	}
}
