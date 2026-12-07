package relay

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"time"

	"github.com/agentydragon/ducktape/agentplane/egress/diagnostics"
	"github.com/agentydragon/ducktape/agentplane/net/httpconnect"
)

// routeEstablishmentContext keeps the existing 10-second budget for routed setup unless the
// configured CONNECT allowance calls for a larger one. A shorter caller deadline still applies.
func (s *sidecar) routeEstablishmentContext(ctx context.Context) (context.Context, context.CancelFunc) {
	return context.WithTimeout(ctx, max(10*time.Second, s.config.Proxy.connectLimits().HandshakeTimeout))
}

// routeFailure carries a safe stage name; the wrapped cause stays in operator logs.
type routeFailure struct {
	reason  string
	headers http.Header
	cause   error
}

func (e *routeFailure) Error() string { return e.reason + ": " + e.cause.Error() }
func (e *routeFailure) Unwrap() error { return e.cause }

func workloadRouteReason(err error) string {
	var failure *routeFailure
	if errors.As(err, &failure) {
		return failure.reason
	}
	return "workload-upstream-request-failed"
}

// dialRouteTunnel opens a CONNECT tunnel through the central proxy, authenticated by the hop SVID.
func (s *sidecar) dialRouteTunnel(ctx context.Context, target string) (net.Conn, error) {
	ctx, cancel := s.routeEstablishmentContext(ctx)
	defer cancel()
	request := &http.Request{Method: http.MethodConnect, URL: &url.URL{Host: target}, Host: target, Header: make(http.Header)}
	rewriteRequest(request)
	connection, err := s.proxyHop.transport.dial(ctx, s.proxyHop.address)
	if err != nil {
		return nil, &routeFailure{reason: "workload-central-proxy-connection-failed", cause: err}
	}
	tunnel, err := httpconnect.Open(ctx, connection, target, request.Header, s.config.Proxy.connectLimits())
	if err != nil {
		return nil, centralConnectFailure(err)
	}
	return tunnel, nil
}

func centralConnectFailure(err error) error {
	reason := "workload-central-proxy-connect-failed"
	var headers http.Header
	var refusal *httpconnect.RefusedError
	if errors.As(err, &refusal) {
		reason = "workload-central-proxy-connect-refused"
		// This authenticated response is from the central proxy, which owns these diagnostics.
		headers = http.Header{}
		for _, name := range []string{diagnostics.DecisionHeader, diagnostics.DetailHeader} {
			if values := refusal.Response.Header.Values(name); len(values) > 0 {
				headers[name] = append([]string(nil), values...)
			}
		}
		switch refusal.Response.Header.Get(diagnostics.DecisionHeader) {
		case diagnostics.DeniedMarker + diagnostics.Unavailable:
			reason = "workload-central-proxy-unavailable"
		case diagnostics.DeniedMarker + diagnostics.HostUnresolved:
			reason = "workload-central-proxy-host-unresolved"
		}
	}
	return &routeFailure{reason: reason, headers: headers, cause: fmt.Errorf("central proxy CONNECT: %w", err)}
}
