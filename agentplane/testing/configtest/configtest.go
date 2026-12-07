package configtest

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func Load[T any](t *testing.T, prefix string, load func() (T, error), environ []string) (T, error) {
	t.Helper()
	for _, entry := range os.Environ() {
		name, _, _ := strings.Cut(entry, "=")
		if strings.HasPrefix(name, prefix) {
			t.Setenv(name, "")
		}
	}
	for _, entry := range environ {
		name, value, _ := strings.Cut(entry, "=")
		t.Setenv(name, value)
	}
	return load()
}

func WriteSettings(t *testing.T, contents string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "settings.yaml")
	if err := os.WriteFile(path, []byte(contents), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

// FileLoader exercises a service's real config loader with a temporary settings file.
// Per-call environment entries override the service's normal startup environment.
func FileLoader[T any](prefix string, load func() (T, error), defaults ...string) func(*testing.T, string, ...string) (T, error) {
	return func(t *testing.T, contents string, overrides ...string) (T, error) {
		t.Helper()
		env := append([]string{prefix + "CONFIG_FILE=" + WriteSettings(t, contents)}, defaults...)
		return Load(t, prefix, load, append(env, overrides...))
	}
}

// WithoutKubernetes clears in-cluster discovery and points kubeconfig at a missing file.
func WithoutKubernetes(t *testing.T) {
	t.Helper()
	t.Setenv("KUBERNETES_SERVICE_HOST", "")
	t.Setenv("KUBERNETES_SERVICE_PORT", "")
	t.Setenv("KUBECONFIG", filepath.Join(t.TempDir(), "missing-kubeconfig"))
}
