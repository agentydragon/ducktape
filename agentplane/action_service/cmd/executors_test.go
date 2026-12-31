package main

import (
	"context"
	"errors"
	"maps"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/action_service/actionconfig"
	"github.com/agentydragon/ducktape/agentplane/action_service/api/action_servicepb"
	serviceexectest "github.com/agentydragon/ducktape/agentplane/action_service/testing/serviceexec"
	"github.com/agentydragon/ducktape/agentplane/action_service/testing/settingstest"

	"github.com/agentydragon/ducktape/agentplane/action_service/internal/admission/catalog"
	"github.com/agentydragon/ducktape/agentplane/action_service/internal/serviceexec"
	"github.com/agentydragon/ducktape/agentplane/action_service/internal/store"
	"github.com/agentydragon/ducktape/agentplane/action_service/internal/worker"
	"github.com/agentydragon/ducktape/agentplane/action_service/sandbox"
	dispatcherpb "github.com/agentydragon/ducktape/agentplane/controlplane/session_dispatcher/api/session_dispatcherpb"
	"github.com/agentydragon/ducktape/agentplane/grpc/discovery"
	historypb "github.com/agentydragon/ducktape/agentplane/history_service/api/history_servicepb"
	"github.com/agentydragon/ducktape/agentplane/testing/grpcserver"
	"github.com/agentydragon/ducktape/agentplane/testing/kubeapiserver"
	"github.com/agentydragon/ducktape/agentplane/thread_service/api/threadspb"
	"google.golang.org/grpc"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protodesc"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/types/descriptorpb"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

var kube *kubeapiserver.Server

// TestMain runs one API server for the sandbox groups' tests; each works in a namespace of its own.
// testEndpoint is the grpc_endpoints entry the tests' groups name. Each test supplies its connections.
const testEndpoint = `grpc_endpoints:
  test-endpoint:
    target: test-endpoint:8080
    request_timeout: 5s
    tls: {ca_file: /test/ca.pem, server_uri: "spiffe://agentplane/history-ingress", cert_file: /test/actions.crt, key_file: /test/actions.key, client_uri: "spiffe://agentplane/actions"}
`

func testProfiles() map[string]*actionconfig.ExecutionProfile {
	return map[string]*actionconfig.ExecutionProfile{
		"self": {ExecutionMode: new(action_servicepb.ExecutionProfileMode_EXECUTION_PROFILE_MODE_CALLER_IDENTITY), Description: new("Delegate caller")},
		"svc":  {ExecutionMode: new(action_servicepb.ExecutionProfileMode_EXECUTION_PROFILE_MODE_ACTION_SERVICE), Description: new("Actions SVID")},
	}
}

func TestMain(m *testing.M) {
	os.Exit(kubeapiserver.Run(m, func(started *kubeapiserver.Server) error {
		kube = started
		return nil
	}))
}

type unusedExecutor struct{}

func (*unusedExecutor) Execute(context.Context, store.ExecutionRequest, *worker.Lease) (store.ExecutionOutcome, error) {
	panic("routing runs no Execution")
}

func TestAnActionRoutesToItsGroupsExecutorWhileTheCatalogOffersIt(t *testing.T) {
	groups := newCatalog(t, `{
		"test-group": {"title": "t", "description": "d", "executor": {"executor_kind": "EXECUTOR_KIND_MCP", "description": "e"}},
		"test-offline": {"title": "t", "description": "d", "executor": {"executor_kind": "EXECUTOR_KIND_MCP", "description": "e"},
			"available": false},
		"test-unbound": {"title": "t", "description": "d", "executor": {"executor_kind": "EXECUTOR_KIND_MCP", "description": "e"}}
	}`)
	for _, group := range groups.Groups() {
		group.Actions["test-action"] = catalog.ActionDefinition{Description: "d"}
	}
	executor := &unusedExecutor{}
	router := executors{catalog: groups, byGroup: map[string]worker.Executor{"test-group": executor, "test-offline": executor}}
	for _, route := range []struct {
		group, action string
		// runs is whether the Execution goes to the executor rather than failing as unsupported.
		runs, ready bool
	}{
		{"test-group", "test-action", true, true},
		{"test-group", "test-unknown", false, false},
		{"test-offline", "test-action", true, false},
		{"test-unbound", "test-action", false, false},
		{"test-unknown", "test-action", false, false},
	} {
		got, ready := router.Route(store.ActionIdentity{Group: route.group, Name: route.action})
		if (got == executor) != route.runs || (got == nil) == route.runs || ready != route.ready {
			t.Errorf("Route(%s/%s) = %v, %v; want it run = %v, ready = %v", route.group, route.action, got, ready,
				route.runs, route.ready)
		}
	}
}

func TestKubernetesBackedExecutorsRequireKubernetes(t *testing.T) {
	if _, err := sandboxExecutors(t.Context(), sandboxGroups(t, "test-agentplane", `[]`), nil, time.Second, nil); err == nil || !strings.Contains(err.Error(), "requires Kubernetes") {
		t.Fatalf("sandboxExecutors without Kubernetes = %v; want fail closed", err)
	}
}

func TestASandboxGroupOffersTheSandboxActionsAndRunsThem(t *testing.T) {
	groups := sandboxGroups(t, sandboxNamespace(t, kube, true), `["create"]`)
	byGroup, err := sandboxExecutors(t.Context(), groups, kube.Config, time.Second, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, bound := byGroup["test-mcp"]; bound || len(byGroup) != 1 {
		t.Errorf("executors are bound to %v, want the sandbox group alone", byGroup)
	}
	router := executors{catalog: groups, byGroup: byGroup}
	if executor, ready := router.Route(store.ActionIdentity{Group: "test-sandbox", Name: "create"}); executor == nil || !ready {
		t.Errorf("create routes to %v, %t; want the sandbox group's executor, ready", executor, ready)
	}
}

func TestAStartupCheckRefusesASandboxGroup(t *testing.T) {
	unsafe := func(err error) bool {
		var refusal *sandbox.TemplateError
		return errors.As(err, &refusal)
	}
	for _, test := range []struct {
		name           string
		automountToken bool
		directTools    string
		refused        func(error) bool
	}{
		{"whose template exposes a ServiceAccount token", true, "[]", unsafe},
		{"whose direct tools name an Action it does not offer", false, `["create", "test-unoffered"]`, func(err error) bool { return err != nil }},
	} {
		t.Run(test.name, func(t *testing.T) {
			namespace := sandboxNamespace(t, kube, false)
			if test.automountToken {
				templates := kube.Clientset.CoreV1().PodTemplates(namespace)
				template, err := templates.Get(t.Context(), "test-template", metav1.GetOptions{})
				if err != nil {
					t.Fatal(err)
				}
				template.Template.Spec.AutomountServiceAccountToken = &test.automountToken
				if _, err := templates.Update(t.Context(), template, metav1.UpdateOptions{}); err != nil {
					t.Fatal(err)
				}
			}
			groups := sandboxGroups(t, namespace, test.directTools)
			if byGroup, err := sandboxExecutors(t.Context(), groups, kube.Config, time.Second, nil); !test.refused(err) {
				t.Errorf("sandboxExecutors() = %v, %v; want it refused", byGroup, err)
			}
		})
	}
}

type pushResult struct{ result string }

func (p pushResult) Execute(context.Context, store.ExecutionRequest, *worker.Lease) (store.ExecutionOutcome, error) {
	return store.ExecutionOutcome{State: store.ExecutionSucceeded, Result: []byte(p.result)}, nil
}

func TestGitHubHintIsLossyAndPreservesExecution(t *testing.T) {
	hints := make(githubHints, 1)
	executor := hintingExecutor{contracts: map[string]string{"push_files": "github.push_files"}, hints: hints}
	request := store.ExecutionRequest{Action: store.ActionIdentity{Name: "push_files"}, Arguments: []byte(`{"owner":"owner","repo":"repo","branch":"work/test"}`)}
	run := func(result string) {
		t.Helper()
		executor.Executor = pushResult{result}
		outcome, err := executor.Execute(t.Context(), request, nil)
		if err != nil || outcome.State != store.ExecutionSucceeded || string(outcome.Result) != result {
			t.Fatalf("changed outcome: %+v %v", outcome, err)
		}
	}
	run(`{"isError":true}`)
	if len(hints) != 0 {
		t.Fatal("tool error emitted a hint")
	}
	run(`{"content":[]}`)
	run(`{"content":[]}`) // The observer has not consumed the first hint.
	select {
	case hint := <-hints:
		if hint.GetBranch() != "work/test" || hint.GetRepository().GetName() != "repo" {
			t.Fatal(hint)
		}
	default:
		t.Fatal("missing push hint")
	}
}

func TestReflectedActionRefresh(t *testing.T) {
	settings, err := settingstest.Settings(`action_groups:
  threads:
    title: t
    description: d
    caller_profile_id: self
    service_profile_id: svc
    executor: {executor_kind: EXECUTOR_KIND_GRPC, description: rpc, endpoint: test-endpoint, service: agentplane.thread_service.api.threads.ThreadService}
`+testEndpoint, testProfiles())
	if err != nil {
		t.Fatal(err)
	}
	groups, err := catalog.New(settings.GetActionGroups(), settings.GetExecutionProfiles())
	if err != nil {
		t.Fatal(err)
	}
	cfg := config{settings: settings, actionGroups: groups}
	group, _ := groups.Group("threads")
	endpoint := grpcEndpoint{connections: serviceexec.Connections{Service: new(grpc.ClientConn)}, timeout: time.Second}
	cache := reflectedSchemaCache(cfg, "threads", group, group.Executor.(catalog.ServiceBinding).Service, endpoint)
	group.Discover = cache.discover
	// Simulate fresh replies, including the files imported by the service.
	files := new(descriptorpb.FileDescriptorSet)
	seen := map[string]bool{}
	var add func(protoreflect.FileDescriptor)
	add = func(file protoreflect.FileDescriptor) {
		if seen[file.Path()] {
			return
		}
		seen[file.Path()] = true
		files.File = append(files.File, protodesc.ToFileDescriptorProto(file))
		for i := 0; i < file.Imports().Len(); i++ {
			add(file.Imports().Get(i).FileDescriptor)
		}
	}
	desc := serviceexectest.Local(&threadspb.ThreadService_ServiceDesc)
	add(desc.ParentFile())
	var offline bool
	cache.fetch = func(context.Context) (*descriptorpb.FileDescriptorSet, error) {
		if offline {
			return nil, errors.New("offline")
		}
		return proto.CloneOf(files), nil
	}
	resolve := func(name string) catalog.ActionDefinition {
		t.Helper()
		_, action, err := groups.Resolve(t.Context(), "threads", name)
		if err != nil {
			t.Fatal(err)
		}
		return action
	}
	before := resolve("ReadThread")
	if _, _, err := groups.Resolve(t.Context(), "threads", "read_thread"); !errors.Is(err, catalog.ErrUnknownAction) {
		t.Fatalf("legacy alias remained discoverable: %v", err)
	}
	changed := groups.Changed()
	if before.Arguments == nil || before.Arguments != resolve("ReadThread").Arguments {
		t.Fatal("unchanged schema rebuilt")
	}
	select {
	case <-changed:
		t.Fatal("unchanged descriptor woke watches")
	default:
	}
	offline = true
	if _, _, err := groups.Resolve(t.Context(), "threads", "ReadThread"); !errors.Is(err, catalog.ErrUnavailable) {
		t.Fatalf("offline: %v", err)
	}
	if observed, _ := groups.Group("threads"); observed.ObservedActions != nil {
		t.Fatal("failed reflection left stale watch snapshot")
	}
	offline = false
	resolve("ReadThread")
	changed = groups.Changed()
	method := files.File[0].Service[desc.Index()].Method[desc.Methods().ByName("ReadThread").Index()]
	method.Name = proto.String("FetchThread")
	changedAction := resolve("FetchThread")
	if changedAction.Arguments == before.Arguments {
		t.Fatal("stale validator")
	}
	if _, _, err := groups.Resolve(t.Context(), "threads", "fetch_thread"); !errors.Is(err, catalog.ErrUnknownAction) {
		t.Fatalf("renamed method legacy alias remained discoverable: %v", err)
	}
	select {
	case <-changed:
	default:
		t.Fatal("descriptor rename did not wake watches")
	}
	observed, _ := groups.Group("threads")
	if _, ok := observed.ObservedActions["FetchThread"]; !ok {
		t.Fatal("watch snapshot missing renamed action")
	}
	if _, _, err := groups.Resolve(t.Context(), "threads", "ReadThread"); !errors.Is(err, catalog.ErrUnknownAction) {
		t.Fatalf("removed method: %v", err)
	}
	// Offers are service-only, and an approval under the caller profile no longer runs.
	current := observed.Current(t.Context())
	if len(current.DirectTools) != 0 || !slices.Equal(current.Actions["FetchThread"].AllowedProfiles, []string{"svc"}) {
		t.Fatalf("unexpected RPC offer: %v", current.DirectTools)
	}
	// An approval for the previous RPC name must not invoke FetchThread.
	snapshot, err := cache.current(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	self, _ := groups.Profile("self")
	svc, _ := groups.Profile("svc")
	if snapshot.supportsAuthority(groups, snapshot.actions["FetchThread"], self) || !snapshot.supportsAuthority(groups, snapshot.actions["FetchThread"], svc) {
		t.Fatal("caller profile still runs, or the service profile does not")
	}
	req := store.ExecutionRequest{Action: store.ActionIdentity{Group: "threads", Name: "FetchThread"}, RPCMethod: before.RPCMethod, ExecutionProfile: svc}
	rejected := func() {
		t.Helper()
		outcome, err := snapshot.attempt(t.Context(), groups, req)
		if err != nil || outcome.Error.GetKind() != action_servicepb.ExecutionErrorKind_EXECUTION_ERROR_KIND_REJECTED {
			t.Fatalf("expected rejection before invocation: %+v %v", outcome, err)
		}
	}
	rejected()
	// Neither side of a local/unary substitution may inherit an approval.
	req.RPCMethod = ""
	rejected()
	req.RPCMethod = snapshot.actions["FetchThread"].RPCMethod
	// The request has no arguments, so it stops at decoding: past the pin and authority checks, before any call.
	acceptedCanonical, err := snapshot.attempt(t.Context(), groups, req)
	if err != nil || acceptedCanonical.Error == nil || acceptedCanonical.Error.GetKind() != action_servicepb.ExecutionErrorKind_EXECUTION_ERROR_KIND_INVALID_ARGUMENTS {
		t.Fatalf("current RPC name with its stored RPC pin was rejected: %+v %v", acceptedCanonical, err)
	}
	req.Action.Name = "FetchThread"
	remote := snapshot
	snapshot = &serviceSnapshot{actions: map[string]catalog.ActionDefinition{"FetchThread": {AllowedProfiles: []string{"self"}}}}
	rejected()
	snapshot = remote
	req.ExecutionProfile = nil
	rejected()
	method.InputType = proto.String(".missing.Type")
	if group.Current(t.Context()).Available {
		t.Fatal("invalid schema served stale catalog")
	}
}

func TestAHandWrittenServiceGroupResolvesWithoutReflection(t *testing.T) {
	settings, err := settingstest.Settings(`action_groups:
  history_wait:
    title: t
    description: d
    caller_profile_id: self
    service_profile_id: svc
    executor: {executor_kind: EXECUTOR_KIND_HISTORY_WAIT, description: local, endpoint: test-endpoint}
`+testEndpoint, testProfiles())
	if err != nil {
		t.Fatal(err)
	}
	groups, err := catalog.New(settings.GetActionGroups(), settings.GetExecutionProfiles())
	if err != nil {
		t.Fatal(err)
	}
	cfg := config{settings: settings, actionGroups: groups}
	group, _ := groups.Group("history_wait")
	// An unconnected endpoint: a hand-written group must never read reflection.
	endpoint := grpcEndpoint{connections: serviceexec.Connections{Service: new(grpc.ClientConn)}, timeout: time.Second}
	if _, err := endpointGroup(cfg, "history_wait", group, group.Executor.(catalog.ServiceBinding), endpoint); err != nil {
		t.Fatal(err)
	}
	if group.Discover != nil {
		t.Fatal("history waits should be offered at startup")
	}
	current := group.Current(t.Context())
	if !current.Available || len(current.Actions) != 1 {
		t.Fatalf("history_wait offered %v, available=%v", slices.Collect(maps.Keys(current.Actions)), current.Available)
	}
	wait := current.Actions["wait_for_turn"]
	if wait.RPCMethod != "" || !slices.Equal(wait.AllowedProfiles, []string{"self", "svc"}) {
		t.Fatalf("wait_for_turn = method %q profiles %v", wait.RPCMethod, wait.AllowedProfiles)
	}
	if pin := current.DirectTools["wait_for_turn"]; pin == nil || *pin != "self" {
		t.Fatalf("wait_for_turn direct tool pinned to %v", pin)
	}
}

func TestGroupsServeAnEndpointsServiceUnderTheirOwnKeysAndTitles(t *testing.T) {
	server := grpc.NewServer()
	historypb.RegisterHistoryServiceServer(server, historypb.UnimplementedHistoryServiceServer{})
	if err := discovery.Register(server, &historypb.HistoryService_ServiceDesc); err != nil {
		t.Fatal(err)
	}
	conn := grpcserver.ConnectInMemory(t, server)
	settings, err := settingstest.Settings(`action_groups:
  first:
    title: First History
    description: The first mount.
    caller_profile_id: self
    service_profile_id: svc
    executor: {executor_kind: EXECUTOR_KIND_GRPC, description: rpc, endpoint: test-endpoint, service: agentplane.history_service.HistoryService}
  second:
    title: Second History
    description: The second mount.
    caller_profile_id: self
    service_profile_id: svc
    executor: {executor_kind: EXECUTOR_KIND_GRPC, description: rpc, endpoint: test-endpoint, service: agentplane.history_service.HistoryService}
  history_wait:
    title: Waits
    description: Hand-written waits.
    caller_profile_id: self
    service_profile_id: svc
    executor: {executor_kind: EXECUTOR_KIND_HISTORY_WAIT, description: local, endpoint: test-endpoint}
`+testEndpoint, testProfiles())
	if err != nil {
		t.Fatal(err)
	}
	groups, err := catalog.New(settings.GetActionGroups(), settings.GetExecutionProfiles())
	if err != nil {
		t.Fatal(err)
	}
	cfg := config{settings: settings, actionGroups: groups}
	endpoint := grpcEndpoint{connections: serviceexec.Connections{Delegated: conn, Service: conn}, timeout: 5 * time.Second}
	for key, group := range groups.Groups() {
		if _, err := endpointGroup(cfg, key, group, group.Executor.(catalog.ServiceBinding), endpoint); err != nil {
			t.Fatal(err)
		}
	}
	for key, title := range map[string]string{"first": "First History", "second": "Second History"} {
		group, summary, err := groups.Resolve(t.Context(), key, "GetSessionSummary")
		if err != nil {
			t.Fatal(err)
		}
		if group.Title != title || group.Executor.(catalog.ServiceBinding).Kind != action_servicepb.ExecutorKind_EXECUTOR_KIND_GRPC {
			t.Fatalf("%s group = %q %+v", key, group.Title, group.Executor)
		}
		if !slices.Equal(summary.AllowedProfiles, []string{"svc"}) || summary.RPCMethod != historypb.HistoryService_GetSessionSummary_FullMethodName {
			t.Fatalf("%s GetSessionSummary = method %q profiles %v", key, summary.RPCMethod, summary.AllowedProfiles)
		}
		if pin := group.DirectTools["GetSessionSummary"]; pin != nil {
			t.Fatalf("%s GetSessionSummary direct tool pinned to %v", key, pin)
		}
	}
	wait, _ := groups.Group("history_wait")
	if current := wait.Current(t.Context()); !slices.Equal(slices.Collect(maps.Keys(current.Actions)), []string{"wait_for_turn"}) {
		t.Fatalf("history_wait offered %v", slices.Collect(maps.Keys(current.Actions)))
	}
}

func TestSubscriptionRPCNamesAreCanonicalAndRejectLegacyNames(t *testing.T) {
	executor := serviceexec.NewGroup(serviceexec.Connections{})
	if err := executor.AddUnaryMethods(serviceexectest.Local(&dispatcherpb.SessionDispatcherService_ServiceDesc), time.Second); err != nil {
		t.Fatal(err)
	}
	actions := executor.Actions()
	for _, tc := range []struct{ legacy, rpc string }{
		{"create_subscription", "CreateSubscription"},
		{"list_subscriptions", "ListSubscriptions"},
		{"get_subscription", "GetSubscription"},
		{"renew_subscription", "RenewSubscription"},
		{"cancel_subscription", "CancelSubscription"},
	} {
		definition, offered := actions[tc.rpc]
		if !offered || !strings.HasSuffix(definition.RPCMethod, "/"+tc.rpc) {
			t.Errorf("%s = %+v, want canonical Action", tc.rpc, definition)
		}
		if _, duplicate := actions[tc.legacy]; duplicate {
			t.Errorf("%s appeared as a duplicate discovery Action", tc.legacy)
		}
		if _, found := actions[tc.legacy]; found {
			t.Errorf("legacy %s resolved as an Action", tc.legacy)
		}
	}
	for _, tc := range []struct{ legacy, rpc string }{
		{"append_mailbox_message", "AppendMailboxMessage"},
		{"get_mailbox_message", "GetMailboxMessage"},
	} {
		definition, offered := actions[tc.rpc]
		if !offered || !strings.HasSuffix(definition.RPCMethod, "/"+tc.rpc) {
			t.Errorf("%s = %+v, want canonical Action", tc.rpc, definition)
		}
		if _, found := actions[tc.legacy]; found {
			t.Errorf("legacy %s resolved as an Action", tc.legacy)
		}
	}
}
