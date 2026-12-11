package pgwire

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"math/big"
	"net"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/egress/internal/pgtest"
	"github.com/jackc/pgx/v5/pgproto3"
	"github.com/xdg-go/scram"
)

const (
	proxySNI       = "pg.proxy.test"
	upstreamSNI    = "postgres.upstream.test"
	requestedUser  = "agent"
	requestedDB    = "agentdb"
	clientPassword = "egress-placeholder"
	actualPassword = "database-secret"
)

type testContextKey struct{}

func TestServeConnUsesSNIIdentityAndAnIndependentUpstreamPassword(t *testing.T) {
	certificate, roots := testCertificate(t, proxySNI, upstreamSNI)
	postgres := startFakePostgres(t, certificate)
	upstreamPort := postgres.port

	serveCtx := context.WithValue(context.Background(), testContextKey{}, "session-context")
	var afterAuth int
	var closed int
	var cancelCleaned int
	var mu sync.Mutex
	target := &Upstream{
		Host:           upstreamSNI,
		Port:           upstreamPort,
		PinnedIP:       net.ParseIP("127.0.0.1"),
		Password:       actualPassword,
		ClientPassword: clientPassword,
		TLSConfig:      &tls.Config{RootCAs: roots},
		RegisterCancel: func(_ context.Context, pid, secret uint32) (uint32, uint32, func(), error) {
			if pid != postgresBackendPID || secret != postgresBackendSecret {
				return 0, 0, nil, errors.New("unexpected actual backend key")
			}
			return clientBackendPID, clientBackendSecret, func() {
				mu.Lock()
				cancelCleaned++
				mu.Unlock()
			}, nil
		},
	}
	target.AfterAuthentication = func(setupCtx, sessionCtx context.Context) error {
		if _, ok := setupCtx.Deadline(); !ok {
			return errors.New("admission setup context has no deadline")
		}
		if sessionCtx.Value(testContextKey{}) != "session-context" {
			return errors.New("admission tracking received a setup context")
		}
		if _, ok := sessionCtx.Deadline(); ok {
			return errors.New("admission tracking context inherited the setup deadline")
		}
		trackedCtx, cancel := context.WithCancel(sessionCtx)
		target.Context = trackedCtx
		target.Close = func() {
			cancel()
			mu.Lock()
			closed++
			mu.Unlock()
		}
		mu.Lock()
		afterAuth++
		mu.Unlock()
		return nil
	}

	proxy, proxyAddress := startProxy(t, certificate, serveCtx, func(_ context.Context, identity ClientIdentity) (*Upstream, error) {
		if identity.TLSName != proxySNI || identity.User != requestedUser || identity.Database != requestedDB {
			return nil, errors.New("client identity did not match the startup packet")
		}
		if identity.StartupParameters["application_name"] != "pgwire-test" {
			return nil, errors.New("startup runtime parameter was lost")
		}
		return target, nil
	}, nil)
	defer proxy.Close()

	// Send the first post-auth message in the same TLS write as the final SCRAM frame.
	payload := []byte{0, 0xff, 0x80, 0, 'a'}
	clientConn, frontend := connectAndStartSCRAM(t, proxyAddress, roots, proxySNI)
	if err := finishSCRAM(t, clientConn, frontend, clientPassword, &pgproto3.Bind{
		ParameterFormatCodes: []int16{1}, Parameters: [][]byte{payload},
	}); err != nil {
		t.Fatal(err)
	}
	defer clientConn.Close()
	backendKey, statuses := readStartupComplete(t, frontend)
	if backendKey.ProcessID != clientBackendPID || backendKey.SecretKey != clientBackendSecret {
		t.Fatalf("client received backend key %+v, want mapped key %d/%d", backendKey, clientBackendPID, clientBackendSecret)
	}
	if backendKey.ProcessID == postgresBackendPID || backendKey.SecretKey == postgresBackendSecret {
		t.Fatalf("client received an upstream backend key: %+v", backendKey)
	}
	if statuses["server_version"] != "17.1" {
		t.Fatalf("server_version = %q, want 17.1", statuses["server_version"])
	}

	message, err := frontend.Receive()
	if err != nil {
		t.Fatal(err)
	}
	row, ok := message.(*pgproto3.DataRow)
	if !ok || len(row.Values) != 1 || !bytes.Equal(row.Values[0], payload) {
		t.Fatalf("binary relay result = %#v; want DataRow containing %x", message, payload)
	}

	select {
	case name := <-postgres.clientSNI:
		if name != upstreamSNI {
			t.Fatalf("upstream TLS SNI = %q, want %q", name, upstreamSNI)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("upstream TLS handshake did not complete")
	}
	select {
	case params := <-postgres.startup:
		if params["user"] != requestedUser || params["database"] != requestedDB || params["application_name"] != "pgwire-test" {
			t.Fatalf("upstream startup parameters = %#v", params)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("upstream did not receive a startup packet")
	}

	_ = clientConn.Close()
	select {
	case err := <-proxy.done:
		if err != nil {
			t.Fatalf("ServeConn returned %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("ServeConn did not stop after the client closed")
	}
	mu.Lock()
	defer mu.Unlock()
	if afterAuth != 1 || closed != 1 || cancelCleaned != 1 {
		t.Fatalf("lifecycle counts: AfterAuthentication=%d Close=%d cancel cleanup=%d", afterAuth, closed, cancelCleaned)
	}
}

func TestServeConnRejectsWrongPlaceholderBeforeAdmissionOrDial(t *testing.T) {
	certificate, roots := testCertificate(t, proxySNI, upstreamSNI)
	postgres := startFakePostgres(t, certificate)
	target := &Upstream{
		Host:           upstreamSNI,
		Port:           postgres.port,
		PinnedIP:       net.ParseIP("127.0.0.1"),
		Password:       actualPassword,
		ClientPassword: "wrong-placeholder",
		TLSConfig:      &tls.Config{RootCAs: roots},
		RegisterCancel: func(context.Context, uint32, uint32) (uint32, uint32, func(), error) {
			return clientBackendPID, clientBackendSecret, func() {}, nil
		},
	}
	var afterAuth int
	var authFailures int
	target.AfterAuthentication = func(context.Context, context.Context) error {
		afterAuth++
		return nil
	}
	target.OnAuthenticationFailure = func() { authFailures++ }
	proxy, proxyAddress := startProxy(t, certificate, context.Background(), func(context.Context, ClientIdentity) (*Upstream, error) {
		return target, nil
	}, nil)
	defer proxy.Close()

	clientConn, frontend := connectAndStartSCRAM(t, proxyAddress, roots, proxySNI)
	defer clientConn.Close()
	// Finish SCRAM with the supplied placeholder. The proxy must reject it
	// before calling AfterAuthentication or opening the upstream socket.
	err := finishSCRAM(t, clientConn, frontend, clientPassword)
	if err == nil {
		t.Fatal("wrong placeholder authenticated")
	}
	if afterAuth != 0 {
		t.Fatalf("AfterAuthentication ran %d times after bad client SCRAM", afterAuth)
	}
	select {
	case <-postgres.accepted:
		t.Fatal("proxy dialed PostgreSQL before validating the client placeholder")
	case <-time.After(100 * time.Millisecond):
	}
	select {
	case err := <-proxy.done:
		if !errors.Is(err, errAuthentication) {
			t.Fatalf("ServeConn error = %v, want authentication failure", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("ServeConn did not reject the wrong placeholder")
	}
	if authFailures != 1 {
		t.Fatalf("OnAuthenticationFailure ran %d times, want 1", authFailures)
	}
}

func TestServeConnSupportsDirectTLSNegotiation(t *testing.T) {
	certificate, roots := testCertificate(t, proxySNI, upstreamSNI)
	postgres := startFakePostgres(t, certificate)
	target := &Upstream{
		Host:           upstreamSNI,
		Port:           postgres.port,
		PinnedIP:       net.ParseIP("127.0.0.1"),
		Password:       actualPassword,
		ClientPassword: clientPassword,
		TLSConfig:      &tls.Config{RootCAs: roots},
		RegisterCancel: func(context.Context, uint32, uint32) (uint32, uint32, func(), error) {
			return clientBackendPID, clientBackendSecret, func() {}, nil
		},
	}
	proxy, proxyAddress := startProxy(t, certificate, context.Background(), func(_ context.Context, identity ClientIdentity) (*Upstream, error) {
		if identity.TLSName != proxySNI || identity.User != requestedUser || identity.Database != requestedDB {
			return nil, errors.New("client identity did not match the startup packet")
		}
		return target, nil
	}, nil)
	defer proxy.Close()

	clientConn, frontend := connectAndStartSCRAMDirect(t, proxyAddress, roots, proxySNI)
	defer clientConn.Close()
	if err := finishSCRAM(t, clientConn, frontend, clientPassword); err != nil {
		t.Fatal(err)
	}
	readStartupComplete(t, frontend)
	_ = clientConn.Close()
	select {
	case err := <-proxy.done:
		if err != nil {
			t.Fatalf("ServeConn returned %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("ServeConn did not stop after the client closed")
	}
}

func TestServeConnRejectsProtocol32WithoutDowngrading(t *testing.T) {
	certificate, roots := testCertificate(t, proxySNI)
	proxy, proxyAddress := startProxy(t, certificate, context.Background(), func(context.Context, ClientIdentity) (*Upstream, error) {
		return nil, errors.New("unsupported startup must not reach authorization")
	}, nil)
	defer proxy.Close()

	raw, err := net.DialTimeout("tcp", proxyAddress, 2*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer raw.Close()
	if err := raw.SetDeadline(time.Now().Add(3 * time.Second)); err != nil {
		t.Fatal(err)
	}
	sslRequest, err := (&pgproto3.SSLRequest{}).Encode(nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := writeAll(raw, sslRequest); err != nil {
		t.Fatal(err)
	}
	var response [1]byte
	if _, err := raw.Read(response[:]); err != nil {
		t.Fatal(err)
	}
	if response[0] != 'S' {
		t.Fatalf("SSLRequest response = %q, want S", response[0])
	}
	clientTLS := tls.Client(raw, &tls.Config{ServerName: proxySNI, RootCAs: roots, MinVersion: tls.VersionTLS12})
	if err := clientTLS.Handshake(); err != nil {
		t.Fatal(err)
	}
	if err := writeAll(clientTLS, []byte{0, 0, 0, 8, 0, 3, 0, 2}); err != nil {
		t.Fatal(err)
	}
	frontend := pgproto3.NewFrontend(clientTLS, clientTLS)
	message, err := frontend.Receive()
	if err != nil {
		t.Fatal(err)
	}
	fatal, ok := message.(*pgproto3.ErrorResponse)
	if !ok {
		t.Fatalf("response to protocol 3.2 startup is %T", message)
	}
	if fatal.Code != "0A000" || fatal.Message != "PostgreSQL protocol 3.2 is unsupported; use protocol 3.0" {
		t.Fatalf("protocol 3.2 rejection = %q %q", fatal.Code, fatal.Message)
	}
	select {
	case err := <-proxy.done:
		if !errors.Is(err, errProtocolVersion) {
			t.Fatalf("ServeConn returned %v, want unsupported-protocol error", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("ServeConn did not reject protocol 3.2")
	}
}

func TestServeConnRejectsReplicationBeforeAuthorization(t *testing.T) {
	cert, roots := testCertificate(t, proxySNI)
	for _, mode := range []string{"true", "database"} {
		t.Run(mode, func(t *testing.T) {
			called := false
			proxy, address := startProxy(t, cert, t.Context(), func(context.Context, ClientIdentity) (*Upstream, error) {
				called = true
				return nil, errUnauthorized
			}, nil)
			raw, err := net.DialTimeout("tcp", address, 2*time.Second)
			if err != nil {
				t.Fatal(err)
			}
			defer raw.Close()
			_ = raw.SetDeadline(time.Now().Add(3 * time.Second))
			_, frontend := startSCRAMWithParams(t, raw, roots, proxySNI, false, map[string]string{"replication": mode})
			message, err := frontend.Receive()
			fatal, ok := message.(*pgproto3.ErrorResponse)
			if err != nil || !ok || fatal.Code != "0A000" {
				t.Fatalf("replication startup = %#v, %v; want unsupported-feature error", message, err)
			}
			select {
			case <-proxy.done:
				if called {
					t.Fatal("replication startup reached authorization")
				}
			case <-time.After(2 * time.Second):
				t.Fatal("replication startup did not close")
			}
		})
	}
}

func TestStartupDeadlineIncludesReadyForQueryWrite(t *testing.T) {
	cert, roots := testCertificate(t, proxySNI, upstreamSNI)
	upstream := startFakePostgres(t, cert)
	server, client := net.Pipe()
	defer client.Close()
	done := make(chan error, 1)
	unregistered := make(chan struct{})
	go func() {
		done <- ServeConn(t.Context(), server, func(*tls.ClientHelloInfo) (*tls.Certificate, error) { return &cert, nil },
			func(context.Context, ClientIdentity) (*Upstream, error) {
				return &Upstream{
					Host: upstreamSNI, PinnedIP: net.IPv4(127, 0, 0, 1), Port: upstream.port,
					ClientPassword: clientPassword, Password: actualPassword, TLSConfig: &tls.Config{RootCAs: roots},
					RegisterCancel: func(context.Context, uint32, uint32) (uint32, uint32, func(), error) {
						return clientBackendPID, clientBackendSecret, func() { close(unregistered) }, nil
					},
				}, nil
			}, nil, Options{HandshakeTimeout: time.Second})
	}()
	_ = client.SetDeadline(time.Now().Add(3 * time.Second))
	secured, frontend := startSCRAMWithParams(t, client, roots, proxySNI, false, nil)
	if err := finishSCRAM(t, secured, frontend, clientPassword); err != nil {
		t.Fatal(err)
	}
	// Stop reading. The unbuffered net.Pipe will block the next TLS write.
	select {
	case err := <-done:
		if err == nil {
			t.Fatal("expected startup write to time out")
		}
	case <-time.After(3 * time.Second):
		t.Fatal("setup deadline did not interrupt startup write")
	}
	select {
	case <-unregistered:
	default:
		t.Fatal("setup timeout did not release the cancellation registration")
	}
}

func TestServeConnBoundsStartupAndHandlesCancelWithoutForwarding(t *testing.T) {
	t.Run("startup timeout", func(t *testing.T) {
		server, client := net.Pipe()
		defer client.Close()
		done := make(chan error, 1)
		go func() {
			done <- ServeConn(context.Background(), server, nil, func(context.Context, ClientIdentity) (*Upstream, error) {
				return nil, errors.New("should not authorize")
			}, nil, Options{HandshakeTimeout: 30 * time.Millisecond})
		}()
		select {
		case err := <-done:
			if err == nil {
				t.Fatal("ServeConn accepted an absent startup packet")
			}
		case <-time.After(time.Second):
			t.Fatal("ServeConn did not enforce the startup timeout")
		}
	})

	t.Run("mapped cancellation callback", func(t *testing.T) {
		server, client := net.Pipe()
		defer client.Close()
		got := make(chan CancelRequest, 1)
		done := make(chan error, 1)
		go func() {
			done <- ServeConn(context.Background(), server, nil, func(context.Context, ClientIdentity) (*Upstream, error) {
				return nil, errors.New("cancel request has no startup identity")
			}, func(_ context.Context, request CancelRequest) error {
				got <- request
				return nil
			}, Options{HandshakeTimeout: time.Second})
		}()
		encoded, err := (&pgproto3.CancelRequest{ProcessID: clientBackendPID, SecretKey: clientBackendSecret}).Encode(nil)
		if err != nil {
			t.Fatal(err)
		}
		if err := writeAll(client, encoded); err != nil {
			t.Fatal(err)
		}
		select {
		case request := <-got:
			if request.ProcessID != clientBackendPID || request.SecretKey != clientBackendSecret {
				t.Fatalf("cancel callback got %+v", request)
			}
		case <-time.After(time.Second):
			t.Fatal("cancel callback was not called")
		}
		if err := <-done; err != nil {
			t.Fatalf("ServeConn returned %v", err)
		}
	})
}

func TestAuthorizationFailureMessageOnlyExposesAllowlistedReasons(t *testing.T) {
	tests := []struct {
		name string
		err  error
		want string
	}{
		{name: "no rule", err: &AuthorizationDenied{Reason: DenyNoRule}, want: "Agentplane egress denied: no-rule"},
		{name: "credentials unavailable", err: &AuthorizationDenied{Reason: DenyCredentialUnavailable}, want: "Agentplane egress denied: credential-unavailable"},
		{name: "unknown reason", err: &AuthorizationDenied{Reason: "secret-password-value"}, want: "connection is not authorized"},
		{name: "arbitrary error", err: errors.New("raw upstream secret"), want: "connection is not authorized"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if got := authorizationFailureMessage(test.err); got != test.want {
				t.Fatalf("authorizationFailureMessage() = %q, want %q", got, test.want)
			}
		})
	}
}

func TestSetupHandoffRejectsExpiredOrRacingDeadline(t *testing.T) {
	t.Run("expired context", func(t *testing.T) {
		setupCtx, cancel := context.WithDeadline(context.Background(), time.Now().Add(10*time.Millisecond))
		defer cancel()
		stop := context.AfterFunc(setupCtx, func() {})
		defer stop()
		<-setupCtx.Done()
		if err := setupHandoffError(setupCtx, context.Background(), stop); !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("setupHandoffError() = %v, want deadline exceeded", err)
		}
	})

	t.Run("expiry callback won race", func(t *testing.T) {
		if err := setupHandoffError(context.Background(), context.Background(), func() bool { return false }); !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("setupHandoffError() = %v, want deadline exceeded", err)
		}
	})
}

func TestServeConnReportsSanitizedUpstreamFailureCategories(t *testing.T) {
	certificate, roots := testCertificate(t, proxySNI, upstreamSNI)
	const serverErrorSecret = "password=" + actualPassword + " SQL=SELECT private_value"

	tests := []struct {
		name             string
		script           pgtest.Script
		refuseTCP        bool
		wantState        string
		wantMessage      string
		upstreamRoots    *x509.CertPool
		handshakeTimeout time.Duration
	}{
		{
			name: "authentication rejection",
			script: pgtest.Script{StartupError: &pgproto3.ErrorResponse{
				Severity: "FATAL", Code: "28P01", Message: serverErrorSecret,
			}},
			wantState:     "28P01",
			wantMessage:   "postgres upstream authentication was rejected",
			upstreamRoots: roots,
		},
		{
			name:             "TLS certificate validation",
			wantState:        "08001",
			wantMessage:      "postgres upstream TLS certificate validation failed",
			upstreamRoots:    x509.NewCertPool(),
			handshakeTimeout: 3 * time.Second,
		},
		{
			name:             "connection refused",
			refuseTCP:        true,
			wantState:        "08001",
			wantMessage:      "postgres upstream connection was refused",
			upstreamRoots:    roots,
			handshakeTimeout: 3 * time.Second,
		},
		{
			name:             "connection timeout",
			script:           pgtest.Script{StallTLS: true},
			wantState:        "08001",
			wantMessage:      "postgres upstream connection timed out",
			upstreamRoots:    roots,
			handshakeTimeout: time.Second,
		},
		{
			name:             "other connection failure",
			script:           pgtest.Script{RefuseTLS: true},
			wantState:        "08001",
			wantMessage:      "postgres upstream connection failed",
			upstreamRoots:    roots,
			handshakeTimeout: 3 * time.Second,
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			port := uint16(0)
			if test.refuseTCP {
				port = unusedTCPPort(t)
			} else {
				port = pgtest.Start(t, certificate, test.script)
			}
			target := &Upstream{
				Host:           upstreamSNI,
				Port:           port,
				PinnedIP:       net.ParseIP("127.0.0.1"),
				Password:       actualPassword,
				ClientPassword: clientPassword,
				TLSConfig:      &tls.Config{RootCAs: test.upstreamRoots},
				RegisterCancel: func(context.Context, uint32, uint32) (uint32, uint32, func(), error) {
					return clientBackendPID, clientBackendSecret, func() {}, nil
				},
			}
			timeout := test.handshakeTimeout
			if timeout == 0 {
				timeout = 3 * time.Second
			}
			proxy, proxyAddress := startProxyWithHandshakeTimeout(t, certificate, context.Background(), func(context.Context, ClientIdentity) (*Upstream, error) {
				return target, nil
			}, nil, timeout)
			defer proxy.Close()

			clientConn, frontend := connectAndStartSCRAM(t, proxyAddress, roots, proxySNI)
			defer clientConn.Close()
			if err := finishSCRAM(t, clientConn, frontend, clientPassword); err != nil {
				t.Fatalf("client SCRAM failed before upstream failure: %v", err)
			}
			message, err := frontend.Receive()
			if err != nil {
				t.Fatalf("receive upstream error response: %v", err)
			}
			response, ok := message.(*pgproto3.ErrorResponse)
			if !ok {
				t.Fatalf("upstream failure response = %T, want ErrorResponse", message)
			}
			if response.Code != test.wantState || response.Message != test.wantMessage {
				t.Fatalf("client error = SQLSTATE %q, message %q; want %q, %q", response.Code, response.Message, test.wantState, test.wantMessage)
			}
			for _, secret := range []string{actualPassword, clientPassword, upstreamSNI, requestedUser, requestedDB, serverErrorSecret} {
				if secret != "" && strings.Contains(response.Message, secret) {
					t.Fatalf("client error exposed %q: %q", secret, response.Message)
				}
			}

			select {
			case serveErr := <-proxy.done:
				if !errors.Is(serveErr, errUpstream) {
					t.Fatalf("ServeConn error = %v, want errUpstream", serveErr)
				}
				if got := serveErr.Error(); got != test.wantMessage {
					t.Fatalf("operator log reason = %q, want %q", got, test.wantMessage)
				}
				for _, secret := range []string{actualPassword, clientPassword, upstreamSNI, requestedUser, requestedDB, serverErrorSecret} {
					if secret != "" && strings.Contains(serveErr.Error(), secret) {
						t.Fatalf("ServeConn error exposed %q: %q", secret, serveErr)
					}
				}
			case <-time.After(3 * time.Second):
				t.Fatal("ServeConn did not finish after upstream failure")
			}
		})
	}
}

func unusedTCPPort(t *testing.T) uint16 {
	t.Helper()
	listener, err := net.ListenTCP("tcp", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1)})
	if err != nil {
		t.Fatal(err)
	}
	port := listener.Addr().(*net.TCPAddr).Port
	if err := listener.Close(); err != nil {
		t.Fatal(err)
	}
	return uint16(port)
}

const (
	postgresBackendPID    = uint32(4242)
	postgresBackendSecret = uint32(9797)
	clientBackendPID      = uint32(7272)
	clientBackendSecret   = uint32(8383)
)

type proxyServer struct {
	listener net.Listener
	done     chan error
}

func (s *proxyServer) Close() error { return s.listener.Close() }

func startProxy(t *testing.T, certificate tls.Certificate, ctx context.Context, authorize AuthorizeFunc, cancel CancelFunc) (*proxyServer, string) {
	return startProxyWithHandshakeTimeout(t, certificate, ctx, authorize, cancel, 3*time.Second)
}

func startProxyWithHandshakeTimeout(t *testing.T, certificate tls.Certificate, ctx context.Context, authorize AuthorizeFunc, cancel CancelFunc, timeout time.Duration) (*proxyServer, string) {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	server := &proxyServer{listener: listener, done: make(chan error, 1)}
	t.Cleanup(func() { _ = listener.Close() })
	go func() {
		conn, err := listener.Accept()
		if err != nil {
			server.done <- err
			return
		}
		server.done <- ServeConn(ctx, conn, func(*tls.ClientHelloInfo) (*tls.Certificate, error) {
			return &certificate, nil
		}, authorize, cancel, Options{HandshakeTimeout: timeout})
	}()
	return server, listener.Addr().String()
}

func connectAndStartSCRAM(t *testing.T, address string, roots *x509.CertPool, serverName string) (*tls.Conn, *pgproto3.Frontend) {
	return connectAndStartSCRAMMode(t, address, roots, serverName, false)
}

func connectAndStartSCRAMDirect(t *testing.T, address string, roots *x509.CertPool, serverName string) (*tls.Conn, *pgproto3.Frontend) {
	return connectAndStartSCRAMMode(t, address, roots, serverName, true)
}

func connectAndStartSCRAMMode(t *testing.T, address string, roots *x509.CertPool, serverName string, directTLS bool) (*tls.Conn, *pgproto3.Frontend) {
	t.Helper()
	raw, err := net.DialTimeout("tcp", address, 2*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if err := raw.SetDeadline(time.Now().Add(3 * time.Second)); err != nil {
		t.Fatal(err)
	}
	return startSCRAMWithParams(t, raw, roots, serverName, directTLS, nil)
}

func startSCRAMWithParams(t *testing.T, raw net.Conn, roots *x509.CertPool, serverName string, directTLS bool, extra map[string]string) (*tls.Conn, *pgproto3.Frontend) {
	t.Helper()
	if !directTLS {
		sslRequest, err := (&pgproto3.SSLRequest{}).Encode(nil)
		if err != nil {
			t.Fatal(err)
		}
		if err := writeAll(raw, sslRequest); err != nil {
			t.Fatal(err)
		}
		var response [1]byte
		if _, err := raw.Read(response[:]); err != nil {
			t.Fatal(err)
		}
		if response[0] != 'S' {
			t.Fatalf("SSLRequest response = %q, want S", response[0])
		}
	}
	tlsConfig := &tls.Config{ServerName: serverName, RootCAs: roots, MinVersion: tls.VersionTLS12}
	if directTLS {
		tlsConfig.NextProtos = []string{"postgresql"}
	}
	conn := tls.Client(raw, tlsConfig)
	if err := conn.Handshake(); err != nil {
		t.Fatal(err)
	}
	if directTLS && conn.ConnectionState().NegotiatedProtocol != "postgresql" {
		t.Fatalf("direct TLS ALPN = %q, want postgresql", conn.ConnectionState().NegotiatedProtocol)
	}
	frontend := pgproto3.NewFrontend(conn, conn)
	frontend.SetMaxBodyLen(maxAuthenticationMessageBytes)
	startup := &pgproto3.StartupMessage{
		ProtocolVersion: pgproto3.ProtocolVersionNumber,
		Parameters: map[string]string{
			"user":             requestedUser,
			"database":         requestedDB,
			"application_name": "pgwire-test",
		},
	}
	for key, value := range extra {
		startup.Parameters[key] = value
	}
	encoded, err := startup.Encode(nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := writeAll(conn, encoded); err != nil {
		t.Fatal(err)
	}
	return conn, frontend
}

func finishSCRAM(t *testing.T, conn *tls.Conn, frontend *pgproto3.Frontend, password string, following ...pgproto3.FrontendMessage) error {
	t.Helper()
	message, err := frontend.Receive()
	if err != nil {
		return err
	}
	if _, ok := message.(*pgproto3.AuthenticationSASL); !ok {
		return errors.New("server did not request SCRAM")
	}
	state := conn.ConnectionState()
	binding, err := scram.NewTLSServerEndpointBinding(&state)
	if err != nil {
		return err
	}
	client, err := scram.SHA256.NewClient("", password, "")
	if err != nil {
		return err
	}
	conversation := client.NewConversationWithChannelBinding(binding)
	first, err := conversation.Step("")
	if err != nil {
		return err
	}
	frontend.Send(&pgproto3.SASLInitialResponse{AuthMechanism: "SCRAM-SHA-256-PLUS", Data: []byte(first)})
	if err := frontend.Flush(); err != nil {
		return err
	}
	message, err = frontend.Receive()
	if err != nil {
		return err
	}
	challenge, ok := message.(*pgproto3.AuthenticationSASLContinue)
	if !ok {
		return errors.New("server did not continue SCRAM")
	}
	final, err := conversation.Step(string(challenge.Data))
	if err != nil {
		return err
	}
	frontend.Send(&pgproto3.SASLResponse{Data: []byte(final)})
	for _, message := range following {
		frontend.Send(message)
	}
	if err := frontend.Flush(); err != nil {
		return err
	}
	message, err = frontend.Receive()
	if err != nil {
		return err
	}
	finalMessage, ok := message.(*pgproto3.AuthenticationSASLFinal)
	if !ok {
		if pgErr, ok := message.(*pgproto3.ErrorResponse); ok {
			return errors.New(pgErr.Message)
		}
		return errors.New("server did not finish SCRAM")
	}
	if _, err := conversation.Step(string(finalMessage.Data)); err != nil {
		return err
	}
	if !conversation.Valid() {
		return errors.New("server SCRAM signature did not verify")
	}
	return nil
}

func readStartupComplete(t *testing.T, frontend *pgproto3.Frontend) (*pgproto3.BackendKeyData, map[string]string) {
	t.Helper()
	statuses := make(map[string]string)
	var backendKey *pgproto3.BackendKeyData
	for {
		message, err := frontend.Receive()
		if err != nil {
			t.Fatal(err)
		}
		switch message := message.(type) {
		case *pgproto3.AuthenticationOk:
		case *pgproto3.ParameterStatus:
			statuses[message.Name] = message.Value
		case *pgproto3.BackendKeyData:
			backendKey = message
		case *pgproto3.ReadyForQuery:
			if backendKey == nil {
				t.Fatal("server did not send BackendKeyData")
			}
			return backendKey, statuses
		default:
			t.Fatalf("unexpected startup response %T", message)
		}
	}
}

func startFakePostgres(t *testing.T, certificate tls.Certificate) (peer struct {
	port      uint16
	accepted  chan struct{}
	clientSNI chan string
	startup   chan map[string]string
},
) {
	peer.accepted = make(chan struct{}, 1)
	peer.clientSNI = make(chan string, 1)
	peer.startup = make(chan map[string]string, 1)
	peer.port = pgtest.Start(t, certificate, pgtest.Script{
		Key:      pgproto3.BackendKeyData{ProcessID: postgresBackendPID, SecretKey: postgresBackendSecret},
		Password: actualPassword,
		Accept: func() {
			select {
			case peer.accepted <- struct{}{}:
			default:
			}
		},
		Startup: func(sni string, msg *pgproto3.StartupMessage) {
			select {
			case peer.clientSNI <- sni:
			default:
			}
			select {
			case peer.startup <- cloneParameters(msg.Parameters):
			default:
			}
		},
	})
	return peer
}

func testCertificate(t *testing.T, names ...string) (tls.Certificate, *x509.CertPool) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	serial, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 128))
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	template := &x509.Certificate{
		SerialNumber:          serial,
		NotBefore:             now.Add(-time.Minute),
		NotAfter:              now.Add(time.Hour),
		DNSNames:              names,
		KeyUsage:              x509.KeyUsageDigitalSignature,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		BasicConstraintsValid: true,
	}
	der, err := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	keyDER, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	certPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
	keyPEM := pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: keyDER})
	certificate, err := tls.X509KeyPair(certPEM, keyPEM)
	if err != nil {
		t.Fatal(err)
	}
	certificate.Leaf, err = x509.ParseCertificate(der)
	if err != nil {
		t.Fatal(err)
	}
	roots := x509.NewCertPool()
	roots.AddCert(certificate.Leaf)
	return certificate, roots
}
