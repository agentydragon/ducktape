package client

import (
	"context"
	"errors"
	"sort"

	"github.com/agentydragon/ducktape/agentplane/github_observer/internal/sources/github/observation"
	githubmodel "github.com/agentydragon/ducktape/agentplane/subscriptions/github/model" // Distinguishes GitHub-owned types from common subscription model types.

	"github.com/google/go-github/v93/github"
)

// CheckRuns reads the latest check runs for an immutable commit SHA.
func (c *Client) CheckRuns(ctx context.Context, revision observation.HeadRevision, installationID int64) ([]observation.CheckRun, error) {
	owner, name, err := splitRepository(revision.Repository.Name)
	if err != nil {
		return nil, err
	}
	if !githubmodel.IsCommitSHA(revision.SHA) {
		return nil, errors.New("commit SHA must be a full lowercase Git SHA")
	}

	runs := make([]observation.CheckRun, 0)
	pages := installationPages(ctx, c, installationID, checkRunsRead, "check runs", func(ctx context.Context, client *github.Client, opts github.ListOptions) (*github.ListCheckRunsResults, *github.Response, error) {
		return client.Checks.ListCheckRunsForRef(ctx, owner, name, revision.SHA, &github.ListCheckRunsOptions{Filter: github.Ptr("latest"), ListOptions: opts})
	})
	for results, err := range pages {
		if err != nil {
			return nil, err
		}
		if results == nil {
			return nil, &InvalidResponseError{Reason: "check runs response is missing"}
		}
		for _, checkRun := range results.CheckRuns {
			run, err := CheckRunObservation(checkRun, revision)
			if err != nil {
				return nil, err
			}
			runs = append(runs, run)
		}
	}
	sort.SliceStable(runs, func(i, j int) bool { return runs[i].ID < runs[j].ID })
	return runs, nil
}

func CheckRunObservation(checkRun *github.CheckRun, revision observation.HeadRevision) (observation.CheckRun, error) {
	if checkRun == nil {
		return observation.CheckRun{}, &InvalidResponseError{Reason: "check run is missing"}
	}
	if checkRun.GetHeadSHA() == "" {
		return observation.CheckRun{}, &InvalidResponseError{Reason: "check run head SHA is missing"}
	}
	if checkRun.GetHeadSHA() != revision.SHA {
		return observation.CheckRun{}, &SourceChangedError{Reason: "GitHub check run refers to a different commit"}
	}
	if checkRun.GetID() <= 0 {
		return observation.CheckRun{}, &InvalidResponseError{Reason: "check run id is missing or invalid"}
	}
	if checkRun.GetName() == "" {
		return observation.CheckRun{}, &InvalidResponseError{Reason: "check run name is missing"}
	}
	status := observation.CheckRunStatus(checkRun.GetStatus())
	if !status.Valid() {
		return observation.CheckRun{}, &InvalidResponseError{Reason: "check run status is invalid"}
	}
	if checkRun.Conclusion != nil && !observation.IsCheckConclusion(*checkRun.Conclusion) {
		return observation.CheckRun{}, &InvalidResponseError{Reason: "check run conclusion is invalid"}
	}
	if status == observation.CheckRunCompleted && checkRun.Conclusion == nil {
		return observation.CheckRun{}, &InvalidResponseError{Reason: "completed check run conclusion is missing"}
	}
	if status != observation.CheckRunCompleted && checkRun.Conclusion != nil {
		return observation.CheckRun{}, &InvalidResponseError{Reason: "non-completed check run has a conclusion"}
	}
	var appID int64
	if checkRun.App != nil {
		appID = checkRun.App.GetID()
		if appID < 0 {
			return observation.CheckRun{}, &InvalidResponseError{Reason: "check run App ID is invalid"}
		}
	}
	return observation.CheckRun{
		RepositoryID: revision.Repository.ID,
		HeadSHA:      revision.SHA,
		ID:           checkRun.GetID(),
		AppID:        appID,
		Name:         checkRun.GetName(),
		Status:       status,
		Conclusion:   checkRun.Conclusion,
		DetailsURL:   checkRun.GetDetailsURL(),
		StartedAt:    timestampTime(checkRun.StartedAt),
		CompletedAt:  timestampTime(checkRun.CompletedAt),
	}, nil
}
