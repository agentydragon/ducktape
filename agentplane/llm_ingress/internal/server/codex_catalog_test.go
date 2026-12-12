package server

import (
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const testCodexCatalog = `{"models":[{"slug":"test/route-a"},{"slug":"test/route-b"}]}`

func writeCodexCatalog(t *testing.T, contents string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "codex_models.json")
	if err := os.WriteFile(path, []byte(contents), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestCodexCatalogIsServedAuthenticatedAndSignalledOnResponses(t *testing.T) {
	caller := identityWorkload(t)
	backend := newFakeLiteLLM()
	backendServer := newBackendServer(t, backend)
	ingress := newConfiguredIngressTestServer(t, config{
		LiteLLMURL: backendServer.URL, LiteLLMKey: testBackendKey,
		CodexModelCatalogFile: writeCodexCatalog(t, testCodexCatalog),
	})
	client := ingress.client(t, caller.URI)

	catalogURL := ingress.URL + codexCatalogPath + "?client_version=0.0.0"
	catalog, catalogBody := request(t, client, http.MethodGet, catalogURL, "", http.Header{})
	anonymous := ingress.client(t, "")
	unauthenticated, _ := request(t, anonymous, http.MethodGet, catalogURL, "", http.Header{})
	post, _ := request(t, anonymous, http.MethodPost, ingress.URL+codexCatalogPath, "{}", http.Header{})
	responses, _ := request(t, client, http.MethodPost, ingress.URL+"/v1/responses", `{}`, http.Header{})
	messages, _ := request(t, client, http.MethodPost, ingress.URL+"/v1/messages", `{}`, http.Header{})

	etag := catalog.Header.Get("ETag")
	if catalog.StatusCode != http.StatusOK || string(catalogBody) != testCodexCatalog || etag == "" ||
		unauthenticated.StatusCode != http.StatusUnauthorized || post.StatusCode != http.StatusUnauthorized {
		t.Fatalf("catalog=%d %s etag=%q anonymous GET=%d POST=%d", catalog.StatusCode, catalogBody, etag, unauthenticated.StatusCode, post.StatusCode)
	}
	if got := responses.Header.Get("X-Models-Etag"); got != etag {
		t.Fatalf("X-Models-Etag on a Responses reply = %q, want the catalog ETag %q", got, etag)
	}
	if got := messages.Header.Get("X-Models-Etag"); got != "" {
		t.Fatalf("X-Models-Etag on a Messages reply = %q", got)
	}
	for _, got := range backend.snapshotRequests() {
		if strings.HasPrefix(got.path, "/agentplane/") {
			t.Fatalf("catalog request reached LiteLLM: %s", got.path)
		}
	}
}

func TestCodexCatalogEndpointWithoutCatalogIsNotForwarded(t *testing.T) {
	backend, ingress, client := newIngressFixture(t)

	catalog, _ := request(t, client, http.MethodGet, ingress.URL+codexCatalogPath, "", http.Header{})
	responses, _ := request(t, client, http.MethodPost, ingress.URL+"/v1/responses", `{}`, http.Header{})

	if catalog.StatusCode != http.StatusNotFound || responses.Header.Get("X-Models-Etag") != "" {
		t.Fatalf("catalog=%d X-Models-Etag=%q", catalog.StatusCode, responses.Header.Get("X-Models-Etag"))
	}
	for _, got := range backend.snapshotRequests() {
		if strings.HasPrefix(got.path, "/agentplane/") {
			t.Fatalf("catalog request reached LiteLLM: %s", got.path)
		}
	}
}

func TestCodexCatalogEtagFollowsContent(t *testing.T) {
	first, err := loadCodexCatalog(writeCodexCatalog(t, testCodexCatalog))
	if err != nil {
		t.Fatal(err)
	}
	same, err := loadCodexCatalog(writeCodexCatalog(t, testCodexCatalog))
	if err != nil {
		t.Fatal(err)
	}
	edited, err := loadCodexCatalog(writeCodexCatalog(t, `{"models":[{"slug":"test/route-a"}]}`))
	if err != nil {
		t.Fatal(err)
	}
	if first.etag != same.etag || first.etag == edited.etag {
		t.Fatalf("etags: first=%s same=%s edited=%s", first.etag, same.etag, edited.etag)
	}
}

func TestCodexCatalogRejectsWhatCodexWouldRefuse(t *testing.T) {
	for name, contents := range map[string]string{
		"not JSON":       `not json`,
		"no models":      `{"models":[]}`,
		"missing slug":   `{"models":[{"slug":"test/route-a"},{"display_name":"no slug"}]}`,
		"duplicate slug": `{"models":[{"slug":"test/route-a"},{"slug":"test/route-a"}]}`,
		"over 1 MiB":     `{"models":[{"slug":"test/route-a","base_instructions":"` + strings.Repeat("x", maxCodexCatalogBytes) + `"}]}`,
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := loadCodexCatalog(writeCodexCatalog(t, contents)); err == nil {
				t.Fatal("catalog was accepted")
			}
		})
	}
	if _, err := loadCodexCatalog(filepath.Join(t.TempDir(), "missing.json")); err == nil {
		t.Fatal("a missing file was accepted")
	}
}
