package github

import (
	"encoding/json"
	"slices"

	githubmodel "github.com/agentydragon/ducktape/agentplane/notification_service/internal/sources/github/model" // Distinguishes GitHub-owned types from common notification model types.

	"github.com/agentydragon/ducktape/agentplane/notification_service/internal/sources/github/client"
	githubstate "github.com/agentydragon/ducktape/agentplane/notification_service/internal/sources/github/state" // Distinguishes GitHub persistence from local state values.

	"github.com/google/go-github/v93/github"
)

// Incomplete reviews and body edits remain raw activity without a state transition.
func webhookReview(body object, number int64, action *string) (*githubstate.PRReviewObservation, error) {
	if !webhookActionIs(action, "submitted", "dismissed") {
		return nil, nil
	}
	reviewObject, err := body.optionalObject("review", "body")
	if err != nil {
		return nil, err
	}
	if reviewObject.present("id") == nil || reviewObject.present("state") == nil ||
		reviewObject.present("user") == nil || reviewObject.present("commit_id") == nil {
		return nil, nil
	}
	var review github.PullRequestReview
	if err := json.Unmarshal(body["review"], &review); err != nil {
		return nil, err
	}
	observation, err := client.ReviewObservation(&review)
	if err != nil || observation == nil {
		return nil, err
	}
	observation.Action = action
	return &githubstate.PRReviewObservation{
		PullRequestNumber: number,
		Review:            *observation,
	}, nil
}

func (pr *webhookPullRequest) lifecycle(headSHA string, action *string) (*githubmodel.PRLifecycleObservation, error) {
	if !webhookActionIs(action, "opened", "closed", "reopened", "synchronize", "edited") {
		return nil, nil
	}
	pullRequest := pr.fields
	base, err := pullRequest.optionalObject("base", "pull_request")
	if err != nil {
		return nil, err
	}
	if pullRequest.present("state") == nil || pullRequest.present("merged") == nil ||
		base.present("ref") == nil {
		return nil, nil
	}
	state, err := pullRequest.text("state", "pull_request")
	if err != nil {
		return nil, err
	}
	baseRef, err := base.text("ref", "pull_request.base")
	if err != nil {
		return nil, err
	}
	mergedRaw := pullRequest.present("merged")
	var merged bool
	if err := json.Unmarshal(mergedRaw, &merged); err != nil {
		return nil, invalidPayload("pull_request.merged is not a boolean")
	}
	lifecycleState, err := client.PullRequestState(state, merged)
	if err != nil {
		return nil, err
	}
	return &githubmodel.PRLifecycleObservation{
		PullRequestNumber: pr.number,
		State:             lifecycleState,
		HeadSHA:           headSHA,
		BaseRef:           baseRef,
		Action:            action,
	}, nil
}

func webhookActionIs(action *string, allowed ...string) bool {
	return action != nil && slices.Contains(allowed, *action)
}
