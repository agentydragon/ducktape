// Package pgwire implements the bounded PostgreSQL protocol edge used by the
// egress proxy. It supports PostgreSQL protocol 3.0 and both SSLRequest and
// direct-TLS client negotiation. PostgreSQL 18 protocol 3.2 is rejected because
// its variable-length cancellation keys are not supported by the mapping API.
// The package terminates client TLS and SCRAM authentication, establishes an
// independently authenticated TLS+SCRAM connection to PostgreSQL, then relays
// the established protocol as opaque bytes. Direct TLS requires negotiating ALPN "postgresql".
package pgwire

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"encoding/binary"
	"errors"
	"io"
	"net"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgproto3"
	"github.com/xdg-go/scram"
)

const (
	// PostgreSQL itself caps startup packets at 10,000 bytes.
	maxStartupPacketBytes = 10_000
	// Authentication messages are small. Keep parsing bounded before switching
	// to byte-for-byte relay mode.
	maxAuthenticationMessageBytes = 64 << 10
	maxStartupNegotiations        = 4
	scramSaltBytes                = 16
	scramIterations               = 4096
)

var (
	errTLSRequired       = errors.New("postgres TLS is required")
	errUnauthorized      = errors.New("postgres connection is not authorized")
	errAuthentication    = errors.New("postgres password authentication failed")
	errUpstream          = errors.New("postgres upstream connection failed")
	errCancelUnavailable = errors.New("postgres cancellation is unavailable")
	errProtocolVersion   = errors.New("unsupported PostgreSQL startup protocol version")
	errClientSNIRequired = errors.New("PostgreSQL client TLS SNI is required")
	errChannelBinding    = errors.New("PostgreSQL TLS channel binding is unavailable")
	errDirectALPN        = errors.New("direct PostgreSQL TLS requires ALPN postgresql")
	errClientPassword    = errors.New("PostgreSQL client password proof is invalid")
)

// ClientIdentity is the client-visible PostgreSQL identity used for egress
// rule selection. TLSName is the SNI supplied before the startup packet.
// StartupParameters is a copy and may be retained by the callback.
type ClientIdentity struct {
	TLSName           string
	User              string
	Database          string
	StartupParameters map[string]string
}

// DenialReason is a safe, operator-defined reason that may be shown to the
// PostgreSQL client. Only these fixed values are rendered; callback errors and
// caller-controlled text are never copied into the PostgreSQL response.
type DenialReason string

const (
	DenyNoRule                DenialReason = "no-rule"
	DenyCredentialUnavailable DenialReason = "credential-unavailable"
	DenyNotAuthorized         DenialReason = "not-authorized"
)

// AuthorizationDenied lets the policy callback return one of the allowlisted
// denial reasons for display to psql. Other errors are reduced to the generic
// authorization message.
type AuthorizationDenied struct {
	Reason DenialReason
}

func (e *AuthorizationDenied) Error() string { return "postgres connection was denied" }

// CancelRequest is the frontend's client-visible cancellation identity. It
// must be resolved by the caller's authorized shared mapping; pgwire never
// forwards this pair as an upstream PostgreSQL CancelRequest.
type CancelRequest struct {
	ProcessID uint32
	SecretKey uint32
}

// AuthorizeFunc matches the SNI and requested PostgreSQL identity to one
// unambiguous egress rule and returns its upstream credentials and pinned
// network destination. It runs before client SCRAM authentication.
type AuthorizeFunc func(context.Context, ClientIdentity) (*Upstream, error)

// CancelFunc resolves a client-visible cancellation handle using caller-owned
// state. A CancelRequest arrives before any StartupMessage and carries no SNI.
type CancelFunc func(context.Context, CancelRequest) error

// Options contains required per-connection resource bounds. HandshakeTimeout
// starts at ServeConn entry and limits SSL/startup/SCRAM/upstream setup. The
// timeout is removed before protocol relay begins.
type Options struct {
	HandshakeTimeout time.Duration
}

// Upstream describes the independently authenticated PostgreSQL connection.
// Host is used for TLS certificate verification and SNI. PinnedIP is the only
// address pgwire will dial, even when Host is a DNS name.
//
// AfterAuthentication runs after client SCRAM succeeds and before pgwire
// opens the upstream connection. setupCtx bounds admission commit work to the
// connection setup deadline; sessionCtx has the lifetime of the active
// connection. It may establish an admission lease and set Context and Close;
// those fields are read immediately afterward. Close runs once ServeConn
// finishes. RegisterCancel must install a durable mapping from the actual
// upstream key to a client-visible key and return a cleanup hook.
type Upstream struct {
	Host           string
	Port           uint16
	PinnedIP       net.IP
	Password       string
	ClientPassword string
	TLSConfig      *tls.Config
	// OnAuthenticationFailure runs only when a well-formed client SCRAM proof
	// fails verification. It receives no password, proof, or raw error.
	OnAuthenticationFailure func()

	AfterAuthentication func(setupCtx, sessionCtx context.Context) error
	Context             context.Context
	Close               func()
	RegisterCancel      func(context.Context, uint32, uint32) (clientPID, clientSecret uint32, cleanup func(), err error)
}

// ServeConn handles one client PostgreSQL connection. The caller owns rule
// policy, cancellation mapping, connection admission, and the lifetime of ctx.
// The certificate callback selects the certificate used for SCRAM channel binding.
func ServeConn(ctx context.Context, client net.Conn, certificate func(*tls.ClientHelloInfo) (*tls.Certificate, error), authorize AuthorizeFunc, cancel CancelFunc, options Options) error {
	if ctx == nil || client == nil || authorize == nil || options.HandshakeTimeout <= 0 {
		return errors.New("postgres connection requires context, client, authorizer and handshake timeout")
	}
	defer client.Close()
	stopClose := context.AfterFunc(ctx, func() { _ = client.Close() })
	defer stopClose()
	setupCtx, cancelSetup := context.WithTimeout(ctx, options.HandshakeTimeout)
	defer cancelSetup()
	// This no-op callback provides a stop/expiry gate at the setup-to-session
	// handoff. The socket deadline bounds setup I/O; keeping the callback from
	// closing the socket leaves room to send a bounded, sanitized timeout error.
	stopSetupClose := context.AfterFunc(setupCtx, func() {})
	defer stopSetupClose()
	setupDeadline, _ := setupCtx.Deadline()
	if err := client.SetDeadline(setupDeadline); err != nil {
		return errors.New("failed to bound PostgreSQL handshake")
	}

	var initialPrefix [4]byte
	if _, err := io.ReadFull(client, initialPrefix[:]); err != nil {
		return errors.New("invalid PostgreSQL startup packet")
	}
	wire := net.Conn(&prefixedConn{
		Conn:   client,
		reader: io.MultiReader(bytes.NewReader(initialPrefix[:]), client),
	})
	var clientTLS *tls.Conn
	var tlsName string
	var serverBinding scram.ChannelBinding
	completeTLS := func(transport net.Conn, requireALPN bool) error {
		tlsConn, name, binding, err := handshakeClientTLS(setupCtx, transport, certificate, requireALPN)
		if errors.Is(err, errClientSNIRequired) {
			sendFatal(tlsConn, "08004", "TLS SNI is required")
			return errors.New("PostgreSQL client did not provide TLS SNI")
		}
		if errors.Is(err, errChannelBinding) {
			sendFatal(tlsConn, "08004", "TLS channel binding unavailable")
			return errors.New("PostgreSQL TLS channel binding unavailable")
		}
		if errors.Is(err, errDirectALPN) {
			sendFatal(tlsConn, "08004", "direct TLS requires ALPN postgresql")
			return errors.New("PostgreSQL direct TLS ALPN negotiation failed")
		}
		if err != nil {
			return errors.New("PostgreSQL client TLS handshake failed")
		}
		clientTLS, tlsName, serverBinding = tlsConn, name, binding
		return nil
	}
	if isDirectTLSClientHello(initialPrefix) {
		if certificate == nil {
			return errTLSRequired
		}
		if err := completeTLS(wire, true); err != nil {
			return err
		}
		wire = clientTLS
	}

	for negotiation := 0; negotiation < maxStartupNegotiations; negotiation++ {
		message, err := receiveStartupPacket(wire)
		if err != nil {
			if errors.Is(err, errProtocolVersion) {
				sendFatal(wire, "0A000", "PostgreSQL protocol 3.2 is unsupported; use protocol 3.0")
				return errProtocolVersion
			}
			return errors.New("invalid PostgreSQL startup packet")
		}

		switch msg := message.(type) {
		case *pgproto3.CancelRequest:
			if cancel == nil {
				return errCancelUnavailable
			}
			if err := cancel(setupCtx, CancelRequest{ProcessID: msg.ProcessID, SecretKey: msg.SecretKey}); err != nil {
				return errors.New("PostgreSQL cancellation was not accepted")
			}
			return nil

		case *pgproto3.GSSEncRequest:
			if clientTLS != nil {
				sendFatal(wire, "08004", "TLS is required")
				return errTLSRequired
			}
			if err := writeAll(wire, []byte{'N'}); err != nil {
				return errors.New("failed PostgreSQL startup negotiation")
			}

		case *pgproto3.SSLRequest:
			if clientTLS != nil {
				sendFatal(wire, "08004", "invalid TLS negotiation")
				return errTLSRequired
			}
			if certificate == nil {
				if err := writeAll(wire, []byte{'N'}); err != nil {
					return errors.New("failed PostgreSQL startup negotiation")
				}
				continue
			}
			if err := writeAll(wire, []byte{'S'}); err != nil {
				return errors.New("failed PostgreSQL TLS negotiation")
			}
			if err := completeTLS(wire, false); err != nil {
				return err
			}
			wire = clientTLS

		case *pgproto3.StartupMessage:
			if clientTLS == nil {
				sendFatal(wire, "08004", "TLS is required")
				return errTLSRequired
			}
			if tlsName == "" {
				sendFatal(wire, "08004", "TLS SNI is required")
				return errors.New("PostgreSQL client did not provide TLS SNI")
			}
			params := cloneParameters(msg.Parameters)
			user := params["user"]
			if user == "" {
				sendFatal(wire, "08004", "a PostgreSQL user is required")
				return errors.New("PostgreSQL startup packet has no user")
			}
			database := params["database"]
			if database == "" {
				// PostgreSQL defaults the database to the user when omitted.
				database = user
				params["database"] = database
			}
			identity := ClientIdentity{
				TLSName:           tlsName,
				User:              user,
				Database:          database,
				StartupParameters: params,
			}
			upstream, err := authorize(setupCtx, identity)
			if upstream != nil {
				defer func() {
					if upstream.Close != nil {
						upstream.Close()
					}
				}()
			}
			if err != nil || upstream == nil {
				sendFatal(wire, "28000", authorizationFailureMessage(err))
				return errUnauthorized
			}
			if err := validateUpstream(upstream); err != nil {
				sendFatal(wire, "28000", "connection is not authorized")
				return errUnauthorized
			}

			if err := authenticateClient(wire, user, upstream.ClientPassword, serverBinding); err != nil {
				if errors.Is(err, errClientPassword) && upstream.OnAuthenticationFailure != nil {
					upstream.OnAuthenticationFailure()
				}
				sendFatal(wire, "28P01", "password authentication failed")
				return errAuthentication
			}
			if upstream.AfterAuthentication != nil {
				// Admission work can be bounded by setupCtx while any tracking
				// context it creates inherits the lifetime of the active session.
				if err := upstream.AfterAuthentication(setupCtx, ctx); err != nil {
					sendFatal(wire, "28000", "connection is not authorized")
					return errUnauthorized
				}
			}
			if setupCtx.Err() != nil {
				return sendUpstreamFailure(wire, setupCtx.Err())
			}
			setupUpstreamCtx, cancelSetupUpstream, stopSetupUpstream := mergedContext(setupCtx, upstream.Context)
			defer cancelSetupUpstream()
			defer stopSetupUpstream()
			config, err := makeUpstreamConfig(upstream, identity)
			if err != nil {
				return sendUpstreamFailure(wire, nil)
			}
			pgConn, err := pgconn.ConnectConfig(setupUpstreamCtx, config)
			if err != nil {
				return sendUpstreamFailure(wire, err)
			}
			hijacked := false
			defer func() {
				if !hijacked {
					_ = pgConn.Close(context.Background())
				}
			}()
			if err := pgConn.SyncConn(setupUpstreamCtx); err != nil {
				return sendUpstreamFailure(wire, err)
			}
			hijackedConn, err := pgConn.Hijack()
			if err != nil {
				return sendUpstreamFailure(wire, nil)
			}
			hijacked = true
			defer hijackedConn.Conn.Close()

			clientPID, clientSecret, cleanup, err := upstream.RegisterCancel(setupUpstreamCtx, hijackedConn.PID, hijackedConn.SecretKey)
			if err != nil || cleanup == nil || clientPID == 0 || clientPID == hijackedConn.PID || clientSecret == hijackedConn.SecretKey {
				if cleanup != nil {
					cleanup()
				}
				return sendUpstreamFailure(wire, nil)
			}
			defer cleanup()
			if err := setupHandoffError(setupCtx, setupUpstreamCtx, stopSetupClose); err != nil {
				return sendUpstreamFailure(wire, err)
			}
			if err := client.SetDeadline(time.Time{}); err != nil {
				return errors.New("failed to clear PostgreSQL setup deadline")
			}
			if err := hijackedConn.Conn.SetDeadline(time.Time{}); err != nil {
				return errors.New("failed to clear PostgreSQL upstream setup deadline")
			}
			if setupCtx.Err() != nil {
				return sendUpstreamFailure(wire, setupCtx.Err())
			}
			if setupUpstreamCtx.Err() != nil {
				return sendUpstreamFailure(wire, setupUpstreamCtx.Err())
			}
			if !time.Now().Before(setupDeadline) {
				return sendUpstreamFailure(wire, context.DeadlineExceeded)
			}
			cancelSetup()
			cancelSetupUpstream()
			sessionCtx, cancelSession, stopSession := mergedContext(ctx, upstream.Context)
			defer cancelSession()
			defer stopSession()
			if err := sendStartupComplete(wire, hijackedConn, clientPID, clientSecret); err != nil {
				return errors.New("failed to complete PostgreSQL startup")
			}
			return relay(sessionCtx, wire, hijackedConn.Conn)

		default:
			sendFatal(wire, "08004", "invalid PostgreSQL startup packet")
			return errors.New("invalid PostgreSQL startup packet")
		}
	}

	sendFatal(wire, "08004", "too many PostgreSQL startup negotiations")
	return errors.New("too many PostgreSQL startup negotiations")
}

func authorizationFailureMessage(err error) string {
	var denied *AuthorizationDenied
	if !errors.As(err, &denied) || denied == nil {
		return "connection is not authorized"
	}
	switch denied.Reason {
	case DenyNoRule:
		return "Agentplane egress denied: no-rule"
	case DenyCredentialUnavailable:
		return "Agentplane egress denied: credential-unavailable"
	case DenyNotAuthorized:
		return "Agentplane egress denied: not-authorized"
	default:
		return "connection is not authorized"
	}
}

type upstreamFailureKind uint8

const (
	upstreamFailureGeneric upstreamFailureKind = iota
	upstreamFailureAuthentication
	upstreamFailureCertificate
	upstreamFailureRefused
	upstreamFailureTimeout
)

type upstreamFailureError struct {
	kind upstreamFailureKind
}

func (e upstreamFailureError) Error() string {
	switch e.kind {
	case upstreamFailureAuthentication:
		return "postgres upstream authentication was rejected"
	case upstreamFailureCertificate:
		return "postgres upstream TLS certificate validation failed"
	case upstreamFailureRefused:
		return "postgres upstream connection was refused"
	case upstreamFailureTimeout:
		return "postgres upstream connection timed out"
	default:
		return "postgres upstream connection failed"
	}
}

func (e upstreamFailureError) Unwrap() error { return errUpstream }

func (e upstreamFailureError) sqlState() string {
	if e.kind == upstreamFailureAuthentication {
		return "28P01"
	}
	return "08001"
}

func classifyUpstreamFailure(err error) upstreamFailureKind {
	var pgErr *pgconn.PgError
	if errors.As(err, &pgErr) && pgErr != nil && strings.HasPrefix(pgErr.Code, "28") {
		return upstreamFailureAuthentication
	}
	var certificateErr *tls.CertificateVerificationError
	if errors.As(err, &certificateErr) {
		return upstreamFailureCertificate
	}
	if errors.Is(err, syscall.ECONNREFUSED) {
		return upstreamFailureRefused
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return upstreamFailureTimeout
	}
	var networkErr net.Error
	if errors.As(err, &networkErr) && networkErr.Timeout() {
		return upstreamFailureTimeout
	}
	return upstreamFailureGeneric
}

// sendUpstreamFailure sends and returns a fixed category. It deliberately uses
// only error types and SQLSTATE codes from the connection library; neither the
// PostgreSQL server's error text nor dial/TLS error text reaches psql or logs.
func sendUpstreamFailure(conn net.Conn, cause error) error {
	failure := upstreamFailureError{kind: classifyUpstreamFailure(cause)}
	if failure.kind == upstreamFailureTimeout {
		// ServeConn sets a setup deadline on this socket. Give the bounded
		// diagnostic write a short independent deadline after a setup timeout.
		_ = conn.SetWriteDeadline(time.Now().Add(250 * time.Millisecond))
	}
	sendFatal(conn, failure.sqlState(), failure.Error())
	return failure
}

func setupHandoffError(setupCtx, upstreamCtx context.Context, stopSetupCallback func() bool) error {
	if err := setupCtx.Err(); err != nil {
		return err
	}
	if err := upstreamCtx.Err(); err != nil {
		return err
	}
	if !stopSetupCallback() {
		return context.DeadlineExceeded
	}
	return nil
}

func handshakeClientTLS(ctx context.Context, transport net.Conn, certificate func(*tls.ClientHelloInfo) (*tls.Certificate, error), requireALPN bool) (*tls.Conn, string, scram.ChannelBinding, error) {
	var selected *tls.Certificate
	clientTLS := tls.Server(transport, &tls.Config{
		MinVersion: tls.VersionTLS12,
		NextProtos: []string{"postgresql"},
		GetCertificate: func(hello *tls.ClientHelloInfo) (*tls.Certificate, error) {
			cert, err := certificate(hello)
			selected = cert
			return cert, err
		},
	})
	if err := clientTLS.HandshakeContext(ctx); err != nil {
		return clientTLS, "", scram.ChannelBinding{}, err
	}
	tlsName := clientTLS.ConnectionState().ServerName
	if tlsName == "" {
		return clientTLS, "", scram.ChannelBinding{}, errClientSNIRequired
	}
	if requireALPN && clientTLS.ConnectionState().NegotiatedProtocol != "postgresql" {
		return clientTLS, tlsName, scram.ChannelBinding{}, errDirectALPN
	}
	if selected == nil || len(selected.Certificate) == 0 {
		return clientTLS, tlsName, scram.ChannelBinding{}, errChannelBinding
	}
	// Bind to the exact DER leaf sent on the wire, not to a cached Leaf.
	leaf, err := x509.ParseCertificate(selected.Certificate[0])
	if err != nil {
		return clientTLS, tlsName, scram.ChannelBinding{}, errChannelBinding
	}
	binding, err := scram.NewTLSServerEndpointBinding(&tls.ConnectionState{
		PeerCertificates: []*x509.Certificate{leaf},
	})
	if err != nil {
		return clientTLS, tlsName, scram.ChannelBinding{}, errChannelBinding
	}
	return clientTLS, tlsName, binding, nil
}

func isDirectTLSClientHello(prefix [4]byte) bool {
	return prefix[0] == 0x16 && prefix[1] == 0x03 && prefix[2] >= 0x01 && prefix[2] <= 0x04
}

type prefixedConn struct {
	net.Conn
	reader io.Reader
}

func (c *prefixedConn) Read(p []byte) (int, error) { return c.reader.Read(p) }

// receiveStartupPacket reads one untyped startup packet without reading past
// it. That lets TLS take over the same socket after an SSLRequest.
func receiveStartupPacket(r io.Reader) (pgproto3.FrontendMessage, error) {
	var lengthBytes [4]byte
	if _, err := io.ReadFull(r, lengthBytes[:]); err != nil {
		return nil, err
	}
	length := binary.BigEndian.Uint32(lengthBytes[:])
	if length < 8 || length > maxStartupPacketBytes {
		return nil, errors.New("invalid startup packet length")
	}
	body := make([]byte, int(length)-4)
	if _, err := io.ReadFull(r, body); err != nil {
		return nil, err
	}
	if len(body) < 4 {
		return nil, errors.New("startup packet is too short")
	}

	var startup pgproto3.StartupMessage
	if err := startup.Decode(body); err == nil {
		return &startup, nil
	}
	if binary.BigEndian.Uint32(body[:4]) == protocolVersion32 {
		return nil, errProtocolVersion
	}
	var ssl pgproto3.SSLRequest
	if len(body) == 4 && ssl.Decode(body) == nil {
		return &ssl, nil
	}
	var cancel pgproto3.CancelRequest
	if len(body) == 12 && cancel.Decode(body) == nil {
		return &cancel, nil
	}
	var gss pgproto3.GSSEncRequest
	if len(body) == 4 && gss.Decode(body) == nil {
		return &gss, nil
	}
	return nil, errors.New("unsupported startup packet")
}

const protocolVersion32 = 196610 // PostgreSQL protocol 3.2 (0x00030002)

// readAuthFrame reads exactly one password frame. A buffered protocol reader
// can consume the start of the opaque stream that takes over after SASL.
func readAuthFrame(r io.Reader) ([]byte, error) {
	var header [5]byte
	if _, err := io.ReadFull(r, header[:]); err != nil {
		return nil, err
	}
	length := binary.BigEndian.Uint32(header[1:])
	if header[0] != 'p' || length < 4 || length-4 > maxAuthenticationMessageBytes {
		return nil, errAuthentication
	}
	body := make([]byte, length-4)
	_, err := io.ReadFull(r, body)
	return body, err
}

func authenticateClient(conn net.Conn, username, password string, binding scram.ChannelBinding) error {
	stored, err := storedPassword(username, password)
	if err != nil {
		return errAuthentication
	}
	server, err := scram.SHA256.NewServer(func(requested string) (scram.StoredCredentials, error) {
		// libpq deliberately sends an empty SCRAM username; PostgreSQL uses the
		// startup parameter as the identity. Accept that form and the explicit
		// matching form used by some drivers, but no different identity.
		if requested != "" && requested != username {
			return scram.StoredCredentials{}, errors.New("unknown PostgreSQL user")
		}
		return stored, nil
	})
	if err != nil {
		return errAuthentication
	}
	conversation := server.NewConversationWithChannelBinding(binding)
	backend := pgproto3.NewBackend(nil, conn)
	backend.Send(&pgproto3.AuthenticationSASL{AuthMechanisms: []string{"SCRAM-SHA-256-PLUS", "SCRAM-SHA-256"}})
	if err := backend.Flush(); err != nil {
		return errAuthentication
	}
	body, err := readAuthFrame(conn)
	var initial pgproto3.SASLInitialResponse
	if err != nil || initial.Decode(body) != nil ||
		(initial.AuthMechanism != "SCRAM-SHA-256" && initial.AuthMechanism != "SCRAM-SHA-256-PLUS") {
		return errAuthentication
	}
	if initial.AuthMechanism == "SCRAM-SHA-256-PLUS" && !binding.IsSupported() {
		return errAuthentication
	}
	serverFirst, err := conversation.Step(string(initial.Data))
	if err != nil {
		return errAuthentication
	}
	backend.Send(&pgproto3.AuthenticationSASLContinue{Data: []byte(serverFirst)})
	if err := backend.Flush(); err != nil {
		return errAuthentication
	}
	body, err = readAuthFrame(conn)
	var response pgproto3.SASLResponse
	if err != nil || response.Decode(body) != nil {
		return errAuthentication
	}
	serverFinal, err := conversation.Step(string(response.Data))
	if serverFinal == scram.ErrInvalidProof {
		return errClientPassword
	}
	if err != nil {
		// SCRAM error details can contain attacker-controlled text. Keep them out
		// of both protocol diagnostics and the caller's error stream.
		return errAuthentication
	}
	if !conversation.Valid() {
		return errAuthentication
	}
	backend.Send(&pgproto3.AuthenticationSASLFinal{Data: []byte(serverFinal)})
	if err := backend.Flush(); err != nil {
		return errAuthentication
	}
	return nil
}

func storedPassword(username, password string) (scram.StoredCredentials, error) {
	client, err := scram.SHA256.NewClient(username, password, "")
	if err != nil {
		// PostgreSQL's SCRAM implementation falls back to the raw password when
		// SASLprep rejects it. Match that behavior without exposing the password.
		client, err = scram.SHA256.NewClientUnprepped(username, password, "")
		if err != nil {
			return scram.StoredCredentials{}, errors.New("invalid SCRAM password")
		}
	}
	salt := make([]byte, scramSaltBytes)
	if _, err := rand.Read(salt); err != nil {
		return scram.StoredCredentials{}, errors.New("failed to create SCRAM challenge")
	}
	return client.GetStoredCredentialsWithError(scram.KeyFactors{Salt: string(salt), Iters: scramIterations})
}

func validateUpstream(upstream *Upstream) error {
	if upstream.Host == "" || strings.TrimSpace(upstream.Host) != upstream.Host || strings.ContainsAny(upstream.Host, "\x00/\\[] \t\r\n") || upstream.Port == 0 {
		return errors.New("invalid upstream address")
	}
	if upstream.PinnedIP == nil || upstream.PinnedIP.To16() == nil {
		return errors.New("upstream destination must have a pinned IP")
	}
	if upstream.RegisterCancel == nil {
		return errors.New("upstream cancellation mapping is required")
	}
	if upstream.TLSConfig != nil && upstream.TLSConfig.InsecureSkipVerify {
		return errors.New("upstream TLS certificate verification cannot be disabled")
	}
	return nil
}

func makeUpstreamConfig(upstream *Upstream, identity ClientIdentity) (*pgconn.Config, error) {
	// ParseConfig marks the result as a pgconn-created Config. All connection
	// fields that can affect the route are overwritten below, including fallback
	// and resolver state that might otherwise come from environment variables.
	config, err := pgconn.ParseConfig("host=localhost port=5432 user=postgres dbname=postgres sslmode=disable")
	if err != nil {
		return nil, errors.New("failed to initialize PostgreSQL upstream configuration")
	}
	tlsConfig := &tls.Config{MinVersion: tls.VersionTLS12}
	if upstream.TLSConfig != nil {
		tlsConfig = upstream.TLSConfig.Clone()
		if tlsConfig.InsecureSkipVerify {
			return nil, errors.New("upstream TLS verification cannot be disabled")
		}
		if tlsConfig.MinVersion < tls.VersionTLS12 {
			tlsConfig.MinVersion = tls.VersionTLS12
		}
	}
	tlsConfig.ServerName = upstream.Host

	config.Host = upstream.Host
	config.Port = upstream.Port
	config.Database = identity.Database
	config.User = identity.User
	config.Password = upstream.Password
	config.TLSConfig = tlsConfig
	config.Fallbacks = nil
	config.SSLNegotiation = "postgres"
	config.RuntimeParams = cloneParameters(identity.StartupParameters)
	config.ConnectTimeout = 0
	config.ValidateConnect = nil
	config.AfterConnect = nil
	pinnedIP := upstream.PinnedIP.String()
	address := net.JoinHostPort(pinnedIP, strconv.Itoa(int(upstream.Port)))
	config.LookupFunc = func(_ context.Context, host string) ([]string, error) {
		if host != upstream.Host {
			return nil, errors.New("unexpected PostgreSQL host lookup")
		}
		return []string{pinnedIP}, nil
	}
	config.DialFunc = func(ctx context.Context, network, destination string) (net.Conn, error) {
		if network != "tcp" || destination != address {
			return nil, errors.New("unexpected PostgreSQL dial destination")
		}
		return (&net.Dialer{}).DialContext(ctx, network, address)
	}
	return config, nil
}

func sendStartupComplete(conn net.Conn, upstream *pgconn.HijackedConn, clientPID, clientSecret uint32) error {
	backend := pgproto3.NewBackend(nil, conn)
	backend.Send(&pgproto3.AuthenticationOk{})
	for name, value := range upstream.ParameterStatuses {
		backend.Send(&pgproto3.ParameterStatus{Name: name, Value: value})
	}
	backend.Send(&pgproto3.BackendKeyData{ProcessID: clientPID, SecretKey: clientSecret})
	backend.Send(&pgproto3.ReadyForQuery{TxStatus: upstream.TxStatus})
	return backend.Flush()
}

func relay(ctx context.Context, client, upstream net.Conn) error {
	var closeOnce sync.Once
	closeBoth := func() {
		closeOnce.Do(func() {
			_ = client.Close()
			_ = upstream.Close()
		})
	}
	stopClose := context.AfterFunc(ctx, closeBoth)
	defer stopClose()
	defer closeBoth()

	type result struct{ err error }
	results := make(chan result, 2)
	copyDirection := func(dst, src net.Conn) {
		_, err := io.Copy(dst, src)
		if half, ok := dst.(interface{ CloseWrite() error }); ok {
			_ = half.CloseWrite()
		} else {
			_ = dst.Close()
		}
		results <- result{err: err}
	}
	go copyDirection(upstream, client)
	go copyDirection(client, upstream)
	first := <-results
	if first.err != nil && !errors.Is(first.err, io.EOF) {
		closeBoth()
	}
	second := <-results
	if ctx.Err() != nil {
		return nil
	}
	if isRelayClose(first.err) && isRelayClose(second.err) {
		return nil
	}
	if first.err != nil || second.err != nil {
		return errors.New("PostgreSQL relay ended with a transport error")
	}
	return nil
}

func isRelayClose(err error) bool {
	return err == nil || errors.Is(err, io.EOF) || errors.Is(err, net.ErrClosed) || errors.Is(err, io.ErrClosedPipe)
}

func mergedContext(parent, upstream context.Context) (context.Context, context.CancelFunc, func() bool) {
	ctx, cancel := context.WithCancel(parent)
	if upstream == nil {
		return ctx, cancel, func() bool { return true }
	}
	stop := context.AfterFunc(upstream, cancel)
	return ctx, cancel, stop
}

func sendFatal(conn net.Conn, code, message string) {
	backend := pgproto3.NewBackend(nil, conn)
	backend.Send(&pgproto3.ErrorResponse{
		Severity:            "FATAL",
		SeverityUnlocalized: "FATAL",
		Code:                code,
		Message:             message,
	})
	_ = backend.Flush()
}

func writeAll(w io.Writer, data []byte) error {
	for len(data) > 0 {
		n, err := w.Write(data)
		if err != nil {
			return err
		}
		if n == 0 {
			return io.ErrShortWrite
		}
		data = data[n:]
	}
	return nil
}

func cloneParameters(params map[string]string) map[string]string {
	copyParams := make(map[string]string, len(params))
	for key, value := range params {
		copyParams[key] = value
	}
	return copyParams
}
