package state

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strconv"
	"time"

	"github.com/agentydragon/ducktape/agentplane/github_observer/internal/sqlcdb"

	"github.com/agentydragon/ducktape/agentplane/github_observer/internal/transaction"
	githubmodel "github.com/agentydragon/ducktape/agentplane/notifications/github/model" // Distinguishes GitHub-owned types from common notification model types.
	"github.com/agentydragon/ducktape/agentplane/notifications/model"
	"github.com/agentydragon/ducktape/agentplane/postgres/lease"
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

type githubCheckRunEventPayload struct {
	githubmodel.CheckRun
	ObservedAt time.Time `json:"observedAt"`
}

type githubCommitStatusEventPayload struct {
	githubmodel.CommitStatus
	ObservedAt time.Time `json:"observedAt"`
}

// observeGitHubCheckRun stores one native check-run state. Equal facts keep their first payload immutable;
// changes append transitions, including a legitimate completed -> in_progress -> completed rerun.
func observeGitHubCheckRun(ctx context.Context, tx transaction.Tx, appID, installationID int64, run githubmodel.CheckRun, at time.Time, position int64) (bool, error) {
	run, err := githubmodel.NormalizeCheckRun(run)
	if err != nil {
		return false, err
	}
	return observeGitHubCommitFact(ctx, tx, appID, installationID, githubmodel.EventCheckRun, run.RepositoryID, run.HeadSHA,
		strconv.FormatInt(run.ID, 10), githubCheckRunEventPayload{CheckRun: run, ObservedAt: at}, position)
}

// observeGitHubCommitStatus stores the newest status row for its context. Older status IDs cannot replace it.
func observeGitHubCommitStatus(ctx context.Context, tx transaction.Tx, appID, installationID int64, status githubmodel.CommitStatus, at time.Time, _ int64) (bool, error) {
	status, err := githubmodel.NormalizeCommitStatus(status)
	if err != nil {
		return false, err
	}
	return observeGitHubCommitFact(ctx, tx, appID, installationID, githubmodel.EventStatus, status.RepositoryID, status.SHA,
		status.Context, githubCommitStatusEventPayload{CommitStatus: status, ObservedAt: at}, 0)
}

// The GitHub lock serializes both webhook and poll writers. Only an appended event
// advances the current row, using the exact sequence and payload returned by the insert.
func observeGitHubCommitFact(ctx context.Context, tx transaction.Tx, appID, installationID int64, event githubmodel.EventName,
	repositoryID int64, sha, entityKey string, fact any, position int64,
) (bool, error) {
	payload, err := json.Marshal(fact)
	if err != nil {
		return false, err
	}
	var count int64
	switch event {
	case githubmodel.EventCheckRun:
		checkRun, ok := fact.(githubCheckRunEventPayload)
		if !ok {
			return false, errors.New("check-run fact has an invalid payload type")
		}
		checkAppID := sql.NullInt64{Int64: checkRun.AppID, Valid: checkRun.AppID != 0}
		// A newer poll has already covered an older queued webhook. Keep
		// the raw action, but do not regress current state or emit it twice.
		count, err = tx.Queries.AppendCheckRun(ctx, sqlcdb.AppendCheckRunParams{AppID: appID, InstallationID: installationID, RepositoryID: repositoryID, Sha: sha, Event: string(event), EntityKey: entityKey, Payload: payload, Provider: optionalInt64(&checkRun.ID), CheckAppID: checkAppID, CheckName: []byte(checkRun.Name), CheckStatus: new(string(checkRun.Status)), Conclusion: checkRun.Conclusion, Position: position})
	case githubmodel.EventStatus:
		// Status IDs increase within a context. Even an identical outcome with a newer ID is a transition.
		status, ok := fact.(githubCommitStatusEventPayload)
		if !ok {
			return false, errors.New("commit-status fact has an invalid payload type")
		}
		count, err = tx.Queries.AppendCommitStatus(ctx, sqlcdb.AppendCommitStatusParams{AppID: appID, InstallationID: installationID, RepositoryID: repositoryID, Sha: sha, Event: string(event), EntityKey: entityKey, Payload: payload, Provider: optionalInt64(&status.ID)})
	default:
		panic("unexpected GitHub commit fact event: " + string(event))
	}
	return count != 0, err
}

func ensureGitHubCommitRefresh(ctx context.Context, tx transaction.Tx, key CommitRefreshKey) error {
	err := tx.Queries.EnsureCommitRefresh(ctx, sqlcdb.EnsureCommitRefreshParams{
		AppID:          int64(key.AppID),
		InstallationID: int64(key.InstallationID),
		RepositoryID:   int64(key.Subject.RepositoryID),
		SubjectKey:     key.Subject.Key,
		Event:          string(key.Event),
	})
	return err
}

// githubCommitParent reads the PR refresh generation and current head captured by a commit observation lease.
func githubCommitParent(ctx context.Context, q Querier, key CommitRefreshKey) (int64, string, error) {
	var generation int64
	var headSHA sql.NullString
	commitParentRow, err := sqlcdb.New(q).CommitParent(ctx, sqlcdb.CommitParentParams{
		RepositoryID: int64(key.Subject.RepositoryID),
		Kind:         key.Subject.Kind,
		SubjectKey:   key.Subject.Key,
	})
	generation = commitParentRow.Generation
	headSHA = commitParentRow.HeadSha
	if err != nil {
		return 0, "", err
	}
	return generation, headSHA.String, nil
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
	err := tx.Queries.InvalidateCommit(ctx, sqlcdb.InvalidateCommitParams{
		AppID:        int64(appID),
		RepositoryID: int64(repositoryID),
		HeadSha:      sha,
		Event:        string(event),
	})
	return err
}
