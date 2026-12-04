package relay

import (
	"context"
	"fmt"
	"net"
	"net/http"
	"net/url"
	"time"

	"github.com/agentydragon/ducktape/agentplane/net/httpconnect"
)

// routeEstablishmentContext keeps the existing 10-second budget for routed setup unless the
// configured CONNECT allowance calls for a larger one. A shorter caller deadline still applies.
func (s *sidecar) routeEstablishmentContext(ctx context.Context) (context.Context, context.CancelFunc) {
	return context.WithTimeout(ctx, max(10*time.Second, s.config.Proxy.connectLimits().HandshakeTimeout))
}

// dialRouteTunnel opens a CONNECT tunnel through the central proxy, authenticated by the hop SVID.
func (s *sidecar) dialRouteTunnel(ctx context.Context, target string) (net.Conn, error) {
	ctx, cancel := s.routeEstablishmentContext(ctx)
	defer cancel()
	request := &http.Request{Method: http.MethodConnect, URL: &url.URL{Host: target}, Host: target, Header: make(http.Header)}
	rewriteRequest(request)
	connection, err := s.proxyHop.transport.dial(ctx, s.proxyHop.address)
	if err != nil {
		return nil, err
	}
	tunnel, err := httpconnect.Open(ctx, connection, target, request.Header, s.config.Proxy.connectLimits())
	if err != nil {
		return nil, fmt.Errorf("central proxy CONNECT: %w", err)
	}
	return tunnel, nil
}
