package relay

import (
	"bufio"
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"log"
	"log/slog"
	"net"
	"net/http"
	"net/http/httputil"
	"time"

	"github.com/agentydragon/ducktape/agentplane/egress/diagnostics"
	"github.com/agentydragon/ducktape/agentplane/egress/internal/duplex"
	"github.com/agentydragon/ducktape/agentplane/egress/internal/tunnelconn"
	"github.com/agentydragon/ducktape/agentplane/net/httpconnect"
	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	"golang.org/x/net/http/httpguts"
	"golang.org/x/net/http2"
)

// A workload route names one HTTP origin the workload already uses. Only the
// credential-holding sidecar originates the destination TLS connection; the
// central proxy sees an authenticated CONNECT and opaque service TLS bytes.
type workloadRoute struct {
	upstream  string
	security  *tls.Config
	transport *http.Transport
	// upgrades carries WebSocket upgrades, which HTTP/2 cannot: the destination may offer h2.
	upgrades *http.Transport
	handler  *httputil.ReverseProxy
}

// upgradeRouter sends a WebSocket upgrade over HTTP/1.1 and everything else over the h2 transport.
type upgradeRouter struct{ route *workloadRoute }

func (r upgradeRouter) RoundTrip(request *http.Request) (*http.Response, error) {
	if httpguts.HeaderValuesContainsToken(request.Header["Connection"], "upgrade") {
		return r.route.upgrades.RoundTrip(request)
	}
	return r.route.transport.RoundTrip(request)
}

func (s *routing) prepareWorkloadRoutes() error {
	if len(s.config.GetWorkloadRoutes()) == 0 {
		return nil
	}
	s.workloadRoutes = make(map[string]*workloadRoute, len(s.config.GetWorkloadRoutes()))
	for authority, config := range s.config.GetWorkloadRoutes() {
		upstream := config.GetUpstream()
		security, err := s.proxyHop.transport.svid.ClientTLSConfig(config.GetServerUri())
		if err != nil {
			return fmt.Errorf("workload route %q: %w", authority, err)
		}
		if config.GetServerOnly() {
			// Public service: still verify its SVID, but do not present a client certificate.
			security.GetClientCertificate = nil
			security.Certificates = nil
		}
		security.NextProtos = []string{"h2", "http/1.1"}
		route := &workloadRoute{upstream: upstream, security: security}
		dialer := func(security *tls.Config) func(context.Context, string, string) (net.Conn, error) {
			return func(ctx context.Context, network, address string) (net.Conn, error) {
				if network != "tcp" || address != upstream {
					return nil, errors.New("unexpected workload route destination")
				}
				return s.dialTLSRoute(ctx, address, security)
			}
		}
		route.transport = &http.Transport{
			ForceAttemptHTTP2:     true,
			ExpectContinueTimeout: time.Second, IdleConnTimeout: time.Minute,
			DialTLSContext: dialer(security),
		}
		http1 := security.Clone()
		http1.NextProtos = []string{"http/1.1"}
		route.upgrades = &http.Transport{ExpectContinueTimeout: time.Second, IdleConnTimeout: time.Minute, DialTLSContext: dialer(http1)}
		route.handler = &httputil.ReverseProxy{
			Transport: upgradeRouter{route: route},
			ModifyResponse: func(response *http.Response) error {
				response.Header.Del(diagnostics.Header)
				return nil
			},
			Rewrite: func(r *httputil.ProxyRequest) {
				r.Out.RequestURI = ""
				r.Out.URL.Scheme = "https"
				r.Out.URL.Host = upstream
				r.Out.Host = upstream
				r.Out.Header.Del("Authorization")
				r.Out.Header.Del("Proxy-Authorization")
				r.Out.Header.Del("Proxy-Connection")
				r.Out.Header.Del(untrustedWorkloadTokenHeader)
			},
			ErrorHandler: func(w http.ResponseWriter, _ *http.Request, err error) {
				slog.Warn("workload TLS route refused", "upstream", upstream, "error", err)
				refuseWorkloadRoute(w, err)
			},
		}
		s.workloadRoutes[authority] = route
	}
	return nil
}

// dialTLSRoute verifies the service TLS peer inside the authenticated central CONNECT tunnel.
func (s *routing) dialTLSRoute(ctx context.Context, target string, security *tls.Config) (net.Conn, error) {
	ctx, cancel := s.routeEstablishmentContext(ctx)
	defer cancel()
	connection, err := s.dialRouteTunnel(ctx, target)
	if err != nil {
		return nil, err
	}
	secured, err := peertls.ClientTLSConnection(ctx, connection, security)
	if err != nil {
		_ = connection.Close()
		return nil, &routeFailure{reason: "workload-destination-tls-failed", cause: fmt.Errorf("destination TLS: %w", err)}
	}
	return secured, nil
}

func (s *routing) closeWorkloadRoutes() {
	for _, route := range s.workloadRoutes {
		route.transport.CloseIdleConnections()
		route.upgrades.CloseIdleConnections()
	}
}

// exchangeWorkloadConnectRoute carries native h2c gRPC frames through the caller's existing HTTP
// CONNECT authority. The sidecar adds destination TLS and its Runner SVID after central admission;
// the central proxy sees only opaque service TLS bytes.
func (s *routing) exchangeWorkloadConnectRoute(w http.ResponseWriter, route *workloadRoute) {
	upstream, err := s.dialTLSRoute(s.workloadContext, route.upstream, route.security)
	if err != nil {
		slog.Warn("workload CONNECT route refused", "upstream", route.upstream, "error", err)
		refuseWorkloadRoute(w, err)
		return
	}
	defer upstream.Close()
	client, buffered, err := http.NewResponseController(w).Hijack()
	if err != nil {
		return
	}
	defer client.Close()
	if _, err := io.WriteString(client, "HTTP/1.1 200 Connection established\r\n\r\n"); err != nil {
		return
	}
	prefaced, err := startsWithHTTP2Preface(buffered.Reader)
	if err != nil {
		return
	}
	if !prefaced {
		// HTTP/1.1 inside the tunnel, as from a WebSocket client: the destination may choose h2 by
		// ALPN, so serve each request through the route's handler instead of relaying bytes.
		_ = upstream.Close()
		s.serveWorkloadTunnel(client, buffered.Reader, route)
		return
	}
	// When upstream finishes, close the workload connection to release its other pump.
	if err := duplex.Copy(s.workloadContext, duplex.Endpoint{
		Conn: client, Reader: buffered.Reader, CloseAfterWrite: true,
	}, duplex.Endpoint{Conn: upstream}); err != nil {
		slog.Warn("workload CONNECT route ended with connection error", "upstream", route.upstream, "error", err)
	}
}

// startsWithHTTP2Preface reads only as far as the first byte that differs from the HTTP/2 client
// preface, so it never waits for bytes a shorter HTTP/1.1 request will not send.
func startsWithHTTP2Preface(reader *bufio.Reader) (bool, error) {
	for n := 1; n <= len(http2.ClientPreface); n++ {
		peeked, err := reader.Peek(n)
		if err != nil {
			return false, err
		}
		if peeked[n-1] != http2.ClientPreface[n-1] {
			return false, nil
		}
	}
	return true, nil
}

// serveWorkloadTunnel serves HTTP/1.1 requests from one CONNECT tunnel until the workload closes it
// or the sidecar stops. A hijacked upgrade keeps the tunnel until the relayed socket ends.
func (s *routing) serveWorkloadTunnel(client net.Conn, reader *bufio.Reader, route *workloadRoute) {
	tunnel := tunnelconn.NewCloseNotify(&tunnelconn.Buffered{Conn: client, Reader: reader})
	stop := context.AfterFunc(s.workloadContext, func() { _ = tunnel.Close() })
	defer stop()
	server := &http.Server{Handler: route.handler, ErrorLog: log.New(io.Discard, "", 0)}
	_ = server.Serve(tunnelconn.NewListener(tunnel, tunnel.Closed()))
	<-tunnel.Closed()
}

func refuseWorkloadRoute(w http.ResponseWriter, err error) {
	var failure *routeFailure
	if errors.As(err, &failure) {
		if values := failure.headers.Values(diagnostics.Header); len(values) > 0 {
			w.Header()[diagnostics.Header] = append([]string(nil), values...)
			w.Header().Set("Content-Type", "text/plain; charset=utf-8")
			w.Header().Set("X-Content-Type-Options", "nosniff")
			w.WriteHeader(http.StatusBadGateway)
			var refusal *httpconnect.RefusedError
			if errors.As(err, &refusal) && refusal.Response.Body != nil {
				_, _ = io.Copy(w, refusal.Response.Body)
			}
			return
		}
	}
	refuse(w, http.StatusBadGateway, workloadRouteReason(err))
}
