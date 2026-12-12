package rpc

import (
	"context"
	"database/sql"
	"sync"
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/identity/auth"
	workloadauthtesting "github.com/agentydragon/ducktape/agentplane/identity/auth/testing"
	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	transporttesting "github.com/agentydragon/ducktape/agentplane/net/peertls/testing"
	"github.com/agentydragon/ducktape/agentplane/notification_service/api/notifications/notificationspb"
	githubmodel "github.com/agentydragon/ducktape/agentplane/notification_service/internal/sources/github/model" // Distinguishes GitHub-owned types from common notification model types.
	"github.com/agentydragon/ducktape/agentplane/notification_service/internal/storagecodec"
	"github.com/agentydragon/ducktape/agentplane/notification_service/internal/subscriptionstore"
	"github.com/agentydragon/ducktape/agentplane/notification_service/internal/transaction"
	"github.com/agentydragon/ducktape/agentplane/notification_service/internal/wakeup"
	"github.com/agentydragon/ducktape/agentplane/notification_service/model"
	"github.com/agentydragon/ducktape/agentplane/policy_controller/testing/policyservice"
	"github.com/agentydragon/ducktape/agentplane/postgres/wakeups"
	identitypb "github.com/agentydragon/ducktape/agentplane/proto/identity"
	sessionpb "github.com/agentydragon/ducktape/agentplane/proto/session"
	dispatcherpb "github.com/agentydragon/ducktape/agentplane/session_dispatcher/dispatcher/api/session/session_dispatcherpb"
	"github.com/agentydragon/ducktape/agentplane/testing/grpcserver"
	"github.com/agentydragon/ducktape/agentplane/testing/kubeapiserver"
	"github.com/google/uuid"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"

	githubstate "github.com/agentydragon/ducktape/agentplane/notification_service/internal/sources/github/state" // Distinguishes GitHub persistence from local state values.
	"github.com/agentydragon/ducktape/agentplane/testing/postgres"
)

const (
	testAudience  = "test-notification-service"
	testNamespace = "test-namespace"
	// callDeadline only bounds a call that stopped making progress, so a hang fails the test.
	callDeadline        = 30 * time.Second
	identityCaller      = "test-identity-svid"
	otherIdentityCaller = "test-other-identity-svid"
	operatorCaller      = "test-app-service-svid"

	sandboxName      = "test-sandbox"
	otherSandboxName = "other-sandbox"
	operatorName     = "test-operator"
	testSession      = "test-session"
)

var (
	kube *kubeapiserver.Server
	// Bound account tokens are used only to verify retired credentials are rejected.
	sandboxToken, otherSandboxToken, operatorToken, outsiderToken string
	// sandboxUID and otherSandboxUID are the UIDs of the two Sandboxes newServer creates for the current test,
	// and successorUID that of the test Sandbox recreateSandbox puts in its place. Tests run one at a time.
	sandboxUID, otherSandboxUID, successorUID string
)

// Test caller selectors choose authenticated connections without sending synthetic metadata.
type (
	callerContextKey struct{}
	routedClientConn struct {
		address                                    string
		unauthenticated, identity, other, operator *grpc.ClientConn
	}
)

func (r *routedClientConn) connection(ctx context.Context) *grpc.ClientConn {
	switch ctx.Value(callerContextKey{}) {
	case identityCaller:
		return r.identity
	case otherIdentityCaller:
		return r.other
	case operatorCaller:
		return r.operator
	default:
		return r.unauthenticated
	}
}

func (r *routedClientConn) Invoke(ctx context.Context, method string, args, reply any, options ...grpc.CallOption) error {
	return r.connection(ctx).Invoke(ctx, method, args, reply, options...)
}

func (r *routedClientConn) NewStream(ctx context.Context, description *grpc.StreamDesc, method string, options ...grpc.CallOption) (grpc.ClientStream, error) {
	return r.connection(ctx).NewStream(ctx, description, method, options...)
}

func useAPIServer(server *kubeapiserver.Server) (err error) {
	kube = server
	for token, account := range map[*string]auth.Account{
		&sandboxToken:      {Namespace: testNamespace, Name: sandboxName},
		&otherSandboxToken: {Namespace: testNamespace, Name: otherSandboxName},
		&operatorToken:     {Namespace: testNamespace, Name: operatorName},
		&outsiderToken:     {Namespace: "test-elsewhere", Name: sandboxName},
	} {
		if *token, err = server.WorkloadToken(context.Background(), account, testAudience); err != nil {
			return err
		}
	}
	return nil
}

type actionsCall struct {
	owner         subscriptionstore.Owner
	requestID     uuid.UUID
	afterSequence int64
}

// fakeActions answers whether the account may follow an Action request.
type fakeActions struct {
	mu    sync.Mutex
	err   error
	calls []actionsCall
}

func (a *fakeActions) Events(_ context.Context, owner subscriptionstore.Owner, requestID uuid.UUID, afterSequence int64) ([]storagecodec.ActionEvent, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.calls = append(a.calls, actionsCall{owner: owner, requestID: requestID, afterSequence: afterSequence})
	return nil, a.err
}

func (a *fakeActions) failWith(err error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.err = err
}

func (a *fakeActions) asked() []actionsCall {
	a.mu.Lock()
	defer a.mu.Unlock()
	return append([]actionsCall(nil), a.calls...)
}

// fakeGitHub authorizes every source under one access unless it fails.
type fakeGitHub struct {
	mu      sync.Mutex
	access  githubstate.AccessKey
	err     error
	sources []githubmodel.Source
}

func (g *fakeGitHub) Authorize(_ context.Context, source githubmodel.Source) (githubstate.AccessKey, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.sources = append(g.sources, source)
	return g.access, g.err
}

func (g *fakeGitHub) failWith(err error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.err = err
}

func (g *fakeGitHub) authorized() []githubmodel.Source {
	g.mu.Lock()
	defer g.mu.Unlock()
	return append([]githubmodel.Source(nil), g.sources...)
}

type fakeSessions struct {
	observed chan struct{}
	sessions map[string]*dispatcherpb.Session
	err      error
	hangs    bool
}

func nativeSession(sessionID, name, uid string) *dispatcherpb.Session {
	identity := &identitypb.Identity{Name: name}
	if name != "" {
		identity.Uid = name + "-identity-uid"
	}
	return &dispatcherpb.Session{SessionId: sessionID, Identity: identity, Placement: &sessionpb.SessionPlacement{Kind: &sessionpb.SessionPlacement_EnvironmentHosted{
		EnvironmentHosted: &sessionpb.EnvironmentHostedPlacement{Environment: &sessionpb.ExactEnvironment{Name: name, Uid: uid}},
	}}}
}

func sessionWithIdentity(sessionID, name, uid string, identity *identitypb.Identity) *dispatcherpb.Session {
	session := nativeSession(sessionID, name, uid)
	if identity != nil {
		session.Identity = proto.Clone(identity).(*identitypb.Identity)
	}
	return session
}

func (o *fakeSessions) GetSession(ctx context.Context, request *dispatcherpb.GetSessionRequest, _ ...grpc.CallOption) (*dispatcherpb.GetSessionResponse, error) {
	if o.observed != nil {
		select {
		case o.observed <- struct{}{}:
		default:
		}
	}
	if o.hangs {
		<-ctx.Done()
		return nil, ctx.Err()
	}
	if o.err != nil {
		return nil, o.err
	}
	session := o.sessions[request.GetSessionId()]
	if session == nil {
		return nil, status.Error(codes.NotFound, "opening not found")
	}
	return &dispatcherpb.GetSessionResponse{Session: session}, nil
}

type serverConfig struct {
	requestTimeout time.Duration
	githubDisabled bool
}

type testServer struct {
	notifications *Notifications
	client        notificationspb.NotificationsClient
	routes        *routedClientConn
	store         *subscriptionstore.Store
	hub           *wakeups.Hub
	db            *sql.DB
	actions       *fakeActions
	github        *fakeGitHub
	openings      *fakeSessions
	identity      *identitypb.Identity
	methods       auth.Methods
	workload      *workloadauthtesting.IdentityWorkload
	otherWorkload *workloadauthtesting.IdentityWorkload
	ca            *transporttesting.CA
}

// newIdentityWorkload creates a Sandbox workload running as a new Identity of policy, the test's own PolicyService
// on its own database.
func newIdentityWorkload(t *testing.T, policy *policyservice.Fixture, name string) workloadauthtesting.IdentityWorkload {
	t.Helper()
	return workloadauthtesting.NewIdentityWorkload(t, kube, policy, testNamespace, name)
}

func (s testServer) connect(t *testing.T, address, uri string) *grpc.ClientConn {
	t.Helper()
	var security credentials.TransportCredentials
	var err error
	if uri == "" {
		security, err = (&peertls.ClientTLS{CAFile: s.ca.RootFile, ServerURI: peertls.NotificationsURI}).Credentials()
	} else {
		security, err = s.ca.Issue(t, uri).ClientCredentials(peertls.NotificationsURI)
	}
	if err != nil {
		t.Fatal(err)
	}
	conn, err := grpc.NewClient(address, grpc.WithTransportCredentials(security), grpc.WithNoProxy())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	return conn
}

func (s testServer) serve(t *testing.T, methods auth.Methods, timeout time.Duration, handler notificationspb.NotificationsServer) *routedClientConn {
	t.Helper()
	serving := s.ca.Issue(t, peertls.NotificationsURI)
	serverTLS, err := serving.WorkloadServerTLSConfigWithServices(peertls.NotificationsURI, true)
	if err != nil {
		t.Fatal(err)
	}
	server := grpc.NewServer(append(methods.ServerOptions(timeout), grpc.Creds(credentials.NewTLS(serverTLS)))...)
	notificationspb.RegisterNotificationsServer(server, handler)
	address := grpcserver.Serve(t, server)
	return &routedClientConn{
		address:         address,
		identity:        s.connect(t, address, s.workload.URI),
		other:           s.connect(t, address, s.otherWorkload.URI),
		operator:        s.connect(t, address, peertls.AppURI),
		unauthenticated: s.connect(t, address, ""),
	}
}

// newServer serves the API over the shared database, emptied of earlier tests' subscriptions, with a hub listening to
// the channel the watches follow. Its workloads register in a PolicyService of their own.
func newServer(t *testing.T, configure ...func(*serverConfig)) testServer {
	t.Helper()
	config := serverConfig{requestTimeout: callDeadline}
	for _, configure := range configure {
		configure(&config)
	}
	db := postgres.Open(t, integrationDatabase.URL)
	if _, err := db.ExecContext(t.Context(), `TRUNCATE subscription CASCADE`); err != nil {
		t.Fatal(err)
	}
	hub, err := wakeups.Listen(t.Context(), integrationDatabase.URL, wakeup.WorkChannel, wakeup.SubscriptionChannel)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { hub.Close() })
	// Identities live in this test's PolicyService only, so its workloads and the service's Identity reads share it.
	policy := policyservice.NewFromConfig(t, kube.Config, testNamespace, peertls.NotificationsURI)
	identityWorkload := newIdentityWorkload(t, policy, sandboxName)
	testIdentity := &identitypb.Identity{Name: identityWorkload.Identity.Name, Uid: string(identityWorkload.Identity.UID)}
	otherWorkload := newIdentityWorkload(t, policy, otherSandboxName)
	sandboxUID, otherSandboxUID, successorUID = string(identityWorkload.Sandbox.UID), string(otherWorkload.Sandbox.UID), ""
	identities := policy.View()
	server := testServer{
		store: subscriptionstore.New(db, transaction.New(db), subscriptionstore.Quotas{
			SessionsPerAccount: 64, ActiveSubscriptionsPerSession: 64,
		}),
		hub: hub, db: db,
		actions:  &fakeActions{},
		github:   &fakeGitHub{access: githubstate.AccessKey{AppID: 11, InstallationID: 22, RepositoryID: 33}},
		identity: testIdentity,
		workload: &identityWorkload, otherWorkload: &otherWorkload,
		ca: transporttesting.NewCA(t),
		openings: &fakeSessions{sessions: map[string]*dispatcherpb.Session{
			testSession: sessionWithIdentity(testSession, sandboxName, sandboxUID, testIdentity),
		}},
	}
	options := Options{
		Store: server.store, Wakeups: hub,
		Actions:                server.actions,
		OperatorReaderServices: []string{peertls.AppURI},
		Sessions:               server.openings, RequestTimeout: config.requestTimeout,
	}
	if !config.githubDisabled {
		options.GitHub = server.github
	}
	server.notifications = NewNotifications(options)
	svidResolver := identityWorkload.SVIDResolver(t, []string{testNamespace}, identities)
	server.methods, err = Methods(options, svidResolver)
	if err != nil {
		t.Fatal(err)
	}
	server.routes = server.serve(t, server.methods, config.requestTimeout, server.notifications)
	server.client = notificationspb.NewNotificationsClient(server.routes)
	return server
}

// bearing selects a test SVID caller, or sends an actual bearer for rejection tests.
func bearing(t *testing.T, token string) context.Context {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), callDeadline)
	t.Cleanup(cancel)
	switch token {
	case "":
		return ctx
	case identityCaller, otherIdentityCaller, operatorCaller:
		return context.WithValue(ctx, callerContextKey{}, token)
	}
	return metadata.AppendToOutgoingContext(ctx, "authorization", "Bearer "+token)
}

func requireCode(t *testing.T, err error, want codes.Code) {
	t.Helper()
	if got := status.Code(err); got != want {
		t.Fatalf("code = %v (%v), want %v", got, err, want)
	}
}

func actionsSource(requestID uuid.UUID, afterSequence int32) *notificationspb.Source {
	return &notificationspb.Source{Provider: &notificationspb.Source_Actions{
		Actions: &notificationspb.ActionsSource{RequestId: requestID.String(), AfterSequence: afterSequence},
	}}
}

// createRequest follows a new Action request for the test Session of the test Sandbox.
func createRequest(key string) *notificationspb.CreateSubscriptionRequest {
	return &notificationspb.CreateSubscriptionRequest{
		SessionId: testSession, IdempotencyKey: key, Source: actionsSource(uuid.New(), 0),
	}
}

// subscribe makes the Sandbox's subscription to a new Action request, for a Session of its own when it names one.
func (s testServer) subscribe(t *testing.T, key string, sessionID ...string) *notificationspb.Subscription {
	t.Helper()
	request := createRequest(key)
	if len(sessionID) > 0 {
		request.SessionId = sessionID[0]
		s.openings.sessions[sessionID[0]] = sessionWithIdentity(sessionID[0], sandboxName, sandboxUID, s.identity)
	}
	response, err := s.client.CreateSubscription(bearing(t, identityCaller), request)
	if err != nil {
		t.Fatal(err)
	}
	return response.GetSubscription()
}

// recreateSandbox deletes the test Sandbox and creates another under its name, whose UID becomes successorUID.
func (s testServer) recreateSandbox(t *testing.T) notificationspb.NotificationsClient {
	t.Helper()
	s.workload.Workload.Revoke(t)
	successor := workloadauthtesting.NewWorkloadForIdentity(t, kube, s.workload.Policy, testNamespace, sandboxName, s.workload.Identity)
	successorUID = string(successor.Sandbox.UID)
	sandboxUID = successorUID
	s.openings.sessions["another-session"] = sessionWithIdentity("another-session", sandboxName, successorUID, s.identity)
	return notificationspb.NewNotificationsClient(s.connect(t, s.routes.address, successor.URI))
}

// record sets the subscription's Action source as read through the given sequence.
func (s testServer) record(t *testing.T, subscription *notificationspb.Subscription, through int64) {
	t.Helper()
	postgres.Exec(t, s.db, `UPDATE subscription SET actions_after_sequence = $2 WHERE id = $1`, subscription.GetId(), through)
}

// subscribedSessionIDs are the IDs of the Sessions with subscriptions the execution Identity incarnation owns.
func (s testServer) subscribedSessionIDs(t *testing.T, identity model.Identity) []string {
	t.Helper()
	rows, err := s.db.QueryContext(t.Context(), `SELECT DISTINCT session_id FROM subscription WHERE owner_identity_name = $1 AND owner_identity_uid = $2`, identity.Name, identity.UID)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			t.Fatal(err)
		}
		ids = append(ids, id)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return ids
}

// requireNoSubscribedSession checks that the test Identity has no Session with subscriptions.
func (s testServer) requireNoSubscribedSession(t *testing.T) {
	t.Helper()
	if sessions := s.subscribedSessionIDs(t, model.Identity{Name: s.identity.GetName(), UID: s.identity.GetUid()}); len(sessions) != 0 {
		t.Fatalf("subscribed Sessions = %v, want none", sessions)
	}
}
