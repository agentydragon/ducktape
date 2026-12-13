package cli

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func guideEnv(t *testing.T) map[string]string {
	t.Helper()
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/index.md", "/actions/recovery.md", "/egress/credentials.md", "/notifications/inbox_handling.md":
			_, _ = fmt.Fprintf(w, "# page %s", r.URL.Path)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(server.Close)
	return map[string]string{"AGENTPLANE_DOCS_URL": server.URL}
}

func TestGuideUsesServiceAndSupportsJSON(t *testing.T) {
	env := guideEnv(t)
	code, stdout, stderr := invoke(env, "guide")
	if code != 0 || stderr != "" || !strings.Contains(stdout, "/index.md") {
		t.Fatalf("index exit=%d stdout=%q stderr=%q", code, stdout, stderr)
	}
	code, stdout, stderr = invoke(env, "--json", "guide", "/actions/recovery.md")
	if code != 0 || stderr != "" {
		t.Fatalf("JSON exit=%d stderr=%q", code, stderr)
	}
	guide := decodeObject(t, stdout)
	if guide["path"] != "/actions/recovery.md" || !strings.Contains(guide["markdown"].(string), "/actions/recovery.md") {
		t.Fatalf("guide = %#v", guide)
	}
	code, _, _ = invoke(env, "guide", "../secrets")
	if code != 2 {
		t.Errorf("unsafe guide exit %d", code)
	}
}
