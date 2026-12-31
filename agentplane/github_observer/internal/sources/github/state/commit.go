package state

import (
	"context"
	"database/sql"
	"strconv"
	"time"

	"github.com/agentydragon/ducktape/agentplane/github_observer/internal/sources/github/storagecodec"
	"github.com/agentydragon/ducktape/agentplane/github_observer/storagepb"

	"github.com/agentydragon/ducktape/agentplane/github_observer/internal/sources/github/observation"
	"github.com/agentydragon/ducktape/agentplane/github_observer/internal/sqlcdb"

	"github.com/agentydragon/ducktape/agentplane/github_observer/internal/transaction"
	"github.com/agentydragon/ducktape/agentplane/postgres/lease"
	githubmodel "github.com/agentydragon/ducktape/agentplane/subscriptions/github/model" // Distinguishes GitHub-owned types from common subscription model types.
	"github.com/agentydragon/ducktape/agentplane/subscriptions/model"
)

var commitRefresh = refreshTable("github_commit_refresh",
	"app_id", "installation_id", "repository_id", "subject_kind", "subject_key", "event")

// CommitRefreshKey is the independently leased repair for one PR, installation, and observation type.
// Keeping check runs and commit statuses separate prevents one endpoint's backoff from delaying the other.
type CommitRefreshKey struct {
	AppID          int64
	InstallationID int64
	Subject        SubjectKey
	Event          githubmodel.EventName
}

func (k CommitRefreshKey) refresh() (lease.Table, []any) {
	return commitRefresh, []any{k.AppID, k.InstallationID, k.Subject.RepositoryID, "pull_request", k.Subject.Key, string(k.Event)}
}

func (k CommitRefreshKey) validate() error {
	if k.AppID <= 0 || k.InstallationID <= 0 {
		return model.Invalid("commit observation refresh must name an App and installation above 0")
	}
	if k.Subject.Kind != "pull_request" {
		return model.Invalid("commit observation refresh must name a pull request")
	}
	if k.Subject.RepositoryID <= 0 {
		return model.Invalid("commit observation refresh must name a repository above 0")
	}
	number, err := strconv.ParseInt(k.Subject.Key, 10, 64)
	if err != nil || number <= 0 {
		return model.Invalid("commit observation refresh must name a positive pull request number")
	}
	if k.Event != githubmodel.EventCheckRun && k.Event != githubmodel.EventStatus {
		return model.Invalid("commit observation refresh event must be check_run or status")
	}
	return nil
}

// observeGitHubCheckRun stores one native check-run state. Equal facts keep their first payload immutable;
// changes append transitions, including a legitimate completed -> in_progress -> completed rerun.
func observeGitHubCheckRun(ctx context.Context, tx transaction.Tx, appID, installationID int64, run observation.CheckRun, at time.Time, position int64) (bool, error) {
	run, err := observation.NormalizeCheckRun(run)
	if err != nil {
		return false, err
	}
	check := storagecodec.CheckRun(run)
	check.ObservedAt = storagecodec.Timestamp(at)
	wire, payload, err := storagecodec.EncodeObservation(&storagepb.Observation{Value: &storagepb.Observation_CheckRun{CheckRun: check}})
	if err != nil {
		return false, err
	}
	// A poll may already cover an older queued webhook. Keep the raw
	// action, but do not regress current state or emit it twice.
	count, err := tx.Queries.AppendCheckRun(ctx, sqlcdb.AppendCheckRunParams{
		AppID: appID, InstallationID: installationID, RepositoryID: run.RepositoryID, Sha: run.HeadSHA,
		Event: string(githubmodel.EventCheckRun), EntityKey: strconv.FormatInt(run.ID, 10), Payload: payload, PayloadProto: wire,
		Provider: run.ID, ObservedAt: at, CheckAppID: sql.NullInt64{Int64: run.AppID, Valid: run.AppID != 0},
		CheckName: []byte(run.Name), CheckStatus: string(run.Status), Conclusion: run.Conclusion, Position: position,
	})
	return count != 0, err
}

// observeGitHubCommitStatus stores the newest status row for its context. Older status IDs cannot replace it.
func observeGitHubCommitStatus(ctx context.Context, tx transaction.Tx, appID, installationID int64, status observation.CommitStatus, at time.Time, _ int64) (bool, error) {
	status, err := observation.NormalizeCommitStatus(status)
	if err != nil {
		return false, err
	}
	fact := storagecodec.CommitStatus(status)
	fact.ObservedAt = storagecodec.Timestamp(at)
	wire, payload, err := storagecodec.EncodeObservation(&storagepb.Observation{Value: &storagepb.Observation_CommitStatus{CommitStatus: fact}})
	if err != nil {
		return false, err
	}
	count, err := tx.Queries.AppendCommitStatus(ctx, sqlcdb.AppendCommitStatusParams{
		AppID: appID, InstallationID: installationID, RepositoryID: status.RepositoryID, Sha: status.SHA,
		Event: string(githubmodel.EventStatus), EntityKey: status.Context, Payload: payload, PayloadProto: wire,
		Provider: status.ID, ObservedAt: at, CommitState: string(status.State),
	})
	return count != 0, err
}

func ensureGitHubCommitRefresh(ctx context.Context, tx transaction.Tx, key CommitRefreshKey) error {
	return tx.Queries.EnsureCommitRefresh(ctx, sqlcdb.EnsureCommitRefreshParams{
		AppID:          int64(key.AppID),
		InstallationID: int64(key.InstallationID),
		RepositoryID:   int64(key.Subject.RepositoryID),
		SubjectKey:     key.Subject.Key,
		Event:          string(key.Event),
	})
}

// githubCommitParent reads the PR refresh generation and current head captured by a commit observation lease.
func githubCommitParent(ctx context.Context, q *sqlcdb.Queries, key CommitRefreshKey) (int64, string, error) {
	commitParentRow, err := q.CommitParent(ctx, int64(key.Subject.RepositoryID), key.Subject.Kind, key.Subject.Key)
	if err != nil {
		return 0, "", err
	}
	return commitParentRow.Generation, commitParentRow.HeadSha.String, nil
}

func invalidateGitHubCommitForPullRequest(ctx context.Context, tx transaction.Tx, repositoryID int64, subjectKey string, appID *int64) error {
	p := sqlcdb.InvalidatePRCommitsParams{RepositoryID: repositoryID, SubjectKey: subjectKey, AllApps: appID == nil}
	if appID != nil {
		p.AppID = *appID
	}
	return tx.Queries.InvalidatePRCommits(ctx, p)
}

// invalidateGitHubCommitForRevision fences only the in-flight refresh for a webhook's native category.
func invalidateGitHubCommitForRevision(ctx context.Context, tx transaction.Tx, appID, repositoryID int64, sha string, event githubmodel.EventName) error {
	if event != githubmodel.EventCheckRun && event != githubmodel.EventStatus {
		return model.Invalid("commit observation invalidation event must be check_run or status")
	}
	return tx.Queries.InvalidateCommit(ctx, sqlcdb.InvalidateCommitParams{
		AppID:        appID,
		RepositoryID: repositoryID,
		HeadSha:      sha,
		Event:        string(event),
	})
}
