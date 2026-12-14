package client

import (
	"fmt"
	"net/http"
	"reflect"
	"testing"
	"time"

	githubmodel "github.com/agentydragon/ducktape/agentplane/notification_service/internal/sources/github/model" // Distinguishes GitHub-owned types from common notification model types.

	fixture "github.com/agentydragon/ducktape/agentplane/notification_service/internal/sources/github/testing" // Shared fake API server; avoids colliding with Go testing.
)

func TestPullRequestCommentsSelectsEndpointPaginatesAndPreservesFacts(t *testing.T) {
	const since = "2026-10-27T01:02:03Z"
	for name, test := range map[string]struct {
		event      githubmodel.EventName
		path       string
		firstPage  string
		secondPage string
		want       []githubmodel.CommentObservation
	}{
		"issue comments": {
			event:      githubmodel.EventIssueComment,
			path:       "/repos/owner/repo/issues/7/comments",
			firstPage:  `[{"id":11,"user":{"id":21,"login":"alice"},"created_at":"2026-10-27T03:02:03+02:00","updated_at":"2026-10-27T03:03:03+02:00","body":"issue comment","html_url":"https://github.test/comments/11"}]`,
			secondPage: `[{"id":12,"created_at":"2026-10-27T01:04:05Z","updated_at":"2026-10-27T01:04:05Z","body":"deleted author","html_url":"https://github.test/comments/12"}]`,
			want: []githubmodel.CommentObservation{
				{ID: 11, User: &githubmodel.Reviewer{ID: 21, Login: "alice"}, CreatedAt: time.Date(2026, 10, 27, 1, 2, 3, 0, time.UTC), UpdatedAt: time.Date(2026, 10, 27, 1, 3, 3, 0, time.UTC), Body: "issue comment", HTMLURL: "https://github.test/comments/11"},
				{ID: 12, CreatedAt: time.Date(2026, 10, 27, 1, 4, 5, 0, time.UTC), UpdatedAt: time.Date(2026, 10, 27, 1, 4, 5, 0, time.UTC), Body: "deleted author", HTMLURL: "https://github.test/comments/12"},
			},
		},
		"pull request review comments": {
			event:      githubmodel.EventPullRequestReviewComment,
			path:       "/repos/owner/repo/pulls/7/comments",
			firstPage:  `[{"id":31,"user":{"id":41,"login":"bob"},"created_at":"2026-10-27T01:02:03Z","updated_at":"2026-10-27T01:05:06Z","body":"inline comment","html_url":"https://github.test/comments/31","path":"main.go","line":8,"original_line":7,"start_line":6,"original_start_line":5,"position":9,"original_position":8,"commit_id":"current-sha","original_commit_id":"original-sha","diff_hunk":"@@ -1 +1 @@","side":"RIGHT","start_side":"LEFT","subject_type":"line","in_reply_to_id":30}]`,
			secondPage: `[{"id":32,"created_at":"2026-10-27T01:06:07Z","updated_at":"2026-10-27T01:06:07Z","body":"second page","html_url":"https://github.test/comments/32"}]`,
			want: []githubmodel.CommentObservation{
				{ID: 31, User: &githubmodel.Reviewer{ID: 41, Login: "bob"}, CreatedAt: time.Date(2026, 10, 27, 1, 2, 3, 0, time.UTC), UpdatedAt: time.Date(2026, 10, 27, 1, 5, 6, 0, time.UTC), Body: "inline comment", HTMLURL: "https://github.test/comments/31", Path: "main.go", Line: intPointer(8), OriginalLine: intPointer(7), StartLine: intPointer(6), OriginalStartLine: intPointer(5), Position: intPointer(9), OriginalPosition: intPointer(8), CommitSHA: "current-sha", OriginalCommitSHA: "original-sha", DiffHunk: "@@ -1 +1 @@", Side: "RIGHT", StartSide: "LEFT", SubjectType: "line", InReplyToID: int64Pointer(30)},
				{ID: 32, CreatedAt: time.Date(2026, 10, 27, 1, 6, 7, 0, time.UTC), UpdatedAt: time.Date(2026, 10, 27, 1, 6, 7, 0, time.UTC), Body: "second page", HTMLURL: "https://github.test/comments/32"},
			},
		},
	} {
		t.Run(name, func(t *testing.T) {
			fake := fixture.NewFake(t)
			fake.Handler = func(w http.ResponseWriter, r *http.Request, path string) bool {
				if path != test.path {
					return false
				}
				if r.Method != http.MethodGet {
					t.Errorf("comment method = %q, want GET", r.Method)
				}
				if got := r.URL.Query().Get("since"); got != since {
					t.Errorf("since = %q, want %q", got, since)
				}
				if got := r.URL.Query().Get("per_page"); got != "100" {
					t.Errorf("per_page = %q, want 100", got)
				}
				switch r.URL.Query().Get("page") {
				case "1":
					replyPage(w, r, path, "per_page=100&since="+since, 2, test.firstPage)
				case "2":
					replyPage(w, r, path, "per_page=100&since="+since, 0, test.secondPage)
				default:
					t.Errorf("unexpected comment page %q", r.URL.Query().Get("page"))
					return false
				}
				return true
			}

			observations, err := newTestClient(t, fake).PullRequestComments(t.Context(), "owner/repo", 7, installationID, test.event, time.Date(2026, 10, 27, 1, 2, 3, 0, time.FixedZone("offset", 3600)))
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(observations, test.want) {
				t.Errorf("PullRequestComments() = %+v, want %+v", observations, test.want)
			}
			if count := fake.Count(test.path); count != 2 {
				t.Errorf("comment page count = %d, want 2", count)
			}
		})
	}
}

func TestPullRequestCommentsRejectsInvalidInputsWithoutRequest(t *testing.T) {
	for name, input := range map[string]struct {
		repository string
		number     int
		event      githubmodel.EventName
	}{
		"invalid repository": {repository: "owner/name/extra", number: 7, event: githubmodel.EventIssueComment},
		"invalid number":     {repository: "owner/repo", number: 0, event: githubmodel.EventIssueComment},
		"unsupported event":  {repository: "owner/repo", number: 7, event: githubmodel.EventPullRequest},
	} {
		t.Run(name, func(t *testing.T) {
			fake := fixture.NewFake(t)
			_, err := newTestClient(t, fake).PullRequestComments(t.Context(), input.repository, input.number, installationID, input.event, time.Now())
			if err == nil {
				t.Fatal("PullRequestComments() succeeded")
			}
			if fake.Total() != 0 {
				t.Errorf("invalid input triggered %d GitHub requests", fake.Total())
			}
		})
	}
}

func TestPullRequestCommentsFailsWholeReadOnInvalidLaterPage(t *testing.T) {
	fake := fixture.NewFake(t)
	const path = "/repos/owner/repo/issues/7/comments"
	fake.Handler = func(w http.ResponseWriter, r *http.Request, gotPath string) bool {
		if gotPath != path {
			return false
		}
		if r.URL.Query().Get("page") == "1" {
			replyPage(w, r, path, "per_page=100", 2, `[{"id":11,"created_at":"2026-10-27T01:02:03Z","updated_at":"2026-10-27T01:02:03Z"}]`)
		} else {
			replyPage(w, r, path, "per_page=100", 0, `[{"id":12,"created_at":"2026-10-27T01:04:05Z"}]`)
		}
		return true
	}

	observations, err := newTestClient(t, fake).PullRequestComments(t.Context(), "owner/repo", 7, installationID, githubmodel.EventIssueComment, time.Time{})
	fixture.AsError[*InvalidResponseError](t, err)
	if observations != nil {
		t.Errorf("observations on error = %+v, want nil", observations)
	}
}

func TestPullRequestCommentsReturnsFailureFromLaterPage(t *testing.T) {
	fake := fixture.NewFake(t)
	const path = "/repos/owner/repo/pulls/7/comments"
	fake.Handler = func(w http.ResponseWriter, r *http.Request, gotPath string) bool {
		if gotPath != path {
			return false
		}
		if r.URL.Query().Get("page") == "1" {
			replyPage(w, r, path, "per_page=100", 2, `[]`)
		} else {
			w.WriteHeader(http.StatusServiceUnavailable)
			fmt.Fprint(w, `{"message":"unavailable"}`)
		}
		return true
	}

	observations, err := newTestClient(t, fake).PullRequestComments(t.Context(), "owner/repo", 7, installationID, githubmodel.EventPullRequestReviewComment, time.Time{})
	if failure := fixture.AsError[*StatusError](t, err); failure.StatusCode != http.StatusServiceUnavailable {
		t.Errorf("failure %+v", failure)
	}
	if observations != nil {
		t.Errorf("observations on error = %+v, want nil", observations)
	}
}

func intPointer(value int) *int       { return &value }
func int64Pointer(value int64) *int64 { return &value }
