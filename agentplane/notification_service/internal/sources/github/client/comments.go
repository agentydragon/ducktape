package client

import (
	"context"
	"errors"
	"time"

	githubmodel "github.com/agentydragon/ducktape/agentplane/notification_service/internal/sources/github/model" // Distinguishes GitHub-owned types from common notification model types.

	"github.com/google/go-github/v93/github"
)

// PullRequestComments reads comments updated since the given time for one pull request. Event selects either issue comments
// or inline pull request review comments. Every page uses the same since value; a malformed comment or failed page
// makes the complete read fail.
func (c *Client) PullRequestComments(ctx context.Context, repository string, number int, installationID int64, event githubmodel.EventName, since time.Time) ([]githubmodel.CommentObservation, error) {
	owner, name, err := splitRepository(repository)
	if err != nil {
		return nil, err
	}
	if number <= 0 {
		return nil, errors.New("pull request number must be above 0")
	}
	if event != githubmodel.EventIssueComment && event != githubmodel.EventPullRequestReviewComment {
		return nil, errors.New("event must be issue_comment or pull_request_review_comment")
	}

	observations := make([]githubmodel.CommentObservation, 0)
	since = since.UTC()
	switch event {
	case githubmodel.EventIssueComment:
		pages := installationPages(ctx, c, installationID, coreReads, "issue comments", func(ctx context.Context, client *github.Client, opts github.ListOptions) ([]*github.IssueComment, *github.Response, error) {
			return client.Issues.ListComments(ctx, owner, name, number, &github.IssueListCommentsOptions{
				Since:       &since,
				ListOptions: opts,
			})
		})
		for comments, err := range pages {
			if err != nil {
				return nil, err
			}
			for _, comment := range comments {
				observation, err := issueCommentObservation(comment)
				if err != nil {
					return nil, err
				}
				observations = append(observations, observation)
			}
		}
	case githubmodel.EventPullRequestReviewComment:
		pages := installationPages(ctx, c, installationID, coreReads, "pull request review comments", func(ctx context.Context, client *github.Client, opts github.ListOptions) ([]*github.PullRequestComment, *github.Response, error) {
			return client.PullRequests.ListComments(ctx, owner, name, number, &github.PullRequestListCommentsOptions{
				Since:       since,
				ListOptions: opts,
			})
		})
		for comments, err := range pages {
			if err != nil {
				return nil, err
			}
			for _, comment := range comments {
				observation, err := pullRequestCommentObservation(comment)
				if err != nil {
					return nil, err
				}
				observations = append(observations, observation)
			}
		}
	}
	return observations, nil
}

func issueCommentObservation(comment *github.IssueComment) (githubmodel.CommentObservation, error) {
	if comment == nil {
		return githubmodel.CommentObservation{}, &InvalidResponseError{Reason: "issue comment is missing"}
	}
	return normalizeCommentObservation(githubmodel.CommentObservation{
		ID:        comment.GetID(),
		User:      commentUser(comment.GetUser()),
		CreatedAt: commentTime(comment.CreatedAt),
		UpdatedAt: commentTime(comment.UpdatedAt),
		Body:      comment.GetBody(),
		HTMLURL:   comment.GetHTMLURL(),
	})
}

func pullRequestCommentObservation(comment *github.PullRequestComment) (githubmodel.CommentObservation, error) {
	if comment == nil {
		return githubmodel.CommentObservation{}, &InvalidResponseError{Reason: "pull request review comment is missing"}
	}
	return normalizeCommentObservation(githubmodel.CommentObservation{
		ID:                comment.GetID(),
		User:              commentUser(comment.GetUser()),
		CreatedAt:         commentTime(comment.CreatedAt),
		UpdatedAt:         commentTime(comment.UpdatedAt),
		Body:              comment.GetBody(),
		HTMLURL:           comment.GetHTMLURL(),
		Path:              comment.GetPath(),
		Line:              comment.Line,
		OriginalLine:      comment.OriginalLine,
		StartLine:         comment.StartLine,
		OriginalStartLine: comment.OriginalStartLine,
		Position:          comment.Position,
		OriginalPosition:  comment.OriginalPosition,
		CommitSHA:         comment.GetCommitID(),
		OriginalCommitSHA: comment.GetOriginalCommitID(),
		DiffHunk:          comment.GetDiffHunk(),
		Side:              comment.GetSide(),
		StartSide:         comment.GetStartSide(),
		SubjectType:       comment.GetSubjectType(),
		InReplyToID:       comment.InReplyTo,
	})
}

func commentUser(user *github.User) *githubmodel.Reviewer {
	if user == nil {
		return nil
	}
	return &githubmodel.Reviewer{ID: user.GetID(), Login: user.GetLogin()}
}

func commentTime(timestamp *github.Timestamp) time.Time {
	if timestamp == nil {
		return time.Time{}
	}
	return timestamp.Time.UTC()
}

func normalizeCommentObservation(comment githubmodel.CommentObservation) (githubmodel.CommentObservation, error) {
	normalized, err := githubmodel.NormalizeComment(comment)
	if err != nil {
		return githubmodel.CommentObservation{}, &InvalidResponseError{Reason: err.Error()}
	}
	return normalized, nil
}
