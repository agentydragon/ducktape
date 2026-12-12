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
		case "/actions/llms.txt", "/actions/recovery.md", "/actions/session_delegation.md", "/actions/action_lifecycle.md", "/actions/kubernetes.md", "/egress/llms.txt", "/egress/credentials.md", "/notifications/inbox_handling.md":
			_, _ = fmt.Fprintf(w, "# page %s", r.URL.Path)
		default:
			http.NotFound(w, r)
		}
	}))
	t.Cleanup(server.Close)
	return map[string]string{"AGENTPLANE_DOCS_URL": server.URL}
}

func TestActionsGuideUsesServiceAndSupportsJSON(t *testing.T) {
	env := guideEnv(t)
	code, stdout, stderr := invoke(env, "actions", "guide")
	if code != 0 || stderr != "" || !strings.Contains(stdout, "/actions/llms.txt") {
		t.Fatalf("index exit=%d stdout=%q stderr=%q", code, stdout, stderr)
	}
	code, stdout, stderr = invoke(env, "--json", "actions", "guide", "recovery")
	if code != 0 || stderr != "" {
		t.Fatalf("JSON exit=%d stderr=%q", code, stderr)
	}
	guide := decodeObject(t, stdout)
	if guide["name"] != "recovery" || !strings.Contains(guide["markdown"].(string), "/actions/recovery.md") {
		t.Fatalf("guide = %#v", guide)
	}
	code, _, _ = invoke(env, "actions", "guide", "../secrets")
	if code != 2 {
		t.Errorf("unsafe guide exit %d", code)
	}
}
