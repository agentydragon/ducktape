package relay

import (
	"bufio"
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/egress/diagnostics"
	"github.com/agentydragon/ducktape/agentplane/egress/sidecar/sidecarconfig"
	"github.com/agentydragon/ducktape/agentplane/identity/credentials/workloadid"
	"github.com/agentydragon/ducktape/agentplane/net/httpconnect"
	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	"github.com/agentydragon/ducktape/agentplane/net/peertls/testing"
	"github.com/agentydragon/ducktape/agentplane/testing/channeltest"
	"github.com/agentydragon/ducktape/agentplane/testing/grpcserver"
	"github.com/agentydragon/ducktape/agentplane/testing/listenertest"
	"github.com/coder/websocket"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials"
	"google.golang.org/grpc/credentials/insecure"
	healthpb "google.golang.org/grpc/health/grpc_health_v1"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/peer"
	"google.golang.org/protobuf/proto"
)

func TestWorkloadHTTPDefaultPortRoutePresentsSVIDThroughOpaqueConnectAndStreams(t *testing.T) {
	ca := peertlstesting.NewCA(t)
	uri, err := workloadid.ID{Namespace: "test", Name: "environment-uid", CredentialID: "credential-id"}.URI()
	if err != nil {
		t.Fatal(err)
	}
	credential := ca.Issue(t, uri)
	release := make(chan struct{})
	defer close(release)
	var calls atomic.Int32
	destination := workloadDestination(t, ca, peertls.EgressProxyURI, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		identity, err := peertls.PeerIdentityFromTLSState(*r.TLS, x509.ExtKeyUsageClientAuth)
		if err != nil || identity != uri || r.ProtoMajor != 2 {
			t.Errorf("destination peer=%q HTTP/%d error=%v", identity, r.ProtoMajor, err)
			http.Error(w, "bad peer", 400)
			return
		}
		if r.Header.Get("Authorization") != "" || r.Header.Get("Proxy-Authorization") != "" || r.Header.Get(untrustedWorkloadTokenHeader) != "" {
			t.Error("caller credential header reached destination")
		}
		calls.Add(1)
		w.Header().Set("Content-Type", "text/event-stream")
		io.WriteString(w, "data: first\n\n")
		w.(http.Flusher).Flush()
		select {
		case <-release:
		case <-r.Context().Done():
		}
	}))
	central, observed := workloadCentral(t, ca, uri, strings.TrimPrefix(destination.URL, "https://"))
	address := workloadSidecar(t, central, credential, workloadRouteSettings(strings.TrimPrefix(destination.URL, "https://"), peertls.EgressProxyURI, false))
	proxyURL, err := url.Parse("http://" + address)
	if err != nil {
		t.Fatal(err)
	}
	transport := &http.Transport{Proxy: http.ProxyURL(proxyURL)}
	defer transport.CloseIdleConnections()
	client := &http.Client{Transport: transport, Timeout: 5 * time.Second}
	request, err := http.NewRequestWithContext(t.Context(), http.MethodGet, "http://rules.test.invalid/watch", nil)
	if err != nil {
		t.Fatal(err)
	}
	request.Header.Set("Authorization", "Bearer forged")
	request.Header.Set("Proxy-Authorization", "Bearer forged-hop")
	request.Header.Set(untrustedWorkloadTokenHeader, "audience forged-projection")
	response, err := client.Do(request)
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	reader := bufio.NewReader(response.Body)
	line, err := reader.ReadString('\n')
	if err != nil || line != "data: first\n" || response.StatusCode != 200 || calls.Load() != 1 {
		t.Fatalf("first streamed line=%q status=%d calls=%d err=%v", line, response.StatusCode, calls.Load(), err)
	}
	// A complete SSE body must reach EOF even while the proxy connection is reusable.
	release <- struct{}{}
	remainder, err := io.ReadAll(reader)
	if err != nil || string(remainder) != "\n" {
		t.Fatalf("stream completion=%q error=%v", remainder, err)
	}

	hop := channeltest.ReceiveWithin(t, 3*time.Second, observed, "central CONNECT")
	if hop.Method != http.MethodConnect || hop.Host != strings.TrimPrefix(destination.URL, "https://") || hop.Header.Get("Proxy-Authorization") != "" || hop.Header.Get(untrustedWorkloadTokenHeader) != "" {
		t.Fatalf("central CONNECT=%+v", hop)
	}
}

func TestPublicWorkloadRouteVerifiesServerWithoutPresentingClientCertificate(t *testing.T) {
	ca := peertlstesting.NewCA(t)
	uri, err := workloadid.ID{Namespace: "test", Name: "environment-uid", CredentialID: "credential-id"}.URI()
	if err != nil {
		t.Fatal(err)
	}
	serverLeaf := ca.IssueWithUsage(t, peertls.DocsURI, x509.ExtKeyUsageServerAuth)
	pair, err := tls.LoadX509KeyPair(serverLeaf.CertFile, serverLeaf.KeyFile)
	if err != nil {
		t.Fatal(err)
	}
	destination := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if len(r.TLS.PeerCertificates) != 0 {
			t.Error("public server received a client certificate")
		}
		_, _ = io.WriteString(w, "docs")
	}))
	destination.TLS = &tls.Config{Certificates: []tls.Certificate{pair}, MinVersion: tls.VersionTLS12}
	destination.StartTLS()
	defer destination.Close()
	credential := ca.Issue(t, uri)
	upstream := strings.TrimPrefix(destination.URL, "https://")
	central, _ := workloadCentral(t, ca, uri, upstream)
	address := workloadSidecar(t, central, credential, workloadRouteSettings(upstream, peertls.DocsURI, true))
	proxyURL, err := url.Parse("http://" + address)
	if err != nil {
		t.Fatal(err)
	}
	transport := &http.Transport{Proxy: http.ProxyURL(proxyURL)}
	defer transport.CloseIdleConnections()
	response, err := (&http.Client{Transport: transport, Timeout: 5 * time.Second}).Get("http://rules.test.invalid:80/index.md")
	if err != nil {
		t.Fatal(err)
	}
	defer response.Body.Close()
	body, err := io.ReadAll(response.Body)
	if err != nil || response.StatusCode != http.StatusOK || string(body) != "docs" {
		t.Fatalf("response status=%d body=%q err=%v", response.StatusCode, body, err)
	}
}

func TestWorkloadRouteDoesNotRetryWrongServiceIdentityAsPlaintext(t *testing.T) {
	ca := peertlstesting.NewCA(t)
	uri, err := workloadid.ID{Namespace: "test", Name: "environment-uid", CredentialID: "credential-id"}.URI()
	if err != nil {
		t.Fatal(err)
	}
	var calls atomic.Int32
	wrongService := ca.IssueWithUsage(t, peertls.ThreadsURI, x509.ExtKeyUsageServerAuth)
	pair, err := tls.LoadX509KeyPair(wrongService.CertFile, wrongService.KeyFile)
	if err != nil {
		t.Fatal(err)
	}
	destination := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) { calls.Add(1); w.WriteHeader(200) }))
	destination.TLS = &tls.Config{Certificates: []tls.Certificate{pair}, MinVersion: tls.VersionTLS12}
	destination.StartTLS()
	t.Cleanup(destination.Close)
	credential := ca.Issue(t, uri)
	central, observed := workloadCentral(t, ca, uri, strings.TrimPrefix(destination.URL, "https://"))
	address := workloadSidecar(t, central, credential, workloadRouteSettings(strings.TrimPrefix(destination.URL, "https://"), peertls.EgressProxyURI, false))
	proxyURL, err := url.Parse("http://" + address)
	if err != nil {
		t.Fatal(err)
	}
	transport := &http.Transport{Proxy: http.ProxyURL(proxyURL)}
	defer transport.CloseIdleConnections()
	response, err := (&http.Client{Transport: transport, Timeout: 5 * time.Second}).Get("http://rules.test.invalid:80/forged")
	if err != nil {
		t.Fatal(err)
	}
	response.Body.Close()
	if response.StatusCode != http.StatusBadGateway || calls.Load() != 0 {
		t.Fatalf("wrong service identity reached handler: status=%d calls=%d", response.StatusCode, calls.Load())
	}
	if got := response.Header.Get(refusedHeader); got != diagnostics.Encode(diagnostics.Refusal{Source: diagnostics.Sidecar, Reason: "workload-destination-tls-failed"}) {
		t.Fatalf("wrong service identity reason = %q", got)
	}
	hop := channeltest.ReceiveWithin(t, 3*time.Second, observed, "workload CONNECT")
	if hop.Method != http.MethodConnect {
		t.Fatal("not a CONNECT")
	}
	select {
	case extra := <-observed:
		t.Fatalf("TLS failure retried: %s", extra.Method)
	default:
	}
}

func workloadDestination(t *testing.T, ca *peertlstesting.CA, uri string, handler http.Handler) *httptest.Server {
	t.Helper()
	config := ca.IssueWithUsage(t, uri, x509.ExtKeyUsageServerAuth)
	security, err := config.WorkloadServerTLSConfig(uri)
	if err != nil {
		t.Fatal(err)
	}
	pair, err := tls.LoadX509KeyPair(config.CertFile, config.KeyFile)
	if err != nil {
		t.Fatal(err)
	}
	security.Certificates = []tls.Certificate{pair}
	server := httptest.NewUnstartedServer(handler)
	server.TLS = security
	server.EnableHTTP2 = true
	server.StartTLS()
	t.Cleanup(server.Close)
	return server
}

func workloadCentral(t *testing.T, ca *peertlstesting.CA, clientURI, target string) (*httptest.Server, <-chan *http.Request) {
	t.Helper()
	requests := make(chan *http.Request, 8)
	serverCredential := ca.Issue(t, peertls.EgressProxyURI)
	security, err := serverCredential.WorkloadServerTLSConfig(peertls.EgressProxyURI)
	if err != nil {
		t.Fatal(err)
	}
	pair, err := tls.LoadX509KeyPair(serverCredential.CertFile, serverCredential.KeyFile)
	if err != nil {
		t.Fatal(err)
	}
	security.Certificates = []tls.Certificate{pair}
	rootPEM, err := os.ReadFile(ca.RootFile)
	if err != nil {
		t.Fatal(err)
	}
	security.ClientCAs = x509.NewCertPool()
	if !security.ClientCAs.AppendCertsFromPEM(rootPEM) {
		t.Fatal("failed to load workload CA for central proxy client verification")
	}
	security.ClientAuth = tls.RequireAndVerifyClientCert
	security.NextProtos = []string{"http/1.1"}
	server := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests <- r.Clone(r.Context())
		if r.TLS == nil {
			t.Error("central proxy request did not use TLS")
			http.Error(w, "TLS required", http.StatusForbidden)
			return
		}
		identity, err := peertls.PeerIdentityFromTLSState(*r.TLS, x509.ExtKeyUsageClientAuth)
		if err != nil || identity != clientURI {
			t.Errorf("central proxy client identity=%q, want %q: %v", identity, clientURI, err)
			http.Error(w, "wrong peer", http.StatusForbidden)
			return
		}
		if r.Method != http.MethodConnect || r.Host != target {
			http.Error(w, "unexpected target", http.StatusForbidden)
			return
		}
		upstream, err := net.DialTimeout("tcp", target, 3*time.Second)
		if err != nil {
			http.Error(w, "destination unavailable", 502)
			return
		}
		defer upstream.Close()
		downstream, buffer, err := w.(http.Hijacker).Hijack()
		if err != nil {
			t.Error(err)
			return
		}
		defer downstream.Close()
		io.WriteString(downstream, "HTTP/1.1 200 Connection established\r\n\r\n")
		ended := make(chan struct{}, 2)
		go func() { io.Copy(upstream, buffer); ended <- struct{}{} }()
		go func() { io.Copy(downstream, upstream); ended <- struct{}{} }()
		<-ended
		upstream.Close()
		downstream.Close()
		<-ended
	}))
	server.TLS = security
	server.EnableHTTP2 = false
	server.StartTLS()
	t.Cleanup(server.Close)
	return server, requests
}

func workloadSidecar(t *testing.T, central *httptest.Server, proxyCredential peertls.Config, route *sidecarconfig.WorkloadRoute) string {
	return workloadSidecarFor(t, central, proxyCredential, "rules.test.invalid:80", route)
}

func workloadSidecarFor(t *testing.T, central *httptest.Server, proxyCredential peertls.Config, authority string, route *sidecarconfig.WorkloadRoute) string {
	t.Helper()
	centralURL, err := url.Parse(central.URL)
	if err != nil {
		t.Fatal(err)
	}
	host, port, err := net.SplitHostPort(centralURL.Host)
	if err != nil {
		t.Fatal(err)
	}
	c := testSidecarConfig(net.JoinHostPort(host, port), proxyCredential)
	c.WorkloadRoutes = map[string]*sidecarconfig.WorkloadRoute{authority: route}
	sidecar, err := newSidecar(c)
	if err != nil {
		t.Fatal(err)
	}
	if err := sidecar.prepareWorkloadRoutes(); err != nil {
		t.Fatal(err)
	}
	listener := listenertest.Loopback(t)
	readiness := listenertest.Loopback(t)
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() { done <- sidecar.serve(ctx, listener, readiness, nil, nil) }()
	t.Cleanup(func() {
		cancel()
		sidecar.closeWorkloadRoutes()
		if err := channeltest.ReceiveWithin(t, 5*time.Second, done, "sidecar shutdown"); err != nil {
			t.Error(err)
		}
	})
	return listener.Addr().String()
}

type workloadRouteHealth struct {
	healthpb.UnimplementedHealthServer
	expectedURI string
	checked     atomic.Bool
}

func (h *workloadRouteHealth) Check(ctx context.Context, _ *healthpb.HealthCheckRequest) (*healthpb.HealthCheckResponse, error) {
	remote, ok := peer.FromContext(ctx)
	if !ok {
		return nil, errors.New("TLS peer missing")
	}
	info, ok := remote.AuthInfo.(credentials.TLSInfo)
	if !ok {
		return nil, fmt.Errorf("TLS peer info missing: %T", remote.AuthInfo)
	}
	identity, err := peertls.PeerIdentityFromTLSState(info.State, x509.ExtKeyUsageClientAuth)
	if err != nil || identity != h.expectedURI {
		return nil, fmt.Errorf("SVID=%q, want %q: %w", identity, h.expectedURI, err)
	}
	values, _ := metadata.FromIncomingContext(ctx)
	if tokens := values.Get("authorization"); len(tokens) != 1 || tokens[0] != "Bearer inert-placeholder" {
		return nil, fmt.Errorf("native gRPC authorization = %q, want only inert CLI placeholder", tokens)
	}
	h.checked.Store(true)
	return &healthpb.HealthCheckResponse{Status: healthpb.HealthCheckResponse_SERVING}, nil
}

func TestWorkloadGRPCConnectRoutePresentsRunnerSVIDAndCarriesNativeMetadata(t *testing.T) {
	ca := peertlstesting.NewCA(t)
	uri, err := workloadid.ID{Namespace: "test", Name: "environment-uid", CredentialID: "credential-id"}.URI()
	if err != nil {
		t.Fatal(err)
	}
	serviceURI := peertls.EgressProxyURI
	serverCredential := ca.IssueWithUsage(t, serviceURI, x509.ExtKeyUsageServerAuth)
	serverTLS, err := serverCredential.WorkloadServerTLSConfig(serviceURI)
	if err != nil {
		t.Fatal(err)
	}
	serverTLS.NextProtos = []string{"h2"}
	clientCredential := ca.Issue(t, uri)
	probe := &workloadRouteHealth{expectedURI: uri}
	server := grpc.NewServer(grpc.Creds(credentials.NewTLS(serverTLS)))
	healthpb.RegisterHealthServer(server, probe)
	destination := grpcserver.Serve(t, server)
	central, observed := workloadCentral(t, ca, uri, destination)
	target := "session-dispatcher.test.invalid:8080"
	proxyAddress := workloadSidecarFor(t, central, clientCredential, target, workloadRouteSettings(destination, serviceURI, false))
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	connection, err := grpc.DialContext(ctx, "passthrough:///"+target,
		grpc.WithTransportCredentials(insecure.NewCredentials()),
		grpc.WithContextDialer(func(ctx context.Context, _ string) (net.Conn, error) {
			connection, err := (&net.Dialer{}).DialContext(ctx, "tcp", proxyAddress)
			if err != nil {
				return nil, err
			}
			return httpconnect.Open(ctx, connection, target, nil, httpconnect.Limits{
				HandshakeTimeout: 10 * time.Second, MaxRefusalBodyBytes: 64 * 1024,
			})
		}), grpc.WithAuthority(target), grpc.WithBlock(), grpc.WithNoProxy())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = connection.Close() })
	callCtx := metadata.AppendToOutgoingContext(ctx, "authorization", "Bearer inert-placeholder")
	if _, err := healthpb.NewHealthClient(connection).Check(callCtx, &healthpb.HealthCheckRequest{}); err != nil {
		t.Fatal(err)
	}
	if !probe.checked.Load() {
		t.Fatal("workload destination did not receive the health check")
	}
	hop := channeltest.ReceiveWithin(t, 3*time.Second, observed, "central workload CONNECT")
	if hop.Method != http.MethodConnect || hop.Host != destination || hop.Header.Get("Proxy-Authorization") != "" || hop.Header.Get(untrustedWorkloadTokenHeader) != "" {
		t.Fatalf("central CONNECT = %+v", hop)
	}
}

func TestWorkloadConnectRefusalForwardsCentralDiagnostics(t *testing.T) {
	for _, header := range []string{
		`{"source":"egress","reason":"unavailable","stage":"destination-connect","cause":"connection-refused"}`,
		`{"source":"egress","reason":"future-reason","future_field":"preserved"}`,
	} {
		headers := http.Header{}
		headers.Set(diagnostics.Header, header)
		err := centralConnectFailure(&httpconnect.RefusedError{Response: &http.Response{Status: "502 Bad Gateway", Header: headers, Body: io.NopCloser(strings.NewReader("central proxy explanation\n"))}})
		response := httptest.NewRecorder()
		refuseWorkloadRoute(response, err)
		if got := response.Header().Values(diagnostics.Header); len(got) != 1 || got[0] != header {
			t.Errorf("diagnostic forwarded as %q, want %q", got, header)
		}
		if got := response.Body.String(); got != "central proxy explanation\n" {
			t.Errorf("body = %q", got)
		}

	}
}

func workloadRouteSettings(upstream, serverURI string, serverOnly bool) *sidecarconfig.WorkloadRoute {
	route := &sidecarconfig.WorkloadRoute{Upstream: proto.String(upstream), ServerUri: proto.String(serverURI)}
	if serverOnly {
		route.ServerOnly = proto.Bool(true)
	}
	return route
}

// Native Codex dials its Responses WebSocket through HTTP_PROXY with CONNECT, even for ws://, and
// a net/http client sends the same upgrade in absolute form. LLM ingress offers h2 and http/1.1.
func TestWorkloadRouteRelaysWebSocketUpgrade(t *testing.T) {
	ca := peertlstesting.NewCA(t)
	uri, err := workloadid.ID{Namespace: "test", Name: "environment-uid", CredentialID: "credential-id"}.URI()
	if err != nil {
		t.Fatal(err)
	}
	credential := ca.Issue(t, uri)
	destination := workloadDestination(t, ca, peertls.EgressProxyURI, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		identity, err := peertls.PeerIdentityFromTLSState(*r.TLS, x509.ExtKeyUsageClientAuth)
		if err != nil || identity != uri {
			http.Error(w, "bad peer", http.StatusForbidden)
			return
		}
		socket, err := websocket.Accept(w, r, nil)
		if err != nil {
			return
		}
		defer socket.CloseNow()
		for {
			kind, message, err := socket.Read(r.Context())
			if err != nil {
				return
			}
			if err := socket.Write(r.Context(), kind, append([]byte("echo: "), message...)); err != nil {
				return
			}
		}
	}))
	central, _ := workloadCentral(t, ca, uri, strings.TrimPrefix(destination.URL, "https://"))
	target := "llm-ingress.test.invalid:8080"
	proxyAddress := workloadSidecarFor(t, central, credential, target, workloadRouteSettings(strings.TrimPrefix(destination.URL, "https://"), peertls.EgressProxyURI, false))
	proxyURL, err := url.Parse("http://" + proxyAddress)
	if err != nil {
		t.Fatal(err)
	}
	for name, transport := range map[string]*http.Transport{
		"connect": {DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			connection, err := (&net.Dialer{}).DialContext(ctx, "tcp", proxyAddress)
			if err != nil {
				return nil, err
			}
			return httpconnect.Open(ctx, connection, target, nil, httpconnect.Limits{
				HandshakeTimeout: 5 * time.Second, MaxRefusalBodyBytes: 64 * 1024,
			})
		}},
		"absolute form": {Proxy: http.ProxyURL(proxyURL)},
	} {
		t.Run(name, func(t *testing.T) {
			defer transport.CloseIdleConnections()
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			socket, _, err := websocket.Dial(ctx, "ws://"+target+"/v1/responses", &websocket.DialOptions{HTTPClient: &http.Client{Transport: transport}})
			if err != nil {
				t.Fatal(err)
			}
			defer socket.CloseNow()
			if err := socket.Write(ctx, websocket.MessageText, []byte("ping")); err != nil {
				t.Fatal(err)
			}
			if _, message, err := socket.Read(ctx); err != nil || string(message) != "echo: ping" {
				t.Fatalf("echo=%q err=%v", message, err)
			}
		})
	}
}
