package model

import (
	"time"

	"github.com/agentydragon/ducktape/agentplane/notification_service/model"
)

// CommentObservation is one issue comment or pull request review comment returned by GitHub.
// Inline fields are populated for pull request review comments when GitHub supplies them.
type CommentObservation struct {
	ID                int64     `json:"id"`
	User              *Reviewer `json:"user,omitempty"`
	CreatedAt         time.Time `json:"createdAt"`
	UpdatedAt         time.Time `json:"updatedAt"`
	Body              string    `json:"body"`
	HTMLURL           string    `json:"htmlUrl"`
	Path              string    `json:"path,omitempty"`
	Line              *int      `json:"line,omitempty"`
	OriginalLine      *int      `json:"originalLine,omitempty"`
	StartLine         *int      `json:"startLine,omitempty"`
	OriginalStartLine *int      `json:"originalStartLine,omitempty"`
	Position          *int      `json:"position,omitempty"`
	OriginalPosition  *int      `json:"originalPosition,omitempty"`
	CommitSHA         string    `json:"commitSha,omitempty"`
	OriginalCommitSHA string    `json:"originalCommitSha,omitempty"`
	DiffHunk          string    `json:"diffHunk,omitempty"`
	Side              string    `json:"side,omitempty"`
	StartSide         string    `json:"startSide,omitempty"`
	SubjectType       string    `json:"subjectType,omitempty"`
	InReplyToID       *int64    `json:"inReplyToId,omitempty"`
}

// NormalizeComment validates and normalizes one comment observation.
func NormalizeComment(comment CommentObservation) (CommentObservation, error) {
	if comment.ID <= 0 {
		return CommentObservation{}, model.Invalid("comment observation ID must be above 0")
	}
	if comment.CreatedAt.IsZero() || comment.UpdatedAt.IsZero() {
		return CommentObservation{}, model.Invalid("comment observation created and updated times are required")
	}
	if comment.UpdatedAt.Before(comment.CreatedAt) {
		return CommentObservation{}, model.Invalid("comment observation updated time precedes created time")
	}
	if comment.User != nil {
		if comment.User.ID <= 0 {
			return CommentObservation{}, model.Invalid("comment observation user ID must be above 0")
		}
		if err := model.CheckText("comment user login", comment.User.Login, 1, 255); err != nil {
			return CommentObservation{}, err
		}
	}
	if err := model.CheckText("comment body", comment.Body, 0, 65536); err != nil {
		return CommentObservation{}, err
	}
	if err := model.CheckText("comment HTML URL", comment.HTMLURL, 0, 4096); err != nil {
		return CommentObservation{}, err
	}
	for name, value := range map[string]string{
		"comment path":                comment.Path,
		"comment commit SHA":          comment.CommitSHA,
		"comment original commit SHA": comment.OriginalCommitSHA,
		"comment diff hunk":           comment.DiffHunk,
		"comment side":                comment.Side,
		"comment start side":          comment.StartSide,
		"comment subject type":        comment.SubjectType,
	} {
		if err := model.CheckText(name, value, 0, 65536); err != nil {
			return CommentObservation{}, err
		}
	}
	if (comment.Line != nil && *comment.Line < 0) || (comment.OriginalLine != nil && *comment.OriginalLine < 0) ||
		(comment.StartLine != nil && *comment.StartLine < 0) || (comment.OriginalStartLine != nil && *comment.OriginalStartLine < 0) ||
		(comment.Position != nil && *comment.Position < 0) || (comment.OriginalPosition != nil && *comment.OriginalPosition < 0) ||
		(comment.InReplyToID != nil && *comment.InReplyToID <= 0) {
		return CommentObservation{}, model.Invalid("comment observation contains an invalid line, position, or reply ID")
	}
	comment.CreatedAt = comment.CreatedAt.UTC().Truncate(time.Microsecond)
	comment.UpdatedAt = comment.UpdatedAt.UTC().Truncate(time.Microsecond)
	return comment, nil
}
