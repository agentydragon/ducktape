package githubapi

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

func TestStackAuthorization(t *testing.T) {
	const root = DefaultGitHubAPIBaseURL + "/repos/test-owner/repo"
	p := PullRequestPolicy{
		Repository: "test-owner/repo", CredentialPrincipalID: 42,
		Stacks: &StackPolicy{
			Read: true, Create: true, Append: true, Unstack: true,
			MemberPullRequests: &StackMemberSelector{Author: "credentialPrincipal", HeadRefs: []string{"refs/heads/agent/*"}},
		},
	}
	fixture := map[string]string{
		"/stacks/8":  `{"number":8,"pull_requests":[{"number":1}]}`,
		"/stacks/9":  `{"number":9,"pull_requests":[{"number":1},{"number":3}]}`,
		"/stacks/11": `{"number":11,"pull_requests":[{"number":7},{"number":1}]}`,
		"/stacks/12": `{"number":12,"pull_requests":[{"number":5},{"number":1}]}`,
		"/pulls/7":   `{"number":7,"state":"closed","user":{"id":42},"head":{"ref":"agent/seven","repo":{"full_name":"test-owner/repo"}}}`,
		"/pulls/1":   `{"number":1,"state":"open","user":{"id":42},"head":{"ref":"agent/one","repo":{"full_name":"test-owner/repo"}}}`,
		"/pulls/2":   `{"number":2,"state":"open","user":{"id":42},"head":{"ref":"agent/two","repo":{"full_name":"test-owner/repo"}}}`,
		"/pulls/3":   `{"number":3,"state":"open","user":{"id":43},"head":{"ref":"agent/three","repo":{"full_name":"test-owner/repo"}}}`,
		"/pulls/4":   `{"number":4,"state":"open","user":{"id":42},"head":{"ref":"agent/fork","repo":{"full_name":"another/repo"}}}`,
		"/pulls/5":   `{"number":5,"state":"open","user":{"id":42},"head":{"ref":"unowned","repo":{"full_name":"test-owner/repo"}}}`,
		"/pulls/6":   `{"number":6,"state":"open","auto_merge":{"merge_method":"squash"},"user":{"id":42},"head":{"ref":"agent/six","repo":{"full_name":"test-owner/repo"}}}`,
	}
	for _, test := range []struct {
		name, method, path, body string
		want                     bool
	}{
		{"read list", "GET", "/stacks?pull_request=1", "", true},
		{"read detail", "GET", "/stacks/8", "", true},
		{"create", "POST", "/stacks", `{"pull_requests":[1,2]}`, true},
		{"append", "POST", "/stacks/8/add", `{"pull_requests":[2]}`, true},
		{"append to mixed stack", "POST", "/stacks/9/add", `{"pull_requests":[2]}`, false},
		{"append human PR", "POST", "/stacks/8/add", `{"pull_requests":[3]}`, false},
		{"append existing member", "POST", "/stacks/8/add", `{"pull_requests":[1]}`, false},
		{"append to unknown stack", "POST", "/stacks/10/add", `{"pull_requests":[2]}`, false},
		{"create with fork head", "POST", "/stacks", `{"pull_requests":[1,4]}`, false},
		{"create with protected head", "POST", "/stacks", `{"pull_requests":[1,5]}`, false},
		{"reject auto-merge", "POST", "/stacks", `{"pull_requests":[1,6]}`, false},
		{"reject string IDs", "POST", "/stacks", `{"pull_requests":[1,"2"]}`, false},
		{"reject extra options", "POST", "/stacks", `{"pull_requests":[1,2],"merge":true}`, false},
		{"read mixed stack", "GET", "/stacks/9", "", true},
		{"unstack agent PRs", "POST", "/stacks/8/unstack", "", true},
		{"unstack with closed agent PR", "POST", "/stacks/11/unstack", "", true},
		{"reject unstack with human PR", "POST", "/stacks/9/unstack", "", false},
		{"reject unstack with non-agent head", "POST", "/stacks/12/unstack", "", false},
		{"reject unstack with unknown membership", "POST", "/stacks/10/unstack", "", false},
		{"reject unstack with payload", "POST", "/stacks/8/unstack", "{}", false},
		{"reject unstack with query", "POST", "/stacks/8/unstack?force=true", "", false},
		{"reject delete as unstack", "DELETE", "/stacks/8", "", false},
		{"reject async merge", "PUT", "/pulls/1/merge-async", "{}", false},
	} {
		t.Run(test.name, func(t *testing.T) {
			req := httptest.NewRequest(test.method, root+test.path, strings.NewReader(test.body))
			forward, err := p.Authorize(req, func(_ context.Context, target url.URL, out any) error {
				suffix, ok := strings.CutPrefix(target.String(), root)
				payload, found := fixture[suffix]
				if !ok || !found {
					return errors.New("unexpected lookup")
				}
				return json.Unmarshal([]byte(payload), out)
			})
			if (err == nil) != test.want {
				t.Fatalf("authorize = %v, want allowed %v", err, test.want)
			}
			if test.want && test.method == http.MethodPost && string(forward.Body) != test.body {
				t.Fatalf("forwarded body = %s", forward.Body)
			}
		})
	}
}

func TestStackWriteRequiresExplicitMemberSelector(t *testing.T) {
	for _, test := range []struct {
		name   string
		stacks StackPolicy
		want   bool
	}{
		{"read-only", StackPolicy{Read: true}, true},
		{"create without selector", StackPolicy{Create: true}, false},
		{"append without selector", StackPolicy{Append: true}, false},
		{"unstack without selector", StackPolicy{Unstack: true}, false},
		{"missing author", StackPolicy{Append: true, MemberPullRequests: &StackMemberSelector{HeadRefs: []string{"refs/heads/agent/*"}}}, false},
		{"unknown author selector", StackPolicy{Append: true, MemberPullRequests: &StackMemberSelector{Author: "any", HeadRefs: []string{"refs/heads/agent/*"}}}, false},
		{"missing head refs", StackPolicy{Create: true, MemberPullRequests: &StackMemberSelector{Author: "credentialPrincipal"}}, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			p := PullRequestPolicy{Repository: "test-owner/repo", CredentialPrincipalID: 42, Stacks: &test.stacks}
			if _, err := p.Endpoint(); (err == nil) != test.want {
				t.Fatalf("policy validation = %v, want valid %v", err, test.want)
			}
		})
	}
}
