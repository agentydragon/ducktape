// Package crdtest exercises generated provider CRDs against Kubernetes admission.
package crdtest

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/bazelbuild/rules_go/go/runfiles"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/client-go/rest"
	"sigs.k8s.io/controller-runtime/pkg/client"
	"sigs.k8s.io/controller-runtime/pkg/envtest"
)

const Namespace = "test"

type Server struct {
	Config *rest.Config
	Client client.Client
}

// Start installs the test's generated CRDs in a fresh control plane.
func Start(t *testing.T) *Server {
	t.Helper()
	binary, err := runfiles.Rlocation("envtest_kubernetes_linux_amd64/kube-apiserver")
	if err != nil {
		t.Fatal(err)
	}
	crds, err := runfiles.Rlocation(os.Getenv("CRD_DIR"))
	if err != nil {
		t.Fatal(err)
	}
	env := &envtest.Environment{
		BinaryAssetsDirectory: filepath.Dir(binary),
		CRDDirectoryPaths:     []string{crds},
		ErrorIfCRDPathMissing: true,
		UseExistingCluster:    new(false),
	}
	cfg, err := env.Start()
	t.Cleanup(func() {
		if err := env.Stop(); err != nil {
			t.Errorf("stop envtest: %v", err)
		}
	})
	if err != nil {
		t.Fatal(err)
	}
	c, err := client.New(cfg, client.Options{})
	if err != nil {
		t.Fatal(err)
	}
	if err := c.Create(t.Context(), &corev1.Namespace{ObjectMeta: metav1.ObjectMeta{Name: Namespace}}); err != nil {
		t.Fatal(err)
	}
	return &Server{Config: cfg, Client: c}
}

// Resource keeps the submitted fields untyped so even malformed specs reach admission.
func Resource(apiVersion, kind, name string, forProvider map[string]any) *unstructured.Unstructured {
	return &unstructured.Unstructured{Object: map[string]any{
		"apiVersion": apiVersion, "kind": kind,
		"metadata": map[string]any{"namespace": Namespace, "name": name},
		"spec":     map[string]any{"forProvider": forProvider},
	}}
}

// RequireInvalid distinguishes validation failures (422) from other API errors.
func RequireInvalid(t *testing.T, err error) {
	t.Helper()
	if !apierrors.IsInvalid(err) {
		t.Fatalf("expected Invalid (422), got %v", err)
	}
}
