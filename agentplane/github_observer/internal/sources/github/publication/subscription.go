package publication

import (
	"context"
	"database/sql"
	"strconv"

	"github.com/agentydragon/ducktape/agentplane/github_observer/internal/sqlcdb"

	githubfilters "github.com/agentydragon/ducktape/agentplane/github_observer/internal/sources/github/filters"
	"github.com/agentydragon/ducktape/agentplane/github_observer/internal/transaction"
	githubmodel "github.com/agentydragon/ducktape/agentplane/notifications/github/model"
	"github.com/agentydragon/ducktape/agentplane/notifications/model"
	"github.com/google/uuid"
)

// BindSubscriptionTx runs after the GitHub lock and authorization grant have been established.
func BindSubscriptionTx(ctx context.Context, tx transaction.Tx, appID, installationID, repositoryID int64,
	kind, key string,
) (model.SubscriptionBinding, error) {
	binding := model.SubscriptionBinding{
		GitHubApp:          sql.NullInt64{Int64: appID, Valid: true},
		GitHubInstallation: sql.NullInt64{Int64: installationID, Valid: true},
		GitHubRepository:   sql.NullInt64{Int64: repositoryID, Valid: true},
		GitHubSubjectKind:  sql.NullString{String: kind, Valid: true},
		GitHubSubjectKey:   sql.NullString{String: key, Valid: true},
	}
	subscriptionHeadRow, err := tx.Queries.SubscriptionHead(ctx)
	binding.GitHubStartPosition = sql.NullInt64{Int64: subscriptionHeadRow.Delivery, Valid: true}
	binding.GitHubCommitAfterSequence = subscriptionHeadRow.Commits
	binding.GitHubPRStateAfterSequence = subscriptionHeadRow.States
	binding.GitHubMergeabilityAfterSequence = subscriptionHeadRow.Merges
	if err != nil {
		return model.SubscriptionBinding{}, err
	}
	if err := tx.Queries.InsertSubject(ctx, sqlcdb.InsertSubjectParams{
		RepositoryID: int64(repositoryID),
		Kind:         kind,
		SubjectKey:   key,
	}); err != nil {
		return model.SubscriptionBinding{}, err
	}
	return binding, nil
}

func InitializeSubscriptionTx(ctx context.Context, tx transaction.Tx, id uuid.UUID, source githubmodel.Source,
	appID, installationID, repositoryID int64, kind, key string,
) error {
	if kind != "pull_request" {
		return nil
	}
	if err := snapshotGitHubCommitObservations(ctx, tx, id, appID, installationID, repositoryID, key, source); err != nil {
		return err
	}
	return snapshotGitHubPRState(ctx, tx, id, appID, installationID, repositoryID, key, source)
}

// Both creation snapshots require a current grant for the fact's exact installation and repository.
// snapshotGitHubCommitObservations stores the current native state for current PR-head revisions at the
// subscription's immutable creation boundary. New transitions have larger sequences and remain replayable.
func snapshotGitHubCommitObservations(ctx context.Context, tx transaction.Tx, subscriptionID uuid.UUID, appID, installationID int64,
	repositoryID int64, key string, source githubmodel.Source,
) error {
	selection := source.CommitObservationSelection()
	if !selection.CheckRuns && !selection.CommitStatuses {
		return nil
	}
	return tx.Queries.SnapshotCommit(ctx, sqlcdb.SnapshotCommitParams{SubscriptionID: subscriptionID, AppID: appID, InstallationID: installationID, RepositoryID: repositoryID, SubjectKey: key, CheckRuns: selection.CheckRuns, CompletedOnly: selection.CompletedCheckRunsOnly, Statuses: selection.CommitStatuses})
}

func snapshotGitHubPRState(ctx context.Context, tx transaction.Tx, subscriptionID uuid.UUID, appID, installationID int64,
	repositoryID int64, key string, source githubmodel.Source,
) error {
	number, err := strconv.ParseInt(key, 10, 64)
	if err != nil {
		return err
	}
	selection := githubfilters.Select(source.Filters(), true)
	if len(selection.Events)+len(selection.Actions) == 0 {
		return nil
	}
	return tx.Queries.SnapshotPR(ctx, sqlcdb.SnapshotPRParams{SubscriptionID: subscriptionID, AppID: appID, InstallationID: installationID, RepositoryID: repositoryID, PrNumber: number, Events: selection.Events, ActionEvents: selection.ActionEvents, Actions: selection.Actions})
}
