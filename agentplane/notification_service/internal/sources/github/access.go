package github

import (
	"context"
	"errors"
	"log/slog"

	githubmodel "github.com/agentydragon/ducktape/agentplane/notification_service/internal/sources/github/model" // Distinguishes GitHub-owned types from common notification model types.

	"github.com/agentydragon/ducktape/agentplane/notification_service/internal/sources/github/client"
	githubstate "github.com/agentydragon/ducktape/agentplane/notification_service/internal/sources/github/state" // Distinguishes GitHub persistence from local state values.
)

// access is the App's access to a repository through the installation that covers it.
func (p *Provider) access(ctx context.Context, repository string) (githubstate.AccessKey, error) {
	installation, err := p.client.Installation(ctx, repository)
	if err != nil {
		return githubstate.AccessKey{}, err
	}
	read, err := p.client.Repository(ctx, repository, installation)
	if err != nil {
		return githubstate.AccessKey{}, err
	}
	return githubstate.AccessKey{AppID: p.appID, InstallationID: installation, RepositoryID: read.ID}, nil
}

// lookupFork always checks GitHub. Only an installation lookup 404 is optional.
// A suspended installation, denied repository or changed identity still fails.
func (p *Provider) lookupFork(ctx context.Context, fork githubmodel.Repository, operation string) (*githubstate.AccessKey, error) {
	access, err := p.access(ctx, fork.Name)
	var notInstalled *client.NotInstalledError
	var deferred *githubstate.RefreshDeferredError
	switch {
	case errors.As(err, &notInstalled):
		p.metrics.forkLookup(ctx, operation, "uncovered")
		return nil, nil
	case errors.As(err, &deferred):
		p.metrics.forkLookup(ctx, operation, "deferred")
		return nil, err
	case err != nil:
		p.metrics.forkLookup(ctx, operation, "error")
		return nil, err
	case access.RepositoryID != fork.ID:
		p.metrics.forkLookup(ctx, operation, "error")
		return nil, &client.SourceChangedError{Reason: "GitHub fork repository identity changed"}
	}
	p.metrics.forkLookup(ctx, operation, "covered")
	return &access, nil
}

// refreshFork shares negative discovery across PRs. Only a successful live
// lookup can create a grant, which still requires its normal access refresh.
func (p *Provider) refreshFork(ctx context.Context, fork githubmodel.Repository) error {
	lookup, err := p.state.AcquireForkLookup(ctx, p.appID, fork.ID, p.forkNegativeTTL)
	if err != nil {
		return err
	}
	if lookup == nil {
		p.metrics.forkCacheHits.Add(ctx, 1)
		return nil
	}
	access, err := p.lookupFork(ctx, fork, "repair")
	if err != nil {
		return errors.Join(err, p.state.ReleaseForkLookup(ctx, *lookup))
	}
	changed, err := p.state.CompleteForkLookup(ctx, *lookup, access != nil)
	if err != nil {
		return err
	}
	if changed {
		slog.InfoContext(ctx, "GitHub PR fork coverage changed", "app_id", p.appID, "repository_id", fork.ID,
			"fork", fork.Name, "covered", access != nil)
	}
	if access == nil {
		return nil
	}
	return p.state.Grant(ctx, *access, fork.Name)
}

// Authorize checks that the App can read the source, and returns the access it reads the source under: the
// installation that covers the source's repository. It fails with the client's typed errors.
func (p *Provider) Authorize(ctx context.Context, source githubmodel.Source) (githubstate.AccessKey, error) {
	access, err := p.access(ctx, source.Repository)
	if err != nil {
		return githubstate.AccessKey{}, err
	}
	// Authorization always checks live access and never writes a grant or observation.
	_, fork, err := p.readSubject(ctx, source.Repository, source.Subject, access)
	if err != nil {
		return githubstate.AccessKey{}, err
	}
	if fork != nil {
		if _, err := p.lookupFork(ctx, *fork, "authorize"); err != nil {
			return githubstate.AccessKey{}, err
		}
	}
	return access, nil
}

// refreshAccess returns the fence of a valid access, asking GitHub first if the access needs validating and no
// other refresh holds it.
func (p *Provider) refreshAccess(ctx context.Context, key githubstate.AccessKey) (githubstate.AccessFence, error) {
	lease, err := p.state.Acquire(ctx, key)
	if err != nil {
		return githubstate.AccessFence{}, err
	}
	if lease != nil {
		name, err := p.readAccess(p.budgetOperation(ctx), key)
		if err != nil {
			return githubstate.AccessFence{}, p.refreshFailed(ctx, *lease, err)
		}
		if err := p.state.CompleteAccess(ctx, *lease, &name); err != nil {
			return githubstate.AccessFence{}, err
		}
	}
	return p.state.Fence(ctx, key)
}

// readAccess returns the repository's current name if GitHub still shows the repository under the installation.
func (p *Provider) readAccess(ctx context.Context, key githubstate.AccessKey) (string, error) {
	repository, err := p.client.RepositoryByID(ctx, key.RepositoryID, key.InstallationID)
	if err != nil {
		return "", err
	}
	installation, err := p.client.Installation(ctx, repository.Name)
	if err != nil {
		return "", err
	}
	if repository.ID != key.RepositoryID || installation != key.InstallationID {
		return "", &client.SourceChangedError{Reason: "GitHub repository/installation identity changed"}
	}
	return repository.Name, nil
}
