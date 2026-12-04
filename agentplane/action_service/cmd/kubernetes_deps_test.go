package main

import (
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/action_service/internal/admission/catalog"
	"github.com/agentydragon/ducktape/agentplane/identity/auth/listener"
	"gopkg.in/yaml.v3"
	"k8s.io/client-go/rest"
)

func groupsFromYAML(t *testing.T, source string) *catalog.Catalog {
	t.Helper()
	var settings catalog.Settings
	if err := yaml.Unmarshal([]byte(source), &settings); err != nil {
		t.Fatal(err)
	}
	groups, err := catalog.New(settings, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	return groups
}

func TestRuntimeLoadsKubernetesOnlyForConfiguredFeatures(t *testing.T) {
	remoteMCP := defaultConfig()
	remoteMCP.ActionGroups = groupsFromYAML(t, `test-mcp:
    title: Test MCP
    description: Remote MCP server
    executor:
      kind: mcp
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
	serviceOnly := remoteMCP
	serviceOnly.CallerServiceAccountNamespaces = []string{"test-agentplane"}
	if serviceOnly.RPC.HasSPIFFE() || serviceOnly.needsKubernetes() {
		t.Fatal("a service-only listener needs Kubernetes for unused workload namespaces")
	}

	policyServiceReader := remoteMCP
	policyServiceReader.RPC.Auth = []*listener.SPIFFEAuth{{CAFile: "/test/client-ca"}}
	policyServiceReader.CallerServiceAccountNamespaces = []string{"test-agentplane"}
	policyServiceReader.ResolveWorkloadsViaPolicyService = true
	loadCalls = 0
	d, err = runtimeDeps(policyServiceReader, func() (*rest.Config, error) {
		loadCalls++
		return nil, errors.New("PolicyService-backed workload resolution must not load Kubernetes")
	})
	if err != nil || loadCalls != 0 || d.Kube != nil {
		t.Fatalf("PolicyService workload resolver dependencies = %+v, %v; kube loads = %d", d, err, loadCalls)
	}
	if policyServiceReader.needsKubernetes() {
		t.Fatal("PolicyService-backed workload resolver needs Kubernetes")
	}

	for name, source := range map[string]string{
		"Pod executor": `test-pod:
    title: Test Pod
    description: Kubernetes executor
    executor:
      kind: pod
      description: Kubernetes executor
      namespace: test-agentplane
      templates: {test-template: test-template}
`,
		"orchestration executor": `test-orchestration:
    title: Test orchestration
    description: Kubernetes executor
    executor:
      kind: orchestration_v1
      description: Kubernetes executor
      namespace: test-agentplane
`,
	} {
		t.Run(name, func(t *testing.T) {
			c := remoteMCP
			c.ActionGroups = groupsFromYAML(t, source)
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

	serviceOnly = remoteMCP
	serviceOnly.RPC.Auth = []*listener.SPIFFEAuth{{CAFile: "/test/client-ca"}}
	if _, err := gate(serviceOnly, deps{}, nil, nil, nil); err != nil {
		t.Fatalf("service-only SVID gate without Kubernetes: %v", err)
	}

	verified := serviceOnly
	verified.CallerServiceAccountNamespaces = []string{"test-agentplane"}
	if !verified.needsKubernetes() {
		t.Fatal("workload SVID verification did not require Kubernetes")
	}
	loadCalls = 0
	if _, err := runtimeDeps(verified, func() (*rest.Config, error) {
		loadCalls++
		return nil, errors.New("direct workload reader requires Kubernetes")
	}); err == nil || loadCalls != 1 {
		t.Fatalf("direct workload reader runtimeDeps error = %v, kube loads = %d; want failed dependency load", err, loadCalls)
	}
	if _, err := gate(verified, deps{}, nil, nil, nil); err == nil || !strings.Contains(err.Error(), "require Kubernetes") {
		t.Fatalf("workload SVID gate without Kubernetes = %v; want fail closed", err)
	}
}

func TestKubernetesBackedExecutorsFailClosedWithoutKubernetes(t *testing.T) {
	pod := groupsFromYAML(t, `test-pod:
    title: Test Pod
    description: Kubernetes executor
    executor:
      kind: pod
      description: Kubernetes executor
      namespace: test-agentplane
      templates: {test-template: test-template}
`)
	if _, err := sandboxExecutors(t.Context(), pod, nil, time.Second, nil); err == nil || !strings.Contains(err.Error(), "requires Kubernetes") {
		t.Fatalf("sandboxExecutors without Kubernetes = %v; want fail closed", err)
	}

	orches := groupsFromYAML(t, `test-orchestration:
    title: Test orchestration
    description: Kubernetes executor
    executor:
      kind: orchestration_v1
      description: Kubernetes executor
      namespace: test-agentplane
`)
	if _, err := orchestrationExecutors(orches, nil, nil, nil, nil, nil, 30*time.Second, time.Second); err == nil || !strings.Contains(err.Error(), "requires Kubernetes") {
		t.Fatalf("orchestrationExecutors without Kubernetes = %v; want fail closed", err)
	}
}
