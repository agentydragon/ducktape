package client

import (
	"context"
	"errors"

	"github.com/agentydragon/ducktape/agentplane/github_observer/internal/sources/github/observation"
	githubmodel "github.com/agentydragon/ducktape/agentplane/subscriptions/github/model" // Distinguishes GitHub-owned types from common subscription model types.

	"github.com/google/go-github/v93/github"
)

// PullRequestState interprets GitHub's state and merged fields for both REST and webhooks.
func PullRequestState(state string, merged bool) (observation.PullRequestState, error) {
	switch state {
	case "open":
		if merged {
			return "", &InvalidResponseError{Reason: "open pull request is marked merged"}
		}
		return observation.PullRequestOpen, nil
	case "closed":
		if merged {
			return observation.PullRequestMerged, nil
		}
		return observation.PullRequestClosed, nil
	default:
		return "", &InvalidResponseError{Reason: "pull request state is invalid"}
	}
}

// PullRequest reads a pull request as an installation.
func (c *Client) PullRequest(ctx context.Context, repository string, number int, installationID int64) (observation.PullRequest, error) {
	owner, name, err := splitRepository(repository)
	if err != nil {
		return observation.PullRequest{}, err
	}
	pullRequest, err := callAsInstallation(ctx, c, installationID, false, func(ctx context.Context, client *github.Client) (*github.PullRequest, *github.Response, error) {
		return client.PullRequests.Get(ctx, owner, name, number)
	})
	if err != nil {
		return observation.PullRequest{}, err
	}
	if pullRequest == nil || pullRequest.Number == nil {
		return observation.PullRequest{}, &InvalidResponseError{Reason: "pull request number is missing"}
	}
	if *pullRequest.Number != number {
		return observation.PullRequest{}, &SourceChangedError{Reason: "GitHub pull request identity changed"}
	}
	if pullRequest.State == nil {
		return observation.PullRequest{}, &InvalidResponseError{Reason: "pull request state is missing"}
	}
	if pullRequest.Merged == nil {
		return observation.PullRequest{}, &InvalidResponseError{Reason: "pull request merged state is missing"}
	}
	state, err := PullRequestState(*pullRequest.State, *pullRequest.Merged)
	if err != nil {
		return observation.PullRequest{}, err
	}
	base := pullRequest.GetBase()
	head := pullRequest.GetHead()
	if head.GetSHA() == "" {
		return observation.PullRequest{}, &InvalidResponseError{Reason: "pull request head is missing"}
	}
	observed := observation.PullRequest{
		HeadSHA: head.GetSHA(), BaseRef: base.GetRef(), State: state, Mergeability: observation.MergeabilityUnknown,
	}
	if state != observation.PullRequestOpen {
		if base.GetRef() == "" {
			return observation.PullRequest{}, &InvalidResponseError{Reason: "pull request base ref is missing"}
		}
		if base.SHA == nil || *base.SHA == "" {
			return observation.PullRequest{}, &InvalidResponseError{Reason: "pull request base sha is missing"}
		}
		observed.BaseSHA = *base.SHA
		if pullRequest.Mergeable != nil {
			if *pullRequest.Mergeable {
				observed.Mergeability = observation.Mergeable
			} else {
				observed.Mergeability = observation.Conflicting
			}
		}
		return observed, nil
	}
	if observed.BaseRef == "" {
		return observed, nil
	}

	var testCommit *github.Commit
	if pullRequest.GetMergeable() && pullRequest.MergeCommitSHA != nil && githubmodel.IsCommitSHA(*pullRequest.MergeCommitSHA) {
		testCommit, err = c.pullRequestTestCommit(ctx, owner, name, *pullRequest.MergeCommitSHA, installationID)
		if err != nil {
			return observation.PullRequest{}, err
		}
	}
	baseSHA, found, err := c.Branch(ctx, repository, observed.BaseRef, installationID)
	if err != nil {
		return observation.PullRequest{}, err
	}
	if !found || !githubmodel.IsCommitSHA(baseSHA) {
		return observed, nil
	}
	observed.BaseSHA = baseSHA
	switch {
	case pullRequest.Mergeable == nil:
		return observed, nil
	case !*pullRequest.Mergeable:
		observed.Mergeability = observation.Conflicting
		return observed, nil
	}
	if testCommit == nil || testCommit.GetSHA() != *pullRequest.MergeCommitSHA || !githubmodel.IsCommitSHA(testCommit.GetSHA()) ||
		len(testCommit.Parents) != 2 || testCommit.Parents[0] == nil || testCommit.Parents[1] == nil {
		return observed, nil
	}
	first, second := testCommit.Parents[0].GetSHA(), testCommit.Parents[1].GetSHA()
	if !githubmodel.IsCommitSHA(first) || !githubmodel.IsCommitSHA(second) ||
		!((first == baseSHA && second == observed.HeadSHA) || (second == baseSHA && first == observed.HeadSHA)) {
		return observed, nil
	}
	observed.Mergeability = observation.Mergeable
	observed.MergeCommit = &observation.MergeCommit{SHA: testCommit.GetSHA(), BaseSHA: baseSHA, HeadSHA: observed.HeadSHA}
	return observed, nil
}

// pullRequestTestCommit reads the test merge as an installation. A missing commit is an unavailable proof, not a
// failure to read the pull request; other errors still reach the caller.
func (c *Client) pullRequestTestCommit(ctx context.Context, owner, repository, sha string, installationID int64) (*github.Commit, error) {
	commit, err := callAsInstallation(ctx, c, installationID, true, func(ctx context.Context, client *github.Client) (*github.Commit, *github.Response, error) {
		return client.Git.GetCommit(ctx, owner, repository, sha)
	})
	if errors.Is(err, errMissing) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return commit, nil
}
