package connections

import (
	"context"
	"database/sql"
	"fmt"
	"net/http"
	"os"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/identity/auth"
	"github.com/agentydragon/ducktape/agentplane/identity/operator"
	"github.com/agentydragon/ducktape/agentplane/identity/operator/testissuer"
	pb "github.com/agentydragon/ducktape/agentplane/mcp_edge/api/connection/connection_servicepb"
	"github.com/agentydragon/ducktape/agentplane/mcp_edge/internal/admission"
	"github.com/agentydragon/ducktape/agentplane/mcp_edge/internal/connectionhttp"
	"github.com/agentydragon/ducktape/agentplane/mcp_edge/migrations"
	"github.com/agentydragon/ducktape/agentplane/policy_controller/testing/policyservice"
	"github.com/agentydragon/ducktape/agentplane/testing/grpcserver"
	"github.com/agentydragon/ducktape/agentplane/testing/listenertest"
	"github.com/agentydragon/ducktape/agentplane/testing/postgres"
	testwakeups "github.com/agentydragon/ducktape/agentplane/testing/wakeups"
	"github.com/google/uuid"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
)

var integrationDatabase *postgres.Database

func TestMain(m *testing.M) {
	// policyservice.RunTests makes the PolicyService that claims_policy_test.go serves keep Identities in its own database.
	os.Exit(policyservice.RunTests(func() int { return postgres.RunIntegrationTests(m.Run, migrations.Up, &integrationDatabase) }))
}

const (
	// callDeadline only bounds a call that stopped making progress, so a hang fails the test.
	callDeadline = 30 * time.Second
	testIssuer   = "https://test-issuer.example"
	// The operators a test calls as: the bearer `Bearer <subject>` proves the subject, of testIssuer.
	testOperator      = "test-operator"
	testOtherOperator = "test-other-operator"
	// updatesConnection is the application name of the LISTEN connection that wakes the watches.
	updatesConnection = "test-connection-updates"
)

var (
	callerIdentity      = auth.Identity{Name: "test-caller", UID: "00000000-0000-4000-8000-000000000001"}
	otherIdentity       = auth.Identity{Name: "test-other-caller", UID: "00000000-0000-4000-8000-000000000002"}
	unavailableIdentity = auth.Identity{Name: "test-unavailable", UID: "00000000-0000-4000-8000-000000000003"}
)

// testGate controls the operator admission that Connection service integration tests depend on.
type testGate struct {
	mu       sync.Mutex
	refused  map[string]bool
	draining context.Context
	drain    context.CancelFunc
}

func subjectOf(ctx context.Context) string {
	md, _ := metadata.FromIncomingContext(ctx)
	subject, _ := auth.BearerToken(md.Get("authorization"))
	return subject
}

func (g *testGate) Operator(ctx context.Context) (string, string) { return testIssuer, subjectOf(ctx) }

func (g *testGate) Recheck(ctx context.Context) error {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.refused[subjectOf(ctx)] {
		return status.Error(codes.Unauthenticated, "invalid bearer")
	}
	return nil
}

func (g *testGate) DrainingContext() context.Context { return g.draining }

// refuse stops accepting the operator's bearer, as the Gate does once a token expires.
func (g *testGate) refuse(subject string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.refused[subject] = true
}

// testIdentities is the current policy namespace Identity view and direct UID reader the test sets.
type testIdentities struct {
	mu         sync.Mutex
	identities []auth.Identity
	uids       map[string]string
	stale      bool
}

func (c *testIdentities) ConnectionIdentities() ([]auth.Identity, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.stale {
		return nil, false
	}
	return slices.Clone(c.identities), true
}

func (c *testIdentities) GetIdentityUID(_ context.Context, name string) (string, bool, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	uid, ok := c.uids[name]
	return uid, ok, nil
}

func (c *testIdentities) goStale() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.stale = true
}

// live makes the named Identities the picker can currently offer.
func (c *testIdentities) live(identities ...auth.Identity) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.identities = identities
	c.uids = make(map[string]string, len(identities))
	for _, identity := range identities {
		c.uids[identity.Name] = identity.UID
	}
}

// served is the service over a database of its own, on a gRPC server and an optional HTTP server.
type served struct {
	db         *sql.DB
	store      *Store
	gate       *testGate
	identities *testIdentities
	issuer     *testissuer.Issuer
	service    pb.ConnectionServiceServer
	client     pb.ConnectionServiceClient
	// url is the base URL of the MCP Edge HTTP routes.
	url string
}

func serve(t *testing.T) *served { return serveWithClaims(t, ClaimsOff()) }

func serveWithClaims(t *testing.T, claims *Claimer) *served {
	t.Helper()
	dsn := integrationDatabase.Clone(t)
	db := postgres.Open(t, dsn)
	// The LISTEN connection is named so a test can drop it.
	listening := postgres.URLWithApplicationName(t, dsn, updatesConnection)
	updates := testwakeups.NewHub(t, listening.String(), UpdatesChannel)
	draining, drain := context.WithCancel(context.Background())
	t.Cleanup(drain)
	s := &served{
		db:   db,
		gate: &testGate{refused: map[string]bool{}, draining: draining, drain: drain},
		identities: &testIdentities{
			identities: []auth.Identity{callerIdentity, otherIdentity},
			uids:       map[string]string{callerIdentity.Name: callerIdentity.UID, otherIdentity.Name: otherIdentity.UID},
		},
	}
	s.store = NewStore(db, s.identities, s.identities, claims)
	connectionService := NewService(s.store, s.gate, updates)
	s.service = connectionService
	server := grpc.NewServer()
	pb.RegisterConnectionServiceServer(server, connectionService)
	grpcAddr := grpcserver.Serve(t, server)
	connection := grpcserver.NewClient(t, grpcAddr, grpc.WithTransportCredentials(insecure.NewCredentials()))
	s.client = pb.NewConnectionServiceClient(connection)
	return s
}

func (s *served) serveHTTP(t *testing.T) {
	t.Helper()
	s.issuer = testissuer.New(t)
	operators, err := operator.NewVerifier(s.issuer.Settings(operator.ProfileAuthentik))
	if err != nil {
		t.Fatal(err)
	}
	handler, err := connectionhttp.NewHandler(t.Context(), s.service, admission.NewGate(operators))
	if err != nil {
		t.Fatal(err)
	}
	listener := listenertest.Loopback(t)
	server := &http.Server{Handler: handler, ReadHeaderTimeout: callDeadline}
	go func() { _ = server.Serve(listener) }()
	t.Cleanup(func() { server.Close() })
	s.url = "http://" + listener.Addr().String()
}

// as is a call context that presents the operator's bearer, bounded by callDeadline.
func as(t *testing.T, subject string) context.Context {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), callDeadline)
	t.Cleanup(cancel)
	return metadata.AppendToOutgoingContext(ctx, "authorization", "Bearer "+subject)
}

func wantCode(t *testing.T, what string, err error, code codes.Code) {
	t.Helper()
	if status.Code(err) != code {
		t.Errorf("%s: %v, want %v", what, err, code)
	}
}

// storedGrant is a grant as the authorization server stores it.
type storedGrant struct {
	identity *auth.Identity
	status   grantStatus
}

// connect stores a Connection created at the time with the grants in revision order. An active grant was activated,
// and a revoked one revoked, a minute after the Connection was created.
func (s *served) connect(t *testing.T, name string, createdAt time.Time, bound *auth.Identity, grants ...storedGrant) uuid.UUID {
	t.Helper()
	id := uuid.New()
	var boundName, boundUID any
	if bound != nil {
		uid, err := uuid.Parse(bound.UID)
		if err != nil {
			t.Fatal(err)
		}
		boundName, boundUID = bound.Name, uid
	}
	if _, err := s.db.ExecContext(t.Context(), `
		INSERT INTO external_connection (id, display_name, bound_identity_name, bound_identity_uid, binding_version, version,
			created_at, updated_at)
		VALUES ($1, $2, $3, $4, 0, 1, $5, $5)`, id, name, boundName, boundUID, createdAt); err != nil {
		t.Fatal(err)
	}
	later := createdAt.Add(time.Minute)
	for i, g := range grants {
		var activatedAt, revokedAt *time.Time
		switch g.status {
		case grantActive:
			activatedAt = &later
		case grantRevoked:
			revokedAt = &later
		}
		var identityName, identityUID any
		if g.identity != nil {
			uid, err := uuid.Parse(g.identity.UID)
			if err != nil {
				t.Fatal(err)
			}
			identityName, identityUID = g.identity.Name, uid
		}
		if _, err := s.db.ExecContext(t.Context(), `
			INSERT INTO external_connection_grant (id, connection_id, revision, original_identity_name, original_identity_uid, issuer, client_id,
				status, created_at, activated_at, revoked_at)
			VALUES ($1, $2, $3, $4, $5, 'https://test-actions.example', $6, $7, $8, $9, $10)`,
			uuid.New(), id, i+1, identityName, identityUID, fmt.Sprintf("test-client-%d", i+1),
			g.status, createdAt, activatedAt, revokedAt); err != nil {
			t.Fatal(err)
		}
	}
	return id
}

// active connects a Connection bound to the account through one active grant, created now.
func (s *served) active(t *testing.T, name string, identity auth.Identity) *pb.Connection {
	t.Helper()
	return s.get(t, s.connect(t, name, now(), &identity, storedGrant{identity: &identity, status: grantActive}))
}

func (s *served) get(t *testing.T, id uuid.UUID) *pb.Connection {
	t.Helper()
	got, err := s.client.GetConnection(as(t, testOperator), &pb.GetConnectionRequest{ConnectionId: id.String()})
	if err != nil {
		t.Fatal(err)
	}
	return got.GetConnection()
}

func (c *testIdentities) LookupUID(uid string) (auth.Identity, bool, error) {
	identities, _ := c.ConnectionIdentities()
	for _, id := range identities {
		if id.UID == uid {
			return id, true, nil
		}
	}
	return auth.Identity{}, false, nil
}
