package observation

import (
	"testing"
	"time"
)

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
