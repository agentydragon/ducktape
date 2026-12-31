package storagecodec

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/github_observer/internal/sources/github/observation"

	"github.com/agentydragon/ducktape/agentplane/github_observer/storagepb"
	"google.golang.org/protobuf/proto"
)

func TestWebhookProviderTime(t *testing.T) {
	const updated = "2026-01-02T03:04:05Z"
	want := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)
	for event, key := range map[string]string{
		"pull_request": "pull_request", "issue_comment": "comment", "pull_request_review_comment": "comment", "issues": "issue",
		"check_run": "check_run", "check_suite": "check_suite", "workflow_run": "workflow_run", "status": "",
	} {
		payload := fmt.Sprintf(`{"updated_at":%q}`, updated)
		if key != "" {
			payload = fmt.Sprintf(`{%q:%s,"updated_at":"2025-01-01T00:00:00Z"}`, key, payload)
		}
		stored, _, err := EncodeFact([]byte(payload))
		if err != nil {
			t.Fatal(err)
		}
		if got := UpdatedAt(event, stored.Fact); got == nil || !got.Equal(want) {
			t.Errorf("%s: got %v", event, got)
		}
	}
}

func TestMailboxReplay(t *testing.T) {
	// Old Dispatcher entries can be retried by a new binary with the same key.
	for _, payload := range []string{
		`{"action":"opened","pull_request":{"body":"a\u003cb","id":9007199254740993,"locked":false,"title":""}}`,
		`{"check_run":{"id":9007199254740993,"name":"a\u0000b\ud800"}}`,
		`{"workflow_job":{"labels":["test"],"steps":[{"name":"test","number":1}]}}`,
	} {
		stored, wire, err := EncodeFact([]byte(payload))
		if err != nil {
			t.Fatal(err)
		}
		if got, err := ReadFact(wire, nil); err != nil || string(got) != payload {
			t.Errorf("replay: %s, %v; want %s", got, err, payload)
		}
		if stored.Fact.GetPullRequest() != nil {
			if got, err := Mailbox(stored.Fact); err != nil || string(got) != payload {
				t.Errorf("render: %s, %v; want %s", got, err, payload)
			}
		}
	}
	snapshot := &storagepb.BranchHead{Kind: new("branch_head_observation"), Repository: new("test/test"), Branch: new("test"), ObservedAt: new("2026-01-01T00:00:00Z")}
	const want = `{"kind":"branch_head_observation","repository":"test/test","branch":"test","headSha":null,"previousHeadSha":null,"observedAt":"2026-01-01T00:00:00Z","webhookSeen":null}`
	if got, err := Mailbox(snapshot); err != nil || string(got) != want {
		t.Fatalf("snapshot: %s, %v", got, err)
	}
}

func TestGitHubCommitObservationsUseNativeCamelCasePayloadFields(t *testing.T) {
	conclusion := "success"
	startedAt := time.Date(2026, 10, 27, 10, 0, 0, 0, time.UTC)
	checkRun := observation.CheckRun{
		RepositoryID: 22, HeadSHA: strings.Repeat("a", 40), AppID: 1001, ID: 42, Name: "build",
		Status: observation.CheckRunCompleted, Conclusion: &conclusion,
		DetailsURL: "https://example.test/checks/42", StartedAt: &startedAt,
	}
	encoded, err := Mailbox(CheckRun(checkRun))
	if err != nil {
		t.Fatal(err)
	}
	want := `{"repositoryId":22,"headSha":"` + strings.Repeat("a", 40) + `","id":42,"appId":1001,"name":"build","status":"completed","conclusion":"success","detailsUrl":"https://example.test/checks/42","startedAt":"2026-10-27T10:00:00Z"}`
	if string(encoded) != want {
		t.Errorf("got %s, want %s", encoded, want)
	}

	commitStatus := observation.CommitStatus{
		RepositoryID: 22, SHA: strings.Repeat("b", 40), ID: 52, Context: "ci/unit",
		State: observation.CommitStatusSuccess, TargetURL: "https://example.test/status/52", Description: new("unit tests passed"),
	}
	encoded, err = Mailbox(CommitStatus(commitStatus))
	if err != nil {
		t.Fatal(err)
	}
	want = `{"repositoryId":22,"sha":"` + strings.Repeat("b", 40) + `","id":52,"context":"ci/unit","state":"success","targetUrl":"https://example.test/status/52","description":"unit tests passed"}`
	if string(encoded) != want {
		t.Errorf("got %s, want %s", encoded, want)
	}
}

func TestCommentObservationUsesLowerCamelJSONFields(t *testing.T) {
	createdAt := time.Date(2026, 10, 27, 10, 0, 0, 0, time.UTC)
	comment := observation.Comment{
		ID: 1, CreatedAt: createdAt, UpdatedAt: createdAt, Body: "inline", HTMLURL: "https://example.test/comment/1",
		Path: "main.go", CommitSHA: "abc", OriginalCommitSHA: "def", Line: new(3), OriginalLine: new(2),
	}
	encoded, err := Mailbox(Comment(7, comment, createdAt))
	if err != nil {
		t.Fatal(err)
	}
	want := `{"pullRequestNumber":7,"id":1,"createdAt":"2026-10-27T10:00:00Z","updatedAt":"2026-10-27T10:00:00Z","body":"inline","htmlUrl":"https://example.test/comment/1","path":"main.go","line":3,"originalLine":2,"commitSha":"abc","originalCommitSha":"def","observedAt":"2026-10-27T10:00:00Z"}`
	if string(encoded) != want {
		t.Errorf("got %s, want %s", encoded, want)
	}
}

func TestReplayOnlyWhenTypedDecodeFails(t *testing.T) {
	const comment = `{"body":"a\ud800b"}`
	wire, err := MigrateObservation("issue_comment", []byte(comment))
	var obs storagepb.Observation
	if err != nil {
		t.Errorf("migrate comment: %v", err)
	} else if err := proto.Unmarshal(wire, &obs); err != nil || obs.Value != nil || string(obs.Replay) != comment {
		t.Errorf("expected replay-only comment, got %v, %v", &obs, err)
	}
	for _, payload := range []string{
		`{"check_run":{"id":1,"pull_requests":{}}}`,
		`{"pull_request":{"number":1.5}}`,
	} {
		_, wire, err := EncodeFact([]byte(payload))
		if err != nil {
			t.Errorf("encode %s: %v", payload, err)
			continue
		}
		var stored storagepb.StoredFact
		if err := proto.Unmarshal(wire, &stored); err != nil || stored.Fact != nil || string(stored.Replay) != payload {
			t.Errorf("expected replay-only fact, got %v, %v", &stored, err)
		}
	}
}
