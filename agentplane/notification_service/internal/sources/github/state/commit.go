package state

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strconv"
	"time"

	githubmodel "github.com/agentydragon/ducktape/agentplane/notification_service/internal/sources/github/model" // Distinguishes GitHub-owned types from common notification model types.
	"github.com/agentydragon/ducktape/agentplane/notification_service/internal/transaction"
	"github.com/agentydragon/ducktape/agentplane/notification_service/model"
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

// InstallationFor selects the same grant for the API read and the stored facts.
// The base uses the subscription's installation. Fork grants arrive in installation order.
func (k CommitRefreshKey) InstallationFor(repositoryID int64, fences []AccessFence) (int64, bool) {
	for _, fence := range fences {
		key := fence.Key
		if key.AppID == k.AppID && key.RepositoryID == repositoryID &&
			(repositoryID != k.Subject.RepositoryID || key.InstallationID == k.InstallationID) {
			return key.InstallationID, true
		}
	}
	return 0, false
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

// CommitTargets returns only repositories that hold the current PR head SHA. Historical head revisions are
// retained for delayed webhook matching, but are not polled as part of current commit observation recovery.
func (g *State) CommitTargets(ctx context.Context, subject SubjectKey) ([]githubmodel.HeadRevision, error) {
	return commitTargets(ctx, g.db, subject)
}

func commitTargets(ctx context.Context, q Querier, subject SubjectKey) ([]githubmodel.HeadRevision, error) {
	if subject.Kind != "pull_request" || subject.RepositoryID <= 0 {
		return nil, model.Invalid("commit observation targets need a pull request subject")
	}
	rows, err := q.QueryContext(ctx, `
		SELECT DISTINCT r.head_repository_id, h.full_name, r.sha
		FROM github_pull_request p
		JOIN github_subject_revision r ON r.repository_id = p.repository_id AND r.kind = 'pull_request'
			AND r.subject_key = p.number::text AND r.sha = p.head_sha
		JOIN github_repository h ON h.repository_id = r.head_repository_id
		WHERE p.repository_id = $1 AND p.number = $2
		ORDER BY r.head_repository_id, r.sha`, subject.RepositoryID, subject.Key)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var targets []githubmodel.HeadRevision
	for rows.Next() {
		var target githubmodel.HeadRevision
		if err := rows.Scan(&target.Repository.ID, &target.Repository.Name, &target.SHA); err != nil {
			return nil, err
		}
		targets = append(targets, target)
	}
	return targets, rows.Err()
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
func observeGitHubCheckRun(ctx context.Context, tx transaction.Tx, appID, installationID int64, run githubmodel.CheckRun, at time.Time) (bool, error) {
	run, err := githubmodel.NormalizeCheckRun(run)
	if err != nil {
		return false, err
	}
	return observeGitHubCommitFact(ctx, tx, appID, installationID, githubmodel.EventCheckRun, run.RepositoryID, run.HeadSHA,
		strconv.FormatInt(run.ID, 10), githubCheckRunEventPayload{CheckRun: run, ObservedAt: at})
}

// observeGitHubCommitStatus stores the newest status row for its context. Older status IDs cannot replace it.
func observeGitHubCommitStatus(ctx context.Context, tx transaction.Tx, appID, installationID int64, status githubmodel.CommitStatus, at time.Time) (bool, error) {
	status, err := githubmodel.NormalizeCommitStatus(status)
	if err != nil {
		return false, err
	}
	return observeGitHubCommitFact(ctx, tx, appID, installationID, githubmodel.EventStatus, status.RepositoryID, status.SHA,
		status.Context, githubCommitStatusEventPayload{CommitStatus: status, ObservedAt: at})
}

// The GitHub lock serializes both webhook and poll writers. Only an appended event
// advances the current row, using the exact sequence and payload returned by the insert.
func observeGitHubCommitFact(ctx context.Context, tx transaction.Tx, appID, installationID int64, event githubmodel.EventName,
	repositoryID int64, sha, entityKey string, fact any,
) (bool, error) {
	payload, err := json.Marshal(fact)
	if err != nil {
		return false, err
	}
	var skip string
	args := []any{appID, installationID, repositoryID, sha, string(event), entityKey, string(payload)}
	switch event {
	case githubmodel.EventCheckRun:
		checkRun, ok := fact.(githubCheckRunEventPayload)
		if !ok {
			return false, errors.New("check-run fact has an invalid payload type")
		}
		projection := checkRun.CheckRun
		checkAppID := sql.NullInt64{Int64: projection.AppID, Valid: projection.AppID != 0}
		checkConclusion := sql.NullString{}
		if projection.Conclusion != nil {
			checkConclusion = sql.NullString{String: *projection.Conclusion, Valid: true}
		}
		skip = `provider_id = $8
			AND check_app_id IS NOT DISTINCT FROM $9
			AND check_name IS NOT DISTINCT FROM $10
			AND check_status IS NOT DISTINCT FROM $11
			AND check_conclusion IS NOT DISTINCT FROM $12`
		args = append(args, projection.ID, checkAppID, sql.NullString{String: projection.Name, Valid: true},
			sql.NullString{String: string(projection.Status), Valid: true}, checkConclusion)
	case githubmodel.EventStatus:
		// Status IDs increase within a context. Even an identical outcome with a newer ID is a transition.
		status, ok := fact.(githubCommitStatusEventPayload)
		if !ok {
			return false, errors.New("commit-status fact has an invalid payload type")
		}
		skip = `provider_id >= $8`
		args = append(args, status.ID)
	default:
		panic("unexpected GitHub commit fact event: " + string(event))
	}
	result, err := tx.ExecContext(ctx, `WITH appended AS (
		INSERT INTO github_commit_event (app_id, installation_id, repository_id, head_sha, event, payload)
		SELECT $1, $2, $3, $4::varchar, $5::varchar, $7::jsonb
		WHERE NOT EXISTS (
			SELECT 1 FROM github_commit_current
			WHERE app_id = $1 AND installation_id = $2 AND repository_id = $3 AND head_sha = $4::varchar
				AND event = $5::varchar AND entity_key = $6::varchar AND `+skip+`
		)
		RETURNING app_id, installation_id, repository_id, head_sha, event, sequence, payload
	)
	INSERT INTO github_commit_current
		(app_id, installation_id, repository_id, head_sha, event, entity_key, last_sequence, payload)
		SELECT app_id, installation_id, repository_id, head_sha, event, $6::varchar, sequence, payload FROM appended
		ON CONFLICT (app_id, installation_id, repository_id, head_sha, event, entity_key) DO UPDATE SET
			last_sequence = EXCLUDED.last_sequence, payload = EXCLUDED.payload`,
		args...)
	if err != nil {
		return false, err
	}
	count, err := result.RowsAffected()
	return count != 0, err
}

func ensureGitHubCommitRefresh(ctx context.Context, tx transaction.Tx, key CommitRefreshKey) error {
	if err := key.validate(); err != nil {
		return err
	}
	_, err := tx.ExecContext(ctx, `INSERT INTO github_commit_refresh
		(app_id, installation_id, repository_id, subject_kind, subject_key, event, generation)
		VALUES ($1, $2, $3, 'pull_request', $4, $5, 0) ON CONFLICT DO NOTHING`,
		key.AppID, key.InstallationID, key.Subject.RepositoryID, key.Subject.Key, string(key.Event))
	return err
}

// githubCommitParent reads the PR refresh generation and current head captured by a commit observation lease.
func githubCommitParent(ctx context.Context, q Querier, key CommitRefreshKey) (int64, string, error) {
	var generation int64
	var headSHA sql.NullString
	err := q.QueryRowContext(ctx, `SELECT s.generation, p.head_sha
		FROM github_subject s LEFT JOIN github_pull_request p ON p.repository_id = s.repository_id
			AND p.number::text = s.subject_key
		WHERE s.repository_id = $1 AND s.kind = $2 AND s.subject_key = $3`,
		key.Subject.RepositoryID, key.Subject.Kind, key.Subject.Key).Scan(&generation, &headSHA)
	if err != nil {
		return 0, "", err
	}
	return generation, headSHA.String, nil
}

func invalidateGitHubCommitForPullRequest(ctx context.Context, tx transaction.Tx, repositoryID int64, subjectKey string, appID *int64) error {
	query := `UPDATE github_commit_refresh SET generation = generation + 1, last_success_at = NULL,
		next_attempt = CASE WHEN error IS NOT NULL THEN next_attempt END, claim = NULL, claim_until = NULL
		WHERE repository_id = $1 AND subject_kind = 'pull_request' AND subject_key = $2`
	args := []any{repositoryID, subjectKey}
	if appID != nil {
		query += ` AND app_id = $3`
		args = append(args, *appID)
	}
	_, err := tx.ExecContext(ctx, query, args...)
	return err
}

// invalidateGitHubCommitForRevision fences only the in-flight refresh for a webhook's native category.
func invalidateGitHubCommitForRevision(ctx context.Context, tx transaction.Tx, appID, repositoryID int64, sha string, event githubmodel.EventName) error {
	if event != githubmodel.EventCheckRun && event != githubmodel.EventStatus {
		return model.Invalid("commit observation invalidation event must be check_run or status")
	}
	_, err := tx.ExecContext(ctx, `UPDATE github_commit_refresh c
		SET generation = generation + 1, claim = NULL, claim_until = NULL
		WHERE c.app_id = $1 AND c.event = $4 AND c.claim IS NOT NULL AND EXISTS (
			SELECT 1 FROM github_subject_revision r JOIN github_pull_request p
				ON p.repository_id = r.repository_id AND p.number::text = r.subject_key
			WHERE r.repository_id = c.repository_id AND r.kind = c.subject_kind AND r.subject_key = c.subject_key
				AND r.head_repository_id = $2 AND r.sha = $3 AND p.head_sha = $3)`,
		appID, repositoryID, sha, string(event))
	return err
}
