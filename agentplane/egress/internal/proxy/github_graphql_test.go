package proxy

import (
	"embed"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/egress/internal/policytest"
	"github.com/agentydragon/ducktape/agentplane/egress/resources"
	resourcepb "github.com/agentydragon/ducktape/agentplane/policy/api/resourcev1"
)

// Captured from GitHub CLI 2.106.1 against a local TLS fixture:
// gh pr ready 42 --repo localhost:<port>/OWNER/REPO, with and without --undo.
//
//go:embed testdata/github_cli/*.json
var ghCLIRequests embed.FS

func TestGitHubCLIDraft(t *testing.T) {
	payload := func(name string) string {
		t.Helper()
		raw, err := ghCLIRequests.ReadFile("testdata/github_cli/" + name + ".json")
		if err != nil {
			t.Fatal(err)
		}
		return string(raw)
	}
	lookup, ready, undo := payload("lookup"), payload("ready"), payload("undo")

	l := newLab(t)
	var lookups, forwarded atomic.Int64
	api, _ := l.upstream(t, fixtureHost, true, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/api/graphql" ||
			r.Header.Get("Authorization") != "Bearer fixture-token" || r.Header.Get("X-HTTP-Method-Override") != "" {
			t.Error("unexpected method, route or headers on the upstream GraphQL request")
		}
		raw, err := io.ReadAll(r.Body)
		if err != nil {
			t.Errorf("reading upstream request: %v", err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		switch string(raw) {
		case lookup, ready, undo:
			forwarded.Add(1)
			io.WriteString(w, `{"data":{"fixture":"original response"}}`)
		default:
			var query struct {
				Query     string
				Variables struct {
					ID string
				}
			}
			if r.UserAgent() != "Agentplane-Egress" || json.Unmarshal(raw, &query) != nil ||
				!strings.HasPrefix(query.Query, "query AuthorizePullRequest(") {
				t.Error("upstream received an unrecognized GraphQL request")
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			lookups.Add(1)
			repo, kind, author := "owner/repo", "PullRequest", 42
			switch query.Variables.ID {
			case "PR_fixture":
			case "PR_human":
				author = 57
			case "PR_other_repo":
				repo = "ungranted/private"
			case "PR_wrong_kind":
				kind = "Issue"
			case "PR_lookup_error":
				io.WriteString(w, `{"errors":[{"message":"fixture lookup failed"}]}`)
				return
			default:
				t.Errorf("unexpected node ID: %q", query.Variables.ID)
				w.WriteHeader(http.StatusBadRequest)
				return
			}
			fmt.Fprintf(w, `{"data":{"node":{"__typename":%q,"repository":{"nameWithOwner":%q},"author":{"databaseId":%d}}}}`,
				kind, repo, author)
		}
	}))
	port := portOf(api)
	origin := "https://" + fixtureHost + ":" + port
	credential := resources.Credential{
		UID: policytest.CredentialUID("github"), Name: "github", Source: resources.SecretKey{Name: "github", Key: "token"},
		Targets: []resources.Target{resources.SchemeToken{Header: "Authorization", Scheme: "Bearer"}},
	}
	l.index.PutCredential(credential)
	l.index.PutSecret(resources.NewSecret("github", map[string]string{"token": "fixture-token"}))
	rule := func(repo string) *resourcepb.Grant {
		return &resourcepb.Grant{Permission: &resourcepb.Grant_Github{Github: &resourcepb.GitHubAccess{CredentialRef: &resourcepb.CredentialRef{Name: credential.Name, Uid: credential.UID}, Repository: &resourcepb.GitHubAPIRule{
			ApiBaseUrl: origin + "/api/v3", Repository: repo, CredentialPrincipalId: "42",
			PullRequests: &resourcepb.GitHubPullRequestRule{
				Read: true, Edit: &resourcepb.GitHubPRAuthor{AuthoredByCredentialPrincipal: &resourcepb.AuthoredByCredentialPrincipal{}},
			},
		}}}}
	}
	// A shared credential can have multiple grants. The native GraphQL
	// URL is identical for both, so rule order must not select the repository.
	l.allow(rule("owner/alternate"), rule("owner/repo"))
	l.options.FeatureGates = FeatureGates{GitHubAPI: true}
	l.options.GitHubAuthorTimeout = 5 * time.Second
	l.start(t, "127.0.0.1:0")

	for _, tc := range []struct {
		name, body string
		status     int
		detail     string
	}{
		{"CLI lookup", lookup, http.StatusOK, ""},
		{"CLI ready", ready, http.StatusOK, ""},
		{"CLI undo", undo, http.StatusOK, ""},
		{"lookup outside grant", strings.Replace(lookup, `"repo": "REPO"`, `"repo": "OTHER"`, 1), http.StatusForbidden, "lacks pull request read access"},
		{"another author's PR", strings.Replace(ready, "PR_fixture", "PR_human", 1), http.StatusForbidden, "authored by the credential's GitHub account"},
		{"PR outside grant", strings.Replace(ready, "PR_fixture", "PR_other_repo", 1), http.StatusForbidden, "in a granted repository"},
		{"unexpected node type", strings.Replace(ready, "PR_fixture", "PR_wrong_kind", 1), http.StatusForbidden, "Could not verify the pull request identity and author"},
		{"identity lookup error", strings.Replace(ready, "PR_fixture", "PR_lookup_error", 1), http.StatusForbidden, "Could not verify the pull request identity and author"},
		{"modified document", strings.Replace(ready, "pullRequest{id}", "pullRequest{id,title}", 1), http.StatusForbidden, "gh pr ready NUMBER --repo OWNER/REPO"},
		{"extra variable", strings.Replace(ready, `"input": {`, `"other":1,"input": {`, 1), http.StatusForbidden, "exactly one pullRequestId"},
		{"duplicate node ID", strings.Replace(ready, `"pullRequestId":`, `"pullRequestId":"PR_other_repo","pullRequestId":`, 1), http.StatusForbidden, "Expected a single, uncompressed JSON GraphQL POST"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, client := l.tunnel(t, port, true)
			req, err := http.NewRequestWithContext(bounded(t), http.MethodPost, origin+"/api/graphql", strings.NewReader(tc.body))
			if err != nil {
				t.Fatal(err)
			}
			req.Header.Set("Authorization", "Bearer "+credential.Placeholder())
			req.Header.Set("Content-Type", "application/json")
			req.Header.Set("X-HTTP-Method-Override", "DELETE")
			resp, err := client.RoundTrip(req)
			if err != nil {
				t.Fatal(err)
			}
			defer resp.Body.Close()
			if resp.StatusCode != tc.status {
				t.Errorf("status = %d, want %d", resp.StatusCode, tc.status)
			}
			body, err := io.ReadAll(resp.Body)
			if err != nil {
				t.Fatal(err)
			}
			if tc.status == http.StatusOK {
				if string(body) != `{"data":{"fixture":"original response"}}` {
					t.Errorf("response was not forwarded unchanged: %q", body)
				}
				return
			}
			if resp.Header.Get("Content-Type") != "application/json" ||
				resp.Header.Get(deniedHeader) != egressRefusal("protocol-rule-forbidden") {
				t.Errorf("unexpected GraphQL refusal headers: %v", resp.Header)
			}
			var refusal struct {
				Message          string `json:"message"`
				DocumentationURL string `json:"documentation_url"`
			}
			if err := json.Unmarshal(body, &refusal); err != nil {
				t.Fatalf("expected a JSON GraphQL refusal: %v, body %q", err, body)
			}
			if !strings.Contains(refusal.Message, tc.detail) ||
				!strings.Contains(refusal.Message, refusal.DocumentationURL) ||
				!strings.HasSuffix(refusal.DocumentationURL, "#github-cli-draft-operations") {
				t.Errorf("expected a useful GitHub CLI message and documentation URL, got %q", body)
			}
			if strings.Contains(refusal.Message, "fixture lookup failed") {
				t.Error("refusal exposed internal GitHub error details")
			}
		})
	}
	if got := lookups.Load(); got != 6 {
		t.Errorf("GitHub identity lookups = %d, want 6", got)
	}
	if got := forwarded.Load(); got != 3 {
		t.Errorf("forwarded CLI requests = %d, want 3", got)
	}
}
