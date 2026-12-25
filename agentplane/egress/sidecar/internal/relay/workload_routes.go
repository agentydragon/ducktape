package relay

import (
	"context"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httputil"
	"time"

	"github.com/agentydragon/ducktape/agentplane/egress/diagnostics"
	"github.com/agentydragon/ducktape/agentplane/egress/internal/duplex"
	"github.com/agentydragon/ducktape/agentplane/net/httpconnect"
	"github.com/agentydragon/ducktape/agentplane/net/peertls"
)

// A workload route names one HTTP origin the workload already uses. Only the
// credential-holding sidecar originates the destination TLS connection; the
// central proxy sees an authenticated CONNECT and opaque service TLS bytes.
type workloadRoute struct {
	upstream  string
	security  *tls.Config
	transport *http.Transport
	handler   *httputil.ReverseProxy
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
		route.transport = &http.Transport{
			ForceAttemptHTTP2:     true,
			ExpectContinueTimeout: time.Second, IdleConnTimeout: time.Minute,
			DialTLSContext: func(ctx context.Context, network, address string) (net.Conn, error) {
				if network != "tcp" || address != upstream {
					return nil, errors.New("unexpected workload route destination")
				}
				return s.dialTLSRoute(ctx, address, security)
			},
		}
		route.handler = &httputil.ReverseProxy{
			Transport: route.transport,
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
	// When upstream finishes, close the workload connection to release its other pump.
	if err := duplex.Copy(s.workloadContext, duplex.Endpoint{
		Conn: client, Reader: buffered.Reader, CloseAfterWrite: true,
	}, duplex.Endpoint{Conn: upstream}); err != nil {
		slog.Warn("workload CONNECT route ended with connection error", "upstream", route.upstream, "error", err)
	}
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
