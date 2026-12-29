package client

import (
	"context"
	"errors"
	"iter"
	"time"

	"github.com/agentydragon/ducktape/agentplane/github_observer/internal/sources/github/observation"
	githubmodel "github.com/agentydragon/ducktape/agentplane/subscriptions/github/model" // Distinguishes GitHub-owned types from common subscription model types.

	"github.com/google/go-github/v93/github"
)

// PullRequestComments reads comments updated since the given time for one pull request. Event selects either issue comments
// or inline pull request review comments. Every page uses the same since value; a malformed comment or failed page
// makes the complete read fail.
func (c *Client) PullRequestComments(ctx context.Context, repository string, number int, installationID int64, event githubmodel.EventName, since time.Time) ([]observation.Comment, error) {
	owner, name, err := splitRepository(repository)
	if err != nil {
		return nil, err
	}
	if number <= 0 {
		return nil, errors.New("pull request number must be above 0")
	}
	since = since.UTC()
	switch event {
	case githubmodel.EventIssueComment:
		pages := installationPages(ctx, c, installationID, coreReads, "issue comments", func(ctx context.Context, client *github.Client, opts github.ListOptions) ([]*github.IssueComment, *github.Response, error) {
			return client.Issues.ListComments(ctx, owner, name, number, &github.IssueListCommentsOptions{
				Since:       &since,
				ListOptions: opts,
			})
		})
		return collectComments(pages, issueCommentObservation)
	case githubmodel.EventPullRequestReviewComment:
		pages := installationPages(ctx, c, installationID, coreReads, "pull request review comments", func(ctx context.Context, client *github.Client, opts github.ListOptions) ([]*github.PullRequestComment, *github.Response, error) {
			return client.PullRequests.ListComments(ctx, owner, name, number, &github.PullRequestListCommentsOptions{
				Since:       since,
				ListOptions: opts,
			})
		})
		return collectComments(pages, pullRequestCommentObservation)
	default:
		return nil, errors.New("event must be issue_comment or pull_request_review_comment")
	}
}

func collectComments[T any](pages iter.Seq2[[]T, error], normalize func(T) (observation.Comment, error)) ([]observation.Comment, error) {
	var observations []observation.Comment
	for comments, err := range pages {
		if err != nil {
			return nil, err
		}
		for _, comment := range comments {
			observed, err := normalize(comment)
			if err != nil {
				return nil, err
			}
			observations = append(observations, observed)
		}
	}
	return observations, nil
}

func issueCommentObservation(comment *github.IssueComment) (observation.Comment, error) {
	if comment == nil {
		return observation.Comment{}, &InvalidResponseError{Reason: "issue comment is missing"}
	}
	return normalizeCommentObservation(observation.Comment{
		ID:        comment.GetID(),
		User:      commentUser(comment.GetUser()),
		CreatedAt: commentTime(comment.CreatedAt),
		UpdatedAt: commentTime(comment.UpdatedAt),
		Body:      comment.GetBody(),
		HTMLURL:   comment.GetHTMLURL(),
	})
}

func pullRequestCommentObservation(comment *github.PullRequestComment) (observation.Comment, error) {
	if comment == nil {
		return observation.Comment{}, &InvalidResponseError{Reason: "pull request review comment is missing"}
	}
	return normalizeCommentObservation(observation.Comment{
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

func commentUser(user *github.User) *observation.Reviewer {
	if user == nil {
		return nil
	}
	return &observation.Reviewer{ID: user.GetID(), Login: user.GetLogin()}
}

func commentTime(timestamp *github.Timestamp) time.Time {
	if timestamp == nil {
		return time.Time{}
	}
	return timestamp.Time.UTC()
}

func normalizeCommentObservation(comment observation.Comment) (observation.Comment, error) {
	normalized, err := observation.NormalizeComment(comment)
	if err != nil {
		return observation.Comment{}, &InvalidResponseError{Reason: err.Error()}
	}
	return normalized, nil
}
