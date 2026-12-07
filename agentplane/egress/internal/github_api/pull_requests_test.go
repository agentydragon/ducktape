package githubapi

import (
	"context"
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
		{"draft over REST", "PATCH", pulls + "/7", `{"draft":false}`, 123, false},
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
			forwarded, err := p.AuthorizePullRequest(req, func(_ context.Context, target url.URL) (int64, error) {
				if target.String() != pulls+"/7" {
					t.Fatalf("unexpected author lookup: %s", target.String())
				}
				return tc.author, nil
			})
			if (err == nil) != tc.want {
				t.Fatalf("authorization err = %v, want allowed %v", err, tc.want)
			}
			if tc.name == "stacked PR" && string(forwarded) != `{"base":"agent/parent","head":"agent/topic/nested"}` {
				t.Fatalf("forwarded body = %s", forwarded)
			}
		})
	}
}
