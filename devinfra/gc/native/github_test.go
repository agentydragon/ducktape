package main

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/cli/go-gh/v2/pkg/api"
)

type roundTripperFunc func(*http.Request) (*http.Response, error)

func (f roundTripperFunc) RoundTrip(request *http.Request) (*http.Response, error) {
	return f(request)
}

func newGitHubTestClient(t *testing.T, transport http.RoundTripper) *api.GraphQLClient {
	t.Helper()
	client, err := api.NewGraphQLClient(api.ClientOptions{
		Host:      githubHost,
		AuthToken: "test-token",
		Timeout:   15 * time.Second,
		Transport: transport,
	})
	if err != nil {
		t.Fatal(err)
	}
	return client
}

func TestFetchPRBatchUsesHostScopedGraphQLClientAndSeparateOpenFilter(t *testing.T) {
	client := newGitHubTestClient(t, roundTripperFunc(func(request *http.Request) (*http.Response, error) {
		if request.URL.Host != "api.github.com" || request.URL.Path != "/graphql" {
			t.Errorf("GraphQL request targeted %s, want api.github.com/graphql", request.URL)
		}
		if request.Header.Get("Authorization") == "" {
			t.Error("GraphQL request did not use the configured host credential")
		}
		var body struct {
			Query     string         `json:"query"`
			Variables map[string]any `json:"variables"`
		}
		if err := json.NewDecoder(request.Body).Decode(&body); err != nil {
			t.Fatal(err)
		}
		if body.Variables["owner"] != "acme" || body.Variables["repo"] != "widgets" || body.Variables["head0"] != "feature" {
			t.Errorf("GraphQL variables = %v", body.Variables)
		}
		if !strings.Contains(body.Query, "open0: pullRequests(headRefName: $head0, states: [OPEN], first: 1)") || !strings.Contains(body.Query, "pageInfo { hasNextPage }") {
			t.Errorf("query does not make a complete server-filtered OPEN check: %s", body.Query)
		}
		if !strings.Contains(body.Query, "merged0: pullRequests(headRefName: $head0, states: [MERGED], first: 10") {
			t.Errorf("query does not preserve merged-PR proof: %s", body.Query)
		}
		return graphQLResponse(request, `{"data":{"repository":{"open0":{"nodes":[{"number":42,"state":"OPEN","headRefOid":"open-tip","baseRefName":"devel","headRepository":{"nameWithOwner":"acme/widgets"}}],"pageInfo":{"hasNextPage":true}},"merged0":{"nodes":[{"number":41,"state":"MERGED","headRefOid":"merged-tip","baseRefName":"devel","headRepository":{"nameWithOwner":"acme/widgets"}}]}}}}`), nil
	}))

	results, err := fetchPRBatch(t.Context(), client, "acme/widgets", []string{"feature"})
	if err != nil {
		t.Fatal(err)
	}
	status := results["refs/heads/feature"]
	if status.unknown || len(status.prs) != 2 || openPR(status.prs) != 42 {
		t.Fatalf("pull request result = %+v", status)
	}
}

func TestFetchPRBatchMarksOnlyOpenQueryFailuresUnknown(t *testing.T) {
	client := newGitHubTestClient(t, roundTripperFunc(func(request *http.Request) (*http.Response, error) {
		return graphQLResponse(request, `{"data":{"repository":{"open0":{"nodes":[],"pageInfo":{"hasNextPage":false}},"merged0":{"nodes":[{"number":17,"state":"MERGED","headRefOid":"merged-tip","baseRefName":"devel","headRepository":{"nameWithOwner":"acme/widgets"}}]},"open1":null,"merged1":{"nodes":[]}}},"errors":[{"message":"open query failed","path":["repository","open1"]}]}`), nil
	}))

	results, err := fetchPRBatch(t.Context(), client, "acme/widgets", []string{"known-empty", "uncertain"})
	if err == nil {
		t.Fatal("expected partial GraphQL error")
	}
	if results["refs/heads/known-empty"].unknown {
		t.Fatal("an unrelated alias error made the complete open check unknown")
	}
	if got := results["refs/heads/known-empty"].prs; len(got) != 1 || got[0].State != "MERGED" {
		t.Fatalf("merged-PR evidence was lost: %+v", got)
	}
	if !results["refs/heads/uncertain"].unknown {
		t.Fatal("failed OPEN alias was treated as a complete negative result")
	}
}

func TestFetchPRBatchUsesCallerContext(t *testing.T) {
	called := false
	client := newGitHubTestClient(t, roundTripperFunc(func(request *http.Request) (*http.Response, error) {
		called = true
		return nil, request.Context().Err()
	}))
	ctx, cancel := context.WithCancel(t.Context())
	cancel()

	results, err := fetchPRBatch(ctx, client, "acme/widgets", []string{"feature"})
	if err == nil || !strings.Contains(err.Error(), context.Canceled.Error()) {
		t.Fatalf("lookup error = %v, want context cancellation", err)
	}
	if called {
		t.Fatal("HTTP request started with an already-canceled context")
	}
	if !results["refs/heads/feature"].unknown {
		t.Fatal("canceled lookup was treated as a completed negative result")
	}
}

func TestFetchPRBatchMarksForkFirstOverflowUnknown(t *testing.T) {
	client := newGitHubTestClient(t, roundTripperFunc(func(request *http.Request) (*http.Response, error) {
		return graphQLResponse(request, `{"data":{"repository":{"open0":{"nodes":[{"number":12,"state":"OPEN","headRefOid":"fork-tip","baseRefName":"devel","headRepository":{"nameWithOwner":"contributor/widgets"}}],"pageInfo":{"hasNextPage":true}},"merged0":{"nodes":[]}}}}`), nil
	}))

	results, err := fetchPRBatch(t.Context(), client, "acme/widgets", []string{"feature"})
	if err != nil {
		t.Fatal(err)
	}
	status := results["refs/heads/feature"]
	if !status.unknown {
		t.Fatalf("fork-first OPEN result with another page was treated as complete: %+v", status)
	}
	if len(status.prs) != 0 {
		t.Fatalf("foreign fork PR was treated as an acme/widgets PR: %+v", status.prs)
	}
}

func TestLookupPullRequestsKeepsMissingOriginLocalOnly(t *testing.T) {
	path := createGitRepository(t)
	repo, err := openGitRepository(t.Context(), path)
	if err != nil {
		t.Fatal(err)
	}
	results := make(chan pullRequestBatch, 1)
	lookupPullRequests(t.Context(), repo, []string{"refs/heads/feature"}, results)
	if len(results) != 0 {
		t.Fatalf("missing origin unexpectedly produced a PR lookup result: %+v", <-results)
	}
}

func TestLookupPullRequestsKeepsNonGitHubRemoteLocalOnly(t *testing.T) {
	path := createGitRepository(t)
	fixtureGit(t, path, "remote", "add", "origin", "https://git.example.com/acme/widgets")
	repo, err := openGitRepository(t.Context(), path)
	if err != nil {
		t.Fatal(err)
	}
	results := make(chan pullRequestBatch, 1)
	lookupPullRequests(t.Context(), repo, []string{"refs/heads/feature"}, results)
	if len(results) != 0 {
		t.Fatalf("non-GitHub remote unexpectedly produced a PR result: %+v", <-results)
	}
}

func TestLookupPullRequestsReviewsMissingKnownGitHubRemote(t *testing.T) {
	path := createGitRepository(t)
	fixtureGit(t, path, "remote", "add", "origin", "https://github.com/contributor/fork.git")
	repo := gitRepository{gitSnapshot: gitSnapshot{path: path, remote: "upstream"}, githubRepository: "acme/widgets"}
	results := make(chan pullRequestBatch, 1)
	lookupPullRequests(t.Context(), repo, []string{"refs/heads/feature"}, results)
	var batch pullRequestBatch
	select {
	case batch = <-results:
	default:
		t.Fatal("missing matched GitHub remote produced no conservative result")
	}
	if batch.err == nil || !batch.results["refs/heads/feature"].unknown {
		t.Fatalf("missing matched remote was treated as local-only: %+v", batch)
	}
}

func TestLookupPullRequestsReviewsConfiguredOriginWithoutURL(t *testing.T) {
	path := createGitRepository(t)
	fixtureGit(t, path, "config", "remote.origin.fetch", "+refs/heads/*:refs/remotes/origin/*")
	repo, err := openGitRepository(t.Context(), path)
	if err != nil {
		t.Fatal(err)
	}
	results := make(chan pullRequestBatch, 1)
	lookupPullRequests(t.Context(), repo, []string{"refs/heads/feature"}, results)
	var batch pullRequestBatch
	select {
	case batch = <-results:
	default:
		t.Fatal("configured origin without a URL produced no conservative result")
	}
	if batch.err == nil || !batch.results["refs/heads/feature"].unknown {
		t.Fatalf("origin without a URL was treated as a non-GitHub remote: %+v", batch)
	}
}

func TestLookupPullRequestsMarksOriginURLFailureUnknown(t *testing.T) {
	path := createGitRepository(t)
	fixtureGit(t, path, "remote", "add", "origin", "https://github.com/acme/widgets")
	repo, err := openGitRepository(t.Context(), path)
	if err != nil {
		t.Fatal(err)
	}
	gitPath, err := exec.LookPath("git")
	if err != nil {
		t.Fatal(err)
	}
	wrapperDir := t.TempDir()
	wrapper := fmt.Sprintf("#!/bin/sh\nif [ \"$1\" = \"-C\" ]; then shift 2; fi\nif [ \"$1\" = \"remote\" ] && [ \"$2\" = \"get-url\" ]; then\n  echo 'simulated remote URL failure' >&2\n  exit 1\nfi\nexec %q -C %q \"$@\"\n", gitPath, path)
	if err := os.WriteFile(filepath.Join(wrapperDir, "git"), []byte(wrapper), 0o755); err != nil {
		t.Fatal(err)
	}
	originalPath := os.Getenv("PATH")
	t.Setenv("PATH", wrapperDir+string(os.PathListSeparator)+originalPath)
	results := make(chan pullRequestBatch, 1)
	lookupPullRequests(t.Context(), repo, []string{"refs/heads/feature"}, results)
	var batch pullRequestBatch
	select {
	case batch = <-results:
	default:
		t.Fatal("configured origin URL failure produced no conservative result")
	}
	if batch.err == nil || !batch.results["refs/heads/feature"].unknown {
		t.Fatalf("origin URL failure was treated as absence: %+v", batch)
	}
}

func graphQLResponse(request *http.Request, body string) *http.Response {
	return &http.Response{
		StatusCode: http.StatusOK,
		Header:     http.Header{"Content-Type": []string{"application/json"}},
		Body:       io.NopCloser(strings.NewReader(body)),
		Request:    request,
	}
}
