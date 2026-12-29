package main

import (
	"fmt"
	"sync/atomic"
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/action_service/internal/admission/catalog"
	"github.com/agentydragon/ducktape/agentplane/action_service/testing/settingstest"
	"github.com/agentydragon/ducktape/agentplane/identity/auth"
	"github.com/agentydragon/ducktape/agentplane/testing/kubeapiserver"
	"github.com/agentydragon/ducktape/agentplane/testing/listenertest"
	corev1 "k8s.io/api/core/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
)

// namespaces numbers the namespaces tests work in.
var namespaces atomic.Int32

func newCatalog(t *testing.T, document string) *catalog.Catalog {
	t.Helper()
	settings, err := settingstest.ActionGroups(document, nil)
	if err != nil {
		t.Fatal(err)
	}
	groups, err := catalog.New(settings.GetActionGroups(), nil, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	return groups
}

// sandboxNamespace is a namespace of kube's holding the test template, whose Pod has the egress sidecar, or not.
func sandboxNamespace(t *testing.T, kube *kubeapiserver.Server, sidecar bool) string {
	t.Helper()
	namespace := fmt.Sprintf("sandbox-test-%d", namespaces.Add(1))
	if _, err := kube.ServiceAccount(t.Context(), auth.Account{Namespace: namespace, Name: "test-caller"}); err != nil {
		t.Fatal(err)
	}
	containers := []corev1.Container{{Name: "workspace", Image: "registry.test/unused"}}
	if sidecar {
		containers = append(containers, corev1.Container{Name: "egress-sidecar", Image: "registry.test/unused"})
	}
	_, err := kube.Clientset.CoreV1().PodTemplates(namespace).Create(t.Context(), &corev1.PodTemplate{
		ObjectMeta: metav1.ObjectMeta{Name: "test-template"},
		Template: corev1.PodTemplateSpec{Spec: corev1.PodSpec{
			AutomountServiceAccountToken: new(false), Containers: containers,
		}},
	}, metav1.CreateOptions{})
	if err != nil {
		t.Fatal(err)
	}
	return namespace
}

// sandboxGroups is a sandbox group over namespace offering directTools, beside an MCP group whose server refuses
// every connection.
func sandboxGroups(t *testing.T, namespace, directTools string) *catalog.Catalog {
	t.Helper()
	refusing := listenertest.RefusingAddress(t)
	return newCatalog(t, `{
		"test-sandbox": {"title": "t", "description": "d", "direct_tools": `+directTools+`,
			"executor": {"executor_kind": "EXECUTOR_KIND_POD", "description": "e", "namespace": "`+namespace+`",
				"templates": {"test-template": "the test box"}, "max_timeout": "1800s"}},
		"test-mcp": {"title": "t", "description": "d", "executor": {"executor_kind": "EXECUTOR_KIND_MCP", "description": "e",
			"config": {"transport": "streamable-http", "url": "http://`+refusing+`/mcp", "auth": "none"}}}
	}`)
}
