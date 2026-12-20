package model

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func TestIsCommitSHA(t *testing.T) {
	for _, test := range []struct {
		sha  string
		want bool
	}{
		{sha: strings.Repeat("a", 40), want: true},
		{sha: strings.ToUpper(strings.Repeat("a", 40))},
		{sha: strings.Repeat("g", 40)},
		{sha: strings.Repeat("a", 39)},
	} {
		if got := IsCommitSHA(test.sha); got != test.want {
			t.Errorf("IsCommitSHA(%q) = %v, want %v", test.sha, got, test.want)
		}
	}
}

func TestSubscriptionRejectsInvalidSubjectsBeforeSelectingDefaults(t *testing.T) {
	for _, subject := range []Subject{
		nil,
		PullRequestSubject{Number: -1},
		IssueSubject{Number: 0},
		BranchSubject{Name: ""},
		BranchSubject{Name: strings.Repeat("a", 256)},
		CommitSubject{SHA: strings.Repeat("A", 40)},
	} {
		source := Source{Repository: "owner/repo", Subject: subject}
		if err := source.Validate(); err == nil {
			t.Errorf("accepted subject %+v", subject)
		}
	}
}

func TestSelectedCIEventsDistinguishesUnknownAndEmpty(t *testing.T) {
	if got := SelectedCIEvents(nil); got != nil {
		t.Errorf("missing filters produced a known selection: %v", got)
	}
	if got := SelectedCIEvents([]EventFilter{{Event: EventPush}}); got == nil || len(got) != 0 {
		t.Errorf("push-only filter should have a known empty CI selection: %#v", got)
	}
}

func TestWorkflowRunsAreOptInForRevisionSubjects(t *testing.T) {
	for _, subject := range []Subject{
		PullRequestSubject{Number: 7}, BranchSubject{Name: "main"}, CommitSubject{SHA: strings.Repeat("a", 40)},
	} {
		source := Source{Repository: "owner/repo", Subject: subject}
		for _, filter := range source.Filters() {
			if filter.Event == EventWorkflowRun {
				t.Errorf("%T receives workflow runs by default", subject)
			}
		}
		source.Events = []EventFilter{{Event: EventWorkflowRun}}
		if err := source.Validate(); err != nil {
			t.Errorf("%T cannot opt into workflow runs: %v", subject, err)
		}
	}
	issue := Source{Repository: "owner/repo", Subject: IssueSubject{Number: 7}, Events: []EventFilter{{Event: EventWorkflowRun}}}
	if err := issue.Validate(); err == nil {
		t.Error("an issue cannot select CI events")
	}
}

func TestMergeabilityChangedIsAPullRequestOnlyActionlessSelector(t *testing.T) {
	pr := Source{Repository: "test-owner/test-repo", Subject: PullRequestSubject{Number: 7}}
	explicit := pr
	explicit.Events = []EventFilter{{Event: EventMergeabilityChanged}}
	if err := explicit.Validate(); err != nil {
		t.Fatalf("pull request selector: %v", err)
	}
	for _, actions := range [][]string{{"opened"}, {}} {
		source := Source{Repository: pr.Repository, Subject: pr.Subject, Events: []EventFilter{{Event: EventMergeabilityChanged, Actions: actions}}}
		if err := source.Validate(); err == nil {
			t.Errorf("selector with actions %v was accepted", actions)
		}
	}
	for _, subject := range []Subject{
		IssueSubject{Number: 7}, BranchSubject{Name: "test-branch"}, CommitSubject{SHA: strings.Repeat("a", 40)},
	} {
		source := Source{Repository: pr.Repository, Subject: subject, Events: []EventFilter{{Event: EventMergeabilityChanged}}}
		if err := source.Validate(); err == nil {
			t.Errorf("selector was accepted for %T", subject)
		}
	}
	found := false
	for _, filter := range pr.Filters() {
		found = found || filter.Event == EventMergeabilityChanged
	}
	if !found {
		t.Fatal("default pull-request events omit mergeability_changed")
	}
}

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
	requireEqual(t, string(encoded), want)

	commitStatus := CommitStatus{
		RepositoryID: 22, SHA: strings.Repeat("b", 40), ID: 52, Context: "ci/unit",
		State: CommitStatusSuccess, TargetURL: "https://example.test/status/52", Description: new("unit tests passed"),
	}
	encoded, err = json.Marshal(commitStatus)
	if err != nil {
		t.Fatal(err)
	}
	want = `{"repositoryId":22,"sha":"` + strings.Repeat("b", 40) + `","id":52,"context":"ci/unit","state":"success","targetUrl":"https://example.test/status/52","description":"unit tests passed"}`
	requireEqual(t, string(encoded), want)
}

func TestGitHubCommitObservationSelectionIsPROnlyAndRespectsCheckRunPolicy(t *testing.T) {
	for name, source := range map[string]Source{
		"branch default": {Repository: "owner/repo", Subject: BranchSubject{Name: "main"}},
		"commit with explicit selectors": {
			Repository: "owner/repo", Subject: CommitSubject{SHA: strings.Repeat("a", 40)},
			Events: []EventFilter{{Event: EventCheckRun}, {Event: EventStatus}},
		},
	} {
		t.Run(name, func(t *testing.T) {
			requireEqual(t, source.CommitObservationSelection(), CommitObservationSelection{})
		})
	}
	pr := Source{Repository: "owner/repo", Subject: PullRequestSubject{Number: 1}}
	requireEqual(t, pr.CommitObservationSelection(), CommitObservationSelection{CheckRuns: true, CompletedCheckRunsOnly: true, CommitStatuses: true})
	pr.Events = []EventFilter{{Event: EventCheckRun}}
	requireEqual(t, pr.CommitObservationSelection(), CommitObservationSelection{CheckRuns: true})
	pr.Events = []EventFilter{{Event: EventCheckRun, Actions: []string{"completed"}}, {Event: EventStatus}}
	requireEqual(t, pr.CommitObservationSelection(), CommitObservationSelection{CommitStatuses: true})
	pr.Events = []EventFilter{{Event: EventCheckRun, Actions: []string{"created"}}}
	requireEqual(t, pr.CommitObservationSelection(), CommitObservationSelection{})
}

func TestNormalizeCommentRequiresOrderedTimestampsAndNormalizesUTC(t *testing.T) {
	location := time.FixedZone("offset", -7*60*60)
	createdAt := time.Date(2026, 10, 27, 1, 2, 3, 456789123, location)
	updatedAt := time.Date(2026, 10, 27, 1, 4, 5, 987654321, location)
	comment, err := NormalizeComment(CommentObservation{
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
	valid := CommentObservation{ID: 1, CreatedAt: createdAt, UpdatedAt: updatedAt}
	for name, edit := range map[string]func(*CommentObservation){
		"missing ID":             func(comment *CommentObservation) { comment.ID = 0 },
		"missing created time":   func(comment *CommentObservation) { comment.CreatedAt = time.Time{} },
		"missing updated time":   func(comment *CommentObservation) { comment.UpdatedAt = time.Time{} },
		"updated before created": func(comment *CommentObservation) { comment.UpdatedAt = comment.CreatedAt.Add(-time.Nanosecond) },
		"invalid user":           func(comment *CommentObservation) { comment.User = &Reviewer{Login: "reviewer"} },
		"negative line": func(comment *CommentObservation) {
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
	comment := CommentObservation{
		ID: 1, CreatedAt: createdAt, UpdatedAt: createdAt, Body: "inline", HTMLURL: "https://example.test/comment/1",
		Path: "main.go", CommitSHA: "abc", OriginalCommitSHA: "def", Line: new(3), OriginalLine: new(2),
	}
	encoded, err := json.Marshal(comment)
	if err != nil {
		t.Fatal(err)
	}
	want := `{"id":1,"createdAt":"2026-10-27T10:00:00Z","updatedAt":"2026-10-27T10:00:00Z","body":"inline","htmlUrl":"https://example.test/comment/1","path":"main.go","line":3,"originalLine":2,"commitSha":"abc","originalCommitSha":"def"}`
	requireEqual(t, string(encoded), want)
}

func requireEqual[T comparable](t *testing.T, got, want T) {
	t.Helper()
	if got != want {
		t.Errorf("got %#v, want %#v", got, want)
	}
}
