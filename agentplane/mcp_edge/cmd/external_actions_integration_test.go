package main

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	actionpb "github.com/agentydragon/ducktape/agentplane/action_service/api/action_servicepb"
	"github.com/agentydragon/ducktape/agentplane/docs/api/docspb"
	"github.com/agentydragon/ducktape/agentplane/identity/auth"
	"github.com/agentydragon/ducktape/agentplane/identity/auth/listener/listenerconfig"
	"github.com/agentydragon/ducktape/agentplane/identity/operator/operatorconfig"
	"github.com/agentydragon/ducktape/agentplane/mcp_edge/api/connection_servicepb"
	"github.com/agentydragon/ducktape/agentplane/mcp_edge/mcpedgeconfig"
	edgemigrations "github.com/agentydragon/ducktape/agentplane/mcp_edge/migrations"
	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	"github.com/agentydragon/ducktape/agentplane/net/peertls/peertlsconfig"
	transporttesting "github.com/agentydragon/ducktape/agentplane/net/peertls/testing"
	resourcepb "github.com/agentydragon/ducktape/agentplane/policy/api/resourcev1"
	"github.com/agentydragon/ducktape/agentplane/policy/client/identitycache"
	"github.com/agentydragon/ducktape/agentplane/policy/testing/policyservice"
	"github.com/agentydragon/ducktape/agentplane/policy/testing/policyspec"
	"github.com/agentydragon/ducktape/agentplane/postgres/migrate"
	identitypb "github.com/agentydragon/ducktape/agentplane/proto/identity"
	"github.com/agentydragon/ducktape/agentplane/testing/grpcserver"
	"github.com/agentydragon/ducktape/agentplane/testing/listenertest"
	"github.com/bazelbuild/rules_go/go/runfiles"
	"github.com/go-jose/go-jose/v4"
	"github.com/go-jose/go-jose/v4/jwt"
	"github.com/google/uuid"
	mcpauth "github.com/modelcontextprotocol/go-sdk/auth"
	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/modelcontextprotocol/go-sdk/oauthex"
	"golang.org/x/oauth2"
	"google.golang.org/grpc"
	"google.golang.org/grpc/metadata"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/durationpb"
	"gopkg.in/yaml.v3"
)

const (
	externalPolicyNamespace = "external-mcp-test"
	upstreamClientID        = "test-upstream-client"
	upstreamClientSecret    = "test-upstream-secret"
	upstreamSubject         = "test-upstream-operator"
	operatorSubject         = "test-edge-operator"
	operatorAudience        = "test-edge-operator-audience"
	callTimeout             = 45 * time.Second
)

var actionsBinaryRlocation string

// TestAnExternalMCPConnectionRunsAnAutoApprovedRemoteActionWithoutKubernetes exercises the production MCP Edge
// listener and Actions binary with a PostgreSQL-backed, API-only PolicyService. The process has no kubeconfig and
// the test starts no Kubernetes API server.
func TestAnExternalMCPConnectionRunsAnAutoApprovedRemoteActionWithoutKubernetes(t *testing.T) {
	ca := transporttesting.NewCA(t)
	upstream, upstreamExchanges := newOIDCUpstream(t)

	policy := externalPolicy(t, ca)
	identity := policy.CreateIdentityAndWait(t, "external-mcp-caller-"+uuid.NewString())
	policy.SeedDatabasePolicySet(t, "remote-echo", &resourcepb.PolicySetSpec{Grants: []*resourcepb.Grant{{Permission: &resourcepb.Grant_AutoApprove{AutoApprove: &resourcepb.ActionPolicy{
		Evaluator: &resourcepb.ActionPolicy_ExactActions{ExactActions: &resourcepb.ActionPolicy_ExactMatch{}}, Actions: policyspec.Actions("remote", "echo"),
	}}}}})
	policy.GrantIdentityPolicy(t, identity, "remote-echo")

	remote, remoteCalls := echoMCPServer(t)
	actions := startActionsBinary(t, ca, policy, "remote", "echo", func(settings map[string]any, _ peertls.Config) {
		settings["action_groups"] = map[string]any{
			"remote": map[string]any{
				"title": "Remote MCP", "description": "A local remote tool fixture", "direct_tools": []string{"echo"},
				"executor": map[string]any{
					"executor_kind": "EXECUTOR_KIND_MCP", "description": "A local remote MCP server",
					"mcp_config": map[string]any{"streamable_http": map[string]any{"url": remote.URL, "no_auth": map[string]any{}}},
				},
			},
		}
	})
	session, connectionClient, operatorToken := connectExternal(t, ca, policy, actions.address, upstream, identity)
	ctx, cancel := context.WithTimeout(t.Context(), callTimeout)
	defer cancel()

	listed, err := session.ListTools(ctx, &mcp.ListToolsParams{})
	if err != nil {
		t.Fatal(err)
	}
	if !toolListed(listed.Tools, "remote__echo") {
		t.Fatalf("tools/list omitted permitted remote__echo: %v", toolNames(listed.Tools))
	}
	guide := callToolJSON(t, session, "get_guide", map[string]any{"path": "/egress/credentials.md"})
	if guide["markdown"] != "# Credentials" {
		t.Fatalf("unexpected guide: %v", guide)
	}
	page := callToolJSON(t, session, "list_actions", map[string]any{"group": "remote", "limit": 20})
	if !actionListed(page, "remote", "echo") {
		t.Fatalf("list_actions omitted remote/echo: %v", page)
	}

	request := callToolJSON(t, session, "request_action", map[string]any{
		"request": map[string]any{
			"idempotency_key": uuid.NewString(),
			"action":          map[string]any{"group": "remote", "name": "echo"},
			"arguments":       map[string]any{"message": "hello from external MCP"},
			"title":           "Echo an external MCP test message",
		},
		"wait":           map[string]any{"wait_seconds": 30, "wait_until": "terminal"},
		"respond_with":   "receipt",
		"include_fields": []string{"id", "state", "decision", "execution"},
	})
	requestID, _ := request["id"].(string)
	if requestID == "" || request["state"] != "succeeded" {
		t.Fatalf("request receipt = %v; want success", request)
	}
	decision, _ := request["decision"].(map[string]any)
	if decision["verdict"] != "allow" || decision["policy"] == nil {
		t.Fatalf("request decision = %v; want policy auto-approval", decision)
	}

	current := callToolJSON(t, session, "get_action_request", map[string]any{
		"request_id":     requestID,
		"wait":           map[string]any{"wait_seconds": 30, "wait_until": "terminal"},
		"include_fields": []string{"id", "state", "decision", "execution"},
	})
	if current["state"] != "succeeded" {
		t.Fatalf("get_action_request = %v; want success", current)
	}
	result := callToolResult(t, session, "get_action_result", map[string]any{"request_id": requestID})
	if !hasText(result, "hello from external MCP") || remoteCalls.Load() != 1 || upstreamExchanges.Load() == 0 {
		t.Fatalf("remote result = %v, upstream OAuth exchanges = %d, remote calls = %d",
			result.Content, upstreamExchanges.Load(), remoteCalls.Load())
	}

	// Check the persisted delegation against the active Connection and grant issued by the Edge OAuth flow.
	operatorCtx := withOperator(ctx, operatorToken)
	connectionList, err := connectionClient.ListConnections(operatorCtx, &connection_servicepb.ListConnectionsRequest{})
	if err != nil {
		t.Fatal(err)
	}
	var connectionID, grantID string
	for _, connection := range connectionList.GetConnections() {
		if connection.GetBoundIdentity().GetName() != identity.Name || connection.GetBoundIdentity().GetUid() != identity.UID {
			continue
		}
		for _, grant := range connection.GetGrants() {
			if grant.GetStatus() == connection_servicepb.GrantStatus_GRANT_STATUS_ACTIVE {
				connectionID, grantID = connection.GetId(), grant.GetId()
			}
		}
	}
	if connectionID == "" || grantID == "" {
		t.Fatalf("no active Connection grant bound to %+v: %v", identity, connectionList.GetConnections())
	}
	stored, err := actions.reader.GetActionRequest(ctx, &actionpb.GetActionRequestRequest{RequestId: requestID})
	if err != nil {
		t.Fatal(err)
	}
	storedRequest := stored.GetActionRequest()
	if !proto.Equal(storedRequest.GetCallerIdentity(), &identitypb.Identity{Name: identity.Name, Uid: identity.UID}) ||
		storedRequest.GetDelegatingActor().GetServiceSpiffeId() != peertls.MCPEdgeURI ||
		storedRequest.GetConnectionProvenance().GetConnectionId() != connectionID ||
		storedRequest.GetConnectionProvenance().GetGrantId() != grantID ||
		storedRequest.GetDecision().GetPolicy() == nil ||
		storedRequest.GetState() != actionpb.ActionState_ACTION_STATE_SUCCEEDED {
		t.Fatalf("stored Action receipt lost the authenticated Connection delegation: %v", storedRequest)
	}
}

func externalPolicy(t *testing.T, ca *transporttesting.CA) *policyservice.Fixture {
	t.Helper()
	return policyservice.NewAPIOnly(t, integrationDatabase.Clone(t), externalPolicyNamespace,
		[]string{peertls.ActionsURI, peertls.MCPEdgeURI}, map[string]string{peertls.MCPEdgeURI: "connection"}, ca)
}

func connectExternal(t *testing.T, ca *transporttesting.CA, policy *policyservice.Fixture, actionAddress string,
	upstream *oidcUpstream, identity auth.Identity, peers ...*peertlsconfig.ToolPeer,
) (*mcp.ClientSession, connection_servicepb.ConnectionServiceClient, string) {
	t.Helper()
	edgeDB := integrationDatabase.Clone(t)
	if err := migrate.Run(t.Context(), edgeDB, edgemigrations.Up); err != nil {
		t.Fatal(err)
	}
	edgeURL, rpcAddress := startEdge(t, ca, policy.PeerFor(peertls.MCPEdgeURI), edgeDB, actionAddress, upstream, peers...)
	appConn := dialSVID(t, rpcAddress, ca, peertls.AppURI, peertls.MCPEdgeURI)
	connectionClient := connection_servicepb.NewConnectionServiceClient(appConn)
	operatorToken, err := upstream.token(operatorSubject, operatorAudience, operatorAudience)
	if err != nil {
		t.Fatal(err)
	}

	clientHandler, err := mcpauth.NewAuthorizationCodeHandler(&mcpauth.AuthorizationCodeHandlerConfig{
		DynamicClientRegistrationConfig: &mcpauth.DynamicClientRegistrationConfig{Metadata: &oauthex.ClientRegistrationMetadata{
			RedirectURIs: []string{"http://127.0.0.1:49152/test-callback"},
			ClientName:   "external MCP test client", TokenEndpointAuthMethod: "none",
		}},
		RedirectURL:              "http://127.0.0.1:49152/test-callback",
		AuthorizationCodeFetcher: authorizationFetcher(t, connectionClient, operatorToken, identity, upstream.server.Client()),
		RequestRefreshToken:      true,
	})
	if err != nil {
		t.Fatal(err)
	}
	client := mcp.NewClient(&mcp.Implementation{Name: "external-test-client", Version: "v1"}, nil)
	ctx, cancel := context.WithTimeout(t.Context(), callTimeout)
	defer cancel()
	session, err := client.Connect(ctx, &mcp.StreamableClientTransport{Endpoint: edgeURL + "/mcp", OAuthHandler: clientHandler}, nil)
	if err != nil {
		t.Fatalf("external MCP client connection: %v", err)
	}
	t.Cleanup(func() { _ = session.Close() })

	return session, connectionClient, operatorToken
}

type oidcUpstream struct {
	server *httptest.Server
	key    *rsa.PrivateKey
	mu     sync.Mutex
	codes  map[string]upstreamCode
}

type upstreamCode struct {
	challenge string
	redirect  string
}

func newOIDCUpstream(t *testing.T) (*oidcUpstream, *atomic.Int32) {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	upstream := &oidcUpstream{key: key, codes: map[string]upstreamCode{}}
	var exchanges atomic.Int32
	upstream.server = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/.well-known/openid-configuration":
			writeJSON(w, http.StatusOK, map[string]any{
				"issuer": upstream.server.URL, "authorization_endpoint": upstream.server.URL + "/authorize",
				"token_endpoint": upstream.server.URL + "/token", "jwks_uri": upstream.server.URL + "/jwks",
				"response_types_supported": []string{"code"}, "subject_types_supported": []string{"public"},
				"id_token_signing_alg_values_supported": []string{"RS256"},
			})
		case "/jwks":
			writeJSON(w, http.StatusOK, jose.JSONWebKeySet{Keys: []jose.JSONWebKey{{
				Key: &upstream.key.PublicKey, KeyID: "external-mcp-test", Algorithm: string(jose.RS256), Use: "sig",
			}}})
		case "/authorize":
			query := r.URL.Query()
			if query.Get("code_challenge_method") != "S256" || query.Get("code_challenge") == "" || query.Get("redirect_uri") == "" {
				http.Error(w, "invalid test authorization request", http.StatusBadRequest)
				return
			}
			code := uuid.NewString()
			upstream.mu.Lock()
			upstream.codes[code] = upstreamCode{challenge: query.Get("code_challenge"), redirect: query.Get("redirect_uri")}
			upstream.mu.Unlock()
			redirect, err := url.Parse(query.Get("redirect_uri"))
			if err != nil {
				http.Error(w, "invalid test redirect", http.StatusBadRequest)
				return
			}
			params := redirect.Query()
			params.Set("code", code)
			params.Set("state", query.Get("state"))
			redirect.RawQuery = params.Encode()
			http.Redirect(w, r, redirect.String(), http.StatusFound)
		case "/token":
			if err := r.ParseForm(); err != nil {
				http.Error(w, "invalid token form", http.StatusBadRequest)
				return
			}
			clientID, clientSecret, basic := r.BasicAuth()
			if !basic {
				clientID, clientSecret = r.PostForm.Get("client_id"), r.PostForm.Get("client_secret")
			}
			upstream.mu.Lock()
			code, found := upstream.codes[r.PostForm.Get("code")]
			delete(upstream.codes, r.PostForm.Get("code"))
			upstream.mu.Unlock()
			if clientID != upstreamClientID || clientSecret != upstreamClientSecret ||
				r.PostForm.Get("grant_type") != "authorization_code" || !found ||
				code.redirect != r.PostForm.Get("redirect_uri") ||
				oauth2.S256ChallengeFromVerifier(r.PostForm.Get("code_verifier")) != code.challenge {
				writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid_grant"})
				return
			}
			accessToken, err := upstream.token(upstreamSubject, upstreamClientID, "")
			if err != nil {
				http.Error(w, "could not sign test access token", http.StatusInternalServerError)
				return
			}
			exchanges.Add(1)
			writeJSON(w, http.StatusOK, map[string]any{
				"access_token": accessToken, "token_type": "Bearer", "expires_in": 3600,
				"refresh_token": uuid.NewString(),
			})
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(upstream.server.Close)
	return upstream, &exchanges
}

func (u *oidcUpstream) token(subject, audience, authorizedParty string) (string, error) {
	now := time.Now()
	claims := map[string]any{
		"iss": u.server.URL, "sub": subject, "aud": audience,
		"iat": now.Unix(), "exp": now.Add(time.Hour).Unix(),
	}
	if authorizedParty != "" {
		claims["azp"] = authorizedParty
	}
	signer, err := jose.NewSigner(jose.SigningKey{Algorithm: jose.RS256, Key: u.key},
		(&jose.SignerOptions{}).WithType("JWT").WithHeader("kid", "external-mcp-test"))
	if err != nil {
		return "", err
	}
	return jwt.Signed(signer).Claims(claims).Serialize()
}

func echoMCPServer(t *testing.T) (*httptest.Server, *atomic.Int32) {
	t.Helper()
	var calls atomic.Int32
	server := mcp.NewServer(&mcp.Implementation{Name: "remote-test-tools", Version: "v1"}, nil)
	mcp.AddTool(server, &mcp.Tool{
		Name: "echo", InputSchema: json.RawMessage(`{"type":"object","properties":{"message":{"type":"string"}},"required":["message"],"additionalProperties":false}`),
	}, func(_ context.Context, _ *mcp.CallToolRequest, input struct {
		Message string `json:"message"`
	},
	) (*mcp.CallToolResult, any, error) {
		calls.Add(1)
		return &mcp.CallToolResult{Content: []mcp.Content{&mcp.TextContent{Text: input.Message}}}, nil, nil
	})
	handler := mcp.NewStreamableHTTPHandler(func(*http.Request) *mcp.Server { return server }, &mcp.StreamableHTTPOptions{Stateless: true})
	upstream := httptest.NewServer(handler)
	t.Cleanup(upstream.Close)
	return upstream, &calls
}

func writeJSON(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(value)
}

type runningActions struct {
	reader  actionpb.ActionServiceClient
	address string
	done    chan error
	output  *lockedBuffer
}

func (p *runningActions) outputText() string { return p.output.String() }

type lockedBuffer struct {
	mu sync.Mutex
	b  strings.Builder
}

func (b *lockedBuffer) Write(data []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.b.Write(data)
}

func (b *lockedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.b.String()
}

func startActionsBinary(
	t *testing.T, ca *transporttesting.CA, policy *policyservice.Fixture, group, action string,
	configure func(map[string]any, peertls.Config),
) *runningActions {
	t.Helper()
	binary, err := runfiles.Rlocation(actionsBinaryRlocation)
	if err != nil {
		t.Fatal(err)
	}
	bound := listenertest.Loopback(t)
	defer bound.Close()
	file, err := bound.File()
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()
	serving := ca.Issue(t, peertls.ActionsURI)
	policyPeer := policy.PeerFor(peertls.ActionsURI)
	settingsMap := map[string]any{
		"service_readers":               []string{peertls.MCPEdgeURI, peertls.GitHubObserverURI},
		"connection_delegation_service": peertls.MCPEdgeURI,
		"policy_namespace":              externalPolicyNamespace,
		"database_pool":                 map[string]any{"max_open": 6, "max_idle": 4},
		"worker_timing": map[string]any{
			"lease": "30s", "sweep": "5s", "executor_heartbeat": "10s",
			"executor_health_timeout": "45s", "drain": "20s", "stop": "5s",
		},
		"mcp_executor_timing": map[string]any{
			"refresh": "19s", "lifecycle": "3s", "execution": "23s", "stable": "4s",
		},
		"push_timing": map[string]any{"sweep": "11s", "retry": "2s", "send": "7s"},
		"background_migrations": map[string]any{
			"lease": "60s", "lock_timeout": "1s", "batch_delay": "0s", "pass_delay": "0s",
			"poll": "1s", "max_retained_wal_bytes": 1 << 30, "status_interval": "1s",
		},
		"rpc": map[string]any{
			"listen_address": "fd:3",
			"tls":            map[string]any{"cert_file": serving.CertFile, "key_file": serving.KeyFile},
			"spiffe":         map[string]string{"ca_file": ca.RootFile},
		},
		"policy_service": map[string]any{"target": policyPeer.Target, "tls": clientTLSBlock(&policyPeer.TLS)},
	}
	configure(settingsMap, serving)
	settings, err := yaml.Marshal(settingsMap)
	if err != nil {
		t.Fatal(err)
	}
	configPath := filepath.Join(t.TempDir(), "actions.yaml")
	if err := os.WriteFile(configPath, settings, 0o600); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	command := exec.CommandContext(ctx, binary)
	command.ExtraFiles = []*os.File{file} // The first entry becomes fd 3 in the child.
	command.Env = withoutEnvironment(os.Environ(), "KUBECONFIG", "AGENTPLANE_ACTIONS_CONFIG_FILE", "AGENTPLANE_ACTIONS_DATABASE_URL")
	command.Env = append(
		command.Env,
		"AGENTPLANE_ACTIONS_CONFIG_FILE="+configPath,
		"AGENTPLANE_ACTIONS_DATABASE_URL="+integrationDatabase.Clone(t),
	)
	output := &lockedBuffer{}
	command.Stdout, command.Stderr = output, output
	if err := command.Start(); err != nil {
		cancel()
		t.Fatalf("start Actions binary: %v", err)
	}
	process := &runningActions{address: bound.Addr().String(), done: make(chan error, 1), output: output}
	go func() {
		process.done <- command.Wait()
		close(process.done)
	}()
	t.Cleanup(func() {
		cancel()
		select {
		case <-process.done:
		case <-time.After(10 * time.Second):
			_ = command.Process.Kill()
			<-process.done
		}
	})
	process.reader = actionpb.NewActionServiceClient(dialSVID(t, process.address, ca, peertls.GitHubObserverURI, peertls.ActionsURI))
	waitActionGroupAvailable(t, process, group, action)
	t.Cleanup(func() {
		if t.Failed() {
			t.Log(process.outputText())
		}
	})
	return process
}

func withoutEnvironment(environment []string, keys ...string) []string {
	filtered := make([]string, 0, len(environment))
	for _, value := range environment {
		key, _, _ := strings.Cut(value, "=")
		if slices.Contains(keys, key) {
			continue
		}
		filtered = append(filtered, value)
	}
	return filtered
}

func waitActionGroupAvailable(
	t *testing.T, process *runningActions, groupName, actionName string,
) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), callTimeout)
	defer cancel()
	ticker := time.NewTicker(50 * time.Millisecond)
	defer ticker.Stop()
	for {
		listed, err := process.reader.ListActionGroups(ctx, &actionpb.ListActionGroupsRequest{})
		if err == nil {
			for _, group := range listed.GetActionGroups() {
				if group.GetKey() != groupName || !group.GetAvailable() {
					continue
				}
				for _, action := range group.GetActions() {
					if action.GetName() == actionName {
						return
					}
				}
			}
		}
		select {
		case exitErr := <-process.done:
			t.Fatalf("Actions exited before offering %s/%s: %v\n%s", groupName, actionName, exitErr, process.outputText())
		case <-ctx.Done():
			t.Fatalf("Actions did not offer %s/%s: %v\n%s", groupName, actionName, err, process.outputText())
		case <-ticker.C:
		}
	}
}

func actionPeer(leaf peertls.Config, address, serverURI string) map[string]any {
	return map[string]any{
		"target": address, "request_timeout": "5s", "tls": clientTLSBlock(transporttesting.ClientTLS(leaf, peertls.ActionsURI, serverURI)),
	}
}

// clientTLSBlock is c as the YAML of a settings file's `tls` block.
func clientTLSBlock(c *peertls.ClientTLS) map[string]string {
	return map[string]string{
		"ca_file": c.CAFile, "server_uri": c.ServerURI, "cert_file": c.CertFile, "key_file": c.KeyFile, "client_uri": c.ClientURI,
	}
}

// clientTLSSettings is the settings block naming c's files and peers.
func clientTLSSettings(c *peertls.ClientTLS) *peertlsconfig.ClientTLS {
	return &peertlsconfig.ClientTLS{
		CaFile: proto.String(c.CAFile), ServerUri: proto.String(c.ServerURI), CertFile: proto.String(c.CertFile),
		KeyFile: proto.String(c.KeyFile), ClientUri: proto.String(c.ClientURI),
	}
}

func dialSVID(t *testing.T, address string, ca *transporttesting.CA, clientURI, serverURI string) *grpc.ClientConn {
	t.Helper()
	peer := identitycache.Peer{Target: address, TLS: *ca.IssueClientTLS(t, clientURI, serverURI)}
	connection, err := peer.Dial()
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = connection.Close() })
	return connection
}

type testDocs struct {
	docspb.UnimplementedDocsServiceServer
}

func (testDocs) GetGuide(_ context.Context, request *docspb.GetGuideRequest) (*docspb.GetGuideResponse, error) {
	return &docspb.GetGuideResponse{Path: request.GetPath(), Markdown: "# Credentials"}, nil
}

func startEdge(
	t *testing.T, ca *transporttesting.CA, policyPeer identitycache.Peer, databaseURL, actionAddress string,
	upstream *oidcUpstream, peers ...*peertlsconfig.ToolPeer,
) (string, string) {
	t.Helper()
	grpcListener := listenertest.Loopback(t)
	httpListener := listenertest.Loopback(t)
	serving := ca.Issue(t, peertls.MCPEdgeURI)
	upstreamSecret := filepath.Join(t.TempDir(), "upstream-secret")
	if err := os.WriteFile(upstreamSecret, []byte(upstreamClientSecret), 0o600); err != nil {
		t.Fatal(err)
	}
	host, portText, err := net.SplitHostPort(httpListener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	port, err := strconv.Atoi(portText)
	if err != nil {
		t.Fatal(err)
	}
	edgeURL := "http://" + httpListener.Addr().String()
	docsTLS, err := ca.Issue(t, peertls.DocsURI).WorkloadServerTLSConfigWithServices(peertls.DocsURI, false)
	if err != nil {
		t.Fatal(err)
	}
	docsCredentials, err := peertls.ServerCredentials(docsTLS)
	if err != nil {
		t.Fatal(err)
	}
	docsServer := grpc.NewServer(grpc.Creds(docsCredentials))
	docspb.RegisterDocsServiceServer(docsServer, testDocs{})
	peers = append(slices.Clone(peers), &peertlsconfig.ToolPeer{
		Group: proto.String("test_docs"), Service: proto.String(docspb.DocsService_ServiceDesc.ServiceName),
		Target: proto.String(grpcserver.Serve(t, docsServer)), ServerUri: proto.String(peertls.DocsURI),
		RefreshInterval: durationpb.New(time.Minute), RefreshTimeout: durationpb.New(time.Second),
		RequestTimeout: durationpb.New(callTimeout),
	})
	c := config{
		settings: &mcpedgeconfig.Settings{
			ToolPeers:  peers,
			ActionsTls: clientTLSSettings(transporttesting.ClientTLS(serving, peertls.MCPEdgeURI, peertls.ActionsURI)),
			Rpc: &listenerconfig.Listener{
				ListenAddress: proto.String(grpcListener.Addr().String()),
				Tls:           &listenerconfig.TLS{CertFile: proto.String(serving.CertFile), KeyFile: proto.String(serving.KeyFile)},
				Spiffe:        &listenerconfig.SpiffeAuth{CaFile: proto.String(ca.RootFile)},
			},
			ActionsTarget: proto.String(actionAddress), DocsTimeout: durationpb.New(10 * time.Second),
			ToolListTimeout: durationpb.New(10 * time.Second),
			PolicyService:   &peertlsconfig.PolicyServicePeer{Target: proto.String(policyPeer.Target), Tls: clientTLSSettings(&policyPeer.TLS)},
			Host:            proto.String(host), HttpPort: proto.Int32(int32(port)),
			OperatorOidc: &operatorconfig.OperatorOidc{
				Issuer: proto.String(upstream.server.URL), Audience: proto.String(operatorAudience),
				JwksUri: proto.String(upstream.server.URL + "/jwks"), Profile: operatorconfig.TokenProfile_TOKEN_PROFILE_AUTHENTIK.Enum(),
			},
			OperatorServices: []string{peertls.AppURI},
			IdentityClaims: &mcpedgeconfig.IdentityClaims{
				Mode: proto.String(identityClaimsOn), CallTimeout: durationpb.New(5 * time.Second), SyncPeriod: durationpb.New(time.Second),
			},
			MaxWait: durationpb.New(30 * time.Second), DirectWait: durationpb.New(30 * time.Second),
		},
		oauth: &mcpedgeconfig.OAuth{
			UpstreamClientId: proto.String(upstreamClientID), UpstreamClientSecretFile: proto.String(upstreamSecret),
			BaseUrl: proto.String(edgeURL), IntegrationAppUrl: proto.String("http://127.0.0.1:49152"),
			UpstreamIssuer: proto.String(upstream.server.URL), UpstreamSubject: proto.String(upstreamSubject),
			ApprovingOperator: &mcpedgeconfig.OperatorPrincipal{Issuer: proto.String(upstream.server.URL), Subject: proto.String(operatorSubject)},
		},
		databaseURL: databaseURL,
	}
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() {
		done <- serve(ctx, c, grpcListener, httpListener)
		close(done)
	}()
	t.Cleanup(func() {
		cancel()
		select {
		case <-done:
		case <-time.After(10 * time.Second):
			t.Error("MCP Edge did not stop")
		}
		_ = grpcListener.Close()
		_ = httpListener.Close()
	})
	awaitHTTPReady(t, edgeURL+"/readyz", done)
	return edgeURL, grpcListener.Addr().String()
}

func awaitHTTPReady(t *testing.T, readyURL string, done <-chan error) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), callTimeout)
	defer cancel()
	ticker := time.NewTicker(50 * time.Millisecond)
	defer ticker.Stop()
	for {
		request, err := http.NewRequestWithContext(ctx, http.MethodGet, readyURL, nil)
		if err != nil {
			t.Fatal(err)
		}
		response, requestErr := http.DefaultClient.Do(request)
		if requestErr == nil {
			_ = response.Body.Close()
			if response.StatusCode == http.StatusNoContent {
				return
			}
		}
		select {
		case serveErr := <-done:
			t.Fatalf("MCP Edge exited before readiness: %v", serveErr)
		case <-ctx.Done():
			t.Fatalf("MCP Edge did not become ready: %v", requestErr)
		case <-ticker.C:
		}
	}
}

func authorizationFetcher(
	t *testing.T, connectionClient connection_servicepb.ConnectionServiceClient, operatorToken string,
	identity auth.Identity, httpClient *http.Client,
) mcpauth.AuthorizationCodeFetcher {
	t.Helper()
	client := *httpClient
	client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	load := func(ctx context.Context, rawURL string) (*http.Response, error) {
		request, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
		if err != nil {
			return nil, err
		}
		return client.Do(request)
	}
	return func(ctx context.Context, args *mcpauth.AuthorizationArgs) (*mcpauth.AuthorizationResult, error) {
		response, err := load(ctx, args.URL)
		if err != nil {
			return nil, err
		}
		if response.StatusCode != http.StatusFound {
			body, _ := io.ReadAll(response.Body)
			_ = response.Body.Close()
			return nil, fmt.Errorf("Edge authorization answered %s: %s", response.Status, body)
		}
		consent, err := url.Parse(response.Header.Get("Location"))
		_ = response.Body.Close()
		if err != nil {
			return nil, err
		}
		handle, found := strings.CutPrefix(consent.Fragment, "/connection-enrollments/")
		if !found || handle == "" {
			return nil, fmt.Errorf("authorization redirected to %q without a Connection enrollment", consent)
		}
		operatorCtx := withOperator(ctx, operatorToken)
		preview, err := connectionClient.PreviewConnectionEnrollment(operatorCtx,
			&connection_servicepb.PreviewConnectionEnrollmentRequest{Handle: handle})
		if err != nil {
			return nil, err
		}
		decision, err := connectionClient.DecideConnectionEnrollment(operatorCtx, &connection_servicepb.DecideConnectionEnrollmentRequest{
			Handle: handle, ExpectedVersion: preview.GetVersion(), Decision: &connection_servicepb.DecideConnectionEnrollmentRequest_Allow{
				Allow: &connection_servicepb.EnrollmentAllow{
					IdentityUid: &identity.UID,
					Connection: &connection_servicepb.EnrollmentAllow_NewConnection{
						NewConnection: &connection_servicepb.NewConnection{DisplayName: "external MCP test Connection"},
					},
				},
			},
		})
		if err != nil {
			return nil, err
		}
		if decision.GetRedirectUrl() == "" {
			return nil, errors.New("Connection consent returned no upstream authorization URL")
		}
		upstreamResponse, err := load(ctx, decision.GetRedirectUrl())
		if err != nil {
			return nil, err
		}
		callback := upstreamResponse.Header.Get("Location")
		_ = upstreamResponse.Body.Close()
		if upstreamResponse.StatusCode != http.StatusFound || callback == "" {
			return nil, fmt.Errorf("upstream authorization answered %s without a callback", upstreamResponse.Status)
		}
		callbackResponse, err := load(ctx, callback)
		if err != nil {
			return nil, err
		}
		clientRedirect := callbackResponse.Header.Get("Location")
		_ = callbackResponse.Body.Close()
		if callbackResponse.StatusCode != http.StatusFound || clientRedirect == "" {
			return nil, fmt.Errorf("Edge callback answered %s without a client redirect", callbackResponse.Status)
		}
		answer, err := url.Parse(clientRedirect)
		if err != nil {
			return nil, err
		}
		return &mcpauth.AuthorizationResult{
			Code: answer.Query().Get("code"), State: answer.Query().Get("state"), Iss: answer.Query().Get("iss"),
		}, nil
	}
}

func withOperator(ctx context.Context, bearer string) context.Context {
	return metadata.AppendToOutgoingContext(ctx, "authorization", "Bearer "+bearer)
}

func testToolPeer(group, target, uri, service string) *peertlsconfig.ToolPeer {
	title := "Test " + group
	return &peertlsconfig.ToolPeer{
		Group: &group, Title: &title, Target: &target, ServerUri: &uri, Service: &service,
		RefreshInterval: durationpb.New(time.Minute), RefreshTimeout: durationpb.New(10 * time.Second), RequestTimeout: durationpb.New(30 * time.Second),
	}
}

func waitForDirectTool(t *testing.T, ctx context.Context, session *mcp.ClientSession, name string) *mcp.ListToolsResult {
	t.Helper()
	for {
		catalog, err := session.ListTools(ctx, nil)
		if err != nil {
			t.Fatalf("waiting for %s: %v", name, err)
		}
		if toolListed(catalog.Tools, name) {
			return catalog
		}
		time.Sleep(25 * time.Millisecond)
	}
}

func toolListed(tools []*mcp.Tool, name string) bool {
	for _, tool := range tools {
		if tool.Name == name {
			return true
		}
	}
	return false
}

func toolNames(tools []*mcp.Tool) []string {
	names := make([]string, 0, len(tools))
	for _, tool := range tools {
		names = append(names, tool.Name)
	}
	return names
}

func actionListed(page map[string]any, group, name string) bool {
	actions, _ := page["actions"].([]any)
	for _, item := range actions {
		action, _ := item.(map[string]any)
		if action["group"] == group && action["name"] == name {
			return true
		}
	}
	return false
}

// Both inventory scenarios grant one rule. The profile test also needs its specific authority.
func waitForAutoApproval(t *testing.T, ctx context.Context, session *mcp.ClientSession, profile string) {
	t.Helper()
	ticker := time.NewTicker(100 * time.Millisecond)
	defer ticker.Stop()
	for {
		view := callToolJSON(t, session, "get_action_policy", map[string]any{"include_fields": []string{"synced", "auto_approve_if"}})
		rules, _ := view["auto_approve_if"].([]any)
		if view["synced"] == true && len(rules) == 1 {
			entry, _ := rules[0].(map[string]any)
			rule, _ := entry["policy"].(map[string]any)
			if profile == "" || rule["execution_profile_id"] == profile {
				return
			}
		}
		select {
		case <-ctx.Done():
			t.Fatalf("auto-approval policy (profile %q) was not ready: %v", profile, view)
		case <-ticker.C:
		}
	}
}

func callToolJSON(t *testing.T, session *mcp.ClientSession, name string, arguments map[string]any) map[string]any {
	t.Helper()
	result := callToolResult(t, session, name, arguments)
	for _, content := range result.Content {
		textContent, ok := content.(*mcp.TextContent)
		if !ok {
			continue
		}
		var value map[string]any
		if err := json.Unmarshal([]byte(textContent.Text), &value); err == nil {
			return value
		}
	}
	t.Fatalf("tool %s returned no JSON object: %v", name, result.Content)
	return nil
}

func callToolResult(t *testing.T, session *mcp.ClientSession, name string, arguments map[string]any) *mcp.CallToolResult {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), callTimeout)
	defer cancel()
	result, err := session.CallTool(ctx, &mcp.CallToolParams{Name: name, Arguments: arguments})
	if err != nil {
		t.Fatalf("MCP tool %s: %v", name, err)
	}
	if result.IsError {
		for _, item := range result.Content {
			if message, ok := item.(*mcp.TextContent); ok {
				t.Log(message.Text)
			}
		}
		t.Fatalf("MCP tool %s returned an error", name)
	}
	return result
}

func hasText(result *mcp.CallToolResult, want string) bool {
	for _, content := range result.Content {
		textContent, ok := content.(*mcp.TextContent)
		if ok && strings.Contains(textContent.Text, want) {
			return true
		}
	}
	return false
}
