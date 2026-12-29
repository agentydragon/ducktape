package client

import (
	"context"
	"errors"

	"github.com/agentydragon/ducktape/agentplane/github_observer/internal/sources/github/observation"
	githubmodel "github.com/agentydragon/ducktape/agentplane/subscriptions/github/model" // Distinguishes GitHub-owned types from common subscription model types.

	"github.com/google/go-github/v93/github"
)

// PullRequestReviews reads submitted and dismissed reviews for one pull request. Pending reviews are not events
// and are omitted. GitHub returns review records in chronological order; the client preserves that order.
func (c *Client) PullRequestReviews(ctx context.Context, repository string, number int, installationID int64) ([]observation.Review, error) {
	owner, name, err := splitRepository(repository)
	if err != nil {
		return nil, err
	}
	if number <= 0 {
		return nil, errors.New("pull request number must be above 0")
	}

	observations := make([]observation.Review, 0)
	pages := installationPages(ctx, c, installationID, coreReads, "pull request reviews", func(ctx context.Context, client *github.Client, opts github.ListOptions) ([]*github.PullRequestReview, *github.Response, error) {
		return client.PullRequests.ListReviews(ctx, owner, name, number, &opts)
	})
	for reviews, err := range pages {
		if err != nil {
			return nil, err
		}
		for _, review := range reviews {
			observed, err := ReviewObservation(review)
			if err != nil {
				return nil, err
			}
			if observed != nil {
				observations = append(observations, *observed)
			}
		}
	}
	return observations, nil
}

// ReviewObservation normalizes the review fields shared by the REST list and pull_request_review webhook. It
// deliberately preserves review.CommitID rather than matching it against the pull request's current head.
func ReviewObservation(review *github.PullRequestReview) (*observation.Review, error) {
	if review == nil {
		return nil, &InvalidResponseError{Reason: "pull request review is missing"}
	}

	var state observation.ReviewState
	switch review.GetState() {
	case "PENDING", "pending":
		return nil, nil
	case "APPROVED", "approved":
		state = observation.ReviewApproved
	case "CHANGES_REQUESTED", "changes_requested":
		state = observation.ReviewChangesRequested
	case "COMMENTED", "commented":
		state = observation.ReviewCommented
	case "DISMISSED", "dismissed":
		state = observation.ReviewDismissed
	default:
		return nil, &InvalidResponseError{Reason: "pull request review state is invalid"}
	}

	if review.GetID() <= 0 {
		return nil, &InvalidResponseError{Reason: "pull request review id is missing or invalid"}
	}
	reviewer := review.GetUser()
	if reviewer == nil || reviewer.GetID() <= 0 || reviewer.GetLogin() == "" {
		return nil, &InvalidResponseError{Reason: "pull request review reviewer identity is missing or invalid"}
	}
	commitSHA := review.GetCommitID()
	if !githubmodel.IsCommitSHA(commitSHA) {
		return nil, &InvalidResponseError{Reason: "pull request review commit SHA is missing or invalid"}
	}

	return &observation.Review{
		ID:          review.GetID(),
		Reviewer:    observation.Reviewer{ID: reviewer.GetID(), Login: reviewer.GetLogin()},
		State:       state,
		CommitSHA:   commitSHA,
		SubmittedAt: timestampTime(review.SubmittedAt),
		Body:        review.GetBody(),
		HTMLURL:     review.GetHTMLURL(),
	}, nil
}
