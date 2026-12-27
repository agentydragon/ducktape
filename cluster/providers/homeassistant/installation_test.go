package homeassistant_test

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"testing"
	"time"

	"github.com/agentydragon/ducktape/cluster/providers/crdtest"
	"github.com/bazelbuild/rules_go/go/runfiles"
	corev1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/util/wait"
	"sigs.k8s.io/controller-runtime/pkg/client"
)

type object = map[string]any

const (
	ns         = crdtest.Namespace
	apiVersion = "homeassistant.m.allegedly.works/v1alpha1"
	url        = "http://127.0.0.1:8123"
)

func start(t *testing.T, binary string, args ...string) {
	t.Helper()
	path, err := runfiles.Rlocation(os.Getenv(binary))
	if err != nil {
		t.Fatal(err)
	}
	log, err := os.OpenFile(filepath.Join(os.Getenv("TEST_UNDECLARED_OUTPUTS_DIR"), binary+".log"), os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { log.Close() })
	ctx, cancel := context.WithCancel(context.Background())
	cmd := exec.CommandContext(ctx, path, args...)
	cmd.Stdout, cmd.Stderr = log, log
	cmd.Cancel = func() error { return cmd.Process.Signal(syscall.SIGTERM) }
	cmd.WaitDelay = 10 * time.Second
	if err := cmd.Start(); err != nil {
		cancel()
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		err := cmd.Wait()
		if ctx.Err() == nil {
			t.Errorf("%s exited unexpectedly: %v", binary, err)
		}
	}()
	t.Cleanup(func() {
		cancel()
		<-done
	})
}

func readyOwner(t *testing.T, c client.Client, installation *unstructured.Unstructured) string {
	t.Helper()
	var owner string
	err := wait.PollUntilContextTimeout(t.Context(), time.Second, 165*time.Second, true, func(ctx context.Context) (bool, error) {
		if t.Failed() {
			return false, context.Canceled
		}
		if err := c.Get(ctx, client.ObjectKeyFromObject(installation), installation); err != nil {
			return false, err
		}
		conditions, _, err := unstructured.NestedSlice(installation.Object, "status", "conditions")
		if err != nil {
			return false, err
		}
		for _, raw := range conditions {
			condition := raw.(object)
			if condition["type"] == "Ready" && condition["status"] == "True" {
				owner, _, err = unstructured.NestedString(installation.Object, "status", "atProvider", "ownerID")
				return owner != "", err
			}
		}
		return false, nil
	})
	if err != nil {
		t.Fatalf("Installation did not become ready: %v; status: %v", err, installation.Object["status"])
	}
	return owner
}

func tokenVersions(t *testing.T, c client.Client) [2]string {
	t.Helper()
	var versions [2]string
	for i, name := range []string{"owner-token", "reader-token"} {
		var secret corev1.Secret
		if err := c.Get(t.Context(), client.ObjectKey{Namespace: ns, Name: name}, &secret); err != nil {
			t.Fatal(err)
		}
		versions[i] = secret.ResourceVersion
	}
	return versions
}

func TestInstallation(t *testing.T) {
	server := crdtest.Start(t)
	c := server.Client
	kubeconfig := filepath.Join(t.TempDir(), "kubeconfig")
	if err := os.WriteFile(kubeconfig, server.KubeConfig, 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("KUBECONFIG", kubeconfig)
	config := t.TempDir()
	if err := os.WriteFile(filepath.Join(config, "configuration.yaml"), []byte("homeassistant:\n  country: US\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	start(t, "HA_BIN", "--skip-pip", "-c", config)
	if err := c.Create(t.Context(), &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Name: "owner", Namespace: ns},
		StringData: map[string]string{"password": "test-only-password"},
	}); err != nil {
		t.Fatal(err)
	}
	provider := &unstructured.Unstructured{Object: object{
		"apiVersion": apiVersion, "kind": "ProviderConfig",
		"metadata": object{"name": "ha", "namespace": ns},
		"spec": object{
			"serverURL": url, "clientID": url + "/",
			"credentials": object{"source": "Secret", "secretRef": object{"name": "owner", "namespace": ns, "key": "password"}},
		},
	}}
	if err := c.Create(t.Context(), provider); err != nil {
		t.Fatal(err)
	}
	installation := func(t *testing.T, policies ...any) *unstructured.Unstructured {
		t.Helper()
		resource := crdtest.Resource(apiVersion, "Installation", "ha", object{
			"ownerUsername": "manager", "ownerDisplayName": "Manager", "timeZone": "America/Los_Angeles",
			"tokens": []any{
				object{"clientName": "owner-test", "secretName": "owner-token"},
				object{"clientName": "reader-test", "secretName": "reader-token", "readOnlyUser": "reader"},
			},
		})
		spec := resource.Object["spec"].(object)
		spec["providerConfigRef"] = object{"name": "ha", "kind": "ProviderConfig"}
		spec["managementPolicies"] = policies
		if err := c.Create(t.Context(), resource); err != nil {
			t.Fatal(err)
		}
		start(t, "PROVIDER_BIN")
		return resource
	}
	var owner string
	var versions [2]string
	if !t.Run("Provision", func(t *testing.T) {
		resource := installation(t, "Observe", "Create", "Update")
		owner = readyOwner(t, c, resource)
		versions = tokenVersions(t, c)
		if err := c.Delete(t.Context(), resource); err != nil {
			t.Fatal(err)
		}
		err := wait.PollUntilContextTimeout(t.Context(), 300*time.Millisecond, 20*time.Second, true, func(ctx context.Context) (bool, error) {
			err := c.Get(ctx, client.ObjectKeyFromObject(resource), resource)
			return apierrors.IsNotFound(err), client.IgnoreNotFound(err)
		})
		if err != nil {
			t.Fatal(err)
		}
	}) {
		return
	}

	// Only HA and the API server survive the restart. The new provider must discover the existing owner and tokens.
	t.Run("Adopt", func(t *testing.T) {
		resource := installation(t, "Observe")
		if got := readyOwner(t, c, resource); got != owner {
			t.Errorf("owner ID changed from %q to %q", owner, got)
		}
		if got := tokenVersions(t, c); got != versions {
			t.Errorf("token Secret versions changed from %v to %v", versions, got)
		}
	})
}
