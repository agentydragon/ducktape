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
	err := tx.Queries.EnsureReviewRefresh(ctx, sqlcdb.EnsureReviewRefreshParams{
		AppID:          int64(key.AppID),
		InstallationID: int64(key.InstallationID),
		RepositoryID:   int64(key.Subject.RepositoryID),
		SubjectKey:     key.Subject.Key,
	})
	return err
}

func githubReviewParent(ctx context.Context, q Querier, key ReviewRefreshKey) (int64, bool, error) {
	var generation int64
	var exists bool
	reviewParentRow, err := sqlcdb.New(q).ReviewParent(ctx, sqlcdb.ReviewParentParams{
		RepositoryID: int64(key.Subject.RepositoryID),
		SubjectKey:   key.Subject.Key,
	})
	generation = reviewParentRow.Generation
	exists = reviewParentRow.Column2
	return generation, exists, err
}

func invalidateGitHubReviewForPullRequest(ctx context.Context, tx transaction.Tx, repositoryID int64, number int64) error {
	err := tx.Queries.InvalidateReview(ctx, sqlcdb.InvalidateReviewParams{
		RepositoryID: int64(repositoryID),
		SubjectKey:   strconv.FormatInt(number, 10),
	})
	return err
}

func invalidateOtherGitHubReviewRefreshes(ctx context.Context, tx transaction.Tx, appID, installationID,
	repositoryID, number int64,
) error {
	err := tx.Queries.InvalidateOtherReviews(ctx, sqlcdb.InvalidateOtherReviewsParams{
		AppID:          int64(appID),
		InstallationID: int64(installationID),
		RepositoryID:   int64(repositoryID),
		SubjectKey:     strconv.FormatInt(number, 10),
	})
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
		var currentPRRow sqlcdb.CurrentPRRow
		currentPRRow, err = tx.Queries.CurrentPR(ctx, sqlcdb.CurrentPRParams{
			AppID:             int64(appID),
			InstallationID:    int64(installationID),
			RepositoryID:      int64(repositoryID),
			PullRequestNumber: int64(pullRequestNumber),
			Event:             string(event),
			EntityID:          int64(entityID),
			PrState:           new(string(lifecycle.State)),
			HeadSha:           new(lifecycle.HeadSHA),
			BaseRef:           new(lifecycle.BaseRef),
		})
		previousState = stringValue(currentPRRow.PrState)
		pollThrough = currentPRRow.PollThroughPosition
		sameState = currentPRRow.Column3.Bool
		previousAction = currentPRRow.Action
	case githubmodel.EventPullRequestReview:
		review, ok := payload.(githubPRStatePayload)
		if !ok {
			return prObservation{}, errors.New("pull request review payload has the wrong type")
		}
		var currentReviewRow sqlcdb.CurrentReviewRow
		currentReviewRow, err = tx.Queries.CurrentReview(ctx, sqlcdb.CurrentReviewParams{
			AppID:             int64(appID),
			InstallationID:    int64(installationID),
			RepositoryID:      int64(repositoryID),
			PullRequestNumber: int64(pullRequestNumber),
			Event:             string(event),
			EntityID:          int64(entityID),
			ReviewerID:        sql.NullInt64{Int64: review.Reviewer.ID, Valid: true},
			ReviewState:       new(string(review.State)),
			CommitSha:         new(review.CommitSHA),
		})
		previousState = stringValue(currentReviewRow.ReviewState)
		pollThrough = currentReviewRow.PollThroughPosition
		sameState = currentReviewRow.Column3.Bool
		previousAction = currentReviewRow.Action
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
		insertPREventRow, err := tx.Queries.InsertPREvent(ctx, sqlcdb.InsertPREventParams{
			AppID:             int64(appID),
			InstallationID:    int64(installationID),
			RepositoryID:      int64(repositoryID),
			PullRequestNumber: int64(pullRequestNumber),
			Event:             string(event),
			Column6:           encoded,
		})
		sequence = insertPREventRow
		if err != nil {
			return prObservation{}, err
		}
	}
	result := prObservation{changed: !baseline}
	upsertPRStateRow, err := tx.Queries.UpsertPRState(ctx, sqlcdb.UpsertPRStateParams{
		AppID:             int64(appID),
		InstallationID:    int64(installationID),
		RepositoryID:      int64(repositoryID),
		PullRequestNumber: int64(pullRequestNumber),
		Event:             string(event),
		EntityID:          int64(entityID),
		LastSequence:      int64(sequence),
		Column8:           encoded,
	})
	result.action = upsertPRStateRow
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
	if err := tx.Queries.WakeSubject(ctx, sqlcdb.WakeSubjectParams{
		RepositoryID: int64(repositoryID),
		SubjectKey:   strconv.FormatInt(observation.PullRequestNumber, 10),
	}); err != nil {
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
