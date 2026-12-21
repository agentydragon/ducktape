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

var reviewRefresh = refreshTable("github_review_refresh", "app_id", "installation_id", "repository_id", "subject_kind", "subject_key")

// ReviewRefreshKey independently leases the review history for one PR and installation.
type ReviewRefreshKey struct {
	AppID          int64
	InstallationID int64
	Subject        SubjectKey
}

func (k ReviewRefreshKey) refresh() (lease.Table, []any) {
	return reviewRefresh, []any{k.AppID, k.InstallationID, k.Subject.RepositoryID, "pull_request", k.Subject.Key}
}

func (k ReviewRefreshKey) validate() error {
	if k.AppID <= 0 || k.InstallationID <= 0 || k.Subject.RepositoryID <= 0 || k.Subject.Kind != "pull_request" {
		return model.Invalid("review refresh must name an App, installation and pull request")
	}
	number, err := strconv.ParseInt(k.Subject.Key, 10, 64)
	if err != nil || number <= 0 {
		return model.Invalid("review refresh must name a positive pull request number")
	}
	return nil
}

type githubPRStatePayload struct {
	PullRequestNumber int64 `json:"pullRequestNumber"`
	githubmodel.ReviewObservation
	ObservedAt time.Time `json:"observedAt"`
}

type githubPRLifecyclePayload struct {
	githubmodel.PRLifecycleObservation
	ObservedAt time.Time `json:"observedAt"`
}

// Reviews and both comment lists share a PR parent, independent of its head SHA.
type feedbackResource interface {
	RefreshKey
	parent() ReviewRefreshKey
	ensure(context.Context, transaction.Tx) error
}

func (key ReviewRefreshKey) parent() ReviewRefreshKey { return key }

func (key ReviewRefreshKey) ensure(ctx context.Context, tx transaction.Tx) error {
	_, err := tx.ExecContext(ctx, `INSERT INTO github_review_refresh
		(app_id, installation_id, repository_id, subject_kind, subject_key, generation)
		VALUES ($1, $2, $3, 'pull_request', $4, 0) ON CONFLICT DO NOTHING`,
		key.AppID, key.InstallationID, key.Subject.RepositoryID, key.Subject.Key)
	return err
}

func githubReviewParent(ctx context.Context, q Querier, key ReviewRefreshKey) (int64, bool, error) {
	var generation int64
	var exists bool
	err := q.QueryRowContext(ctx, `SELECT s.generation, p.repository_id IS NOT NULL
		FROM github_subject s LEFT JOIN github_pull_request p ON p.repository_id = s.repository_id
			AND p.number::text = s.subject_key
		WHERE s.repository_id = $1 AND s.kind = 'pull_request' AND s.subject_key = $2`,
		key.Subject.RepositoryID, key.Subject.Key).Scan(&generation, &exists)
	return generation, exists, err
}

func invalidateGitHubReviewForPullRequest(ctx context.Context, tx transaction.Tx, repositoryID int64, number int64) error {
	_, err := tx.ExecContext(ctx, `UPDATE github_review_refresh SET generation = generation + 1, last_success_at = NULL,
		next_attempt = CASE WHEN error IS NOT NULL THEN next_attempt END, claim = NULL, claim_until = NULL
		WHERE repository_id = $1 AND subject_kind = 'pull_request' AND subject_key = $2`, repositoryID, strconv.FormatInt(number, 10))
	return err
}

func invalidateOtherGitHubReviewRefreshes(ctx context.Context, tx transaction.Tx, appID, installationID,
	repositoryID, number int64,
) error {
	_, err := tx.ExecContext(ctx, `UPDATE github_review_refresh SET generation = generation + 1, last_success_at = NULL,
		next_attempt = CASE WHEN error IS NOT NULL THEN next_attempt END, claim = NULL, claim_until = NULL
		WHERE repository_id = $3 AND subject_kind = 'pull_request' AND subject_key = $4
			AND NOT (app_id = $1 AND installation_id = $2)`,
		appID, installationID, repositoryID, strconv.FormatInt(number, 10))
	return err
}

// A matching observation carries the action stored with the immutable transition.
// A stale review rejected after dismissal matches nothing and returns the zero value.
type prObservation struct {
	changed bool
	action  string
}

// observeGitHubPRState stores one review or lifecycle fact and appends a transition only when the normalized
// state changes. Descriptive URL/login and observed timestamps do not make an otherwise identical webhook and
// REST observation distinct. Current payload is never rewritten under an existing event identity.
func observeGitHubPRState(ctx context.Context, tx transaction.Tx, appID, installationID, repositoryID int64,
	pullRequestNumber, entityID int64, event githubmodel.EventName, payload any, position int64,
) (prObservation, error) {
	encoded, err := json.Marshal(payload)
	if err != nil {
		return prObservation{}, err
	}
	var sameState bool
	var pollThrough int64
	var previousState, previousAction string
	switch event {
	case githubmodel.EventPullRequest:
		lifecycle, ok := payload.(githubPRLifecyclePayload)
		if !ok {
			return prObservation{}, errors.New("pull request lifecycle payload has the wrong type")
		}
		err = tx.QueryRowContext(ctx, `SELECT pr_state, poll_through_position,
				pr_state = $7 AND head_sha = $8 AND base_ref = $9, COALESCE(action, '')
			FROM github_pr_state_current WHERE app_id = $1 AND installation_id = $2 AND repository_id = $3
				AND pull_request_number = $4 AND event = $5 AND entity_id = $6`,
			appID, installationID, repositoryID, pullRequestNumber, event, entityID,
			string(lifecycle.State), lifecycle.HeadSHA, lifecycle.BaseRef).
			Scan(&previousState, &pollThrough, &sameState, &previousAction)
	case githubmodel.EventPullRequestReview:
		review, ok := payload.(githubPRStatePayload)
		if !ok {
			return prObservation{}, errors.New("pull request review payload has the wrong type")
		}
		err = tx.QueryRowContext(ctx, `SELECT review_state, poll_through_position,
				reviewer_id = $7 AND review_state = $8 AND commit_sha = $9, COALESCE(action, '')
			FROM github_pr_state_current WHERE app_id = $1 AND installation_id = $2 AND repository_id = $3
				AND pull_request_number = $4 AND event = $5 AND entity_id = $6`,
			appID, installationID, repositoryID, pullRequestNumber, event, entityID,
			review.Reviewer.ID, string(review.State), review.CommitSHA).
			Scan(&previousState, &pollThrough, &sameState, &previousAction)
	default:
		return prObservation{}, errors.New("unsupported pull request observation event")
	}
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return prObservation{}, err
	}
	found := err == nil
	if found && position > 0 && position <= pollThrough && !sameState {
		// The poll superseded this state. Leave its original action available
		// to webhook subscribers since no transition represents it.
		return prObservation{}, nil
	}
	if found && event == githubmodel.EventPullRequestReview && previousState == string(githubmodel.ReviewDismissed) &&
		payload.(githubPRStatePayload).State != githubmodel.ReviewDismissed {
		return prObservation{}, nil
	}
	if found && sameState {
		return prObservation{action: previousAction}, nil
	}
	// Only the first open poll is quiet. An explicit opening action creates a transition.
	lifecycle, isLifecycle := payload.(githubPRLifecyclePayload)
	baseline := !found && isLifecycle && lifecycle.State == githubmodel.PullRequestOpen && lifecycle.Action == nil
	var sequence int64
	if !baseline {
		if err := tx.QueryRowContext(ctx, `INSERT INTO github_pr_state_event
			(app_id, installation_id, repository_id, pull_request_number, event, payload, payload_json)
			VALUES ($1, $2, $3, $4, $5, github_legacy_projection($6::json), $6::json) RETURNING sequence`,
			appID, installationID, repositoryID, pullRequestNumber, event, string(encoded)).Scan(&sequence); err != nil {
			return prObservation{}, err
		}
	}
	result := prObservation{changed: !baseline}
	err = tx.QueryRowContext(ctx, `INSERT INTO github_pr_state_current
		(app_id, installation_id, repository_id, pull_request_number, event, entity_id, last_sequence, payload, payload_json)
		VALUES ($1, $2, $3, $4, $5, $6, $7, github_legacy_projection($8::json), $8::json)
		ON CONFLICT (app_id, installation_id, repository_id, pull_request_number, event, entity_id)
		DO UPDATE SET last_sequence = EXCLUDED.last_sequence, payload = EXCLUDED.payload, payload_json = EXCLUDED.payload_json
		RETURNING COALESCE(action, '')`,
		appID, installationID, repositoryID, pullRequestNumber, event, entityID, sequence, string(encoded)).Scan(&result.action)
	return result, err
}

func observeGitHubPRReview(ctx context.Context, tx transaction.Tx, appID, installationID, repositoryID,
	pullRequestNumber int64, review githubmodel.ReviewObservation, at time.Time, position int64,
) (prObservation, error) {
	var err error
	review, err = githubmodel.NormalizeReview(review)
	if err != nil {
		return prObservation{}, err
	}
	return observeGitHubPRState(ctx, tx, appID, installationID, repositoryID, pullRequestNumber,
		review.ID, githubmodel.EventPullRequestReview,
		githubPRStatePayload{PullRequestNumber: pullRequestNumber, ReviewObservation: review, ObservedAt: at}, position)
}

func observeGitHubPRLifecycle(ctx context.Context, tx transaction.Tx, appID, installationID, repositoryID int64,
	observation githubmodel.PRLifecycleObservation, at time.Time, position int64,
) (prObservation, error) {
	var err error
	observation, err = githubmodel.NormalizePRLifecycle(observation)
	if err != nil {
		return prObservation{}, err
	}
	payload := githubPRLifecyclePayload{PRLifecycleObservation: observation, ObservedAt: at}
	result, err := observeGitHubPRState(ctx, tx, appID, installationID, repositoryID, observation.PullRequestNumber,
		observation.PullRequestNumber, githubmodel.EventPullRequest, payload, position)
	if err != nil || !result.changed {
		return result, err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE github_subject SET generation = generation + 1
		WHERE repository_id = $1 AND kind = 'pull_request' AND subject_key = $2`,
		repositoryID, strconv.FormatInt(observation.PullRequestNumber, 10)); err != nil {
		return prObservation{}, err
	}
	if err := invalidateGitHubReviewForPullRequest(ctx, tx, repositoryID, observation.PullRequestNumber); err != nil {
		return prObservation{}, err
	}
	return result, nil
}

func PRNumber(subject SubjectKey) int64 {
	number, _ := strconv.ParseInt(subject.Key, 10, 64)
	return number
}
