// Package proxy is the central egress proxy: CONNECT tunnels, intercepted with a forged leaf, and
// plain HTTP proxying, on net/http and httputil.ReverseProxy. Every request, inside a tunnel or
// not, passes identity, policy, credential and address checks before anything is dialed; a failure
// anywhere is a refusal, never a forward.
//
// The checks see the authority a request names (the CONNECT target for the CONNECT itself, the
// request's own authority for what runs inside), and the dial goes to exactly the address the check
// pinned for that authority.
package proxy

import (
	"bufio"
	"bytes"
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"io"
	"log"
	"log/slog"
	"net"
	"net/http"
	"net/http/httputil"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/agentydragon/ducktape/agentplane/egress/internal/decision"
	"github.com/agentydragon/ducktape/agentplane/egress/internal/github_api"
	"github.com/agentydragon/ducktape/agentplane/egress/internal/identity"
	"github.com/agentydragon/ducktape/agentplane/egress/internal/policy"
	"github.com/agentydragon/ducktape/agentplane/egress/internal/presentation"
	"github.com/agentydragon/ducktape/agentplane/egress/internal/tunnelconn"
	"github.com/agentydragon/ducktape/agentplane/egress/internal/upstream"
	"github.com/agentydragon/ducktape/agentplane/observability"
	"github.com/google/uuid"
)

// Options is everything the proxy needs to run; none of it has a default.
type Options struct {
	TLSPassthroughTargets          []string
	FeatureGates                   FeatureGates
	GitHubAuthorTimeout            time.Duration
	GitHubStackPRLookupParallelism int
	// IdleTimeout closes client connections and intercepted tunnels idle between requests.
	IdleTimeout time.Duration
	// StalePolicyCutoff bounds an active flow's use of the last known policy.
	StalePolicyCutoff time.Duration
	// ReadHeaderTimeout bounds header reads and the wait for the first byte inside CONNECT.
	ReadHeaderTimeout time.Duration
	// CA signs the leaf certificates Environment clients are shown inside a tunnel.
	CA tls.Certificate
	// UpstreamRoots verifies the destinations, independently of CA.
	UpstreamRoots  *x509.CertPool
	UpstreamPools  UpstreamPoolLimits
	Authentication *identity.Authenticator
	Policy         *policy.Index
	Upstream       *upstream.Resolver
	// RecordDenial queues a refusal without blocking.
	RecordDenial func(decision.Record)
	// CommitAdmission must acknowledge a durable admission record before a request or tunnel proceeds.
	CommitAdmission func(context.Context, decision.Record) error
	// PostgresCancels routes query cancellations to the replica owning a PostgreSQL session.
	PostgresCancels      PostgresCancellation
	PostgresSetupTimeout time.Duration
	PostgresDrainGrace   time.Duration
}

// Proxy serves egress requests until Drain.
type Proxy struct {
	staleDisconnects atomic.Int64

	options         Options
	leaves          *leafIssuer
	producer        uuid.UUID
	flights         *flights
	tunnels         tunnels
	postgresTunnels tunnels
	postgresFlights *flights
	// upstreams pools upstream connections by the pin they were dialed for.
	upstreams *upstreams
	server    *http.Server
}

// New returns a Proxy. The interception CA must be able to sign.
func New(options Options) (*Proxy, error) {
	if len(options.CA.Certificate) == 0 || options.CA.PrivateKey == nil || options.UpstreamRoots == nil ||
		options.Authentication == nil || options.Policy == nil || options.Upstream == nil ||
		options.RecordDenial == nil || options.CommitAdmission == nil {
		return nil, errors.New("interception CA, upstream roots, identity, policy, upstream resolver and decision history are required")
	}
	if options.StalePolicyCutoff <= 0 {
		return nil, errors.New("stale policy cutoff must be positive")
	}
	if options.IdleTimeout <= 0 || options.ReadHeaderTimeout <= 0 {
		return nil, errors.New("idle and read header timeouts must be positive")
	}
	limits := options.UpstreamPools
	if limits.MaxCachedUpstreams <= 0 || limits.MaxIdlePerUpstream <= 0 || limits.IdleTimeout <= 0 || limits.TLSHandshakeTimeout <= 0 {
		return nil, errors.New("upstream pool limits and timeouts must be positive")
	}
	if (options.PostgresCancels == nil) != (options.PostgresSetupTimeout == 0) || options.PostgresSetupTimeout < 0 ||
		(options.PostgresCancels == nil) != (options.PostgresDrainGrace == 0) || options.PostgresDrainGrace < 0 {
		return nil, errors.New("PostgreSQL cancellation, setup timeout, and drain grace must be configured together")
	}
	if err := validatePassthroughTargets(options.TLSPassthroughTargets); err != nil {
		return nil, err
	}
	leaves, err := newLeafIssuer(options.CA)
	if err != nil {
		return nil, err
	}
	p := &Proxy{
		options: options, leaves: leaves, producer: uuid.New(), flights: newFlights(), postgresFlights: newFlights(),
		upstreams: newUpstreams(options.UpstreamRoots, limits),
	}
	p.server = &http.Server{
		Handler: observability.HTTPHandler(http.HandlerFunc(p.serve)), ReadHeaderTimeout: options.ReadHeaderTimeout,
		// The outer server applies its idle timeout between plain proxy requests.
		IdleTimeout: options.IdleTimeout, ErrorLog: log.New(io.Discard, "", 0),
		ConnContext: func(ctx context.Context, conn net.Conn) context.Context {
			// Abort the socket directly. TLS Close can wait to send close_notify.
			if secured, ok := conn.(*tls.Conn); ok {
				conn = secured.NetConn()
			}
			return context.WithValue(ctx, clientTransportKey{}, clientTransport{id: uuid.NewString(), conn: conn})
		},
	}
	return p, nil
}

// Serve accepts proxy connections on listener until Drain, when it returns http.ErrServerClosed.
func (p *Proxy) Serve(listener net.Listener) error {
	registration, err := p.registerPolicyMetrics()
	if err != nil {
		return err
	}
	defer registration.Unregister()
	return p.server.Serve(listener)
}

// Drain stops the proxy admitting anything new and lets the requests in flight finish and their
// responses reach the client. It returns once they have, or ctx ends, and either way closes every
// tunnel before it returns. Opaque PostgreSQL sessions get a separate grace
// window because the proxy cannot distinguish an idle session from a live query.
func (p *Proxy) Drain(ctx context.Context) error {
	p.options.Policy.Health.MarkDraining()
	postgresDrained := make(chan struct{})
	go func() {
		defer close(postgresDrained)
		grace, cancel := context.WithTimeout(ctx, p.options.PostgresDrainGrace)
		defer cancel()
		_ = p.postgresFlights.wait(grace)
		p.postgresTunnels.closeAll()
	}()
	// Shutdown closes the listeners first; requests inside tunnels are invisible to it, so they are
	// waited for separately, and then each tunnel is shut down to let what they answered be written.
	err := errors.Join(p.server.Shutdown(ctx), p.flights.wait(ctx), p.tunnels.shutdown(ctx))
	p.tunnels.closeAll()
	<-postgresDrained
	p.upstreams.closeIdle()
	return errors.Join(err, p.server.Close())
}

type clientTransportKey struct{}

type clientTransport struct {
	id   string
	conn net.Conn
}

// connection is the authenticated state of one client connection, which a tunnel's requests share:
// their headers are behind the tunnel's TLS, so what the CONNECT presented is what applies.
type connection struct {
	clientTransport
	peerState *tls.ConnectionState

	mu   sync.Mutex
	auth *authenticated
}

// newConnection starts the state of a request that arrived on the accepted connection, whose
// identifier the decisions it leads to share.
func newConnection(r *http.Request) *connection {
	client := &connection{clientTransport: r.Context().Value(clientTransportKey{}).(clientTransport)}
	if r.TLS != nil {
		state := *r.TLS
		client.peerState = &state
	}
	return client
}

func (c *connection) abort() { _ = c.conn.Close() }

func (p *Proxy) serve(w http.ResponseWriter, r *http.Request) {
	switch {
	case r.Method == http.MethodConnect:
		p.connect(w, r)
	case r.URL.IsAbs():
		// Only the identifier is shared along the client connection: a plain request proves its own
		// bearer, so one without inherits nothing.
		p.forward(w, r, newConnection(r))
	default:
		http.Error(w, "proxy requests only", http.StatusBadRequest)
	}
}

func (p *Proxy) connect(w http.ResponseWriter, r *http.Request) {
	host, port, err := net.SplitHostPort(r.Host)
	portNumber, portErr := strconv.ParseUint(port, 10, 16)
	if err != nil || portErr != nil || portNumber == 0 || host == "" {
		http.Error(w, "CONNECT needs host:port", http.StatusBadRequest)
		return
	}
	client := newConnection(r)
	if r.Host == postgresTunnelAuthority {
		p.connectPostgres(w, r, client)
		return
	}
	if slices.Contains(p.options.TLSPassthroughTargets, r.Host) {
		p.connectPassthrough(w, r, client, host, int(portNumber))
		return
	}
	result := p.gate(r, client, nil, host, int(portNumber))
	if denied, ok := result.decision.(policy.Denied); ok {
		deny(w, denied.Reason)
		return
	}
	ctx, stop, ok := p.track(r.Context(), result.authorized, client.abort)
	if !ok {
		deny(w, decision.Unavailable)
		return
	}
	defer stop()
	conn, buffered, err := http.NewResponseController(w).Hijack()
	if err != nil {
		http.Error(w, "CONNECT needs HTTP/1.1", http.StatusHTTPVersionNotSupported)
		return
	}
	defer conn.Close()
	if ctx.Err() != nil || !p.tunnels.add(conn) {
		return
	}
	defer p.tunnels.remove(conn)
	// Acknowledge without contacting the upstream. Each request inside is admitted on its own, so a
	// refused one dials nothing.
	if _, err := io.WriteString(conn, "HTTP/1.1 200 Connection established\r\n\r\n"); err != nil {
		return
	}
	p.serveTunnel(conn, buffered.Reader, r.Host, client)
}

// serveTunnel serves one CONNECT tunnel: TLS (HTTP/1.1 or h2 by ALPN) intercepted with a forged
// leaf, or cleartext HTTP/1.1 or prior-knowledge h2c.
func (p *Proxy) serveTunnel(conn net.Conn, buffered *bufio.Reader, authority string, client *connection) {
	if err := conn.SetReadDeadline(time.Now().Add(p.options.ReadHeaderTimeout)); err != nil {
		return
	}
	first, err := buffered.Peek(1)
	if err != nil || conn.SetReadDeadline(time.Time{}) != nil {
		return
	}
	scheme := "http"
	// The close notification sits below TLS so the server is handed the *tls.Conn itself and
	// negotiates h2 from its ALPN result.
	notify := tunnelconn.NewCloseNotify(&tunnelconn.Buffered{Conn: conn, Reader: buffered})
	var tunneled net.Conn = notify
	if first[0] == tlsRecordHandshake {
		scheme = "https"
		fallbackName, _, _ := net.SplitHostPort(authority)
		secured := tls.Server(tunneled, &tls.Config{
			MinVersion: tls.VersionTLS12, NextProtos: []string{"h2", "http/1.1"},
			GetCertificate: func(hello *tls.ClientHelloInfo) (*tls.Certificate, error) {
				if hello.ServerName != "" {
					return p.leaves.issue(hello.ServerName)
				}
				return p.leaves.issue(fallbackName)
			},
		})
		handshake, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if err := secured.HandshakeContext(handshake); err != nil {
			slog.Warn("tunnel TLS handshake failed", "error", err)
			return
		}
		tunneled = secured
	}
	protocols := new(http.Protocols)
	protocols.SetHTTP1(true)
	protocols.SetHTTP2(true)
	protocols.SetUnencryptedHTTP2(true)
	inner := &http.Server{
		Protocols: protocols, ErrorLog: log.New(io.Discard, "", 0), ReadHeaderTimeout: p.options.ReadHeaderTimeout,
		// The idle period starts once all in-flight responses finish.
		IdleTimeout: p.options.IdleTimeout,
		Handler: observability.HTTPHandler(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
			if req.Method == http.MethodConnect {
				http.Error(w, "CONNECT inside a tunnel", http.StatusMethodNotAllowed)
				return
			}
			// The inner authority is authoritative: it is what policy and the pinned dial see.
			host := req.Host
			if host == "" {
				host = authority
			}
			req.URL.Scheme, req.URL.Host = scheme, host
			p.forward(w, req, client)
		})),
	}
	p.tunnels.serving(conn, inner)
	// http.Server serves one accepted connection and returns when it ends, or when Drain shuts the
	// server down; the connection itself ends later in that case, once its responses are written.
	_ = inner.Serve(tunnelconn.NewListener(tunneled, notify.Closed()))
	<-notify.Closed()
}

// forward gates one proxied request (target in req.URL) and relays it only if every gate passes.
func (p *Proxy) forward(w http.ResponseWriter, req *http.Request, client *connection) {
	// Counted before the gate: a request is in flight from the moment it can be admitted, so a drain
	// that has started waiting never misses one that is about to be.
	defer p.flights.begin()()
	host, port := req.URL.Hostname(), req.URL.Port()
	if port == "" {
		port = map[string]string{"http": "80", "https": "443"}[req.URL.Scheme]
	}
	portNumber, err := strconv.ParseUint(port, 10, 16)
	if err != nil || portNumber == 0 {
		http.Error(w, "invalid port", http.StatusBadRequest)
		return
	}
	body, err := readEnvelope(req)
	if err != nil {
		slog.Info("request body unreadable", "error", err)
		http.Error(w, "request body", http.StatusBadRequest)
		return
	}
	result := p.gate(req, client, body, host, int(portNumber))
	switch v := result.decision.(type) {
	case policy.Denied:
		deny(w, v.Reason)
	case policy.Allowed:
		ctx, stop, ok := p.track(req.Context(), result.authorized, abortRequest(w, req, client))
		if !ok {
			deny(w, decision.Unavailable)
			return
		}
		defer stop()
		p.relay(w, req.WithContext(ctx), v, result.pin, net.JoinHostPort(host, port), result.authorized, func(reason decision.Reason) {
			p.recordDenial(req, client, host, int(portNumber), reason, result.caller)
		})
	}
}

// readEnvelope reads the start of a request body that a JSON credential could be presented in, and
// leaves req.Body to replay it. It is nil for every other request, whose body the decision never
// reads and which therefore streams.
func readEnvelope(req *http.Request) ([]byte, error) {
	if !presentation.IsJSONEnvelope(req.Header) {
		return nil, nil
	}
	if req.Body == nil {
		return []byte{}, nil
	}
	head, err := io.ReadAll(io.LimitReader(req.Body, presentation.MaxJSONBodyBytes+1))
	if err != nil {
		return nil, err
	}
	req.Body = &replayedBody{Reader: io.MultiReader(bytes.NewReader(head), req.Body), Closer: req.Body}
	return head, nil
}

type replayedBody struct {
	io.Reader
	io.Closer
}

// relay forwards an admitted request to the address the gate pinned for target, with the
// credentials the decision substituted.
func (p *Proxy) relay(w http.ResponseWriter, req *http.Request, admitted policy.Allowed, pin upstream.Pin, target string, authorized func(known bool) bool, recordDenial func(decision.Reason)) {
	transport := p.upstreams.transport(upstreamKey{
		target: strings.ToLower(target),
		dialed: net.JoinHostPort(pin.Address.Unmap().String(), strconv.Itoa(pin.Port)),
		scheme: req.URL.Scheme,
		h2c:    req.URL.Scheme == "http" && req.ProtoMajor == 2,
		// An upgrade (WebSocket) is HTTP/1.1 only.
		attemptHTTP2: req.Header.Get("Upgrade") == "",
	})
	scoped := admitted.ProtocolRule != nil
	if scoped {
		if err := prepareProtocolRequest(req, admitted, transport, p.options.GitHubAuthorTimeout, p.options.GitHubStackPRLookupParallelism); err != nil {
			if refusal, ok := err.(githubapi.GraphQLRefusal); ok {
				recordDenial(decision.ProtocolRuleForbidden)
				denyGitHubGraphQL(w, refusal)
				return
			}
			reason, detail := protocolRefusal(err)
			recordDenial(reason)
			if detail != "" {
				w.Header().Set("Content-Type", "text/plain; charset=utf-8")
				w.Header().Set("X-Content-Type-Options", "nosniff")
			}
			deny(w, reason)
			if detail != "" {
				io.WriteString(w, "Agentplane egress: "+detail+"\n")
			}
			return
		}
		if req.Context().Err() != nil || !authorized(false) {
			deny(w, decision.Unavailable)
			return
		}
	} else {
		for _, rewrite := range admitted.Rewrites {
			rewrite.Apply(req.Header)
		}
		if admitted.BodyRewrite != nil {
			req.Body = io.NopCloser(bytes.NewReader(admitted.BodyRewrite.Content))
			req.ContentLength = int64(len(admitted.BodyRewrite.Content))
			req.TransferEncoding = nil
		}
	}
	authority := req.URL.Host
	(&httputil.ReverseProxy{
		Rewrite: func(out *httputil.ProxyRequest) { out.Out.Host = "" },
		ModifyResponse: func(resp *http.Response) error {
			// This header identifies a decision made by the proxy, never the upstream.
			resp.Header.Del(deniedHeader)
			if scoped && resp.StatusCode >= 300 && resp.StatusCode < 400 && resp.Header.Get("Location") != "" {
				return errors.New("protocol upstream redirects are not supported")
			}
			return nil
		},
		Transport: roundTripperFunc(func(out *http.Request) (*http.Response, error) {
			if out.URL.Host != authority {
				return nil, errors.New("authority changed after admission")
			}
			return transport.RoundTrip(out)
		}),
		// Upstream errors can contain private URLs: return only a bounded diagnostic.
		ErrorLog:     log.New(io.Discard, "", 0),
		ErrorHandler: func(w http.ResponseWriter, _ *http.Request, _ error) { deny(w, decision.Unavailable) },
	}).ServeHTTP(w, req)
}

type roundTripperFunc func(*http.Request) (*http.Response, error)

func (f roundTripperFunc) RoundTrip(req *http.Request) (*http.Response, error) { return f(req) }
