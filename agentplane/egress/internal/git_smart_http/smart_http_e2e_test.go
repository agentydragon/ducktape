package gitsmarthttp

import (
	"context"
	"encoding/pem"
	"io"
	"net/http"
	"net/http/cgi"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// Exercise Git's real wire format through the smart HTTP handler. The test
// frontend adapts ordinary HTTP server requests to Authorize's forward-proxy
// request shape; it does not exercise central proxy identity or credential setup.
func TestSmartHTTPCloneAndPush(t *testing.T) {
	root := t.TempDir()
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	runGit := func(args ...string) (string, error) {
		cmd := exec.CommandContext(ctx, "git", args...)
		cmd.Dir = root
		cmd.Env = append(os.Environ(), "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=/dev/null", "GIT_TERMINAL_PROMPT=0")
		out, err := cmd.CombinedOutput()
		return strings.TrimSpace(string(out)), err
	}
	git := func(args ...string) string {
		t.Helper()
		out, err := runGit(args...)
		if err != nil {
			t.Fatalf("git %q: %v\n%s", args, err, out)
		}
		return out
	}

	const repo = "repo.git"
	git("init", "--bare", "--initial-branch=main", repo)
	git("-C", repo, "config", "http.receivepack", "true")
	git("init", "--initial-branch=main", "seed")
	// A local seed push sets up the initial main commit before the test frontend starts.
	commit := func(dir, message string) string {
		t.Helper()
		git("-C", dir, "-c", "user.name=Test", "-c", "user.email=test@example.test",
			"commit", "--allow-empty", "-m", message)
		return git("-C", dir, "rev-parse", "HEAD")
	}
	commit("seed", "initial")
	main := commit("seed", "main tip")
	git("-C", "seed", "push", filepath.Join(root, repo), "HEAD:refs/heads/main")

	backend := httptest.NewServer(&cgi.Handler{
		Path: filepath.Join(git("--exec-path"), "git-http-backend"),
		Dir:  root,
		Env:  []string{"GIT_PROJECT_ROOT=" + root, "GIT_HTTP_EXPORT_ALL=1", "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=/dev/null"},
	})
	defer backend.Close()
	target, err := url.Parse(backend.URL)
	if err != nil {
		t.Fatal(err)
	}
	relay := httputil.NewSingleHostReverseProxy(target)
	frontend := httptest.NewUnstartedServer(nil)
	origin := frontend.Listener.Addr().String()
	policy := SmartHTTPPolicy{
		RepositoryURL: "https://" + origin + "/" + repo,
		Fetch:         true,
		Push:          []PushPermission{{Refs: "refs/heads/agent/*", Create: true, ForcePush: true, Delete: true}},
	}
	frontend.Config.Handler = http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		forward := req.Clone(req.Context())
		forward.URL.Scheme, forward.URL.Host = "https", req.Host
		body, err := policy.Authorize(forward, nil)
		if err != nil {
			http.Error(w, err.Error(), http.StatusForbidden)
			return
		}
		if body != nil {
			forward.Body = io.NopCloser(body)
		}
		// The HTTP server closes the original request body.
		relay.ServeHTTP(w, forward)
	})
	frontend.StartTLS()
	defer frontend.Close()

	ca := filepath.Join(root, "test-ca.pem")
	if err := os.WriteFile(ca, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: frontend.Certificate().Raw}), 0o600); err != nil {
		t.Fatal(err)
	}
	https := []string{"-c", "http.proxy=", "-c", "http.sslCAInfo=" + ca}
	git(append(https, "clone", "--depth=1", frontend.URL+"/"+repo, "clone")...)
	if got := git("-C", "clone", "rev-parse", "HEAD"); got != main {
		t.Fatalf("cloned HEAD = %s, want %s", got, main)
	}

	if got := git("-C", "clone", "rev-parse", "--is-shallow-repository"); got != "true" {
		t.Fatalf("expected a shallow clone, got %s", got)
	}

	const agentRef = "refs/heads/agent/team/test"
	push := func(refs ...string) []string {
		return append(append([]string{"-C", "clone"}, https...), append([]string{"push", "origin"}, refs...)...)
	}
	first := commit("clone", "create agent branch")
	git(push("HEAD:" + agentRef)...)
	if got := git("-C", repo, "rev-parse", agentRef); got != first {
		t.Fatalf("created server ref %s = %s, want %s", agentRef, got, first)
	}
	second := commit("clone", "advance agent branch")
	git(push("HEAD:" + agentRef)...)
	if got := git("-C", repo, "rev-parse", agentRef); got != second {
		t.Fatalf("advanced server ref %s = %s, want %s", agentRef, got, second)
	}

	git(push("+" + first + ":" + agentRef)...)
	if got := git("-C", repo, "rev-parse", agentRef); got != first {
		t.Fatalf("rewritten server ref %s = %s, want %s", agentRef, got, first)
	}

	commit("clone", "attempt mixed push")
	out, err := runGit(push("HEAD:"+agentRef, "HEAD:refs/heads/main")...)
	if err == nil || !strings.Contains(out, "403") {
		t.Fatalf("mixed push should be refused by the handler: err=%v\n%s", err, out)
	}
	if got := git("-C", repo, "rev-parse", agentRef); got != first {
		t.Fatalf("mixed push advanced the allowed ref to %s, want %s", got, first)
	}
	if got := git("-C", repo, "rev-parse", "refs/heads/main"); got != main {
		t.Fatalf("mixed push advanced main to %s, want %s", got, main)
	}
	git(push(":" + agentRef)...)
	if got := git("-C", repo, "for-each-ref", "--format=%(refname)", agentRef); got != "" {
		t.Fatalf("deleted ref still exists: %s", got)
	}
}
