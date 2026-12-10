package relay

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"sync"
	"sync/atomic"
	"time"

	"github.com/agentydragon/ducktape/agentplane/egress/diagnostics"
	"github.com/agentydragon/ducktape/agentplane/egress/internal/identity"
	"github.com/agentydragon/ducktape/agentplane/net/httpconnect"
	netlistener "github.com/agentydragon/ducktape/agentplane/net/listener"
	"github.com/agentydragon/ducktape/agentplane/observability"
)

const (
	refusedHeader                = diagnostics.Header
	untrustedWorkloadTokenHeader = identity.UntrustedWorkloadTokenHeader
	readinessPath                = "/readyz"
	maxHeadBytes                 = 64 * 1024
)

type sidecar struct {
	workloadContext context.Context
	workloadRoutes  map[string]*workloadRoute
	config          config
	proxyHop        *proxyHop
	ready           atomic.Bool

	readinessServer   *http.Server
	readinessListener net.Listener
	proxyServer       *http.Server
	proxyListener     net.Listener
	postgresListener  net.Listener
	proxyTransport    *http.Transport
	routes            *platformRoutes

	activeMu sync.Mutex
	active   map[net.Conn]struct{}
}

func (s *sidecar) run(ctx context.Context) error {
	if err := s.prepareWorkloadRoutes(); err != nil {
		return err
	}
	defer s.closeWorkloadRoutes()
	readinessListener, err := netlistener.Open(s.config.ReadinessListenAddress)
	if err != nil {
		return fmt.Errorf("start readiness listener: %w", err)
	}

	routes, err := s.bindPlatformRoutes(*s.config.PlatformRoutes)
	if err != nil {
		_ = readinessListener.Close()
		return err
	}
	var postgresListener net.Listener
	if s.config.PostgresListenAddress != "" {
		postgresListener, err = netlistener.Open(s.config.PostgresListenAddress)
		if err != nil {
			_ = readinessListener.Close()
			closePlatformRoutes(routes)
			return fmt.Errorf("start PostgreSQL relay listener: %w", err)
		}
	}

	proxyListener, err := netlistener.Open(s.config.ListenAddress)
	if err != nil {
		_ = readinessListener.Close()
		closePlatformRoutes(routes)
		if postgresListener != nil {
			_ = postgresListener.Close()
		}
		return fmt.Errorf("start HTTP proxy listener: %w", err)
	}
	return s.serve(ctx, proxyListener, readinessListener, routes, postgresListener)
}

func (s *sidecar) serve(ctx context.Context, proxyListener, readinessListener net.Listener, routes *platformRoutes, postgresListener net.Listener) error {
	s.workloadContext = ctx
	s.proxyListener = proxyListener
	s.postgresListener = postgresListener
	s.proxyServer = s.newProxyServer(s.proxyHandler())
	s.routes = routes
	s.bindReadiness(readinessListener)
	var serving sync.WaitGroup
	defer func() {
		s.stopProxy()
		closePlatformRoutes(s.routes)
		s.stopReadiness()
		serving.Wait()
	}()

	if ctx.Err() != nil {
		return nil
	}
	serveErrors := make(chan error, 4)
	serve := func(name string, run func() error) {
		serving.Go(func() {
			if err := run(); err != nil {
				if errors.Is(err, http.ErrServerClosed) {
					return
				}
				serveErrors <- fmt.Errorf("%s stopped: %w", name, err)
			} else {
				serveErrors <- fmt.Errorf("%s stopped unexpectedly", name)
			}
		})
	}
	serve("readiness listener", func() error { return s.readinessServer.Serve(s.readinessListener) })
	if routes != nil {
		serve("platform routes", func() error { return routes.server.Serve(routes.listen) })
		slog.Info("platform routes listening", "address", routes.listen.Addr(), "route_count", len(s.config.PlatformRoutes.Routes))
	}
	if postgresListener != nil {
		serve("PostgreSQL relay listener", func() error { return s.servePostgres(ctx, postgresListener) })
		slog.Info("PostgreSQL relay listening", "address", postgresListener.Addr())
	}
	serve("HTTP proxy listener", func() error {
		return s.proxyServer.Serve(&trackingListener{Listener: proxyListener, sidecar: s})
	})
	s.ready.Store(true)
	slog.Info("relaying HTTP proxy traffic", "listen", proxyListener.Addr(), "upstream", s.config.Proxy.Address)

	select {
	case <-ctx.Done():
		return nil
	case err := <-serveErrors:
		if ctx.Err() != nil {
			return nil
		}
		return err
	}
}

// newProxyServer serves the workload's proxy listener. A hijacked CONNECT has no deadline because
// the server clears the header deadline before the handler runs. IdleTimeout applies between requests.
func (s *sidecar) newProxyServer(handler http.Handler) *http.Server {
	return &http.Server{
		Handler:           handler,
		MaxHeaderBytes:    maxHeadBytes,
		ReadHeaderTimeout: time.Duration(s.config.ReadHeaderTimeoutSeconds) * time.Second,
		IdleTimeout:       time.Duration(s.config.IdleTimeoutSeconds) * time.Second,
	}
}

func (s *sidecar) bindReadiness(listener net.Listener) {
	s.readinessListener = listener
	s.readinessServer = &http.Server{
		Handler: observability.HTTPHandler(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
			if request.URL.Path != readinessPath {
				http.NotFound(writer, request)
				return
			}
			if request.Method != http.MethodGet && request.Method != http.MethodHead {
				writer.Header().Set("Allow", http.MethodGet)
				http.Error(writer, "method not allowed", http.StatusMethodNotAllowed)
				return
			}
			ready := s.ready.Load()
			writer.Header().Set("Content-Type", "application/json; charset=utf-8")
			writer.WriteHeader(map[bool]int{true: http.StatusOK, false: http.StatusServiceUnavailable}[ready])
			if ready && request.Method != http.MethodHead {
				_, _ = writer.Write([]byte(`{"ready":true}`))
			} else if !ready && request.Method != http.MethodHead {
				_, _ = writer.Write([]byte(`{"ready":false}`))
			}
		})),
	}
}

func (s *sidecar) stopReadiness() {
	if s.readinessServer == nil {
		return
	}
	s.ready.Store(false)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := s.readinessServer.Shutdown(ctx); err != nil {
		slog.Warn("readiness shutdown did not drain", "error", err)
		_ = s.readinessServer.Close()
	}
	_ = s.readinessListener.Close()
}

func (s *sidecar) stopProxy() {
	s.ready.Store(false)
	if s.proxyServer != nil {
		_ = s.proxyServer.Close()
	}
	if s.proxyTransport != nil {
		s.proxyTransport.CloseIdleConnections()
	}
	if s.proxyListener != nil {
		_ = s.proxyListener.Close()
	}
	if s.postgresListener != nil {
		_ = s.postgresListener.Close()
	}
	s.activeMu.Lock()
	connections := make([]net.Conn, 0, len(s.active))
	for conn := range s.active {
		connections = append(connections, conn)
		delete(s.active, conn)
	}
	s.activeMu.Unlock()
	for _, conn := range connections {
		_ = conn.Close()
	}
}

type trackingListener struct {
	net.Listener
	sidecar *sidecar
}

func (l *trackingListener) Accept() (net.Conn, error) {
	conn, err := l.Listener.Accept()
	if err != nil {
		return nil, err
	}
	tracked := &trackedClientConn{Conn: conn, sidecar: l.sidecar}
	l.sidecar.track(tracked, true)
	return tracked, nil
}

type trackedClientConn struct {
	net.Conn
	sidecar *sidecar
}

func (c *trackedClientConn) Close() error {
	c.sidecar.track(c, false)
	return c.Conn.Close()
}

func (c *trackedClientConn) CloseWrite() error {
	if closer, ok := c.Conn.(interface{ CloseWrite() error }); ok {
		return closer.CloseWrite()
	}
	return c.Conn.Close()
}

func (s *sidecar) proxyHandler() http.Handler {
	proxyURL := &url.URL{Scheme: "https", Host: s.proxyHop.address}
	dialHop := func(ctx context.Context, network, address string) (net.Conn, error) {
		if network != "tcp" || address != s.proxyHop.address {
			return nil, errors.New("unexpected central proxy destination")
		}
		return s.proxyHop.transport.dial(ctx, address)
	}
	transport := &http.Transport{
		Proxy: http.ProxyURL(proxyURL),
		// DialTLSContext returns an already-handshaken connection so the SVID expiry
		// watcher and the transport use the same authenticated hop as CONNECT routes.
		DialTLSContext:        dialHop,
		IdleConnTimeout:       time.Minute,
		ExpectContinueTimeout: time.Second,
	}
	s.proxyTransport = transport
	proxy := &httputil.ReverseProxy{
		Transport: transport,
		Rewrite: func(request *httputil.ProxyRequest) {
			request.Out.RequestURI = ""
			rewriteRequest(request.Out)
		},
		ErrorHandler: func(writer http.ResponseWriter, _ *http.Request, err error) {
			slog.Warn("central proxy request failed", "address", s.config.Proxy.Address, "error", err)
			refuse(writer, http.StatusBadGateway, "proxy-unreachable")
		},
	}
	return http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		if request.Method == http.MethodConnect {
			s.handleConnect(writer, request)
			return
		}
		absolute := request.URL.Scheme == "http" && request.URL.Host != ""
		if request.URL.Scheme == "" && request.URL.Host == "" && request.Host != "" {
			// Local clients may send origin-form requests to the proxy listener.
			// Only absolute-form requests select a privileged workload route.
			request = request.Clone(request.Context())
			request.URL.Scheme = "http"
			request.URL.Host = request.Host
		} else if request.URL.Scheme != "http" || request.URL.Host == "" {
			refuse(writer, http.StatusBadRequest, "bad-request")
			return
		}
		authority := request.URL.Host
		if request.URL.Port() == "" {
			authority = net.JoinHostPort(request.URL.Hostname(), "80")
		}
		if absolute {
			if route := s.workloadRoutes[authority]; route != nil {
				route.handler.ServeHTTP(writer, request)
				return
			}
		}
		proxy.ServeHTTP(writer, request)
	})
}

func (s *sidecar) handleConnect(writer http.ResponseWriter, request *http.Request) {
	authority := request.URL.Host
	if authority == "" {
		authority = request.Host
	}
	if authority == "" {
		refuse(writer, http.StatusBadRequest, "bad-request")
		return
	}
	if route := s.workloadRoutes[authority]; route != nil {
		s.exchangeWorkloadConnectRoute(writer, route)
		return
	}
	hop := &http.Request{Header: request.Header.Clone()}
	rewriteRequest(hop)
	upstream, tunnel, release, err := s.openTrackedTunnel(request.Context(), authority, hop.Header)
	if release != nil {
		defer release()
	}
	var refused *httpconnect.RefusedError
	switch {
	case errors.As(err, &refused):
		for name, values := range refused.Response.Header {
			for _, value := range values {
				writer.Header().Add(name, value)
			}
		}
		writer.Header().Set("Connection", "close")
		writer.WriteHeader(refused.Response.StatusCode)
		if _, err := io.Copy(writer, refused.Response.Body); err != nil {
			slog.Warn("relaying CONNECT refusal from central proxy failed", "error", err)
		}
		return
	case err != nil:
		slog.Warn("CONNECT through central proxy failed", "error", err)
		refuse(writer, http.StatusBadGateway, "proxy-unreachable")
		return
	}
	client, buffered, err := http.NewResponseController(writer).Hijack()
	if err != nil {
		slog.Warn("hijacking CONNECT client failed", "error", err)
		return
	}
	defer client.Close()
	if _, err := io.WriteString(client, "HTTP/1.1 200 Connection established\r\n\r\n"); err != nil {
		return
	}
	if err := pipeDuplex(client, buffered.Reader, upstream, tunnel, halfCloseWrite); err != nil {
		slog.Warn("CONNECT relay ended with connection error", "address", s.config.Proxy.Address, "error", err)
	}
}

// openTrackedTunnel keeps the transport visible to shutdown during CONNECT and relay.
func (s *sidecar) openTrackedTunnel(ctx context.Context, authority string, headers http.Header) (upstream, tunnel net.Conn, release func(), err error) {
	upstream, err = s.proxyHop.transport.dial(ctx, s.proxyHop.address)
	if err != nil {
		return nil, nil, nil, err
	}
	s.track(upstream, true)
	release = func() {
		s.track(upstream, false)
		_ = upstream.Close()
	}
	tunnel, err = httpconnect.Open(ctx, upstream, authority, headers, s.config.Proxy.connectLimits())
	if err != nil {
		release()
		return nil, nil, nil, err
	}
	return upstream, tunnel, release, nil
}

// rewriteRequest strips caller-supplied proxy credentials and the retired workload-token header.
func rewriteRequest(request *http.Request) {
	request.Header.Del("Proxy-Connection")
	request.Header.Del(untrustedWorkloadTokenHeader)
	// The hop authenticates by SVID alone; a caller's Proxy-Authorization never reaches the proxy.
	request.Header.Del("Proxy-Authorization")
	if _, ok := request.Header["User-Agent"]; !ok {
		request.Header["User-Agent"] = []string{""}
	}
}

func refuse(writer http.ResponseWriter, status int, reason string) {
	diagnostics.WriteRefusal(writer, status, diagnostics.Refusal{Source: diagnostics.Sidecar, Reason: reason})
}

func (s *sidecar) track(conn net.Conn, add bool) {
	s.activeMu.Lock()
	defer s.activeMu.Unlock()
	if s.active == nil {
		s.active = make(map[net.Conn]struct{})
	}
	if add {
		s.active[conn] = struct{}{}
	} else {
		delete(s.active, conn)
	}
}

func halfCloseWrite(conn net.Conn) {
	if writer, ok := conn.(interface{ CloseWrite() error }); ok {
		_ = writer.CloseWrite()
	}
}

func pipeDuplex(client net.Conn, clientReader io.Reader, upstream net.Conn, upstreamReader io.Reader, closeClientWrite func(net.Conn)) error {
	results := make(chan error, 2)
	go func() {
		_, err := io.Copy(upstream, clientReader)
		halfCloseWrite(upstream)
		results <- err
	}()
	go func() {
		_, err := io.Copy(client, upstreamReader)
		closeClientWrite(client)
		results <- err
	}()
	first := <-results
	if first != nil {
		_ = client.Close()
		_ = upstream.Close()
	}
	second := <-results
	if first != nil {
		return first
	}
	return second
}
