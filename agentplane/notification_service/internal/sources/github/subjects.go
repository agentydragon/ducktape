package github

import (
	"context"
	"fmt"

	"github.com/agentydragon/ducktape/agentplane/notification_service/internal/sources/github/client"
	githubmodel "github.com/agentydragon/ducktape/agentplane/notification_service/internal/sources/github/model" // Distinguishes GitHub-owned types from common notification model types.

	githubstate "github.com/agentydragon/ducktape/agentplane/notification_service/internal/sources/github/state" // Distinguishes GitHub persistence from local state values.
)

// refreshSubject refreshes the subject unless it is fresh or another refresh holds it: the commits it is at, in
// the repositories holding them, and the grant on a pull request's fork when the App is installed there.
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
	observation, fork, err := p.readSubject(readCtx, name, source.Subject, base.Key)
	if err != nil {
		return p.refreshFailed(ctx, *lease, err)
	}
	if fork != nil {
		if err := p.state.Grant(ctx, fork.access, fork.name); err != nil {
			return p.refreshFailed(ctx, *lease, err)
		}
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
// shared state. Only a refresh consumes the observation and optional fork grant.
func (p *Provider) readSubject(ctx context.Context, name string, subject githubmodel.Subject, base githubstate.AccessKey) (githubstate.SubjectObservation, *forkGrant, error) {
	here := githubmodel.Repository{ID: base.RepositoryID, Name: name}
	var observation githubstate.SubjectObservation
	switch s := subject.(type) {
	case githubmodel.PullRequestSubject:
		pr, err := p.client.PullRequest(ctx, name, int(s.Number), base.InstallationID)
		if err != nil {
			return observation, nil, err
		}
		observation.PullRequest = &pr.PullRequestObservation
		observation.Revisions = []githubmodel.HeadRevision{{Repository: here, SHA: pr.HeadSHA}}
		// Base CI may build a fork's head. Associate both repositories by
		// identity, but require a separate grant for the fork's deliveries.
		if fork := pr.HeadRepository; fork != nil && fork.ID != base.RepositoryID {
			observation.Revisions = append(observation.Revisions, githubmodel.HeadRevision{Repository: *fork, SHA: pr.HeadSHA})
			grant, err := p.forkAccess(ctx, *fork)
			return observation, grant, err
		}
	case githubmodel.IssueSubject:
		return observation, nil, p.client.CheckIssue(ctx, name, int(s.Number), base.InstallationID)
	case githubmodel.BranchSubject:
		sha, found, err := p.client.Branch(ctx, name, s.Name, base.InstallationID)
		if err != nil {
			return observation, nil, err
		}
		observation.Branch = &githubstate.BranchObservation{Found: found, SHA: sha}
		if found {
			observation.Revisions = []githubmodel.HeadRevision{{Repository: here, SHA: sha}}
		}
	case githubmodel.CommitSubject:
		if err := p.client.CheckCommit(ctx, name, s.SHA, base.InstallationID); err != nil {
			return observation, nil, err
		}
		observation.Revisions = []githubmodel.HeadRevision{{Repository: here, SHA: s.SHA}}
	default:
		return observation, nil, fmt.Errorf("unsupported GitHub subject %T", s)
	}
	return observation, nil, nil
}
