package homeassistant_test

import (
	"context"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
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

func readyID(t *testing.T, c client.Client, resource *unstructured.Unstructured) string {
	t.Helper()
	var owner string
	err := wait.PollUntilContextTimeout(t.Context(), time.Second, 165*time.Second, true, func(ctx context.Context) (bool, error) {
		if t.Failed() {
			return false, context.Canceled
		}
		if err := c.Get(ctx, client.ObjectKeyFromObject(resource), resource); err != nil {
			return false, err
		}
		conditions, _, err := unstructured.NestedSlice(resource.Object, "status", "conditions")
		if err != nil {
			return false, err
		}
		for _, raw := range conditions {
			condition := raw.(object)
			if condition["type"] == "Ready" && condition["status"] == "True" {
				field := "userID"
				if resource.GetKind() == "Installation" {
					field = "ownerID"
				}
				owner, _, err = unstructured.NestedString(resource.Object, "status", "atProvider", field)
				return owner != "", err
			}
		}
		return false, nil
	})
	if err != nil {
		t.Fatalf("%s/%s did not become ready: %v; status: %v", resource.GetKind(), resource.GetName(), err, resource.Object["status"])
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
	// Seed loopback proxy trust on first boot. HA imports HTTP YAML as
	// pending; Installation has to confirm it before the trial expires.
	const configuration = `homeassistant:
  country: US
http:
  server_host: [127.0.0.1]
  trusted_proxies: [127.0.0.1/32]
  use_x_forwarded_for: true
`
	if err := os.WriteFile(filepath.Join(config, "configuration.yaml"), []byte(configuration), 0o600); err != nil {
		t.Fatal(err)
	}
	start(t, "HA_BIN", "--skip-pip", "-c", config)
	// Model the loopback Caddy sidecar, including on WebSocket upgrades.
	backend := &url.URL{Scheme: "http", Host: "127.0.0.1:8123"}
	proxy := httptest.NewServer(&httputil.ReverseProxy{Rewrite: func(r *httputil.ProxyRequest) {
		r.SetURL(backend)
		r.SetXForwarded()
		// The reader allows local logins only. Model a cluster caller.
		r.Out.Header.Set("X-Forwarded-For", "10.0.0.123")
	}})
	t.Cleanup(proxy.Close)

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
			"ownerUsername": "manager", "serverURL": proxy.URL, "clientID": proxy.URL + "/",
			"credentials": object{"source": "Secret", "secretRef": object{"name": "owner", "namespace": ns, "key": "password"}},
		},
	}}
	if err := c.Create(t.Context(), provider); err != nil {
		t.Fatal(err)
	}
	if err := c.Create(t.Context(), &corev1.Secret{
		ObjectMeta: metav1.ObjectMeta{Name: "reader-login", Namespace: ns},
		StringData: map[string]string{"password": "reader-test-password"},
	}); err != nil {
		t.Fatal(err)
	}
	const tokenKind = "LongLivedAccessToken"
	for _, fields := range []object{
		{"clientName": "missing", "secretName": "missing"},
		{"clientName": "both", "secretName": "both", "owner": true, "userRef": object{"name": "reader"}},
	} {
		invalid := crdtest.Resource(apiVersion, tokenKind, "invalid", fields)
		crdtest.RequireInvalid(t, c.Create(t.Context(), invalid))
	}
	reconcile := func(t *testing.T, policies ...any) []*unstructured.Unstructured {
		t.Helper()
		fields := object{"username": "reader"}
		if len(policies) == 0 {
			fields["passwordSecretRef"] = object{"name": "reader-login", "key": "password"}
		}
		resources := []*unstructured.Unstructured{
			crdtest.Resource(apiVersion, "Installation", "ha", object{
				"ownerDisplayName": "Manager", "timeZone": "America/Los_Angeles",
				"http": object{
					"useXForwardedFor": true,
					"trustedProxies":   []any{"127.0.0.1/32"},
					"serverHost":       []any{"127.0.0.1"},
				},
			}),
			crdtest.Resource(apiVersion, "User", "reader", fields),
			crdtest.Resource(apiVersion, tokenKind, "owner-test", object{"clientName": "owner-test", "secretName": "owner-token", "owner": true}),
			crdtest.Resource(apiVersion, tokenKind, "reader-test", object{"clientName": "reader-test", "secretName": "reader-token", "userRef": object{"name": "reader"}}),
		}
		start(t, "PROVIDER_BIN")
		var owner, reader string
		for i, r := range resources {
			spec := r.Object["spec"].(object)
			spec["providerConfigRef"] = object{"name": "ha", "kind": "ProviderConfig"}
			if len(policies) > 0 {
				spec["managementPolicies"] = policies
			}
			if err := c.Create(t.Context(), r); err != nil {
				t.Fatal(err)
			}
			id := readyID(t, c, r)
			switch i {
			case 0:
				owner = id
			case 1:
				reader = id
			case 2:
				if id != owner {
					t.Fatal("owner token identity mismatch")
				}
			case 3:
				if id != reader || id == owner {
					t.Fatal("reader token identity mismatch")
				}
			}
		}
		return resources
	}
	remove := func(t *testing.T, r *unstructured.Unstructured) {
		t.Helper()
		if err := c.Delete(t.Context(), r); err != nil {
			t.Fatal(err)
		}
		err := wait.PollUntilContextTimeout(t.Context(), 300*time.Millisecond, 20*time.Second, true, func(ctx context.Context) (bool, error) {
			err := c.Get(ctx, client.ObjectKeyFromObject(r), r)
			return apierrors.IsNotFound(err), client.IgnoreNotFound(err)
		})
		if err != nil {
			t.Fatalf("%s: %v finalizers=%v policies=%v status=%v", r.GetKind(), err, r.GetFinalizers(), r.Object["spec"].(object)["managementPolicies"], r.Object["status"])
		}
	}
	var owner, reader string
	var versions [2]string
	if !t.Run("Provision", func(t *testing.T) {
		resources := reconcile(t)
		owner = readyID(t, c, resources[0])
		reader = readyID(t, c, resources[1])
		before := tokenVersions(t, c)
		// Lose the reader Secret, then reconcile only its token.
		remove(t, resources[3])
		if err := c.Delete(t.Context(), &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Namespace: ns, Name: "reader-token"}}); err != nil {
			t.Fatal(err)
		}
		token := crdtest.Resource(apiVersion, tokenKind, "reader-test", object{})
		token.Object["spec"] = resources[3].Object["spec"]
		if err := c.Create(t.Context(), token); err != nil {
			t.Fatal(err)
		}
		if readyID(t, c, token) != reader {
			t.Fatal("repair replaced reader")
		}
		versions = tokenVersions(t, c)
		if versions[0] != before[0] || versions[1] == before[1] {
			t.Fatal("expected only reader Secret to change")
		}
		resources[3] = token
		for i := len(resources) - 1; i >= 0; i-- {
			remove(t, resources[i])
		}
	}) {
		return
	}
	if !t.Run("Adopt", func(t *testing.T) {
		resources := reconcile(t, "Observe")
		if readyID(t, c, resources[0]) != owner || readyID(t, c, resources[1]) != reader {
			t.Error("account IDs changed")
		}
		if got := tokenVersions(t, c); got != versions {
			t.Errorf("token Secret versions changed from %v to %v", versions, got)
		}
		for i := len(resources) - 1; i >= 0; i-- {
			remove(t, resources[i])
		}
	}) {
		return
	}
	t.Run("ManageExistingLogin", func(t *testing.T) {
		// Simulate adopting a reader whose old password is unknown. Force a fresh
		// token login to prove User applied the new password to the same account.
		var login corev1.Secret
		if err := c.Get(t.Context(), client.ObjectKey{Namespace: ns, Name: "reader-login"}, &login); err != nil {
			t.Fatal(err)
		}
		login.Data["password"] = []byte("replacement-test-password")
		if err := c.Update(t.Context(), &login); err != nil {
			t.Fatal(err)
		}
		if err := c.Delete(t.Context(), &corev1.Secret{ObjectMeta: metav1.ObjectMeta{Namespace: ns, Name: "reader-token"}}); err != nil {
			t.Fatal(err)
		}
		resources := reconcile(t)
		if readyID(t, c, resources[1]) != reader || readyID(t, c, resources[3]) != reader {
			t.Fatal("managed adoption replaced the reader")
		}
		if got := tokenVersions(t, c); got[0] != versions[0] || got[1] == versions[1] {
			t.Fatal("expected only the reader token to rotate on repair")
		}
	})
}
