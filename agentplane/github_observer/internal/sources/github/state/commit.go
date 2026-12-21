package state

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strconv"
	"time"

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
	var skip string
	var name []byte
	args := []any{appID, installationID, repositoryID, sha, string(event), entityKey, string(payload)}
	switch event {
	case githubmodel.EventCheckRun:
		checkRun, ok := fact.(githubCheckRunEventPayload)
		if !ok {
			return false, errors.New("check-run fact has an invalid payload type")
		}
		checkAppID := sql.NullInt64{Int64: checkRun.AppID, Valid: checkRun.AppID != 0}
		// A newer poll has already covered an older queued webhook. Keep
		// the raw action, but do not regress current state or emit it twice.
		skip = `(($13::bigint > 0 AND poll_through_position >= $13) OR (provider_id = $8
			AND check_app_id IS NOT DISTINCT FROM $9
			AND COALESCE(check_name_bytes, convert_to(check_name, 'UTF8')) IS NOT DISTINCT FROM $10::bytea
			AND check_status IS NOT DISTINCT FROM $11
			AND check_conclusion IS NOT DISTINCT FROM $12))`
		name = []byte(checkRun.Name)
		args = append(args, checkRun.ID, checkAppID, name, string(checkRun.Status), checkRun.Conclusion, position)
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
	nameSQL := "NULL::bytea"
	if name != nil {
		nameSQL = "$10::bytea"
	}
	result, err := tx.ExecContext(ctx, `WITH appended AS (
		INSERT INTO github_commit_event (app_id, installation_id, repository_id, head_sha, event, payload, payload_json)
		SELECT $1, $2, $3, $4::varchar, $5::varchar, github_legacy_projection($7::json), $7::json
		WHERE NOT EXISTS (
			SELECT 1 FROM github_commit_current
			WHERE app_id = $1 AND installation_id = $2 AND repository_id = $3 AND head_sha = $4::varchar
				AND event = $5::varchar AND entity_key = $6::varchar AND `+skip+`
		)
		RETURNING app_id, installation_id, repository_id, head_sha, event, sequence, payload, payload_json
	)
	INSERT INTO github_commit_current
		(app_id, installation_id, repository_id, head_sha, event, entity_key, last_sequence, payload, payload_json, check_name_bytes)
		SELECT app_id, installation_id, repository_id, head_sha, event, $6::varchar, sequence, payload, payload_json, `+nameSQL+` FROM appended
		ON CONFLICT (app_id, installation_id, repository_id, head_sha, event, entity_key) DO UPDATE SET
			last_sequence = EXCLUDED.last_sequence, payload = EXCLUDED.payload,
			payload_json = EXCLUDED.payload_json, check_name_bytes = EXCLUDED.check_name_bytes`,
		args...)
	if err != nil {
		return false, err
	}
	count, err := result.RowsAffected()
	return count != 0, err
}

func ensureGitHubCommitRefresh(ctx context.Context, tx transaction.Tx, key CommitRefreshKey) error {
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
		WHERE c.app_id = $1 AND c.repository_id = $2 AND c.event = $4 AND c.claim IS NOT NULL AND EXISTS (
			SELECT 1 FROM github_pull_request p
			WHERE p.repository_id = c.repository_id AND p.number::text = c.subject_key AND p.head_sha = $3)`,
		appID, repositoryID, sha, string(event))
	return err
}
