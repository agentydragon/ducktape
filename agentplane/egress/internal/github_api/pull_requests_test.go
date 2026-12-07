package githubapi

import (
	"context"
	"encoding/json"
	"io"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

func TestPullRequestAuthorization(t *testing.T) {
	p := PullRequestPolicy{
		Repository: "owner/repo", Read: true, CreateHeadRefs: []string{"refs/heads/agent/*"},
		EditOwn: true, CloseOwn: true, CredentialPrincipalID: 123,
	}
	const pulls = "https://api.github.com/repos/owner/repo/pulls"
	for _, tc := range []struct {
		name, method, url, body string
		author                  int64
		want                    bool
	}{
		{"read", "GET", pulls, "", 0, true},
		{"stacked PR", "POST", pulls, `{"head":"owner:agent/topic/nested","base":"agent/parent"}`, 0, true},
		{"cross-repo head", "POST", pulls, `{"head":"other:agent/topic","base":"main"}`, 0, false},
		{"head repo override", "POST", pulls, `{"head":"agent/topic","head_repo":"other","base":"main"}`, 0, false},
		{"disallowed branch", "POST", pulls, `{"head":"main","base":"agent/topic"}`, 0, false},
		{"edit own", "PATCH", pulls + "/7", `{"title":"new title"}`, 123, true},
		{"close own", "PATCH", pulls + "/7", `{"state":"closed"}`, 123, true},
		{"edit human", "PATCH", pulls + "/7", `{"title":"new title"}`, 345, false},
		{"close human", "PATCH", pulls + "/7", `{"state":"closed"}`, 345, false},
		{"reopen", "PATCH", pulls + "/7", `{"state":"open"}`, 123, false},
		{"merge", "PUT", pulls + "/7/merge", `{}`, 123, false},
		{"other origin", "GET", "https://fixture.example/repos/owner/repo/pulls", "", 0, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var body io.Reader
			if tc.body != "" {
				body = strings.NewReader(tc.body)
			}
			req := httptest.NewRequest(tc.method, tc.url, body)
			forwarded, err := p.Authorize(req, func(_ context.Context, target url.URL, result any) error {
				if target.String() != pulls+"/7" {
					t.Fatalf("unexpected author lookup: %s", target.String())
				}
				result.(*pullRequestDetails).User.ID = tc.author
				return nil
			})
			if (err == nil) != tc.want {
				t.Fatalf("authorization err = %v, want allowed %v", err, tc.want)
			}
			if tc.name == "stacked PR" && string(forwarded.Body) != `{"base":"agent/parent","head":"agent/topic/nested"}` {
				t.Fatalf("forwarded body = %s", forwarded.Body)
			}
		})
	}
}

func TestDraftChangeRequiresMatchingPR(t *testing.T) {
	const (
		api   = "https://github.example/api/v3"
		prURL = api + "/repos/owner/repo/pulls/7"
	)
	for _, tc := range []struct {
		name, body, response string
		editOwn, want        bool
	}{
		{"ready", `{"draft":false}`, `{"number":7,"node_id":"PR_from_lookup","user":{"id":123},"base":{"repo":{"full_name":"owner/repo"}}}`, true, true},
		{"missing node ID", `{"draft":false}`, `{"number":7,"user":{"id":123},"base":{"repo":{"full_name":"owner/repo"}}}`, true, false},
		{"wrong number", `{"draft":true}`, `{"number":8,"node_id":"PR_from_lookup","user":{"id":123},"base":{"repo":{"full_name":"owner/repo"}}}`, true, false},
		{"wrong base repo", `{"draft":true}`, `{"number":7,"node_id":"PR_from_lookup","user":{"id":123},"base":{"repo":{"full_name":"other/repo"}}}`, true, false},
		{"close only", `{"draft":false}`, `{"number":7,"node_id":"PR_from_lookup","user":{"id":123},"base":{"repo":{"full_name":"owner/repo"}}}`, false, false},
		{"client node ID", `{"draft":true,"node_id":"PR_client_supplied"}`, `{"number":7,"node_id":"PR_from_lookup","user":{"id":123},"base":{"repo":{"full_name":"owner/repo"}}}`, true, false},
		{"non-boolean draft", `{"draft":"false"}`, `{"number":7,"node_id":"PR_from_lookup","user":{"id":123},"base":{"repo":{"full_name":"owner/repo"}}}`, true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			policy := PullRequestPolicy{APIBaseURL: api, Repository: "owner/repo", EditOwn: tc.editOwn, CloseOwn: true, CredentialPrincipalID: 123}
			req := httptest.NewRequest("PATCH", prURL, strings.NewReader(tc.body))
			forward, err := policy.Authorize(req, func(_ context.Context, target url.URL, result any) error {
				if target.String() != prURL {
					t.Fatalf("unexpected PR lookup: %s", target.String())
				}
				return json.Unmarshal([]byte(tc.response), result)
			})
			if (err == nil) != tc.want {
				t.Fatalf("authorization err = %v, want allowed %v", err, tc.want)
			}
			if tc.want && (forward.Draft == nil || forward.Draft.URL.String() != "https://github.example/api/graphql") {
				t.Fatalf("expected the GitHub Enterprise GraphQL mutation, got %+v", forward.Draft)
			}
		})
	}
}
