package main

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/action_service/actionconfig"
	"github.com/agentydragon/ducktape/agentplane/action_service/internal/admission/catalog"
	"github.com/agentydragon/ducktape/agentplane/action_service/testing/settingstest"
	"github.com/agentydragon/ducktape/agentplane/identity/auth/listener"
	"github.com/agentydragon/ducktape/agentplane/identity/auth/listener/listenerconfig"
	"google.golang.org/protobuf/proto"
	"k8s.io/client-go/rest"
)

// withSettings is c with its own copy of the settings, which change leaves as it wants them.
func withSettings(c config, change func(*actionconfig.Settings)) config {
	c.settings = proto.CloneOf(c.settings)
	change(c.settings)
	return c
}

// spiffeAuth is a listener that admits SVIDs, without the files a server would need.
var spiffeAuth = &listenerconfig.Listener{Auth: []*listenerconfig.Auth{{Mode: new(listener.SPIFFE), CaFile: new("/test/client-ca")}}}

func groupsFromYAML(t *testing.T, source string) *catalog.Catalog {
	t.Helper()
	settings, err := settingstest.ActionGroups(source, nil)
	if err != nil {
		t.Fatal(err)
	}
	groups, err := catalog.New(settings.GetActionGroups(), nil, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	return groups
}

func TestRuntimeLoadsKubernetesOnlyForConfiguredFeatures(t *testing.T) {
	remoteMCP := testConfig()
	remoteMCP.actionGroups = groupsFromYAML(t, `test-mcp:
    title: Test MCP
    description: Remote MCP server
    executor:
      executor_kind: EXECUTOR_KIND_MCP
      description: Remote server
      config:
        transport: streamable-http
        url: http://127.0.0.1:12345/mcp
        auth: none
`)
	loadCalls := 0
	d, err := runtimeDeps(remoteMCP, func() (*rest.Config, error) {
		loadCalls++
		return nil, errors.New("Kubernetes must not be loaded")
	})
	if err != nil || loadCalls != 0 || d.Kube != nil || d.PushTransport == nil {
		t.Fatalf("remote MCP dependencies = %+v, %v; kube loads = %d", d, err, loadCalls)
	}
	if remoteMCP.needsKubernetes() {
		t.Fatal("remote MCP-only configuration needs Kubernetes")
	}
	orchestration := remoteMCP
	orchestration.actionGroups = groupsFromYAML(t, `test-orchestration:
    title: Test orchestration
    description: EnvironmentService executor
    executor:
      executor_kind: EXECUTOR_KIND_ORCHESTRATION_V1
      description: EnvironmentService executor
      namespace: test-agentplane
`)
	if orchestration.needsKubernetes() {
		t.Fatal("an orchestration_v1 group needs Kubernetes")
	}
	if withSettings(remoteMCP, func(s *actionconfig.Settings) {
		s.CallerServiceAccountNamespaces = []string{"test-agentplane"}
	}).needsKubernetes() {
		t.Fatal("a service-only listener needs Kubernetes for unused workload namespaces")
	}

	t.Run("workload SVIDs without Kubernetes", func(t *testing.T) {
		c := withSettings(remoteMCP, func(s *actionconfig.Settings) {
			s.Rpc = spiffeAuth
			s.CallerServiceAccountNamespaces = []string{"test-agentplane"}
		})
		loadCalls = 0
		d, err := runtimeDeps(c, func() (*rest.Config, error) {
			loadCalls++
			return nil, errors.New("workload SVID resolution must not load Kubernetes")
		})
		if err != nil || loadCalls != 0 || d.Kube != nil {
			t.Fatalf("workload resolver dependencies = %+v, %v; kube loads = %d", d, err, loadCalls)
		}
		if c.needsKubernetes() {
			t.Fatal("workload SVID resolution needs Kubernetes")
		}
	})

	for name, source := range map[string]string{
		"Pod executor": `test-pod:
    title: Test Pod
    description: Kubernetes executor
    executor:
      executor_kind: EXECUTOR_KIND_POD
      description: Kubernetes executor
      namespace: test-agentplane
      templates: {test-template: test-template}
`,
	} {
		t.Run(name, func(t *testing.T) {
			c := remoteMCP
			c.actionGroups = groupsFromYAML(t, source)
			if !c.needsKubernetes() {
				t.Fatal("Kubernetes-backed executor did not require Kubernetes")
			}
			loadCalls = 0
			_, err := runtimeDeps(c, func() (*rest.Config, error) {
				loadCalls++
				return nil, errors.New("Kubernetes unavailable")
			})
			if err == nil || loadCalls != 1 {
				t.Fatalf("runtimeDeps error = %v, kube loads = %d; want failed dependency load", err, loadCalls)
			}
		})
	}

	serviceOnly := withSettings(remoteMCP, func(s *actionconfig.Settings) { s.Rpc = spiffeAuth })
	if _, err := gate(serviceOnly, deps{}, nil, nil, nil); err != nil {
		t.Fatalf("service-only SVID gate without Kubernetes: %v", err)
	}
}

func TestKubernetesBackedExecutorsFailClosedWithoutKubernetes(t *testing.T) {
	pod := groupsFromYAML(t, `test-pod:
    title: Test Pod
    description: Kubernetes executor
    executor:
      executor_kind: EXECUTOR_KIND_POD
      description: Kubernetes executor
      namespace: test-agentplane
      templates: {test-template: test-template}
`)
	if _, err := sandboxExecutors(t.Context(), pod, nil, time.Second, nil); err == nil || !strings.Contains(err.Error(), "requires Kubernetes") {
		t.Fatalf("sandboxExecutors without Kubernetes = %v; want fail closed", err)
	}
}
