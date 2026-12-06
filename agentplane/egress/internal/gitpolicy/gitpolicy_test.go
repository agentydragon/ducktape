package gitpolicy

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"
)

func TestReceivePackAuthorization(t *testing.T) {
	empty := strings.Repeat("0", 40)
	old := strings.Repeat("a", 40)
	next := strings.Repeat("b", 40)
	command := func(oldID, newID, ref string) string {
		return oldID + " " + newID + " " + ref
	}
	packet := func(line string) string { return fmt.Sprintf("%04x%s", len(line)+4, line) }
	create := command(empty, next, "refs/heads/agent/team/work")
	update := command(old, next, "refs/heads/agent/update")
	ok := func(_ context.Context, ref, oldID, newID string) error {
		if ref != "refs/heads/agent/update" || oldID != old || newID != next {
			t.Fatalf("unexpected ancestry check: %q %q %q", ref, oldID, newID)
		}
		return nil
	}
	for _, tc := range []struct {
		name, body string
		confirm    ConfirmFastForward
		want       bool
	}{
		{"create nested branch", packet(create+"\x00 report-status-v2 side-band-64k agent=git/2.50") + "0000PACK", nil, true},
		{"verified update", packet(update) + "0000PACK", ok, true},
		{"no verifier", packet(update) + "0000PACK", nil, false},
		{"non-fast-forward", packet(update) + "0000PACK", func(context.Context, string, string, string) error { return errors.New("diverged") }, false},
		{"mixed push", packet(create) + packet(command(old, next, "refs/heads/main")) + "0000PACK", nil, false},
		{"tag", packet(command(empty, next, "refs/tags/agent/x")) + "0000PACK", nil, false},
		{"delete", packet(command(old, empty, "refs/heads/agent/x")) + "0000", nil, false},
		{"push options", packet(create+"\x00 push-options") + "0000", nil, false},
		{"truncated", packet(create) + "000", nil, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			body, err := AuthorizeReceivePack(t.Context(), strings.NewReader(tc.body), []PushPermission{
				{Refs: "refs/heads/agent/*", Create: true, FastForward: true},
			}, tc.confirm)
			if (err == nil) != tc.want {
				t.Fatalf("authorization err = %v, want allowed %v", err, tc.want)
			}
			if !tc.want {
				if body != nil {
					t.Fatal("denied push returned a body to forward")
				}
				return
			}
			forwarded, err := io.ReadAll(body)
			if err != nil || string(forwarded) != tc.body {
				t.Fatalf("forwarded = %q, err = %v", forwarded, err)
			}
		})
	}
}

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

func TestSmartHTTPDiscoveryIsServiceSpecific(t *testing.T) {
	p := SmartHTTPPolicy{RepositoryURL: "https://forge.example/team/repo.git", Fetch: true}
	for _, tc := range []struct {
		suffix string
		want   bool
	}{
		{"/info/refs?service=git-upload-pack", true},
		{"/info/refs?service=git-receive-pack", false},
		{"/info/refs", false},
		{"/info/refs?service=git-upload-pack&service=git-receive-pack", false},
	} {
		req := httptest.NewRequest(http.MethodGet, p.RepositoryURL+tc.suffix, nil)
		if _, err := p.Authorize(req, nil); (err == nil) != tc.want {
			t.Errorf("%s: err = %v, want allowed %v", tc.suffix, err, tc.want)
		}
	}
}
