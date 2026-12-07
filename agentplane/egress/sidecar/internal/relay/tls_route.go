package relay

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/agentydragon/ducktape/agentplane/net/httpconnect"
)

// routeEstablishmentContext keeps the existing 10-second budget for routed setup unless the
// configured CONNECT allowance calls for a larger one. A shorter caller deadline still applies.
func (s *sidecar) routeEstablishmentContext(ctx context.Context) (context.Context, context.CancelFunc) {
	return context.WithTimeout(ctx, max(10*time.Second, s.config.Proxy.connectLimits().HandshakeTimeout))
}

// routeFailure carries a safe stage name; the wrapped cause stays in operator logs.
type routeFailure struct {
	reason string
	detail string
	cause  error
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
	detail := ""
	var refusal *httpconnect.RefusedError
	if errors.As(err, &refusal) {
		reason = "workload-central-proxy-connect-refused"
		detail = safeConnectDetail(refusal.Response.Header.Get("X-Agentplane-Egress-Detail"))
		// The central proxy is trusted, but relay only known, non-sensitive reasons.
		switch refusal.Response.Header.Get("X-Agentplane-Egress") {
		case "denied; reason=unavailable":
			reason = "workload-central-proxy-unavailable"
		case "denied; reason=host-unresolved":
			reason = "workload-central-proxy-host-unresolved"
		}
	}
	return &routeFailure{reason: reason, detail: detail, cause: fmt.Errorf("central proxy CONNECT: %w", err)}
}

// Accept only documented categories, never arbitrary upstream text.
func safeConnectDetail(value string) string {
	parts := strings.Split(value, "; ")
	if len(parts) != 2 {
		return ""
	}
	stages := map[string]bool{
		"stage=policy-check": true, "stage=destination-resolution": true,
		"stage=admission-or-identity-check": true, "stage=identity-check": true,
		"stage=destination-connect": true, "stage=client-handoff": true,
	}
	causes := map[string]bool{
		"cause=unavailable": true, "cause=failed": true, "cause=connection-refused": true,
		"cause=timed-out": true, "cause=canceled": true, "cause=network-unreachable": true,
	}
	if !stages[parts[0]] || !causes[parts[1]] {
		return ""
	}
	return value
}
