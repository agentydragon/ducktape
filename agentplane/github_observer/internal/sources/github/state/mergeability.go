package state

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strconv"
	"time"

	githubstoragecodec "github.com/agentydragon/ducktape/agentplane/github_observer/internal/sources/github/storagecodec"
	"github.com/agentydragon/ducktape/agentplane/github_observer/internal/transaction"
	githubmodel "github.com/agentydragon/ducktape/agentplane/notifications/github/model" // Distinguishes GitHub-owned types from common notification model types.
	"github.com/agentydragon/ducktape/agentplane/protosettings"
)

// Rechecks bound the early reads of a PR whose mergeability GitHub has not settled (the mergeability_recheck
// setting). The delay walks the schedule for one observed result; MaxAttempts caps the rechecks of one (base_ref,
// head_sha, state), however often the base branch moves or mergeability flips, because base moves make GitHub
// recompute mergeability and would otherwise keep a PR on the first delay indefinitely. One UNKNOWN or CONFLICTING
// result gets at most unknownRechecks or conflictRechecks. A result that exhausts them stays visible until periodic
// repair or an invalidating event obtains a new observation.
const (
	unknownRechecks  = 4
	conflictRechecks = 3
)

// observePullRequest runs under the subject lease and access fence checked by CompleteSubject. Its event and
// observation commit together; mailbox fan-out can retry independently without losing a transition.
func (lease RefreshLease) observePullRequest(ctx context.Context, tx transaction.Tx, rechecks protosettings.Backoff, subject SubjectKey, access AccessKey, observation githubmodel.PullRequestObservation, at time.Time, changed *bool, tally *repairTally) error {
	if subject.Kind != "pull_request" {
		return errors.New("a pull request observation requires a pull request subject")
	}
	number, err := strconv.ParseInt(subject.Key, 10, 64)
	if err != nil {
		return err
	}
	if err := observation.Validate(); err != nil {
		return err
	}
	var mergeCommitSHA any
	if proof := observation.MergeCommit; proof != nil {
		mergeCommitSHA = proof.SHA
	}
	var previousHead sql.NullString
	err = tx.QueryRowContext(ctx, `SELECT head_sha FROM github_pull_request WHERE repository_id = $1 AND number = $2`,
		subject.RepositoryID, number).Scan(&previousHead)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	var previousLifecycle struct {
		state   githubmodel.PullRequestState
		headSHA string
		baseRef string
	}
	previousLifecycleFound := false
	err = tx.QueryRowContext(ctx, `SELECT pr_state, head_sha, base_ref
		FROM github_pr_state_current WHERE app_id = $1 AND installation_id = $2 AND repository_id = $3
			AND pull_request_number = $4 AND event = 'pull_request' AND entity_id = $4`,
		access.AppID, access.InstallationID, subject.RepositoryID, number).
		Scan(&previousLifecycle.state, &previousLifecycle.headSHA, &previousLifecycle.baseRef)
	if err == nil {
		previousLifecycleFound = true
	} else if !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	var lifecycleAction *string
	if previousLifecycleFound {
		action := ""
		switch {
		case previousLifecycle.state == githubmodel.PullRequestOpen && observation.State != githubmodel.PullRequestOpen:
			action = "closed"
		case previousLifecycle.state != githubmodel.PullRequestOpen && observation.State == githubmodel.PullRequestOpen:
			action = "reopened"
		case previousLifecycle.headSHA != observation.HeadSHA:
			action = "synchronize"
		case previousLifecycle.baseRef != observation.BaseRef:
			action = "edited"
		}
		if action != "" {
			lifecycleAction = &action
		}
	}
	previous := githubmodel.MergeabilityUnknown
	// attempt walks the delays for one observed result; headRechecks counts every recheck of the head. Neither
	// restarts when only base_sha moves.
	var attempt, headRechecks int
	if err := tx.QueryRowContext(ctx, `SELECT last_settled_mergeability,
		CASE WHEN (base_ref, head_sha, state, mergeability) = ($3, $4, $5, $6)
			THEN mergeability_recheck_attempt ELSE 0 END,
		CASE WHEN (base_ref, head_sha, state) = ($3, $4, $5) THEN mergeability_head_rechecks ELSE 0 END
		FROM github_pull_request WHERE repository_id = $1 AND number = $2`,
		subject.RepositoryID, number, observation.BaseRef, observation.HeadSHA,
		observation.State, observation.Mergeability).Scan(&previous, &attempt, &headRechecks); err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	pending := observation.State == githubmodel.PullRequestOpen && observation.Mergeability == githubmodel.MergeabilityUnknown
	var recheckAt *time.Time
	unknownRetryPending := pending && attempt < unknownRechecks
	conflictRetryPending := observation.State == githubmodel.PullRequestOpen &&
		observation.Mergeability == githubmodel.Conflicting && attempt < conflictRechecks
	if _, allowed := rechecks.Attempt(headRechecks); (unknownRetryPending || conflictRetryPending) && allowed {
		delay, _ := rechecks.Attempt(attempt)
		next := at.Add(delay)
		recheckAt = &next
		attempt++
		headRechecks++
	} else if observation.State != githubmodel.PullRequestOpen || observation.Mergeability == githubmodel.Mergeable {
		attempt = 0
	}
	settled := previous
	if observation.State == githubmodel.PullRequestOpen && observation.Mergeability != githubmodel.MergeabilityUnknown {
		settled = observation.Mergeability
	}
	if _, err := tx.ExecContext(ctx, `
		INSERT INTO github_pull_request AS p (repository_id, number, base_ref, head_sha, base_sha, state, mergeability, last_settled_mergeability, observed_at, merge_commit_sha, mergeability_recheck_attempt, mergeability_head_rechecks)
		VALUES ($1, $2, $3, $4, $5, $6, $7, $8, $9, $10, $11, $12)
		ON CONFLICT (repository_id, number) DO UPDATE SET base_ref = EXCLUDED.base_ref,
			head_sha = EXCLUDED.head_sha, base_sha = EXCLUDED.base_sha, state = EXCLUDED.state,
			mergeability = EXCLUDED.mergeability, last_settled_mergeability = EXCLUDED.last_settled_mergeability,
			observed_at = EXCLUDED.observed_at, merge_commit_sha = EXCLUDED.merge_commit_sha,
			mergeability_recheck_attempt = EXCLUDED.mergeability_recheck_attempt,
			mergeability_head_rechecks = EXCLUDED.mergeability_head_rechecks,
			snapshot_version = p.snapshot_version + CASE WHEN
				(p.base_ref, p.head_sha, p.base_sha, p.state, p.mergeability) IS DISTINCT FROM
				(EXCLUDED.base_ref, EXCLUDED.head_sha, EXCLUDED.base_sha, EXCLUDED.state, EXCLUDED.mergeability)
				THEN 1 ELSE 0 END`,
		subject.RepositoryID, number, observation.BaseRef, observation.HeadSHA, observation.BaseSHA,
		observation.State, observation.Mergeability, settled, at, mergeCommitSHA, attempt, headRechecks); err != nil {
		return err
	}
	if previousHead.Valid && previousHead.String != observation.HeadSHA {
		if err := invalidateGitHubCommitForPullRequest(ctx, tx, subject.RepositoryID, subject.Key, nil); err != nil {
			return err
		}
	}
	lifecycle, err := observeGitHubPRLifecycle(ctx, tx, access.AppID, access.InstallationID,
		subject.RepositoryID, githubmodel.PRLifecycleObservation{
			PullRequestNumber: number, State: observation.State, HeadSHA: observation.HeadSHA,
			BaseRef: observation.BaseRef, Action: lifecycleAction,
		}, at, 0)
	if err != nil {
		return err
	}
	if lease.pendingThrough > 0 {
		if err := lease.markPRPoll(ctx, tx, access.AppID, access.InstallationID, subject, githubmodel.EventPullRequest, []int64{number}); err != nil {
			return err
		}
	}
	*changed = *changed || lifecycle.changed
	// A lifecycle action is a transition the stored state, written by receipts and earlier reads, did not have.
	tally.first = tally.first || !previousLifecycleFound
	tally.observe(lifecycleAction != nil, nil, at)
	if recheckAt != nil {
		_, err := tx.ExecContext(ctx, `UPDATE github_subject SET next_attempt = $4
			WHERE repository_id = $1 AND kind = $2 AND subject_key = $3`,
			subject.RepositoryID, subject.Kind, subject.Key, *recheckAt)
		if err != nil {
			return err
		}
	}
	if pending || observation.State != githubmodel.PullRequestOpen || previous == settled || (previous == githubmodel.MergeabilityUnknown && settled == githubmodel.Mergeable) {
		return nil
	}
	var repository string
	if err := tx.QueryRowContext(ctx, `SELECT full_name FROM github_repository WHERE repository_id = $1`, subject.RepositoryID).Scan(&repository); err != nil {
		return err
	}
	payload, err := json.Marshal(githubstoragecodec.MergeabilityPayload{
		Repository: repository, PullRequestNumber: number, BaseRef: observation.BaseRef,
		HeadSHA: observation.HeadSHA, BaseSHA: observation.BaseSHA, PreviousMergeability: previous,
		Mergeability: settled, ObservedAt: at, MergeCommit: observation.MergeCommit,
	})
	if err != nil {
		return err
	}
	if _, err := tx.ExecContext(ctx, `INSERT INTO github_mergeability_event
		(app_id, installation_id, repository_id, pull_request_number, payload, payload_json) VALUES ($1, $2, $3, $4, github_legacy_projection($5::json), $5::json)`,
		access.AppID, access.InstallationID, subject.RepositoryID, number, string(payload)); err != nil {
		return err
	}
	*changed = true
	return nil
}

// invalidateChangedSubjects fences in-flight branch and pull-request reads affected by a GitHub event.
// A saved PR base is authoritative only while no refresh is running; a retarget may race that read.
func invalidateChangedSubjects(ctx context.Context, tx transaction.Tx, ingest Ingest) error {
	started := time.Now()
	defer func() { tx.Phase(ctx, transaction.PhasePRInvalidation, time.Since(started)) }()
	for _, subject := range ingest.Subjects {
		switch {
		case ingest.Event == string(githubmodel.EventPullRequest) && subject.Kind == "pull_request":
			result, err := tx.ExecContext(ctx, `UPDATE github_subject
				SET generation = generation + 1, last_success_at = NULL,
					next_attempt = CASE WHEN error IS NOT NULL THEN next_attempt END, claim = NULL, claim_until = NULL
				WHERE repository_id = $1 AND kind = $2 AND subject_key = $3`,
				subject.RepositoryID, subject.Kind, subject.Key)
			if err != nil {
				return err
			}
			if err := addPRInvalidationRows(tx, result); err != nil {
				return err
			}
			if ingest.HeadSHA != nil {
				var currentHead sql.NullString
				err := tx.QueryRowContext(ctx, `SELECT head_sha FROM github_pull_request WHERE repository_id = $1 AND number::text = $2`,
					subject.RepositoryID, subject.Key).Scan(&currentHead)
				if err != nil && !errors.Is(err, sql.ErrNoRows) {
					return err
				}
				if currentHead.Valid && currentHead.String != *ingest.HeadSHA {
					if err := invalidateGitHubCommitForPullRequest(ctx, tx, subject.RepositoryID, subject.Key, &ingest.AppID); err != nil {
						return err
					}
				}
			}
		case subject.Kind == "branch" && githubmodel.EventName(ingest.Event).IsRef():
			// Ref events also invalidate the branch's own current-head read. Preserve an existing error
			// backoff; periodic repair remains responsible for webhooks that never arrive.
			if _, err := tx.ExecContext(ctx, `UPDATE github_subject SET generation = generation + 1, last_success_at = NULL,
				next_attempt = CASE WHEN error IS NOT NULL THEN next_attempt END, claim = NULL, claim_until = NULL
				WHERE repository_id = $1 AND kind = 'branch' AND subject_key = $2`, subject.RepositoryID, subject.Key); err != nil {
				return err
			}
			if err := invalidateBasePullRequests(ctx, tx, subject); err != nil {
				return err
			}
		}
	}
	return nil
}

func invalidateBasePullRequests(ctx context.Context, tx transaction.Tx, subject SubjectKey) error {
	// Webhooks create PR subjects even when nobody follows them. An empty, unclaimed cache
	// cannot publish a stale result. Rewriting those rows also fires a watch trigger per PR.
	// A claim must always be fenced, including the first read and a retarget in progress.
	result, err := tx.ExecContext(ctx, `WITH affected AS (
				SELECT s.subject_key FROM github_subject s
				LEFT JOIN github_pull_request p ON p.repository_id = s.repository_id AND p.number::text = s.subject_key
				WHERE s.repository_id = $1 AND s.kind = 'pull_request'
					AND (s.claim IS NOT NULL OR s.last_success_at IS NOT NULL OR (s.next_attempt IS NOT NULL AND s.error IS NULL))
					AND (s.claim IS NOT NULL OR p.number IS NULL OR (p.state = 'OPEN' AND p.base_ref = $2))
			)
			UPDATE github_subject s
				SET generation = generation + 1, last_success_at = NULL,
					next_attempt = CASE WHEN error IS NOT NULL THEN next_attempt END, claim = NULL, claim_until = NULL
				FROM affected WHERE s.repository_id = $1 AND s.kind = 'pull_request' AND s.subject_key = affected.subject_key`,
		subject.RepositoryID, subject.Key)
	if err != nil {
		return err
	}
	return addPRInvalidationRows(tx, result)
}

func addPRInvalidationRows(tx transaction.Tx, result sql.Result) error {
	rows, err := result.RowsAffected()
	if err == nil {
		tx.AddPRRowsChanged(rows)
	}
	return err
}
