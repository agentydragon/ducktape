package server

import (
	"bufio"
	"bytes"
	"compress/gzip"
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"maps"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/identity/auth"
	workloadauthtesting "github.com/agentydragon/ducktape/agentplane/identity/auth/testing"
	"github.com/agentydragon/ducktape/agentplane/identity/credentials/resolver"
	"github.com/agentydragon/ducktape/agentplane/llm_ingress/api/modelconfigpb"
	"github.com/agentydragon/ducktape/agentplane/llm_ingress/llmingressconfig"
	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	transporttesting "github.com/agentydragon/ducktape/agentplane/net/peertls/testing"
	"github.com/agentydragon/ducktape/agentplane/policy/api/policypb"
	"github.com/agentydragon/ducktape/agentplane/policy/client/identitycache"
	"github.com/agentydragon/ducktape/agentplane/policy/testing/policyservice"
	"github.com/agentydragon/ducktape/agentplane/testing/channeltest"
	"github.com/agentydragon/ducktape/agentplane/testing/grpcserver"
	"github.com/agentydragon/ducktape/agentplane/testing/httptransport"
	"github.com/agentydragon/ducktape/agentplane/testing/kubeapiserver"
	"github.com/agentydragon/ducktape/agentplane/testing/listenertest"

	"github.com/bazelbuild/rules_go/go/runfiles"
	"github.com/google/uuid"
	"go.opentelemetry.io/otel/baggage"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials"
	healthpb "google.golang.org/grpc/health/grpc_health_v1"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/durationpb"
	"google.golang.org/protobuf/types/known/emptypb"
	corev1 "k8s.io/api/core/v1"
)

var ingressServerRlocation string

const (
	testAudience   = "test-llm-ingress"
	testNamespace  = "test-environments"
	testBackendKey = "sk-server-held-test-key"
)

var api *kubeapiserver.Server

func TestMain(m *testing.M) {
	os.Exit(policyservice.RunTests(func() int {
		return kubeapiserver.Run(m, func(server *kubeapiserver.Server) error {
			api = server
			return nil
		})
	}))
}

var toolStream = []byte(
	"event: response.output_item.added\n" +
		"data: {\"type\":\"response.output_item.added\",\"item\":{\"type\":\"function_call\",\"name\":\"shell\",\"call_id\":\"call_1\"}}\n\n" +
		"event: response.function_call_arguments.delta\n" +
		"data: {\"type\":\"response.function_call_arguments.delta\",\"delta\":\"{\\\"command\\\":\\\"pwd\\\"}\"}\n\n" +
		"event: response.completed\n" +
		"data: {\"type\":\"response.completed\",\"response\":{\"status\":\"completed\"}}\n\n",
)
var anthropicError = []byte(`{"type":"error","error":{"type":"overloaded_error","message":"backend busy"}}`)

// workload is a new Pod running as the ServiceAccount name in testNamespace and a token for
// audiences bound to it.
func workload(t *testing.T, name string, audiences ...string) (*corev1.Pod, string) {
	t.Helper()
	pod, err := api.Pod(t.Context(), auth.Account{Namespace: testNamespace, Name: name})
	if err != nil {
		t.Fatal(err)
	}
	token, err := api.PodToken(t.Context(), pod, audiences...)
	if err != nil {
		t.Fatal(err)
	}
	return pod, token
}

// workloadToken is a token for testAudience bound to a new Pod running as the ServiceAccount name in testNamespace.
func workloadToken(t *testing.T, name string) string {
	t.Helper()
	_, token := workload(t, name, testAudience)
	return token
}

type ingressTestServer struct {
	*httptest.Server
	ca *transporttesting.CA
}

func identityWorkload(t *testing.T) workloadauthtesting.Workload {
	t.Helper()
	return workloadauthtesting.NewWorkload(t, api, policyservice.ForTest(t, testPolicyNamespace, peertls.SessionsURI), testNamespace, "llm-"+uuid.NewString())
}

func newIngressTestServer(t *testing.T, backendURL string) *ingressTestServer {
	t.Helper()
	return newConfiguredIngressTestServer(t, testConfig(backendURL))
}

func newConfiguredIngressTestServer(t *testing.T, c config) *ingressTestServer {
	t.Helper()
	return serveIngressTestHandler(t, newConfiguredIngressTestHandler(t, c))
}

func serveIngressTestHandler(t *testing.T, handler *ingressHandler) *ingressTestServer {
	t.Helper()
	ca := transporttesting.NewCA(t)
	files := ca.Issue(t, peertls.LLMIngressURI)
	serverTLS, err := files.WorkloadServerTLSConfigWithServices(peertls.LLMIngressURI, true)
	if err != nil {
		t.Fatal(err)
	}
	pair, err := tls.LoadX509KeyPair(files.CertFile, files.KeyFile)
	if err != nil {
		t.Fatal(err)
	}
	serverTLS.Certificates = []tls.Certificate{pair}
	server := httptest.NewUnstartedServer(handler)
	server.TLS = serverTLS
	server.StartTLS()
	t.Cleanup(server.Close)
	return &ingressTestServer{Server: server, ca: ca}
}

func (s *ingressTestServer) client(t *testing.T, uri string) *http.Client {
	t.Helper()
	var clientTLS *tls.Config
	var err error
	if uri == "" {
		clientTLS, err = (peertls.ClientTLS{CAFile: s.ca.RootFile, ServerURI: peertls.LLMIngressURI}).TLSConfig()
	} else {
		clientTLS, err = s.ca.Issue(t, uri).ClientTLSConfig(peertls.LLMIngressURI)
	}
	if err != nil {
		t.Fatal(err)
	}
	transport := &http.Transport{TLSClientConfig: clientTLS}
	t.Cleanup(transport.CloseIdleConnections)
	return &http.Client{Transport: transport, Timeout: 5 * time.Second}
}

// newIngressFixture serves an ingress in front of a new fake LiteLLM, with a client authenticated as a new
// Identity workload.
func newIngressFixture(t *testing.T) (*fakeLiteLLM, *ingressTestServer, *http.Client) {
	t.Helper()
	caller := identityWorkload(t)
	backend := newFakeLiteLLM(t)
	ingress := newIngressTestServer(t, backend.URL)
	return backend, ingress, ingress.client(t, caller.URI)
}

// identityViewOf is an Identity view of the PolicyService of t over policyNamespace.
func identityViewOf(t *testing.T, policyNamespace string) *identitycache.Cache {
	t.Helper()
	return policyservice.ForTest(t, policyNamespace, peertls.SessionsURI).View()
}

// testConfig serves backendURL with the default attribution.
func testConfig(backendURL string) config {
	return config{
		settings: &llmingressconfig.Settings{
			LitellmUrl:  proto.String(backendURL),
			Attribution: defaultAttribution(),
			Forwarding:  testForwarding(),
			RouteGrants: &llmingressconfig.RouteGrants{
				PolicyNamespace: proto.String(testPolicyNamespace),
				Mode:            llmingressconfig.RouteGrantMode_ROUTE_GRANT_MODE_OBSERVE.Enum(),
				MaxBodyBytes:    proto.Int32(1 << 20),
			},
		},
		liteLLMKey: testBackendKey,
	}
}

func newConfiguredIngressTestHandler(t *testing.T, c config) *ingressHandler {
	t.Helper()
	callers := policyservice.ForTest(t, testPolicyNamespace, peertls.SessionsURI).SVIDResolver(t, []string{testNamespace}, identityViewOf(t, testPolicyNamespace))
	handler, err := newIngressHandler(c, callers, nil, routeGrantView{}, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(handler.transport.CloseIdleConnections)
	return handler
}

type capturedRequest struct {
	method  string
	path    string
	headers http.Header
	body    []byte
}

type fakeLiteLLM struct {
	*httptest.Server
	mu              sync.Mutex
	requests        []capturedRequest
	streamCancelled chan struct{}
}

func newFakeLiteLLM(t *testing.T) *fakeLiteLLM {
	t.Helper()
	fake := &fakeLiteLLM{streamCancelled: make(chan struct{}, 1)}
	fake.Server = httptest.NewServer(http.HandlerFunc(fake.handle))
	t.Cleanup(fake.Close)
	return fake
}

func (f *fakeLiteLLM) handle(writer http.ResponseWriter, request *http.Request) {
	body, err := io.ReadAll(request.Body)
	if err != nil {
		http.Error(writer, "could not read request", http.StatusBadRequest)
		return
	}
	f.mu.Lock()
	f.requests = append(f.requests, capturedRequest{
		method: request.Method, path: request.URL.RequestURI(), headers: request.Header.Clone(), body: body,
	})
	f.mu.Unlock()

	switch request.URL.Path {
	case "/compressed":
		var compressed bytes.Buffer
		zipper := gzip.NewWriter(&compressed)
		if _, err := zipper.Write(toolStream); err != nil {
			http.Error(writer, "compress failed", http.StatusInternalServerError)
			return
		}
		if err := zipper.Close(); err != nil {
			http.Error(writer, "compress failed", http.StatusInternalServerError)
			return
		}
		writer.Header().Set("Content-Type", "text/event-stream")
		writer.Header().Set("Content-Encoding", "gzip")
		writer.Header().Add("Set-Cookie", "first=1")
		writer.Header().Add("Set-Cookie", "second=2")
		writer.Header().Set("Connection", "x-drop")
		writer.Header().Set("x-drop", "hop-only")
		writer.Header().Set("Authorization", "Bearer "+testBackendKey)
		_, _ = writer.Write(compressed.Bytes())
	case "/gated-stream":
		writer.Header().Set("Content-Type", "text/event-stream")
		writer.WriteHeader(http.StatusOK)
		_, _ = io.WriteString(writer, "first\n")
		writer.(http.Flusher).Flush()
		<-request.Context().Done()
		f.streamCancelled <- struct{}{}
	case "/truncated":
		writer.Header().Set("Content-Length", "100")
		writer.WriteHeader(http.StatusOK)
		_, _ = io.WriteString(writer, "partial")
		writer.(http.Flusher).Flush()
	case "/v1/messages":
		writer.Header().Set("Content-Type", "application/json")
		writer.Header().Set("x-backend-shape", "messages")
		writer.WriteHeader(529)
		_, _ = writer.Write(anthropicError)
	default:
		writer.Header().Set("Content-Type", "text/event-stream")
		writer.Header().Set("x-backend-shape", "responses")
		writer.WriteHeader(http.StatusOK)
		for _, chunk := range [][]byte{toolStream[:97], toolStream[97:241], toolStream[241:]} {
			_, _ = writer.Write(chunk)
			writer.(http.Flusher).Flush()
		}
	}
}

func (f *fakeLiteLLM) snapshotRequests() []capturedRequest {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]capturedRequest(nil), f.requests...)
}

// openResponse leaves the body to tests that need to control when it is read or closed.
func openResponse(t *testing.T, client *http.Client, method, url, body string, headers http.Header) *http.Response {
	t.Helper()
	var reader io.Reader
	if body != "" {
		reader = strings.NewReader(body)
	}
	req, err := http.NewRequestWithContext(t.Context(), method, url, reader)
	if err != nil {
		t.Fatal(err)
	}
	req.Header = headers.Clone()
	response, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	return response
}

func request(t *testing.T, client *http.Client, method, url, body string, headers http.Header) (*http.Response, []byte) {
	t.Helper()
	response := openResponse(t, client, method, url, body, headers)
	result, err := io.ReadAll(response.Body)
	_ = response.Body.Close()
	if err != nil {
		t.Fatal(err)
	}
	return response, result
}

func bearer(token string) http.Header {
	return http.Header{"Authorization": {"Bearer " + token}}
}

func TestTwoWorkloadsShareBackendKeyAndKeepVerifiedMetadataDistinct(t *testing.T) {
	caller := identityWorkload(t)
	other := identityWorkload(t)
	backend := newFakeLiteLLM(t)
	ingress := newIngressTestServer(t, backend.URL)
	client := ingress.client(t, caller.URI)

	body := `{"model":"chatgpt-sub/oai-responses/gpt-5.6-luna","stream":true,"metadata":{"environment_name":"forged"}}`
	firstHeaders := http.Header{}
	firstHeaders.Set("Content-Type", "application/json")
	firstHeaders.Set("x-litellm-spend-logs-metadata", `{"agentplane.environment_name":"forged"}`)
	firstHeaders.Set("x-litellm-customer-id", "forged")
	firstHeaders.Set("x-api-key", "forged")
	firstHeaders.Set("x-litellm-api-key", "forged")
	for _, name := range []string{"x-agentplane-pod-uid", "x-environment-name", "x-sandbox-name", "x-pod-uid", "x-agent-id", "x-thread-id"} {
		firstHeaders.Set(name, "forged")
	}
	first, firstBody := request(t, client, http.MethodPost, ingress.URL+"/v1/responses?trace=kept", body, firstHeaders)
	second, secondBody := request(t, ingress.client(t, other.URI), http.MethodPost, ingress.URL+"/v1/responses?trace=kept", body, http.Header{})
	if first.StatusCode != http.StatusOK || second.StatusCode != http.StatusOK {
		t.Fatalf("responses: first=%d %s, second=%d %s", first.StatusCode, firstBody, second.StatusCode, secondBody)
	}
	if !bytes.Equal(firstBody, toolStream) || !bytes.Equal(secondBody, toolStream) {
		t.Fatal("provider-native stream bytes changed")
	}
	if first.Header.Get("Content-Type") != "text/event-stream" || first.Header.Get("x-backend-shape") != "responses" {
		t.Fatalf("response headers were not passed through: %v", first.Header)
	}

	requests := backend.snapshotRequests()
	if len(requests) != 2 {
		t.Fatalf("backend saw %d requests, want 2", len(requests))
	}
	for _, got := range requests {
		if got.method != http.MethodPost || got.path != "/v1/responses?trace=kept" {
			t.Fatalf("backend request target = %s %s", got.method, got.path)
		}
		if !bytes.Equal(got.body, []byte(body)) {
			t.Fatal("provider-native request body changed")
		}
		if got.headers.Get("Authorization") != "Bearer "+testBackendKey {
			t.Fatalf("backend authorization = %q", got.headers.Get("Authorization"))
		}
		for _, name := range []string{
			"x-litellm-customer-id", "x-api-key", "x-litellm-api-key", "x-agentplane-pod-uid",
			"x-environment-name", "x-sandbox-name", "x-pod-uid", "x-agent-id", "x-thread-id",
		} {
			if got.headers.Get(name) != "" {
				t.Errorf("forged header %q reached backend", name)
			}
		}
	}
	var firstMetadata, secondMetadata map[string]string
	if err := json.Unmarshal([]byte(requests[0].headers.Get("x-litellm-spend-logs-metadata")), &firstMetadata); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal([]byte(requests[1].headers.Get("x-litellm-spend-logs-metadata")), &secondMetadata); err != nil {
		t.Fatal(err)
	}
	wantFirst := map[string]string{
		"agentplane.identity":        caller.Subject.Identity.Name,
		"agentplane.identity_uid":    caller.Subject.Identity.UID,
		"agentplane.environment_uid": string(caller.Environment.UID),
		"agentplane.pod_name":        caller.Subject.PodName,
		"agentplane.pod_uid":         caller.Subject.PodUID,
	}
	if !maps.Equal(firstMetadata, wantFirst) || secondMetadata["agentplane.pod_name"] != other.Subject.PodName ||
		secondMetadata["agentplane.pod_uid"] != other.Subject.PodUID ||
		secondMetadata["agentplane.environment_uid"] != string(other.Environment.UID) {
		t.Fatalf("verified metadata: first=%v second=%v", firstMetadata, secondMetadata)
	}
	for _, transcript := range [][]byte{firstBody, secondBody} {
		if bytes.Contains(transcript, []byte(testBackendKey)) {
			t.Fatal("a credential appeared in a caller response")
		}
	}
}

func TestAnthropicStatusErrorBodyAndRequestShapePassUnchanged(t *testing.T) {
	backend, ingress, client := newIngressFixture(t)

	body := `{"model":"anthropic-api/ant-messages/claude-haiku-4-5-20251001","max_tokens":32,"messages":[]}`
	response, gotBody := request(t, client, http.MethodPost, ingress.URL+"/v1/messages", body, http.Header{})
	if response.StatusCode != 529 || !bytes.Equal(gotBody, anthropicError) ||
		response.Header.Get("Content-Type") != "application/json" || response.Header.Get("x-backend-shape") != "messages" {
		t.Fatalf("response: status=%d headers=%v body=%s", response.StatusCode, response.Header, gotBody)
	}
	got := backend.snapshotRequests()
	if len(got) != 1 || !bytes.Equal(got[0].body, []byte(body)) || got[0].headers.Get("Authorization") != "Bearer "+testBackendKey {
		t.Fatalf("backend request was not passed through: %+v", got)
	}
}

func TestMissingCertificateAndAllBearersFailBeforeBackend(t *testing.T) {
	_, validBearer := workload(t, "llm-bearer-"+uuid.NewString(), testAudience)
	caller := identityWorkload(t)
	backend := newFakeLiteLLM(t)
	ingress := newIngressTestServer(t, backend.URL)
	for _, uri := range []string{"", caller.URI} {
		client := ingress.client(t, uri)
		for _, headers := range []http.Header{
			{},
			{"Authorization": {"not-a-bearer"}},
			bearer("test-unknown-token"), bearer(validBearer),
			{"Authorization": {"Bearer " + validBearer, "Bearer second"}},
		} {
			if uri != "" && len(headers) == 0 {
				continue
			}
			response, body := request(t, client, http.MethodPost, ingress.URL+"/v1/messages", "{}", headers)
			if response.StatusCode != http.StatusUnauthorized || !strings.Contains(string(body), `"detail":"invalid workload credentials"`) {
				t.Errorf("refusal: uri=%q status=%d body=%s", uri, response.StatusCode, body)
			}
		}
	}
	if got := backend.snapshotRequests(); len(got) != 0 {
		t.Fatalf("unauthenticated requests reached backend: %d", len(got))
	}
}

func TestStreamIsIncrementalAndClientDisconnectCancelsBackend(t *testing.T) {
	backend, ingress, client := newIngressFixture(t)

	response := openResponse(t, client, http.MethodPost, ingress.URL+"/gated-stream", "", http.Header{})
	if response.StatusCode != http.StatusOK {
		_ = response.Body.Close()
		t.Fatalf("status=%d", response.StatusCode)
	}
	first, err := bufio.NewReader(response.Body).ReadString('\n')
	_ = response.Body.Close()
	if err != nil || first != "first\n" {
		t.Fatalf("first streamed chunk = %q, err=%v", first, err)
	}
	channeltest.ReceiveWithin(t, 5*time.Second, backend.streamCancelled, "backend request cancellation after client disconnect")
}

func TestCompressedBytesDuplicateHeadersAndHopHeaderRemoval(t *testing.T) {
	backend, ingress, client := newIngressFixture(t)

	headers := http.Header{}
	headers.Set("Accept-Encoding", "gzip")
	headers.Set("Connection", "x-drop")
	headers.Set("x-drop", "hop-only")
	response, raw := request(t, client, http.MethodPost, ingress.URL+"/compressed", "", headers)
	zipper, err := gzip.NewReader(bytes.NewReader(raw))
	if err != nil {
		t.Fatal(err)
	}
	decompressed, err := io.ReadAll(zipper)
	_ = zipper.Close()
	if err != nil {
		t.Fatal(err)
	}
	if response.StatusCode != http.StatusOK || !bytes.Equal(decompressed, toolStream) ||
		response.Header.Get("Content-Encoding") != "gzip" {
		t.Fatalf("status=%d content-encoding=%q decompressed=%q", response.StatusCode, response.Header.Get("Content-Encoding"), decompressed)
	}
	if got := response.Header.Values("Set-Cookie"); len(got) != 2 || got[0] != "first=1" || got[1] != "second=2" {
		t.Fatalf("duplicate Set-Cookie headers = %v", got)
	}
	if response.Header.Get("Authorization") != "" || response.Header.Get("x-drop") != "" {
		t.Fatalf("sensitive or hop header reached caller: %v", response.Header)
	}
	got := backend.snapshotRequests()
	if len(got) != 1 || got[0].headers.Get("x-drop") != "" {
		t.Fatalf("hop header reached backend: %+v", got)
	}
}

// directCaller is the attribution of a subject admitted directly.
func directCaller(subject auth.Subject) verifiedCaller {
	return verifiedCaller{claims: subjectClaims(subject), logAttrs: callerLogAttrs(subject)}
}

// forwardedHeaders applies what Rewrite applies to the outgoing request headers.
func forwardedHeaders(headers http.Header, subject auth.Subject, attribution *llmingressconfig.Attribution) (http.Header, error) {
	verified, err := verifiedRequestHeaders(subjectClaims(subject), testBackendKey, attribution, nil)
	if err != nil {
		return nil, err
	}
	forwarded := headers.Clone()
	dropUntrustedRequestHeaders(forwarded, attribution)
	maps.Copy(forwarded, verified)
	return forwarded, nil
}

func TestCredentialAndIdentityHeadersAreReplacedByVerifiedOnes(t *testing.T) {
	headers := http.Header{
		"Authorization":                 {"Bearer workload-token"},
		"X-Api-Key":                     {"forged"},
		"X-Litellm-Api-Key":             {"forged"},
		"X-Litellm-Spend-Logs-Metadata": {`{"forged":true}`},
		"X-Agentplane-Pod-Uid":          {"forged"},
		"Baggage":                       {"litellm.metadata.spend_logs_metadata.agentplane.namespace=forged,ordinary=untrusted"},
		"Content-Length":                {"8"},
		"X-Ordinary":                    {"kept"},
	}
	principal := auth.Principal{
		Account: auth.Account{Namespace: testNamespace, Name: "environment-a"},
		PodName: "environment-a", PodUID: "pod-a-uid",
	}
	attribution := defaultAttribution()
	attribution.Baggage = []*llmingressconfig.Field{
		claimField("litellm.metadata.spend_logs_metadata.agentplane.namespace", llmingressconfig.VerifiedClaim_VERIFIED_CLAIM_NAMESPACE),
		claimField("litellm.metadata.spend_logs_metadata.agentplane.service_account", llmingressconfig.VerifiedClaim_VERIFIED_CLAIM_SERVICE_ACCOUNT),
		claimField("litellm.metadata.spend_logs_metadata.agentplane.pod_name", llmingressconfig.VerifiedClaim_VERIFIED_CLAIM_POD_NAME),
		claimField("litellm.metadata.spend_logs_metadata.agentplane.pod_uid", llmingressconfig.VerifiedClaim_VERIFIED_CLAIM_POD_UID),
	}
	forwarded, err := forwardedHeaders(headers, principal, attribution)
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{
		"X-Api-Key", "X-Litellm-Api-Key",
		"X-Agentplane-Pod-Uid", "Content-Length",
	} {
		if forwarded.Get(name) != "" {
			t.Errorf("request header %q was retained: %v", name, forwarded)
		}
	}
	if forwarded.Get("Authorization") != "Bearer "+testBackendKey || forwarded.Get("X-Ordinary") != "kept" {
		t.Fatalf("request headers were not rebuilt safely: %v", forwarded)
	}
	if got := forwarded.Get("Baggage"); strings.Contains(got, "forged") || strings.Contains(got, "ordinary") ||
		!strings.Contains(got, "litellm.metadata.spend_logs_metadata.agentplane.namespace="+testNamespace) {
		t.Fatalf("baggage was not rebuilt from verified identity: %q", got)
	}
	parsedBaggage, err := baggage.Parse(forwarded.Get("Baggage"))
	if err != nil || len(parsedBaggage.Members()) != 4 ||
		parsedBaggage.Member("litellm.metadata.spend_logs_metadata.agentplane.pod_uid").Value() != principal.PodUID {
		t.Fatalf("forwarded baggage cannot be extracted as four verified claims: %v, err=%v", parsedBaggage, err)
	}
	for _, test := range []struct {
		name              string
		attribution       *llmingressconfig.Attribution
		wantSpendMetadata bool
		wantBaggage       bool
	}{
		{name: "spend only", attribution: defaultAttribution(), wantSpendMetadata: true},
		{name: "baggage only", attribution: &llmingressconfig.Attribution{Baggage: attribution.Baggage}, wantBaggage: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			only, err := forwardedHeaders(headers, principal, test.attribution)
			if err != nil {
				t.Fatal(err)
			}
			if (only.Get("X-Litellm-Spend-Logs-Metadata") != "") != test.wantSpendMetadata ||
				(only.Get("Baggage") != "") != test.wantBaggage {
				t.Fatalf("unexpected attribution headers: %v", only)
			}
		})
	}
	custom := &llmingressconfig.Attribution{
		JsonHeaders: []*llmingressconfig.JsonHeader{{Name: proto.String("X-Custom-Verified"), Fields: []*llmingressconfig.Field{claimField("Pod.Name", llmingressconfig.VerifiedClaim_VERIFIED_CLAIM_POD_NAME)}}},
		Baggage:     []*llmingressconfig.Field{claimField("custom.PodUid", llmingressconfig.VerifiedClaim_VERIFIED_CLAIM_POD_UID)},
	}
	headers.Set("X-Custom-Verified", `{"Pod.Name":"forged"}`)
	customForwarded, err := forwardedHeaders(headers, principal, custom)
	if err != nil {
		t.Fatal(err)
	}
	if customForwarded.Get("X-Litellm-Spend-Logs-Metadata") != "" || customForwarded.Get("X-Custom-Verified") != `{"Pod.Name":"environment-a"}` ||
		customForwarded.Get("Baggage") != "custom.PodUid=pod-a-uid" {
		t.Fatalf("custom attribution did not preserve key spelling and verified sources: %v", customForwarded)
	}
	var metadata map[string]string
	if err := json.Unmarshal([]byte(forwarded.Get("X-Litellm-Spend-Logs-Metadata")), &metadata); err != nil ||
		metadata["agentplane.pod_uid"] != "pod-a-uid" {
		t.Fatalf("trusted metadata was not stamped: %v, err=%v", metadata, err)
	}
}

func TestIdentityCallerIsAttributedByIdentityWithoutAccountClaims(t *testing.T) {
	subject := auth.IdentityPrincipal{
		Identity: auth.Identity{Name: "agent-a", UID: "identity-a-uid"},
		Workload: auth.Workload{Environment: auth.Environment{UID: "env-a-uid"}},
	}
	attribution := defaultAttribution()
	attribution.Baggage = []*llmingressconfig.Field{
		claimField("agentplane.namespace", llmingressconfig.VerifiedClaim_VERIFIED_CLAIM_NAMESPACE),
		claimField("agentplane.identity", llmingressconfig.VerifiedClaim_VERIFIED_CLAIM_IDENTITY),
		claimField("agentplane.environment_uid", llmingressconfig.VerifiedClaim_VERIFIED_CLAIM_ENVIRONMENT_UID),
	}
	forwarded, err := forwardedHeaders(http.Header{}, subject, attribution)
	if err != nil {
		t.Fatal(err)
	}
	var metadata map[string]string
	if err := json.Unmarshal([]byte(forwarded.Get("X-Litellm-Spend-Logs-Metadata")), &metadata); err != nil {
		t.Fatal(err)
	}
	want := map[string]string{
		"agentplane.identity":        "agent-a",
		"agentplane.identity_uid":    "identity-a-uid",
		"agentplane.environment_uid": "env-a-uid",
	}
	if !maps.Equal(metadata, want) {
		t.Fatalf("Identity caller metadata = %v, want %v without namespace or service_account", metadata, want)
	}
	// Baggage members serialize in no fixed order.
	parsed, err := baggage.Parse(forwarded.Get("Baggage"))
	if err != nil {
		t.Fatal(err)
	}
	members := map[string]string{}
	for _, member := range parsed.Members() {
		members[member.Key()] = member.Value()
	}
	if !maps.Equal(members, map[string]string{"agentplane.identity": "agent-a", "agentplane.environment_uid": "env-a-uid"}) {
		t.Fatalf("Identity caller baggage = %v, want its identity and Environment alone", members)
	}
}

func TestTruncatedBackendResponseDoesNotLookLikeSuccessfulEndOfStream(t *testing.T) {
	_, ingress, client := newIngressFixture(t)

	response := openResponse(t, client, http.MethodPost, ingress.URL+"/truncated", "", http.Header{})
	body, readErr := io.ReadAll(response.Body)
	_ = response.Body.Close()
	if readErr == nil {
		t.Fatalf("truncated backend body looked complete: status=%d body=%q", response.StatusCode, body)
	}
}

func TestRevokedAndDisallowedNamespaceCertificatesAreRefused(t *testing.T) {
	caller := identityWorkload(t)
	foreign := workloadauthtesting.NewWorkload(t, api, policyservice.ForTest(t, testPolicyNamespace, peertls.SessionsURI), "test-elsewhere", "llm-"+uuid.NewString())
	backend := newFakeLiteLLM(t)
	ingress := newIngressTestServer(t, backend.URL)
	client := ingress.client(t, caller.URI)
	response, body := request(t, client, http.MethodPost, ingress.URL+"/v1/messages", "", http.Header{})
	if response.StatusCode != 529 || !bytes.Equal(body, anthropicError) {
		t.Fatalf("first valid request: status=%d body=%s", response.StatusCode, body)
	}
	caller.Revoke(t)
	for _, denied := range []*http.Client{client, ingress.client(t, foreign.URI)} {
		response, body := request(t, denied, http.MethodPost, ingress.URL+"/v1/messages", "", http.Header{})
		if response.StatusCode != http.StatusUnauthorized {
			t.Errorf("refusal status=%d body=%s", response.StatusCode, body)
		}
	}
	if got := len(backend.snapshotRequests()); got != 1 {
		t.Fatalf("backend saw %d requests, want only first valid request", got)
	}
}

// forwardingWarning exercises the HTTP response and the single diagnostic
// emitted for a failed request when body logging is off.
func forwardingWarning(t *testing.T, configure func(*ingressHandler)) map[string]any {
	t.Helper()
	caller := identityWorkload(t)
	handler := newConfiguredIngressTestHandler(t, testConfig("http://upstream.invalid"))
	var logs bytes.Buffer
	handler.logger = slog.New(slog.NewJSONHandler(&logs, nil))
	configure(handler)
	server := serveIngressTestHandler(t, handler)
	response, body := request(t, server.client(t, caller.URI), http.MethodPost,
		server.URL+"/v1/responses?request_token=query-secret", "prompt-secret", http.Header{})
	if response.StatusCode != http.StatusBadGateway || !bytes.Contains(body, []byte("LiteLLM backend unavailable")) {
		t.Fatalf("status=%d body=%s", response.StatusCode, body)
	}
	var record map[string]any
	if err := json.Unmarshal(logs.Bytes(), &record); err != nil {
		t.Fatalf("expected one JSON warning, got %s (%v)", logs.String(), err)
	}
	requestID, _ := record["id"].(string)
	if record["level"] != "WARN" || requestID == "" || record["method"] != http.MethodPost || record["path"] != "/v1/responses" ||
		record["subject_kind"] != "identity" || record["subject_name"] != caller.Identity.Name ||
		record["pod"] != caller.Subject.PodName || record["pod_uid"] != caller.Subject.PodUID {
		t.Fatalf("warning omitted request context: %v", record)
	}
	if _, ok := record["namespace"]; ok {
		t.Fatalf("Identity caller logged an account namespace: %v", record)
	}
	for _, secret := range []string{
		"backend-user", "backend-password", "api_key", "query-secret", "request_token",
		"prompt-secret", testBackendKey,
	} {
		if strings.Contains(logs.String(), secret) || bytes.Contains(body, []byte(secret)) {
			t.Errorf("forwarding failure leaked %q in warning or response", secret)
		}
	}
	return record
}

func TestProxyTransportFailureWarnsWithSafeDiagnosticsWhenBodyLoggingIsDisabled(t *testing.T) {
	innerError := errors.New("dial tcp: lookup upstream.invalid: no such host")
	record := forwardingWarning(t, func(handler *ingressHandler) {
		handler.roundTripper = httptransport.RoundTripperFunc(func(*http.Request) (*http.Response, error) {
			return nil, &url.Error{
				Op:  "Post",
				URL: "http://backend-user:backend-password@upstream.invalid/v1/responses?api_key=query-secret",
				Err: innerError,
			}
		})
	})
	if record["msg"] != "llm backend forwarding failed" || record["error"] != innerError.Error() {
		t.Fatalf("expected the inner transport error in the warning, got %v", record)
	}
}

func TestForwardSlotTimeoutWarnsAndPreservesBadGatewayWhenBodyLoggingIsDisabled(t *testing.T) {
	const timeout = time.Millisecond
	record := forwardingWarning(t, func(handler *ingressHandler) {
		handler.poolWaitTimeout = timeout
		handler.pool = make(chan struct{}, 1)
		handler.pool <- struct{}{}
	})
	if record["msg"] != "llm forwarding slot acquisition timed out" || record["timeout"] != timeout.String() {
		t.Fatalf("expected the slot timeout in the warning, got %v", record)
	}
}

// The Transport finishes reading the request body after it has written it, concurrently with the
// response. On HTTP/1, writing response headers to the caller closes the unread request body, which
// makes the Transport abort the backend connection and truncate the response the caller is reading.
func TestRequestBodyStaysReadableAfterResponseHeadersReachCaller(t *testing.T) {
	caller := identityWorkload(t)
	handler := newConfiguredIngressTestHandler(t, testConfig("http://upstream.invalid"))
	headersReceived := make(chan struct{})
	bodyRead := make(chan string, 1)
	handler.roundTripper = httptransport.RoundTripperFunc(func(request *http.Request) (*http.Response, error) {
		reader, writer := io.Pipe()
		go func() {
			_, _ = io.WriteString(writer, "first\n")
			<-headersReceived
			got, err := io.ReadAll(request.Body)
			if err != nil {
				bodyRead <- err.Error()
			} else {
				bodyRead <- string(got)
			}
			_ = writer.Close()
		}()
		return &http.Response{
			StatusCode: http.StatusOK,
			Header:     http.Header{"Content-Type": {"text/event-stream"}},
			Body:       reader,
			Request:    request,
		}, nil
	})
	server := serveIngressTestHandler(t, handler)
	client := server.client(t, caller.URI)

	response := openResponse(t, client, http.MethodPost, server.URL+"/v1/responses", `{"prompt":"p"}`, http.Header{"Content-Type": {"application/json"}})
	defer response.Body.Close()
	close(headersReceived)
	if _, err := io.ReadAll(response.Body); err != nil {
		t.Fatalf("response was truncated: %v", err)
	}
	if got := <-bodyRead; got != `{"prompt":"p"}` {
		t.Fatalf("request body read after response headers = %q", got)
	}
}

func TestForwardSlotCancellationDoesNotWriteGatewayErrorOrWarning(t *testing.T) {
	var logs bytes.Buffer
	handler := &ingressHandler{
		logger:          slog.New(slog.NewJSONHandler(&logs, nil)),
		pool:            make(chan struct{}, 1),
		poolWaitTimeout: time.Minute,
	}
	handler.pool <- struct{}{}
	requestContext, cancel := context.WithCancel(context.Background())
	cancel()
	incoming := httptest.NewRequest(http.MethodPost, "/v1/responses?request_token=secret", nil).WithContext(requestContext)
	response := httptest.NewRecorder()

	handler.forward(response, incoming, directCaller(auth.Principal{}))

	if response.Code != http.StatusOK || response.Body.Len() != 0 || logs.Len() != 0 || len(handler.pool) != 1 {
		t.Fatalf("canceled slot wait wrote a response or warning: code=%d body=%q logs=%s pool=%d",
			response.Code, response.Body.String(), logs.String(), len(handler.pool))
	}
}

func TestBackendOutageIsSanitizedAndDoesNotForwardWorkloadCredentials(t *testing.T) {
	caller := identityWorkload(t)
	backend := newFakeLiteLLM(t)
	backend.Close()
	ingress := newIngressTestServer(t, backend.URL)
	client := ingress.client(t, caller.URI)
	response, body := request(t, client, http.MethodPost, ingress.URL+"/v1/messages", "", http.Header{})
	if response.StatusCode != http.StatusBadGateway || len(backend.snapshotRequests()) != 0 || bytes.Contains(body, []byte(testBackendKey)) {
		t.Fatalf("status=%d body=%s backend requests=%d", response.StatusCode, body, len(backend.snapshotRequests()))
	}
}

func TestRealBinaryStartsWithSettingsFileAndExplicitSecret(t *testing.T) {
	binary, err := runfiles.Rlocation(ingressServerRlocation)
	if err != nil {
		t.Fatal(err)
	}
	caller := identityWorkload(t)

	var backendRequests int
	var backendMu sync.Mutex
	backendServer := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		_, _ = io.Copy(io.Discard, request.Body)
		backendMu.Lock()
		backendRequests++
		backendMu.Unlock()
		writer.Header().Set("Content-Type", "application/json")
		writer.WriteHeader(529)
		_, _ = writer.Write(anthropicError)
	}))
	defer backendServer.Close()

	directory := t.TempDir()
	settings := filepath.Join(directory, "settings.yaml")
	ca := transporttesting.NewCA(t)
	serverFiles := ca.Issue(t, peertls.LLMIngressURI)
	policyCredentials, err := ca.Issue(t, peertls.PolicyControllerURI).ServerCredentials(peertls.LLMIngressURI)
	if err != nil {
		t.Fatal(err)
	}
	policyServer := grpc.NewServer(grpc.Creds(policyCredentials))
	releaseIdentitySnapshot := make(chan struct{})
	policy := &fakePolicy{
		namespace:               testPolicyNamespace,
		identity:                caller.Identity,
		releaseIdentitySnapshot: releaseIdentitySnapshot,
		workloadURI:             caller.URI,
	}
	policypb.RegisterPolicyServiceServer(policyServer, policy)
	policyAddress := grpcserver.Serve(t, policyServer)
	settingsYAML := "allowed_service_account_namespaces: [" + testNamespace + "]\n" +
		fmt.Sprintf("policy_service: {target: %q, tls: {ca_file: %q, server_uri: %s, cert_file: %q, key_file: %q, client_uri: %s}}\n",
			policyAddress, ca.RootFile, peertls.PolicyControllerURI, serverFiles.CertFile, serverFiles.KeyFile, peertls.LLMIngressURI) +
		"litellm_url: " + backendServer.URL + "\n" +
		"models:\n  - model: configured/model\n    total_context_budget_tokens: 8192\n" +
		"log_level: LOG_LEVEL_INFO\n" + forwardingSettings +
		"route_grants: {policy_namespace: " + testPolicyNamespace + ", mode: ROUTE_GRANT_MODE_OBSERVE, max_body_bytes: 1048576}\n"
	if err := os.WriteFile(settings, []byte(settingsYAML), 0o600); err != nil {
		t.Fatal(err)
	}
	listener := listenertest.Loopback(t)
	port := listener.Addr().(*net.TCPAddr).Port
	address := listener.Addr().String()
	_ = listener.Close()
	rpcYAML := fmt.Sprintf("rpc: {listen_address: %q, tls: {cert_file: %q, key_file: %q}, spiffe: {ca_file: %q}}\n", address, serverFiles.CertFile, serverFiles.KeyFile, ca.RootFile)
	if err := os.WriteFile(settings, []byte(settingsYAML+rpcYAML), 0o600); err != nil {
		t.Fatal(err)
	}

	var logs bytes.Buffer
	command := exec.Command(binary)
	command.Env = []string{
		"OTEL_SDK_DISABLED=true",
		configFileEnv + "=" + settings,
		liteLLMKeyEnv + "=" + testBackendKey,
	}
	command.Stdout = &logs
	command.Stderr = &logs
	if err := command.Start(); err != nil {
		t.Fatal(err)
	}
	waited := make(chan error, 1)
	go func() { waited <- command.Wait() }()
	stopped := false
	stop := func() error {
		if stopped {
			return nil
		}
		stopped = true
		_ = command.Process.Signal(os.Interrupt)
		select {
		case err := <-waited:
			return err
		case <-time.After(5 * time.Second):
			_ = command.Process.Kill()
			return <-waited
		}
	}
	defer func() {
		if err := stop(); err != nil {
			t.Errorf("ingress binary exited during shutdown: %v; logs: %s", err, logs.String())
		}
	}()

	verified := ca.Issue(t, caller.URI)
	clientTLS, err := verified.ClientTLSConfig(peertls.LLMIngressURI)
	if err != nil {
		t.Fatal(err)
	}
	client := &http.Client{Transport: &http.Transport{TLSClientConfig: clientTLS}}
	defer client.CloseIdleConnections()
	baseURL := "https://127.0.0.1:" + strconv.Itoa(port)
	deadline := time.Now().Add(10 * time.Second)
	for {
		response, err := client.Get(baseURL + "/healthz")
		if err == nil {
			_ = response.Body.Close()
			if response.StatusCode == http.StatusOK {
				break
			}
		}
		select {
		case processErr := <-waited:
			stopped = true
			t.Fatalf("binary exited before becoming healthy: %v; logs: %s", processErr, logs.String())
		default:
		}
		if time.Now().After(deadline) {
			processErr := stop()
			t.Fatalf("binary did not become healthy (exit %v); logs: %s", processErr, logs.String())
		}
		time.Sleep(25 * time.Millisecond)
	}

	// The deployed healthprobe verifies the server without presenting a certificate.
	anonymousTLS := clientTLS.Clone()
	anonymousTLS.Certificates = nil
	anonymousTLS.GetClientCertificate = nil
	anonymousConn, err := grpc.NewClient(address, grpc.WithTransportCredentials(credentials.NewTLS(anonymousTLS)), grpc.WithNoProxy())
	if err != nil {
		t.Fatal(err)
	}
	defer anonymousConn.Close()
	healthClient := healthpb.NewHealthClient(anonymousConn)
	waitForModelConfigHealth(t, healthClient, "", healthpb.HealthCheckResponse_NOT_SERVING)
	close(releaseIdentitySnapshot)
	waitForModelConfigHealth(t, healthClient, "", healthpb.HealthCheckResponse_SERVING)

	probeCtx, cancelProbe := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancelProbe()
	_, err = modelconfigpb.NewModelConfigServiceClient(anonymousConn).GetModelConfig(probeCtx, &modelconfigpb.GetModelConfigRequest{Model: "configured/model"})
	if status.Code(err) != codes.Unauthenticated {
		t.Fatalf("anonymous model config: %v, want Unauthenticated", err)
	}

	anonymousClient := &http.Client{Transport: &http.Transport{TLSClientConfig: anonymousTLS}}
	defer anonymousClient.CloseIdleConnections()
	healthHTTP, _ := request(t, anonymousClient, http.MethodGet, baseURL+"/healthz", "", http.Header{})
	if healthHTTP.StatusCode != http.StatusOK {
		t.Fatalf("anonymous HTTP health: status=%d", healthHTTP.StatusCode)
	}
	for _, headers := range []http.Header{{}, {"Authorization": {"Bearer retired-token"}}} {
		response, _ := request(t, anonymousClient, http.MethodPost, baseURL+"/v1/messages", `{"messages":[]}`, headers)
		if response.StatusCode != http.StatusUnauthorized {
			t.Fatalf("anonymous inference: status=%d, want 401", response.StatusCode)
		}
	}

	credentials, err := verified.ClientCredentials(peertls.LLMIngressURI)
	if err != nil {
		t.Fatal(err)
	}
	conn, err := grpc.NewClient(address, grpc.WithTransportCredentials(credentials), grpc.WithNoProxy())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	lookupCtx, cancelLookup := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancelLookup()
	modelResponse, err := modelconfigpb.NewModelConfigServiceClient(conn).GetModelConfig(lookupCtx, &modelconfigpb.GetModelConfigRequest{Model: "configured/model"})
	if err != nil || modelResponse.TotalContextBudgetTokens == nil || modelResponse.GetTotalContextBudgetTokens() != 8192 {
		t.Fatalf("binary gRPC model response: %v, %v", modelResponse, err)
	}

	for range 2 {
		messageResponse, messageBody := request(t, client, http.MethodPost, baseURL+"/v1/messages",
			`{"messages":[]}`, http.Header{})
		if messageResponse.StatusCode != 529 || !bytes.Equal(messageBody, anthropicError) {
			t.Fatalf("binary proxy response: status=%d body=%s", messageResponse.StatusCode, messageBody)
		}
	}
	if got := policy.workloadLookups.Load(); got != 3 {
		t.Fatalf("PolicyService workload lookups = %d, want one for ModelConfig and two inference requests", got)
	}
	backendMu.Lock()
	gotBackendRequests := backendRequests
	backendMu.Unlock()
	if gotBackendRequests != 2 {
		t.Fatalf("backend requests=%d, want 2", gotBackendRequests)
	}
	if err := stop(); err != nil {
		t.Fatalf("ingress binary did not shut down cleanly: %v; logs: %s", err, logs.String())
	}
	if strings.Contains(logs.String(), testBackendKey) {
		t.Fatal("binary logs contained the LiteLLM key")
	}
}

func TestLargeRequestBodyStreamsWithoutFullBuffering(t *testing.T) {
	caller := identityWorkload(t)
	firstChunk := bytes.Repeat([]byte("x"), 64*1024)
	received := make(chan struct{})
	var total atomic.Int64
	backend := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		buffer := make([]byte, 32*1024)
		signaled := false
		for {
			n, err := request.Body.Read(buffer)
			total.Add(int64(n))
			if n > 0 && !signaled {
				signaled = true
				close(received)
			}
			if err != nil {
				break
			}
		}
		_, _ = io.WriteString(writer, strconv.FormatInt(total.Load(), 10))
	}))
	t.Cleanup(backend.Close)
	ingress := newIngressTestServer(t, backend.URL)
	client := ingress.client(t, caller.URI)

	pipeReader, pipeWriter := io.Pipe()
	defer pipeWriter.Close()
	req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, ingress.URL+"/upload", pipeReader)
	if err != nil {
		t.Fatal(err)
	}
	type result struct {
		body []byte
		err  error
	}
	done := make(chan result, 1)
	go func() {
		response, err := client.Do(req)
		if err != nil {
			done <- result{err: err}
			return
		}
		defer response.Body.Close()
		body, err := io.ReadAll(response.Body)
		done <- result{body: body, err: err}
	}()
	if _, err := pipeWriter.Write(firstChunk); err != nil {
		t.Fatal(err)
	}
	// The request body is still open: only a streaming proxy has delivered bytes to the backend.
	channeltest.ClosedWithin(t, 5*time.Second, received, "backend request receipt while the body is open")
	if _, err := pipeWriter.Write(firstChunk); err != nil {
		t.Fatal(err)
	}
	_ = pipeWriter.Close()
	got := <-done
	if got.err != nil || string(got.body) != strconv.Itoa(2*len(firstChunk)) {
		t.Fatalf("body=%q err=%v", got.body, got.err)
	}
}

// Regression: with request logging on, a bodyless request (GET /v1/models) crashed the process
// from the transport's body probe goroutine.
func TestBodylessRequestIsForwardedWithRequestLogging(t *testing.T) {
	caller := identityWorkload(t)
	backend := httptest.NewServer(http.HandlerFunc(func(writer http.ResponseWriter, request *http.Request) {
		_, _ = io.WriteString(writer, request.Method+" "+request.URL.Path)
	}))
	t.Cleanup(backend.Close)
	c := testConfig(backend.URL)
	c.settings.LogLlmRequests = proto.Bool(true)
	ingress := newConfiguredIngressTestServer(t, c)
	client := ingress.client(t, caller.URI)
	for _, method := range []string{http.MethodGet, http.MethodDelete} {
		response, body := request(t, client, method, ingress.URL+"/v1/models", "", http.Header{})
		if response.StatusCode != http.StatusOK || string(body) != method+" /v1/models" {
			t.Fatalf("%s: status=%d body=%q", method, response.StatusCode, body)
		}
	}
}

func TestProtocolUpgradeIsNotForwardedToBackend(t *testing.T) {
	backend, ingress, client := newIngressFixture(t)

	headers := http.Header{}
	headers.Set("Connection", "Upgrade")
	headers.Set("Upgrade", "websocket")
	response, _ := request(t, client, http.MethodGet, ingress.URL+"/v1/models", "", headers)
	got := backend.snapshotRequests()
	if response.StatusCode == http.StatusSwitchingProtocols || len(got) != 1 ||
		got[0].headers.Get("Upgrade") != "" || got[0].headers.Get("Connection") != "" {
		t.Fatalf("status=%d backend requests=%+v", response.StatusCode, got)
	}
}

func TestCredentialReadOutageIsSanitizedBeforeBackend(t *testing.T) {
	caller := identityWorkload(t)
	backend := newFakeLiteLLM(t)
	callers, err := auth.NewSVIDResolverWithRecords(unavailableRecords{})
	if err != nil {
		t.Fatal(err)
	}
	handler, err := newIngressHandler(testConfig(backend.URL), callers, nil, routeGrantView{}, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(handler.transport.CloseIdleConnections)
	server := serveIngressTestHandler(t, handler)
	response, body := request(t, server.client(t, caller.URI), http.MethodPost, server.URL+"/v1/responses", "", http.Header{})
	if response.StatusCode != http.StatusInternalServerError || len(backend.snapshotRequests()) != 0 || bytes.Contains(body, []byte(testBackendKey)) || bytes.Contains(body, []byte("127.0.0.1")) {
		t.Fatalf("unsafe credential-read failure: status=%d body=%s backend requests=%d", response.StatusCode, body, len(backend.snapshotRequests()))
	}
}

// unavailableRecords fails every registration read with a cause that names an internal address.
type unavailableRecords struct{}

func (unavailableRecords) Resolve(context.Context, *x509.Certificate) (resolver.Peer, error) {
	return resolver.Peer{}, fmt.Errorf("%w: dial tcp 127.0.0.1:1: connect: connection refused", resolver.ErrUnavailable)
}

// fakePolicy serves one Identity and its workload proof through PolicyService, standing in for the Policy Controller.
type fakePolicy struct {
	policypb.UnimplementedPolicyServiceServer
	namespace               string
	identity                auth.Identity
	releaseIdentitySnapshot <-chan struct{}
	workloadURI             string
	workloadLookups         atomic.Int32
}

func (f *fakePolicy) ResolveWorkloadCredential(_ context.Context, request *policypb.ResolveWorkloadCredentialRequest) (*policypb.ResolveWorkloadCredentialResponse, error) {
	f.workloadLookups.Add(1)
	if request.GetUri() != f.workloadURI {
		return nil, status.Error(codes.NotFound, "current workload credential not found")
	}
	return &policypb.ResolveWorkloadCredentialResponse{IdentityUid: f.identity.UID}, nil
}

func (f *fakePolicy) WatchIdentities(_ *policypb.WatchIdentitiesRequest, stream grpc.ServerStreamingServer[policypb.WatchIdentitiesResponse]) error {
	if f.releaseIdentitySnapshot != nil {
		select {
		case <-f.releaseIdentitySnapshot:
		case <-stream.Context().Done():
			return stream.Context().Err()
		}
	}
	resource := &policypb.Identity{Identity: &policypb.PolicyResourceIdentity{Namespace: f.namespace, Name: f.identity.Name, Uid: f.identity.UID}}
	for _, frame := range []*policypb.WatchIdentitiesResponse{
		{Frame: &policypb.WatchIdentitiesResponse_Upsert{Upsert: resource}},
		{Frame: &policypb.WatchIdentitiesResponse_CaughtUp{CaughtUp: &emptypb.Empty{}}},
	} {
		if err := stream.Send(frame); err != nil {
			return err
		}
	}
	<-stream.Context().Done()
	return stream.Context().Err()
}

// WatchPolicySets serves no PolicySets, so the ingress grants no LLM route.
func (f *fakePolicy) WatchPolicySets(_ *policypb.WatchPolicySetsRequest, stream grpc.ServerStreamingServer[policypb.WatchPolicySetsResponse]) error {
	if err := stream.Send(&policypb.WatchPolicySetsResponse{Frame: &policypb.WatchPolicySetsResponse_CaughtUp{CaughtUp: &emptypb.Empty{}}}); err != nil {
		return err
	}
	<-stream.Context().Done()
	return stream.Context().Err()
}

func (f *fakePolicy) WatchPolicyBindings(_ *policypb.WatchPolicyBindingsRequest, stream grpc.ServerStreamingServer[policypb.WatchPolicyBindingsResponse]) error {
	if err := stream.Send(&policypb.WatchPolicyBindingsResponse{Frame: &policypb.WatchPolicyBindingsResponse_CaughtUp{CaughtUp: &emptypb.Empty{}}}); err != nil {
		return err
	}
	<-stream.Context().Done()
	return stream.Context().Err()
}

func testForwarding() *llmingressconfig.Forwarding {
	return &llmingressconfig.Forwarding{
		HttpSlots:           proto.Int32(100),
		SlotWaitTimeout:     durationpb.New(5 * time.Second),
		DialTimeout:         durationpb.New(5 * time.Second),
		TlsHandshakeTimeout: durationpb.New(5 * time.Second),
		TcpKeepAlive:        durationpb.New(30 * time.Second),
		WriteTimeout:        durationpb.New(60 * time.Second),
		IdleConnTimeout:     durationpb.New(90 * time.Second),
		MaxIdleConns:        proto.Int32(100),
		MaxIdleConnsPerHost: proto.Int32(20),
	}
}
