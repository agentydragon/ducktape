package main

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/action_service/internal/services"

	"github.com/agentydragon/ducktape/agentplane/action_service/actionconfig"
	"github.com/agentydragon/ducktape/agentplane/action_service/api/action_servicepb"
	"github.com/agentydragon/ducktape/agentplane/action_service/testing/settingstest"
	"github.com/agentydragon/ducktape/agentplane/proto/actionpb"

	"github.com/agentydragon/ducktape/agentplane/action_service/internal/admission/catalog"
	"github.com/agentydragon/ducktape/agentplane/action_service/internal/serviceexec"
	"github.com/agentydragon/ducktape/agentplane/action_service/internal/store"
	"github.com/agentydragon/ducktape/agentplane/action_service/internal/worker"
	"github.com/agentydragon/ducktape/agentplane/action_service/sandbox"
	"github.com/agentydragon/ducktape/agentplane/testing/kubeapiserver"
	"google.golang.org/grpc"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protodesc"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/types/descriptorpb"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

var kube *kubeapiserver.Server

// TestMain runs one API server for the sandbox groups' tests; each works in a namespace of its own.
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
		"test-group": {"title": "t", "description": "d", "executor": {"executor_kind": "EXECUTOR_KIND_MCP", "description": "e"},
			"actions": {"test-action": {"description": "d"}}},
		"test-offline": {"title": "t", "description": "d", "executor": {"executor_kind": "EXECUTOR_KIND_MCP", "description": "e"},
			"available": false, "actions": {"test-action": {"description": "d"}}},
		"test-unbound": {"title": "t", "description": "d", "executor": {"executor_kind": "EXECUTOR_KIND_MCP", "description": "e"},
			"actions": {"test-action": {"description": "d"}}}
	}`)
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
	settings, err := settingstest.ActionGroups(`{"threads":{"caller_profile_id":"self","title":"t","description":"d","available":true,"executor":{"executor_kind":"EXECUTOR_KIND_THREADS","description":"rpc"}}}`, map[string]*actionconfig.ExecutionProfile{
		"self": {ExecutionMode: new(action_servicepb.ExecutionProfileMode_EXECUTION_PROFILE_MODE_CALLER_IDENTITY), Description: new("Delegate caller")},
	})
	if err != nil {
		t.Fatal(err)
	}
	groups, err := catalog.New(settings.GetActionGroups(), settings.GetExecutionProfiles(), time.Second)
	if err != nil {
		t.Fatal(err)
	}
	cfg := config{actionGroups: groups}
	group, _ := groups.Group("threads")
	service := services.ByGroup(cfg.settings)["threads"]
	cache := newSchemaCache(cfg, "threads", group, service, serviceexec.Connections{Delegated: new(grpc.ClientConn)}, nil)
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
	desc := serviceexec.Local(service.API)
	add(desc.ParentFile())
	unprofiled := *group
	unprofiled.CallerProfileID = ""
	withoutCaller := newSchemaCache(cfg, "threads", &unprofiled, service, serviceexec.Connections{}, nil)
	if _, err := withoutCaller.build(files); err == nil || !strings.Contains(err.Error(), "no delegated connection") {
		t.Fatalf("offering unprofiled Actions without a caller connection: %v", err)
	}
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
	before := resolve("read_thread")
	if len(before.Aliases) != 1 || before.Aliases[0] != "ReadThread" {
		t.Fatalf("reflected RPC alias = %v, want ReadThread", before.Aliases)
	}
	if alias := resolve("ReadThread"); alias.RPCMethod != before.RPCMethod || alias.CanonicalName != "read_thread" {
		t.Fatalf("RPC alias resolved to a different Action: %+v", alias)
	}
	changed := groups.Changed()
	if before.Arguments == nil || before.Arguments != resolve("read_thread").Arguments {
		t.Fatal("unchanged schema rebuilt")
	}
	select {
	case <-changed:
		t.Fatal("unchanged descriptor woke watches")
	default:
	}
	offline = true
	if _, _, err := groups.Resolve(t.Context(), "threads", "read_thread"); !errors.Is(err, catalog.ErrUnavailable) {
		t.Fatalf("offline: %v", err)
	}
	if observed, _ := groups.Group("threads"); observed.ObservedActions != nil {
		t.Fatal("failed reflection left stale watch snapshot")
	}
	offline = false
	resolve("read_thread")
	changed = groups.Changed()
	method := files.File[0].Service[desc.Index()].Method[desc.Methods().ByName("ReadThread").Index()]
	method.Name = proto.String("FetchThread")
	changedAction := resolve("fetch_thread")
	if changedAction.Arguments == before.Arguments {
		t.Fatal("stale validator")
	}
	if len(changedAction.Aliases) != 1 || changedAction.Aliases[0] != "FetchThread" || resolve("FetchThread").RPCMethod != changedAction.RPCMethod {
		t.Fatalf("renamed method alias did not resolve to one Action: %+v", changedAction)
	}
	select {
	case <-changed:
	default:
		t.Fatal("descriptor rename did not wake watches")
	}
	observed, _ := groups.Group("threads")
	if _, ok := observed.ObservedActions["fetch_thread"]; !ok {
		t.Fatal("watch snapshot missing renamed action")
	}
	if _, _, err := groups.Resolve(t.Context(), "threads", "read_thread"); !errors.Is(err, catalog.ErrUnknownAction) {
		t.Fatalf("removed method: %v", err)
	}
	// A newly annotated method needs neither a direct_tools entry nor an Action override.
	current := observed.Current(t.Context())
	if pin := current.DirectTools["fetch_thread"]; pin == nil || *pin != "self" {
		t.Fatalf("missing caller pin: %v", current.DirectTools)
	}
	// Restore only the public Action name. An old approval must not invoke FetchThread.
	annotation := proto.GetExtension(method.Options, actionpb.E_Action).(*actionpb.Action)
	annotation.Name = "read_thread"
	snapshot, err := cache.current(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	self, _ := groups.Profile("self")
	req := store.ExecutionRequest{Action: store.ActionIdentity{Group: "threads", Name: "read_thread"}, RPCMethod: before.RPCMethod, ExecutionProfile: &self}
	if !supportsAuthority(groups, snapshot.actions["read_thread"], &self) {
		t.Fatal("caller mode unexpectedly unavailable")
	}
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
	req.RPCMethod = snapshot.actions["read_thread"].RPCMethod
	req.Action.Name = "FetchThread"
	acceptedAlias, err := snapshot.attempt(t.Context(), groups, req)
	if err != nil || acceptedAlias.Error == nil || acceptedAlias.Error.GetKind() != action_servicepb.ExecutionErrorKind_EXECUTION_ERROR_KIND_CALLER_IDENTITY_UNAVAILABLE {
		t.Fatalf("current alias with its stored RPC pin was rejected: %+v %v", acceptedAlias, err)
	}
	req.Action.Name = "read_thread"
	remote := snapshot
	snapshot = &serviceSnapshot{actions: map[string]catalog.ActionDefinition{"read_thread": {AllowedProfiles: []string{"self"}}}}
	rejected()
	snapshot = remote
	req.ExecutionProfile = nil
	rejected()
	method.InputType = proto.String(".missing.Type")
	if group.Current(t.Context()).Available {
		t.Fatal("invalid schema served stale catalog")
	}
}

func TestSubscriptionRPCNamesRemainCompatibilityAliases(t *testing.T) {
	settings, err := settingstest.ActionGroups(`{
		"sessions": {
			"title": "Sessions", "description": "Manage inbox subscriptions",
			"executor": {"executor_kind": "EXECUTOR_KIND_SESSION_DISPATCHER", "description": "Session Dispatcher"}
		}
	}`, nil)
	if err != nil {
		t.Fatal(err)
	}
	service := services.ByGroup(settings)["sessions"]
	executor, err := service.Compile("sessions", serviceexec.Local(service.API), serviceexec.Connections{}, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	actions := executor.Actions()
	for _, tc := range []struct{ legacy, rpc string }{
		{"list_subscriptions", "ListSubscriptions"},
		{"get_subscription", "GetSubscription"},
	} {
		definition, offered := actions[tc.legacy]
		if !offered || len(definition.Aliases) != 1 || definition.Aliases[0] != tc.rpc {
			t.Errorf("%s = %+v, want one %s RPC alias", tc.legacy, definition, tc.rpc)
		}
		if _, duplicate := actions[tc.rpc]; duplicate {
			t.Errorf("%s appeared as a duplicate discovery Action", tc.rpc)
		}
		canonical, alias, found := catalog.FindAction(actions, tc.rpc)
		if !found || canonical != tc.legacy || alias.RPCMethod != definition.RPCMethod {
			t.Errorf("%s resolved to %q / %+v, want %s with the same method pin", tc.rpc, canonical, alias, tc.legacy)
		}
	}
}
