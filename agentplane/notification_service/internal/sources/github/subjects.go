package github

import (
	"context"
	"fmt"

	"github.com/agentydragon/ducktape/agentplane/notification_service/internal/sources/github/client"
	githubmodel "github.com/agentydragon/ducktape/agentplane/notification_service/internal/sources/github/model" // Distinguishes GitHub-owned types from common notification model types.

	githubstate "github.com/agentydragon/ducktape/agentplane/notification_service/internal/sources/github/state" // Distinguishes GitHub persistence from local state values.
)

// refreshSubject records revisions in the repository named by the subscription.
func (p *Provider) refreshSubject(ctx context.Context, source githubmodel.Source, subject githubstate.SubjectKey, base githubstate.AccessFence) error {
	lease, err := p.state.Acquire(ctx, subject)
	if err != nil || lease == nil {
		return err
	}
	name, err := p.state.RepositoryName(ctx, subject.RepositoryID)
	if err != nil {
		return p.refreshFailed(ctx, *lease, err)
	}
	readCtx := p.budgetOperation(ctx)
	observation, err := p.readSubject(readCtx, name, source.Subject, base.Key)
	if err != nil {
		return p.refreshFailed(ctx, *lease, err)
	}
	if branch := observation.Branch; branch != nil && !branch.Found {
		// A ref 404 can also mean lost access. Confirm the same repository and
		// installation are readable before publishing a deletion.
		currentName, err := p.readAccess(readCtx, base.Key)
		if err != nil {
			return p.refreshFailed(ctx, *lease, err)
		}
		if currentName != name {
			return p.refreshFailed(ctx, *lease, &client.SourceChangedError{Reason: "repository name changed while checking branch"})
		}
	}
	return p.state.CompleteSubject(ctx, *lease, []githubstate.AccessFence{base}, observation)
}

// readSubject checks the subject through the base installation without writing
// shared state. Only a refresh persists the observation.
func (p *Provider) readSubject(ctx context.Context, name string, subject githubmodel.Subject, base githubstate.AccessKey) (githubstate.SubjectObservation, error) {
	here := githubmodel.Repository{ID: base.RepositoryID, Name: name}
	var observation githubstate.SubjectObservation
	switch s := subject.(type) {
	case githubmodel.PullRequestSubject:
		pr, err := p.client.PullRequest(ctx, name, int(s.Number), base.InstallationID)
		if err != nil {
			return observation, err
		}
		observation.PullRequest = &pr
		observation.Revisions = []githubmodel.HeadRevision{{Repository: here, SHA: pr.HeadSHA}}
	case githubmodel.IssueSubject:
		return observation, p.client.CheckIssue(ctx, name, int(s.Number), base.InstallationID)
	case githubmodel.BranchSubject:
		sha, found, err := p.client.Branch(ctx, name, s.Name, base.InstallationID)
		if err != nil {
			return observation, err
		}
		observation.Branch = &githubstate.BranchObservation{Found: found, SHA: sha}
		if found {
			observation.Revisions = []githubmodel.HeadRevision{{Repository: here, SHA: sha}}
		}
	case githubmodel.CommitSubject:
		if err := p.client.CheckCommit(ctx, name, s.SHA, base.InstallationID); err != nil {
			return observation, err
		}
		observation.Revisions = []githubmodel.HeadRevision{{Repository: here, SHA: s.SHA}}
	default:
		return observation, fmt.Errorf("unsupported GitHub subject %T", s)
	}
	return observation, nil
}
