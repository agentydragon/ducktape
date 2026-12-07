package proxy

import (
	"context"
	"crypto/tls"
	"encoding/base64"
	"encoding/pem"
	"fmt"
	"io"
	"math/rand/v2"
	"net"
	"net/http"
	"net/http/cgi"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	egressrulespb "github.com/agentydragon/ducktape/agentplane/egress/api/rules/egress_rulespb"
	"github.com/agentydragon/ducktape/agentplane/egress/resources"
	policyapi "github.com/agentydragon/ducktape/agentplane/policy/api/v1alpha1"
	policypb "github.com/agentydragon/ducktape/agentplane/policy/v1"
	"google.golang.org/protobuf/proto"
)

func TestGitSmartHTTPWorkflows(t *testing.T) {
	l := newLab(t)
	dir := t.TempDir()
	ctx, cancel := context.WithTimeout(t.Context(), 60*time.Second)
	defer cancel()
	runGit := func(args ...string) (string, error) {
		cmd := exec.CommandContext(ctx, "git", args...)
		cmd.Dir = dir
		cmd.Env = append(os.Environ(), "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=/dev/null",
			"GIT_TERMINAL_PROMPT=0", "NO_PROXY=", "no_proxy=")
		out, err := cmd.CombinedOutput()
		return strings.TrimSpace(string(out)), err
	}
	git := func(args ...string) string {
		t.Helper()
		out, err := runGit(args...)
		if err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
		return out
	}
	const repo = "repo.git"
	git("init", "--bare", "--initial-branch=main", repo)
	for _, option := range []string{"http.receivepack", "uploadpack.allowFilter", "uploadpack.allowReachableSHA1InWant"} {
		git("-C", repo, "config", option, "true")
	}
	git("init", "--initial-branch=main", "seed")
	git("-C", "seed", "config", "user.name", "Test")
	git("-C", "seed", "config", "user.email", "test@example.test")
	git("-C", "seed", "commit", "--allow-empty", "-m", "first")
	if err := os.WriteFile(filepath.Join(dir, "seed", "payload"), []byte("lazy blob\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	git("-C", "seed", "add", "payload")
	git("-C", "seed", "commit", "-m", "add blob")
	git("-C", "seed", "commit", "--allow-empty", "-m", "third")
	main := git("-C", "seed", "rev-parse", "HEAD")
	// Upload-pack carries one want per distinct tip. Generate enough for stock Git
	// to compress its request without changing Git's HTTP buffer settings.
	tree := git("-C", "seed", "rev-parse", "HEAD^{tree}")
	for i := range 40 {
		tip := git("-C", "seed", "commit-tree", tree, "-p", main, "-m", fmt.Sprintf("branch %d", i))
		git("-C", "seed", "update-ref", fmt.Sprintf("refs/heads/fixture/%02d", i), tip)
	}
	git("-C", "seed", "push", "--all", filepath.Join(dir, repo))

	backend := &cgi.Handler{
		Path: filepath.Join(git("--exec-path"), "git-http-backend"),
		Dir:  dir,
		Env:  []string{"GIT_PROJECT_ROOT=" + dir, "GIT_HTTP_EXPORT_ALL=1", "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=/dev/null"},
	}
	var gzipFetches, fetches, writes, probes, streams atomic.Int64
	var upstreamDenial atomic.Bool
	server, _ := l.upstream(t, fixtureHost, true, http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		if _, password, ok := req.BasicAuth(); !ok || password != "fixture-token" {
			t.Error("stock Git did not receive the substituted credential upstream")
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		if upstreamDenial.Load() {
			w.Header().Set(deniedHeader, "upstream must not set the proxy denial header")
			w.WriteHeader(http.StatusForbidden)
			return
		}
		switch req.URL.Path {
		case "/" + repo + "/git-upload-pack":
			fetches.Add(1)
			if req.Header.Get("Content-Encoding") == "gzip" {
				gzipFetches.Add(1)
			}
		case "/" + repo + "/git-receive-pack":
			switch req.ContentLength {
			case 4:
				probes.Add(1)
			case -1:
				streams.Add(1)
				// net/http/cgi rejects chunked input. Run the same receive-pack
				// subprocess directly so the fixture also streams the body.
				writes.Add(1)
				w.Header().Set("Content-Type", "application/x-git-receive-pack-result")
				cmd := exec.CommandContext(req.Context(), "git", "receive-pack", "--stateless-rpc", filepath.Join(dir, repo))
				cmd.Stdin, cmd.Stdout = req.Body, w
				if err := cmd.Run(); err != nil {
					t.Errorf("streamed receive-pack: %v", err)
				}
				return
			default:
				writes.Add(1)
			}
		}
		backend.ServeHTTP(w, req)
	}))
	origin := "https://" + fixtureHost + ":" + portOf(server) + "/" + repo
	credential := resources.Credential{
		Name: "scm", Source: &policypb.EgressCredentialSpec_Source{Source: &policypb.EgressCredentialSpec_Source_SecretRef{SecretRef: &policypb.EgressCredentialSpec_Source_SecretKeyRef{Name: "scm", Key: "token"}}},
		Targets: []*egressrulespb.Target{{Method: egressrulespb.Target_METHOD_BASIC_PASSWORD, Header: proto.String("Authorization")}},
	}
	l.index.PutCredential(credential)
	l.index.PutSecret(resources.NewSecret("scm", map[string]string{"token": "fixture-token"}))
	l.allow(policyapi.Rule{
		Type: resources.GitSmartHTTPRuleType, CredentialRef: &policyapi.CredentialRef{Name: credential.Name},
		GitSmartHTTP: &policyapi.GitSmartHTTPRule{
			RepositoryURL: origin, Fetch: true,
			Push: []policyapi.GitPushRule{{Refs: "refs/heads/agent/*", Operations: []string{"create"}}},
		},
	})
	l.options.FeatureGates.GitSmartHTTP = true
	// curl verifies the HTTPS proxy by DNS name. Use a localhost server leaf;
	// the central proxy still authenticates the stock client via its workload SVID.
	proxyCA, _ := makeCA(t, "Git test HTTPS proxy")
	proxyTLS := l.proxyTLS.Clone()
	localhostLeaf := issue(t, proxyCA, "localhost")
	proxyTLS.GetCertificate = func(*tls.ClientHelloInfo) (*tls.Certificate, error) { return &localhostLeaf, nil }
	_, gitProxyAddr := startProxy(t, "127.0.0.1:0", l.options, proxyTLS)
	_, proxyPort, err := net.SplitHostPort(gitProxyAddr)
	if err != nil {
		t.Fatal(err)
	}
	writeCA := func(name string, raw []byte) string {
		t.Helper()
		path := filepath.Join(dir, name+".pem")
		if err := os.WriteFile(path, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: raw}), 0o600); err != nil {
			t.Fatal(err)
		}
		return path
	}
	client := l.proxyCA.Issue(t, l.workload.URI)
	args := []string{
		"-c", "http.proxy=https://localhost:" + proxyPort,
		"-c", "http.proxySSLCAInfo=" + writeCA("proxy", proxyCA.Certificate[0]),
		"-c", "http.proxySSLCert=" + client.CertFile,
		"-c", "http.proxySSLKey=" + client.KeyFile,
		"-c", "http.sslCAInfo=" + writeCA("interception", l.options.CA.Certificate[0]),
		"-c", "http.extraHeader=Authorization: Basic " + base64.StdEncoding.EncodeToString([]byte("x-access-token:"+credential.Placeholder())),
	}
	remoteGit := func(extra ...string) string {
		t.Helper()
		return git(append(args, extra...)...)
	}
	remoteGit("clone", origin, "full")
	if gzipFetches.Load() == 0 {
		t.Fatal("default clone did not exercise gzip upload-pack")
	}
	if tip := git("-C", "full", "rev-parse", "origin/fixture/39"); tip == main {
		t.Fatal("default clone did not fetch the distinct fixture branch")
	}
	git("-C", "seed", "commit", "--allow-empty", "-m", "advance upstream")
	newMain := git("-C", "seed", "rev-parse", "HEAD")
	git("-C", "seed", "push", filepath.Join(dir, repo), "main")
	remoteGit("-C", "full", "fetch")
	if got := git("-C", "full", "rev-parse", "origin/main"); got != newMain {
		t.Fatalf("fetch origin/main = %s, want %s", got, newMain)
	}

	remoteGit("clone", "--depth=1", origin, "shallow")
	remoteGit("-C", "shallow", "fetch", "--deepen=1")
	if count := git("-C", "shallow", "rev-list", "--count", "HEAD"); count != "2" {
		t.Fatalf("deepened history = %s commits, want 2", count)
	}
	remoteGit("-C", "shallow", "fetch", "--unshallow")
	if count := git("-C", "shallow", "rev-list", "--count", "HEAD"); count != "4" {
		t.Fatalf("unshallowed history = %s commits, want 4", count)
	}

	remoteGit("clone", "--filter=blob:none", "--no-checkout", origin, "partial")
	blob := git("-C", "seed", "rev-parse", "HEAD:payload")
	if out, err := runGit("--no-lazy-fetch", "-C", "partial", "cat-file", "-e", blob); err == nil {
		t.Fatalf("partial clone already has blob %s: %s", blob, out)
	}
	before := fetches.Load()
	if body := remoteGit("-C", "partial", "show", "HEAD:payload"); body != "lazy blob" || fetches.Load() <= before {
		t.Fatalf("on-demand blob did not use upload-pack: body=%q, requests before=%d after=%d", body, before, fetches.Load())
	}

	// Use incompressible data larger than Git's default 1 MiB HTTP buffer.
	large := make([]byte, 2<<20)
	rand.NewChaCha8([32]byte{}).Read(large)
	if err := os.WriteFile(filepath.Join(dir, "full", "large"), large, 0o600); err != nil {
		t.Fatal(err)
	}
	git("-C", "full", "add", "large")
	git("-C", "full", "-c", "user.name=Test", "-c", "user.email=test@example.test", "commit", "-m", "large push")
	remoteGit("-C", "full", "-c", "http.version=HTTP/1.1", "push", "--atomic", "origin",
		"HEAD:refs/heads/agent/first", "HEAD:refs/heads/agent/second")
	if probes.Load() == 0 || streams.Load() == 0 {
		t.Fatalf("large push did not exercise both the probe and streaming: probes=%d streams=%d", probes.Load(), streams.Load())
	}
	tip := git("-C", "full", "rev-parse", "HEAD")
	for _, ref := range []string{"refs/heads/agent/first", "refs/heads/agent/second"} {
		if got := git("-C", repo, "rev-parse", ref); got != tip {
			t.Errorf("%s = %s, want %s", ref, got, tip)
		}
	}

	before = writes.Load()
	if out, err := runGit(append(args, "-C", "full", "push", "--atomic", "origin",
		"HEAD:refs/heads/agent/third", "HEAD:refs/heads/forbidden")...); err == nil || !strings.Contains(out, "403") {
		t.Fatalf("mixed atomic push: %v\n%s", err, out)
	}
	if writes.Load() != before {
		t.Fatal("denied atomic push was sent upstream")
	}
	if got := git("-C", repo, "for-each-ref", "refs/heads/agent/third", "refs/heads/forbidden"); got != "" {
		t.Fatalf("denied atomic push changed refs: %s", got)
	}

	l.start(t, "127.0.0.1:0")
	_, tunnel := l.tunnel(t, portOf(server), true)
	checkResponse := func(service, encoding, requestBody, reason, detail string) {
		t.Helper()
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, origin+"/"+service, strings.NewReader(requestBody))
		if err != nil {
			t.Fatal(err)
		}
		req.SetBasicAuth("x-access-token", credential.Placeholder())
		req.Header.Set("Content-Type", "application/x-"+service+"-request")
		if encoding != "" {
			req.Header.Set("Content-Encoding", encoding)
		}
		resp, err := tunnel.RoundTrip(req)
		if err != nil {
			t.Fatal(err)
		}
		body, err := io.ReadAll(resp.Body)
		resp.Body.Close()
		if err != nil || !strings.Contains(string(body), detail) {
			t.Errorf("response body %q, err=%v; want detail %q", body, err, detail)
		}
		if got := resp.Header.Get(deniedHeader); resp.StatusCode != http.StatusForbidden || got != reason {
			t.Errorf("%s encoding %q: status=%d reason=%q, want 403 %q", service, encoding, resp.StatusCode, got, reason)
		}
	}
	encodingRefusal := egressRefusal("protocol-content-encoding-unsupported")
	checkResponse("git-upload-pack", "br", "0000", encodingRefusal, "Git fetch accepts")
	checkResponse("git-upload-pack", "gzip, br", "0000", encodingRefusal, "Git fetch accepts")
	checkResponse("git-receive-pack", "gzip", "0000", encodingRefusal, "Git push must be uncompressed")
	command := func(old, next, ref string) string {
		line := old + " " + next + " " + ref
		return fmt.Sprintf("%04x%s0000", len(line)+4, line)
	}
	checkResponse("git-receive-pack", "", command(strings.Repeat("0", 40), tip, "refs/heads/forbidden"),
		egressRefusal("git-push-ref-not-allowed"), "destination is outside the branch patterns")
	checkResponse("git-receive-pack", "", command(tip, strings.Repeat("0", 40), "refs/heads/agent/first"),
		egressRefusal("git-push-operation-not-allowed"), "deleting this branch is not granted")
	checkResponse("git-receive-pack", "", "0000PACK",
		egressRefusal("git-push-invalid-commands"), "invalid or oversized Git receive-pack")
	upstreamDenial.Store(true)
	checkResponse("git-upload-pack", "", "0000", "", "")
}
