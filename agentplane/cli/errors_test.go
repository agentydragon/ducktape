package cli

import (
	"context"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"strings"
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/action_service/api/action_servicepb"
	"github.com/agentydragon/ducktape/agentplane/cli/internal/invocation"
	"github.com/agentydragon/ducktape/agentplane/egress/diagnostics"
	"github.com/agentydragon/ducktape/agentplane/testing/listenertest"
	rpcCode "google.golang.org/genproto/googleapis/rpc/code"
	"google.golang.org/genproto/googleapis/rpc/errdetails"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/types/known/durationpb"
)

func TestGRPCFailuresMapToExitCodes(t *testing.T) {
	cases := []struct {
		name     string
		code     codes.Code
		wantExit int
	}{
		{"invalid argument", codes.InvalidArgument, invocation.ExitRefused},
		{"unauthenticated", codes.Unauthenticated, invocation.ExitRefused},
		{"permission denied", codes.PermissionDenied, invocation.ExitRefused},
		{"not found", codes.NotFound, invocation.ExitNotFound},
		{"already exists", codes.AlreadyExists, invocation.ExitConflict},
		{"aborted", codes.Aborted, invocation.ExitConflict},
		{"rate limited", codes.ResourceExhausted, invocation.ExitTransient},
		{"unavailable", codes.Unavailable, invocation.ExitTransient},
		{"deadline exceeded", codes.DeadlineExceeded, invocation.ExitTransient},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			fake, endpoint := newActionFake(t)
			fake.getRequest = func(context.Context, *action_servicepb.GetActionRequestRequest) (*action_servicepb.GetActionRequestResponse, error) {
				return nil, status.Error(tc.code, "test service refusal")
			}
			code, stdout, stderr := invoke(actionsEnv(endpoint), "actions", "get", missingID)
			if code != tc.wantExit || stdout != "" || fake.count("GetActionRequest") != 1 {
				t.Fatalf("exit %d, stdout %q, calls %+v; want exit %d after one RPC", code, stdout, fake.callLog(), tc.wantExit)
			}
			got := errorOf(t, stderr)
			if got.Code != rpcCode.Code_name[int32(tc.code)] || got.Source != "grpc" || !strings.Contains(got.Message, "test service refusal") {
				t.Errorf("envelope %+v; want %s from service with its gRPC status", got, tc.code)
			}
			if tc.code == codes.DeadlineExceeded && !strings.Contains(got.Message, "/agentplane.action_service.ActionService/GetActionRequest") {
				t.Errorf("deadline error does not name the RPC: %q", got.Message)
			}
		})
	}
}

func TestGRPCRetryInfoBecomesRetryAfterSeconds(t *testing.T) {
	fake, endpoint := newActionFake(t)
	fake.getRequest = func(context.Context, *action_servicepb.GetActionRequestRequest) (*action_servicepb.GetActionRequestResponse, error) {
		st, err := status.New(codes.ResourceExhausted, "slow down").WithDetails(&errdetails.RetryInfo{RetryDelay: durationpb.New(7 * time.Second)})
		if err != nil {
			return nil, err
		}
		return nil, st.Err()
	}
	code, _, stderr := invoke(actionsEnv(endpoint), "actions", "get", missingID)
	got := errorOf(t, stderr)
	if code != invocation.ExitTransient || got.Code != "RESOURCE_EXHAUSTED" || got.RetryAfterSeconds == nil || *got.RetryAfterSeconds != 7 {
		t.Errorf("exit %d, envelope %+v; want transient with a 7-second retry delay", code, got)
	}
}

func TestUnreachableServiceExitsTransient(t *testing.T) {
	endpoint := "http://" + listenertest.RefusingAddress(t)
	code, stdout, stderr := invoke(actionsEnv(endpoint), "actions", "get", missingID)
	got := errorOf(t, stderr)
	if code != invocation.ExitTransient || stdout != "" || got.Code != "UNAVAILABLE" || got.Source != "grpc" {
		t.Errorf("exit %d, stdout %q, envelope %+v; want exit 3 with UNAVAILABLE from gRPC", code, stdout, got)
	}
}

func TestDeadlineExitsTransient(t *testing.T) {
	fake, endpoint := newActionFake(t)
	fake.getRequest = func(ctx context.Context, _ *action_servicepb.GetActionRequestRequest) (*action_servicepb.GetActionRequestResponse, error) {
		<-ctx.Done()
		return nil, status.FromContextError(ctx.Err()).Err()
	}
	code, stdout, stderr := invoke(actionsEnv(endpoint), "actions", "get", missingID, "--timeout", "0.2")
	got := errorOf(t, stderr)
	if code != invocation.ExitTransient || stdout != "" || got.Code != "DEADLINE_EXCEEDED" || fake.count("GetActionRequest") != 1 {
		t.Errorf("exit %d, stdout %q, envelope %+v; want deadline exceeded after one RPC", code, stdout, got)
	}
}

func proxySubprocessEnv(values map[string]string) []string {
	current := make([]string, 0, len(os.Environ())+len(values))
	for _, item := range os.Environ() {
		name, _, _ := strings.Cut(item, "=")
		if _, replaced := values[name]; !replaced {
			current = append(current, item)
		}
	}
	for name, value := range values {
		current = append(current, name+"="+value)
	}
	return current
}

func runProxyChild(t *testing.T, testName, endpoint, proxyURL string) {
	runProxyChildWithProxies(t, testName, endpoint, proxyURL, proxyURL)
}

func runProxyChildWithProxies(t *testing.T, testName, endpoint, httpProxyURL, httpsProxyURL string) {
	t.Helper()
	command := exec.Command(os.Args[0], "-test.run=^"+testName+"$")
	command.Env = proxySubprocessEnv(map[string]string{
		"AGENTPLANE_CLI_PROXY_CHILD":       "1",
		"AGENTPLANE_CLI_PROXY_ACTIONS_URL": endpoint,
		"HTTP_PROXY":                       httpProxyURL,
		"http_proxy":                       httpProxyURL,
		"HTTPS_PROXY":                      httpsProxyURL,
		"https_proxy":                      httpsProxyURL,
		"ALL_PROXY":                        "",
		"all_proxy":                        "",
		"NO_PROXY":                         "",
		"no_proxy":                         "",
	})
	output, err := command.CombinedOutput()
	if err != nil {
		t.Fatalf("proxy subprocess failed: %v\n%s", err, output)
	}
}

func TestGRPCClientUsesHTTPSProxyCONNECTForH2C(t *testing.T) {
	if os.Getenv("AGENTPLANE_CLI_PROXY_CHILD") == "1" {
		code, stdout, stderr := invoke(actionsEnv(os.Getenv("AGENTPLANE_CLI_PROXY_ACTIONS_URL")), "actions", "list")
		if code != 0 || stdout != "" || stderr != "" {
			t.Fatalf("exit %d, stdout %q, stderr %q", code, stdout, stderr)
		}
		return
	}

	fake, directEndpoint := newActionFake(t)
	destination := strings.TrimPrefix(directEndpoint, "http://")
	_, port, err := net.SplitHostPort(destination)
	if err != nil {
		t.Fatal(err)
	}
	target := "actions.test.invalid:" + port
	endpoint := "http://" + target
	connected := make(chan string, 1)
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodConnect {
			t.Errorf("proxy method %s, want CONNECT", r.Method)
			w.WriteHeader(http.StatusMethodNotAllowed)
			return
		}
		connected <- r.Host
		client, _, err := w.(http.Hijacker).Hijack()
		if err != nil {
			t.Errorf("hijack proxy connection: %v", err)
			return
		}
		defer client.Close()
		upstream, err := net.Dial("tcp", destination)
		if err != nil {
			t.Errorf("dial local gRPC server: %v", err)
			_, _ = io.WriteString(client, "HTTP/1.1 502 Bad Gateway\r\n\r\n")
			return
		}
		defer upstream.Close()
		if _, err := io.WriteString(client, "HTTP/1.1 200 Connection established\r\n\r\n"); err != nil {
			t.Errorf("write CONNECT response: %v", err)
			return
		}
		go func() { _, _ = io.Copy(upstream, client) }()
		_, _ = io.Copy(client, upstream)
	}))
	defer proxy.Close()
	unusedHTTPProxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Errorf("grpc-go selected HTTP_PROXY for an http Actions URL: %s %s", r.Method, r.URL)
		w.WriteHeader(http.StatusBadGateway)
	}))
	defer unusedHTTPProxy.Close()

	runProxyChildWithProxies(t, "TestGRPCClientUsesHTTPSProxyCONNECTForH2C", endpoint, unusedHTTPProxy.URL, proxy.URL)
	select {
	case got := <-connected:
		if got != target {
			t.Errorf("CONNECT target %q, want %q", got, target)
		}
	default:
		t.Fatal("grpc-go did not open the configured HTTP CONNECT proxy")
	}
	if fake.count("ListActionGroups") != 1 {
		t.Fatalf("gRPC server calls %+v; want ListActionGroups over CONNECT+h2c", fake.callLog())
	}
	for _, call := range fake.callLog() {
		if len(call.authorization) != 1 || call.authorization[0] != "Bearer "+testCredential {
			t.Errorf("authorization metadata %q; want the configured placeholder", call.authorization)
		}
	}
}

func TestGRPCConnectRefusalPreservesProxySourceAndReason(t *testing.T) {
	if os.Getenv("AGENTPLANE_CLI_PROXY_CHILD") == "1" {
		code, stdout, stderr := invoke(actionsEnv(os.Getenv("AGENTPLANE_CLI_PROXY_ACTIONS_URL")), "actions", "list")
		got := errorOf(t, stderr)
		if code != invocation.ExitTransient || stdout != "" || got.Source != "grpc" || !strings.Contains(got.Message, "no-rule") {
			t.Fatalf("exit %d, stdout %q, error %+v; want the egress CONNECT refusal", code, stdout, got)
		}
		return
	}

	connected := make(chan struct{}, 1)
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodConnect {
			t.Errorf("proxy method %s, want CONNECT", r.Method)
		}
		connected <- struct{}{}
		w.Header().Set(diagnostics.Header, diagnostics.Encode(diagnostics.Refusal{Source: diagnostics.Egress, Reason: "no-rule"}))
		w.WriteHeader(http.StatusForbidden)
	}))
	defer proxy.Close()
	endpoint := "http://actions.test.invalid:8080"
	runProxyChild(t, "TestGRPCConnectRefusalPreservesProxySourceAndReason", endpoint, proxy.URL)
	select {
	case <-connected:
	default:
		t.Fatal("grpc-go did not send CONNECT through the configured proxy")
	}
}

func TestGRPCConnectRefusalShowsEgressDetailInTransportMessage(t *testing.T) {
	if os.Getenv("AGENTPLANE_CLI_PROXY_CHILD") == "1" {
		code, _, stderr := invoke(actionsEnv(os.Getenv("AGENTPLANE_CLI_PROXY_ACTIONS_URL")), "actions", "list")
		got := errorOf(t, stderr)
		if code != invocation.ExitTransient || got.Source != "grpc" || (!strings.Contains(got.Message, diagnostics.DestinationConnect) || !strings.Contains(got.Message, diagnostics.ConnectionRefused)) {
			t.Fatalf("exit %d, error %+v; want CONNECT detail in transport message", code, got)
		}
		return
	}
	proxy := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set(diagnostics.Header, diagnostics.Encode(diagnostics.Refusal{Source: diagnostics.Egress, Reason: diagnostics.Unavailable, Stage: diagnostics.DestinationConnect, Cause: diagnostics.ConnectionRefused}))
		w.WriteHeader(http.StatusBadGateway)
	}))
	defer proxy.Close()
	runProxyChild(t, "TestGRPCConnectRefusalShowsEgressDetailInTransportMessage", "http://actions.test.invalid:8080", proxy.URL)
}

func TestCredentialIsSentAsBearerAndNeverPrinted(t *testing.T) {
	fake, endpoint := newActionFake(t)
	fake.getRequest = func(context.Context, *action_servicepb.GetActionRequestRequest) (*action_servicepb.GetActionRequestResponse, error) {
		return nil, status.Error(codes.Unauthenticated, "test refusal for Bearer "+testCredential)
	}
	env := listService(actionsEnv(endpoint), "history", "http://history.test.invalid")
	code, stdout, stderr := invoke(env, "actions", "get", missingID)
	got := errorOf(t, stderr)
	if code != invocation.ExitRefused || got.Code != "UNAUTHENTICATED" || got.Source != "grpc" || stdout != "" ||
		strings.Contains(stderr, testCredential) || strings.Contains(stderr, "history.test.invalid") ||
		!strings.Contains(got.Message, "actions, history") || !strings.Contains(got.Message, "/platform/rpc_troubleshooting.md") {
		t.Errorf("exit %d, stdout %q, error %+v; want auth diagnostics with route names and guide only", code, stdout, got)
	}
	for _, call := range fake.callLog() {
		if len(call.authorization) != 1 || call.authorization[0] != "Bearer "+testCredential {
			t.Errorf("authorization metadata = %q, want bearer placeholder", call.authorization)
		}
	}
}

func TestPolicyRefusalDoesNotSuggestRoutingTroubleshooting(t *testing.T) {
	fake, endpoint := newActionFake(t)
	fake.getRequest = func(context.Context, *action_servicepb.GetActionRequestRequest) (*action_servicepb.GetActionRequestResponse, error) {
		return nil, status.Error(codes.PermissionDenied, "test policy refusal for Bearer "+testCredential)
	}
	code, stdout, stderr := invoke(actionsEnv(endpoint), "actions", "get", missingID)
	got := errorOf(t, stderr)
	if code != invocation.ExitRefused || got.Code != "PERMISSION_DENIED" || stdout != "" ||
		got.Message != "test policy refusal for Bearer [redacted]" {
		t.Errorf("exit %d, stdout %q, error %+v; want the redacted policy refusal without route hints", code, stdout, got)
	}
}

func TestEachGroupNeedsItsOwnConfiguration(t *testing.T) {
	cases := []struct {
		args    []string
		missing string
	}{
		{[]string{"actions", "list"}, "lists no " + testServices["actions"]},
		{[]string{"rpc", "sessions"}, `lists no "sessions"`},
		{[]string{"rpc", "history"}, `lists no "history"`},
		{[]string{"notifications", "subscriptions"}, "lists no " + testServices["sessions"]},
		{[]string{"egress", "rules"}, "lists no " + testServices["egress_rules"]},
	}
	// Only the Environment Service is listed.
	const endpoint = "http://environments.test.invalid"
	env := listService(map[string]string{"AGENTPLANE_ENVIRONMENTS_CREDENTIAL": testCredential}, "environments", endpoint)
	for _, tc := range cases {
		code, stdout, stderr := invoke(env, append(tc.args)...)
		got := errorOf(t, stderr)
		if code != invocation.ExitUsage || stdout != "" || !strings.Contains(got.Message, tc.missing) ||
			!strings.Contains(got.Message, "/platform/rpc_troubleshooting.md") || !strings.Contains(got.Message, "environments") ||
			strings.Contains(stderr, testCredential) || strings.Contains(stderr, endpoint) {
			t.Errorf("%v: exit %d, stdout %q, error %+v; want exit 2 naming %s with route guidance", tc.args, code, stdout, got, tc.missing)
		}
	}
}

func TestServiceListIsReadBeforeAnyRPC(t *testing.T) {
	refusing := "http://" + listenertest.RefusingAddress(t)
	cases := map[string]struct {
		services string
		exit     int
	}{
		"unset":         {"", invocation.ExitUsage},
		"not ProtoJSON": {"sessions=" + refusing, invocation.ExitUsage},
		"no URL":        {`{"services":[{"name":"sessions","service":"` + testServices["sessions"] + `"}]}`, invocation.ExitUsage},
		// A list, so the CLI rather than the encoding refuses a name listed twice.
		"a name listed twice": {
			`{"services":[{"name":"sessions","service":"` + testServices["sessions"] + `","url":"` + refusing + `"},` +
				`{"name":"sessions","service":"` + testServices["sessions"] + `","url":"` + refusing + `"}]}`,
			invocation.ExitUsage,
		},
		// Environments keep the CLI they started with while the deployment adds fields.
		"a field from a newer deployment": {
			`{"services":[{"name":"sessions","service":"` + testServices["sessions"] + `","url":"` + refusing + `","addedLater":true}]}`,
			invocation.ExitTransient,
		},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			env := map[string]string{invocation.RPCServicesVariable: tc.services}
			code, stdout, stderr := invoke(env, "rpc", "sessions")
			if code != tc.exit || stdout != "" {
				t.Fatalf("exit %d, stdout %q, stderr %q; want exit %d", code, stdout, stderr, tc.exit)
			}
		})
	}
}

func TestUsageErrorsExitBeforeAnyActionRPC(t *testing.T) {
	fake, endpoint := newActionFake(t)
	cases := [][]string{
		{"actions", "get"},
		{"actions", "get", missingID, "--key", "k"},
		{"actions", "show", "no-slash"},
		{"actions", "submit", "g/a"},
		{"actions", "submit", "g/a", "--title", "t", "--arguments", "{not json"},
		{"actions", "submit", "g/a", "--title", "t", "--until", "decision"},
		{"actions", "wait", missingID, "--until", "never"},
		{"actions", "requests", "--limit", "-1"},
		{"actions", "events", missingID, "--after=-1"},
		{"actions", "requests", "--state", "not_a_state"},
	}
	for _, args := range cases {
		code, stdout, stderr := invoke(actionsEnv(endpoint), args...)
		if code != invocation.ExitUsage || stdout != "" || fake.count("ListActionGroups")+fake.count("GetAction") +
			+fake.count("GetActionPolicy") + fake.count("SubmitActionRequest") + fake.count("GetActionRequest") +
			+fake.count("WatchActionRequest") + fake.count("QueryActionRequests") + fake.count("ListActionRequestEvents") != 0 {
			t.Errorf("%v: exit %d, stdout %q, calls %+v, stderr %q; want exit 2 before any action RPC", args, code, stdout, fake.callLog(), stderr)
		}
	}
}

func TestWaitDeadlineUsesTheClientBudget(t *testing.T) {
	fake, endpoint := newActionFake(t)
	fake.getRequest = func(context.Context, *action_servicepb.GetActionRequestRequest) (*action_servicepb.GetActionRequestResponse, error) {
		return &action_servicepb.GetActionRequestResponse{ActionRequest: receiptAt(waitedID, action_servicepb.ActionState_ACTION_STATE_RUNNING)}, nil
	}
	fake.watchRequest = func(_ *action_servicepb.WatchActionRequestRequest, stream grpc.ServerStreamingServer[action_servicepb.WatchActionRequestResponse]) error {
		<-stream.Context().Done()
		return status.FromContextError(stream.Context().Err()).Err()
	}
	code, _, _ := invoke(actionsEnv(endpoint), "actions", "wait", waitedID, "--timeout", "0.2")
	if code != invocation.ExitDeadline {
		t.Errorf("exit %d; want deadline exit after a 0.2s budget", code)
	}
}
