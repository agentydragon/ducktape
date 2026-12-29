package observation

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func TestGitHubCommitObservationsUseNativeCamelCasePayloadFields(t *testing.T) {
	conclusion := "success"
	startedAt := time.Date(2026, 10, 27, 10, 0, 0, 0, time.UTC)
	checkRun := CheckRun{
		RepositoryID: 22, HeadSHA: strings.Repeat("a", 40), AppID: 1001, ID: 42, Name: "build",
		Status: CheckRunCompleted, Conclusion: &conclusion,
		DetailsURL: "https://example.test/checks/42", StartedAt: &startedAt,
	}
	encoded, err := json.Marshal(checkRun)
	if err != nil {
		t.Fatal(err)
	}
	want := `{"repositoryId":22,"headSha":"` + strings.Repeat("a", 40) + `","id":42,"appId":1001,"name":"build","status":"completed","conclusion":"success","detailsUrl":"https://example.test/checks/42","startedAt":"2026-10-27T10:00:00Z"}`
	if string(encoded) != want {
		t.Errorf("got %s, want %s", encoded, want)
	}

	commitStatus := CommitStatus{
		RepositoryID: 22, SHA: strings.Repeat("b", 40), ID: 52, Context: "ci/unit",
		State: CommitStatusSuccess, TargetURL: "https://example.test/status/52", Description: new("unit tests passed"),
	}
	encoded, err = json.Marshal(commitStatus)
	if err != nil {
		t.Fatal(err)
	}
	want = `{"repositoryId":22,"sha":"` + strings.Repeat("b", 40) + `","id":52,"context":"ci/unit","state":"success","targetUrl":"https://example.test/status/52","description":"unit tests passed"}`
	if string(encoded) != want {
		t.Errorf("got %s, want %s", encoded, want)
	}
}

func TestNormalizeCommentRequiresOrderedTimestampsAndNormalizesUTC(t *testing.T) {
	location := time.FixedZone("offset", -7*60*60)
	createdAt := time.Date(2026, 10, 27, 1, 2, 3, 456789123, location)
	updatedAt := time.Date(2026, 10, 27, 1, 4, 5, 987654321, location)
	comment, err := NormalizeComment(Comment{
		ID: 1, CreatedAt: createdAt, UpdatedAt: updatedAt,
		User: &Reviewer{ID: 2, Login: "reviewer"}, Body: "comment", HTMLURL: "https://example.test/comment/1",
	})
	if err != nil {
		t.Fatal(err)
	}
	if comment.CreatedAt.Location() != time.UTC || comment.UpdatedAt.Location() != time.UTC {
		t.Errorf("comment timestamps have locations %v and %v, want UTC", comment.CreatedAt.Location(), comment.UpdatedAt.Location())
	}
	if want := createdAt.UTC().Truncate(time.Microsecond); !comment.CreatedAt.Equal(want) {
		t.Errorf("CreatedAt = %s, want %s", comment.CreatedAt, want)
	}
	if want := updatedAt.UTC().Truncate(time.Microsecond); !comment.UpdatedAt.Equal(want) {
		t.Errorf("UpdatedAt = %s, want %s", comment.UpdatedAt, want)
	}
}

func TestNormalizeCommentRejectsInvalidRequiredFields(t *testing.T) {
	createdAt := time.Date(2026, 10, 27, 1, 2, 3, 0, time.UTC)
	updatedAt := createdAt.Add(time.Minute)
	valid := Comment{ID: 1, CreatedAt: createdAt, UpdatedAt: updatedAt}
	for name, edit := range map[string]func(*Comment){
		"missing ID":             func(comment *Comment) { comment.ID = 0 },
		"missing created time":   func(comment *Comment) { comment.CreatedAt = time.Time{} },
		"missing updated time":   func(comment *Comment) { comment.UpdatedAt = time.Time{} },
		"updated before created": func(comment *Comment) { comment.UpdatedAt = comment.CreatedAt.Add(-time.Nanosecond) },
		"invalid user":           func(comment *Comment) { comment.User = &Reviewer{Login: "reviewer"} },
		"negative line": func(comment *Comment) {
			line := -1
			comment.Line = &line
		},
	} {
		t.Run(name, func(t *testing.T) {
			comment := valid
			edit(&comment)
			if _, err := NormalizeComment(comment); err == nil {
				t.Error("NormalizeComment() succeeded")
			}
		})
	}
}

func TestCommentObservationUsesLowerCamelJSONFields(t *testing.T) {
	createdAt := time.Date(2026, 10, 27, 10, 0, 0, 0, time.UTC)
	comment := Comment{
		ID: 1, CreatedAt: createdAt, UpdatedAt: createdAt, Body: "inline", HTMLURL: "https://example.test/comment/1",
		Path: "main.go", CommitSHA: "abc", OriginalCommitSHA: "def", Line: new(3), OriginalLine: new(2),
	}
	encoded, err := json.Marshal(comment)
	if err != nil {
		t.Fatal(err)
	}
	want := `{"id":1,"createdAt":"2026-10-27T10:00:00Z","updatedAt":"2026-10-27T10:00:00Z","body":"inline","htmlUrl":"https://example.test/comment/1","path":"main.go","line":3,"originalLine":2,"commitSha":"abc","originalCommitSha":"def"}`
	if string(encoded) != want {
		t.Errorf("got %s, want %s", encoded, want)
	}
}
