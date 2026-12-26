package main

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/action_service/internal/store"
	"github.com/agentydragon/ducktape/agentplane/action_service/internal/worker"
	"github.com/agentydragon/ducktape/agentplane/action_service/sandbox"
	"github.com/agentydragon/ducktape/agentplane/testing/kubeapiserver"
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

func TestAnOrchestrationGroupOffersItsActionsAndRunsThem(t *testing.T) {
	groups := newCatalog(t, `{
		"test-orchestration": {"title": "t", "description": "d", "direct_tools": ["launch_sandbox"],
			"executor": {"executor_kind": "EXECUTOR_KIND_ORCHESTRATION_V1", "description": "e", "namespace": "test-agentplane"}},
		"test-unknown-tool": {"title": "t", "description": "d", "direct_tools": ["test-unoffered"],
			"executor": {"executor_kind": "EXECUTOR_KIND_ORCHESTRATION_V1", "description": "e", "namespace": "test-agentplane"}}
	}`)
	if _, err := orchestrationExecutors(groups, nil, nil, 30*time.Second, time.Second); err == nil {
		t.Error("a group whose direct tools name an Action it does not offer was accepted")
	}
	groups = newCatalog(t, `{"test-orchestration": {"hidden_actions":["submit_input"], "title": "t", "description": "d", "direct_tools": ["launch_sandbox"],
		"executor": {"executor_kind": "EXECUTOR_KIND_ORCHESTRATION_V1", "description": "e", "namespace": "test-agentplane"}}}`)
	if _, err := orchestrationExecutors(groups, nil, nil, 30*time.Second, time.Second); err == nil || !strings.Contains(err.Error(), "hidden_actions names Action submit_input") {
		t.Errorf("hiding a retired broker Action returned %v, want an unknown hidden Action error", err)
	}
	groups = newCatalog(t, `{"test-orchestration": {"hidden_actions":["list_launch_presets"], "title": "t", "description": "d", "direct_tools": ["launch_sandbox"],
		"executor": {"executor_kind": "EXECUTOR_KIND_ORCHESTRATION_V1", "description": "e", "namespace": "test-agentplane"}}}`)
	byGroup, err := orchestrationExecutors(groups, nil, nil, 30*time.Second, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	router := executors{catalog: groups, byGroup: byGroup}
	if executor, ready := router.Route(store.ActionIdentity{Group: "test-orchestration", Name: "launch_sandbox"}); executor == nil || !ready {
		t.Errorf("launch_sandbox routes to %v, %t; want the orchestration group's executor, ready", executor, ready)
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
