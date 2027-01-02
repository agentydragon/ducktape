package proxy

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"net/http"
	"net/netip"
	"strconv"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/egress/internal/decision"
	"github.com/agentydragon/ducktape/agentplane/egress/internal/pgtest"
	"github.com/agentydragon/ducktape/agentplane/egress/internal/policy"
	"github.com/agentydragon/ducktape/agentplane/egress/internal/upstream"
	"github.com/agentydragon/ducktape/agentplane/egress/resources"
	workloadauthtesting "github.com/agentydragon/ducktape/agentplane/identity/auth/testing"
	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	resourcepb "github.com/agentydragon/ducktape/agentplane/policy/api/resourcev1"
	"github.com/agentydragon/ducktape/agentplane/testing/listenertest"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgproto3"
)

const (
	postgresProxyTestHost     = "postgres.test"
	postgresProxyTestUser     = "reader"
	postgresProxyTestDatabase = "app"
	postgresProxyTestPassword = "database-password"
	postgresProxyBackendPID   = uint32(12345)
	postgresProxyClientPID    = uint32(23456)
	postgresProxyClientKey    = uint32(78901)
)

var postgresProxyBackendKey = []byte{0, 1, 9, 50}

func TestSendPostgresCancelStopsStalledConnectionWhenContextIsCanceled(t *testing.T) {
	l := newLab(t)
	listener := listenertest.Loopback(t)
	defer listener.Close()
	_, portText, err := net.SplitHostPort(listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	port, err := strconv.Atoi(portText)
	if err != nil {
		t.Fatal(err)
	}
	accepted := make(chan net.Conn, 1)
	go func() {
		conn, err := listener.Accept()
		if err == nil {
			accepted <- conn
		}
	}()

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		done <- l.proxy.sendPostgresCancel(ctx, upstream.Pin{
			Host: postgresProxyTestHost, Port: port, Address: netip.MustParseAddr("127.0.0.1"),
		}, postgresProxyTestHost, postgresProxyBackendPID, postgresProxyBackendKey)
	}()
	var conn net.Conn
	select {
	case conn = <-accepted:
	case <-time.After(5 * time.Second):
		cancel()
		t.Fatal("cancellation did not establish its upstream socket")
	}
	defer conn.Close()
	if err := conn.SetReadDeadline(time.Now().Add(5 * time.Second)); err != nil {
		t.Fatal(err)
	}
	var sslRequest [8]byte
	if _, err := io.ReadFull(conn, sslRequest[:]); err != nil {
		t.Fatalf("read PostgreSQL SSLRequest: %v", err)
	}
	cancel()
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("cancellation succeeded without an upstream SSL response")
		}
	case <-time.After(time.Second):
		t.Fatal("canceling the context did not interrupt the established stalled socket")
	}
}

func TestPostgresCancellationWorksDuringPolicyWatchFailure(t *testing.T) {
	l := newLab(t)
	var startups atomic.Int64
	canceled := make(chan pgproto3.CancelRequest, 4)
	port := pgtest.Start(t, issue(t, l.upstreamCA, postgresProxyTestHost), pgtest.Script{
		Key:     pgproto3.BackendKeyData{ProcessID: postgresProxyBackendPID, SecretKey: postgresProxyBackendKey},
		Startup: func(string, *pgproto3.StartupMessage) { startups.Add(1) },
		Cancel:  func(message pgproto3.CancelRequest) { canceled <- message },
	})
	portNumber := int32(port)
	l.lookup = func(host string) []netip.Addr {
		if host == postgresProxyTestHost {
			return []netip.Addr{netip.MustParseAddr("127.0.0.1")}
		}
		return nil
	}
	credential := resources.Credential{
		Name: "postgres-reader", UID: "00000000-0000-4000-8000-000000000001",
		Source:  resources.SecretKey{Name: "postgres", Key: "password"},
		Targets: []resources.Target{resources.PostgresPassword{}},
	}
	l.index.PutCredential(credential)
	l.index.PutSecret(resources.NewSecret("postgres", map[string]string{"password": postgresProxyTestPassword}))
	l.allow(&resourcepb.Grant{Permission: &resourcepb.Grant_Postgres{Postgres: &resourcepb.PostgresAccess{CredentialRef: &resourcepb.CredentialRef{Uid: credential.UID}, Endpoint: &resourcepb.PostgresRule{
		Host: postgresProxyTestHost, Port: portNumber, Username: postgresProxyTestUser,
		Databases: []string{postgresProxyTestDatabase},
	}}}})
	cancellations := newProxyTestPostgresCancellations()
	l.options.PostgresCancels = cancellations
	l.options.PostgresSetupTimeout = 5 * time.Second
	l.options.PostgresDrainGrace = 100 * time.Millisecond
	l.proxy, l.address = startProxy(t, "127.0.0.1:0", l.options, l.proxyTLS)

	client, err := connectProxyTestPostgres(t, l, credential.Placeholder())
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close(context.Background())
	if client.PID() != postgresProxyClientPID || binary.BigEndian.Uint32(client.SecretKey()) != postgresProxyClientKey {
		t.Fatalf("client backend key = %d/%x, want mapped key %d/%d", client.PID(), client.SecretKey(), postgresProxyClientPID, postgresProxyClientKey)
	}
	if got := startups.Load(); got != 1 {
		t.Fatalf("fake PostgreSQL startup count = %d, want 1 active session", got)
	}

	_, err = connectProxyTestPostgres(t, l, "wrong-placeholder")
	var badPassword *pgconn.PgError
	if !errors.As(err, &badPassword) || badPassword.Code != "28P01" {
		t.Fatalf("wrong placeholder got %v, want SQLSTATE 28P01", err)
	}
	var admissions, refusals int
	for _, record := range l.records.all() {
		if record.Method != "POSTGRES" {
			continue
		}
		if record.Phase != decision.PostgresStartup || record.Host != postgresProxyTestHost {
			t.Fatalf("unexpected PostgreSQL startup audit record: %+v", record)
		}
		if record.Outcome == decision.Allow {
			admissions++
		} else if record.Reason != nil && *record.Reason == decision.PlaceholderUnresolved {
			refusals++
		}
	}
	if admissions != 1 || refusals != 1 {
		t.Fatalf("PostgreSQL startup audit recorded %d admissions and %d bad placeholder refusals, want one each", admissions, refusals)
	}

	failWatch(l, policy.Credentials)
	if l.index.Health.Available() {
		t.Fatal("policy health remained available after a watch failure")
	}
	sendProxyTestPostgresCancel(t, l, l.proxyClientTLS, client.PID(), client.SecretKey())
	select {
	case got := <-canceled:
		if got.ProcessID != postgresProxyBackendPID || !bytes.Equal(got.SecretKey, postgresProxyBackendKey) {
			t.Fatalf("upstream cancellation key = %d/%x, want real key %d/%x", got.ProcessID, got.SecretKey, postgresProxyBackendPID, postgresProxyBackendKey)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("cancellation did not reach the active PostgreSQL session while policy health was down")
	}

	other := workloadauthtesting.NewRegisteredWorkload(t, l.policy, runnerNamespace, "other-"+uuid.NewString()[:8])
	otherLeaf := l.proxyCA.Issue(t, other.URI)
	otherClientTLS, err := otherLeaf.ClientTLSConfig(peertls.EgressProxyURI)
	if err != nil {
		t.Fatal(err)
	}
	otherClientTLS.NextProtos = []string{"http/1.1"}
	sendProxyTestPostgresCancel(t, l, otherClientTLS, client.PID(), client.SecretKey())
	select {
	case got := <-canceled:
		t.Fatalf("cross-Identity cancellation reached PostgreSQL: %d/%x", got.ProcessID, got.SecretKey)
	case <-time.After(100 * time.Millisecond):
	}

	startupCount := startups.Load()
	rejected, err := connectProxyTestPostgres(t, l, credential.Placeholder())
	if err == nil {
		_ = rejected.Close(context.Background())
		t.Fatal("new PostgreSQL session admitted while policy health was down")
	}
	var fatal *pgconn.PgError
	if !errors.As(err, &fatal) || fatal.Code != "28000" {
		t.Fatalf("startup denial = %v, want SQLSTATE 28000", err)
	}
	if got := startups.Load(); got != startupCount {
		t.Fatalf("fake PostgreSQL startup count = %d after unhealthy startup, want unchanged %d", got, startupCount)
	}

	// The replacement keeps the legacy rule, placeholder and password usable. Even during a
	// watch outage, the session must end when the locally observed credential UID changes.
	credential.UID = "00000000-0000-4000-8000-000000000002"
	l.index.PutCredential(credential)
	if err := client.Conn().SetReadDeadline(time.Now().Add(5 * time.Second)); err != nil {
		t.Fatal(err)
	}
	var one [1]byte
	if _, err := client.Conn().Read(one[:]); err == nil || isTimeout(err) {
		t.Fatalf("revoked PostgreSQL session remained open: %v", err)
	}
	if err := client.Conn().SetReadDeadline(time.Time{}); err != nil {
		t.Fatal(err)
	}
	if !cancellations.waitUnregistered(5 * time.Second) {
		t.Fatal("revoked session kept its cancellation registration")
	}
}

func TestPostgresDrainClosesIdleSessionAfterItsGrace(t *testing.T) {
	l := newLab(t)
	l.proxy.options.PostgresDrainGrace = 100 * time.Millisecond
	client, tunnel := net.Pipe()
	defer client.Close()
	defer tunnel.Close()
	finish := l.proxy.postgresFlights.begin()
	defer finish()
	if !l.proxy.postgresTunnels.add(tunnel) {
		t.Fatal("could not track an idle PostgreSQL tunnel")
	}
	defer l.proxy.postgresTunnels.remove(tunnel)

	start := time.Now()
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer cancel()
	if err := l.proxy.Drain(ctx); err != nil {
		t.Fatal(err)
	}
	if elapsed := time.Since(start); elapsed < l.proxy.options.PostgresDrainGrace {
		t.Fatalf("drain returned after %v without honoring grace", elapsed)
	}
	_ = client.SetReadDeadline(time.Now().Add(time.Second))
	if _, err := client.Read(make([]byte, 1)); !errors.Is(err, io.EOF) {
		t.Fatalf("idle PostgreSQL tunnel remained open: %v", err)
	}
}

func connectProxyTestPostgres(t *testing.T, l *lab, placeholder string) (*pgconn.PgConn, error) {
	t.Helper()
	config, err := pgconn.ParseConfig("host=127.0.0.1 sslmode=disable")
	if err != nil {
		t.Fatal(err)
	}
	config.User, config.Database, config.Password = postgresProxyTestUser, postgresProxyTestDatabase, placeholder
	config.SSLNegotiation = "postgres"
	config.TLSConfig = &tls.Config{
		MinVersion: tls.VersionTLS12, RootCAs: l.roots, ServerName: postgresProxyTestHost,
	}
	config.DialFunc = func(ctx context.Context, _, _ string) (net.Conn, error) {
		tunnel, response := connectAtWithin(t, ctx, l.address, l.proxyClientTLS, postgresTunnelAuthority, "")
		if response.StatusCode != http.StatusOK {
			_ = tunnel.Close()
			return nil, errors.New(response.Status)
		}
		return tunnel, nil
	}
	return pgconn.ConnectConfig(bounded(t), config)
}

func sendProxyTestPostgresCancel(t *testing.T, l *lab, clientTLS *tls.Config, pid uint32, secret []byte) {
	t.Helper()
	tunnel, response := connectAt(t, l.address, clientTLS, postgresTunnelAuthority, "")
	if response.StatusCode != http.StatusOK {
		t.Fatalf("PostgreSQL cancellation CONNECT: %s", response.Status)
	}
	request, err := (&pgproto3.CancelRequest{ProcessID: pid, SecretKey: secret}).Encode(nil)
	if err != nil {
		t.Fatal(err)
	}
	writeProxyTestPostgres(t, tunnel, request)
	_ = tunnel.Close()
}

func writeProxyTestPostgres(t *testing.T, conn net.Conn, data []byte) {
	t.Helper()
	for len(data) > 0 {
		written, err := conn.Write(data)
		if err != nil {
			t.Fatal(err)
		}
		if written == 0 {
			t.Fatal("PostgreSQL test write returned no progress")
		}
		data = data[written:]
	}
}

func isTimeout(err error) bool {
	var timeout net.Error
	return errors.As(err, &timeout) && timeout.Timeout()
}

type proxyTestPostgresCancellation struct {
	mu      sync.Mutex
	entries map[postgresTestCancelKey]proxyTestCancelEntry
}

type postgresTestCancelKey struct{ pid, secret uint32 }

type proxyTestCancelEntry struct {
	name, uid string
	cancel    func(context.Context)
}

func newProxyTestPostgresCancellations() *proxyTestPostgresCancellation {
	return &proxyTestPostgresCancellation{entries: make(map[postgresTestCancelKey]proxyTestCancelEntry)}
}

func (c *proxyTestPostgresCancellation) Register(name, uid string, cancel func(context.Context)) (uint32, uint32, func(), error) {
	if name == "" || uid == "" || cancel == nil {
		return 0, 0, nil, errors.New("invalid test cancellation registration")
	}
	key := postgresTestCancelKey{pid: postgresProxyClientPID, secret: postgresProxyClientKey}
	c.mu.Lock()
	if _, exists := c.entries[key]; exists {
		c.mu.Unlock()
		return 0, 0, nil, errors.New("duplicate test cancellation registration")
	}
	c.entries[key] = proxyTestCancelEntry{name: name, uid: uid, cancel: cancel}
	c.mu.Unlock()
	var once sync.Once
	cleanup := func() {
		once.Do(func() {
			c.mu.Lock()
			delete(c.entries, key)
			c.mu.Unlock()
		})
	}
	return key.pid, key.secret, cleanup, nil
}

func (c *proxyTestPostgresCancellation) Cancel(ctx context.Context, name, uid string, pid, secret uint32) error {
	c.mu.Lock()
	entry, exists := c.entries[postgresTestCancelKey{pid: pid, secret: secret}]
	c.mu.Unlock()
	if !exists || entry.name != name || entry.uid != uid {
		return errors.New("test cancellation identity or key mismatch")
	}
	entry.cancel(ctx)
	return nil
}

func (c *proxyTestPostgresCancellation) waitUnregistered(timeout time.Duration) bool {
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		c.mu.Lock()
		registered := len(c.entries) != 0
		c.mu.Unlock()
		if !registered {
			return true
		}
		time.Sleep(10 * time.Millisecond)
	}
	return false
}
