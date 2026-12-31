package state

import (
	"context"
	"database/sql"
	"errors"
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

// Reviews and both comment lists share a PR parent, independent of its head SHA.
type feedbackResource interface {
	RefreshKey
	parent() ReviewRefreshKey
	ensure(context.Context, transaction.Tx) error
}

func (key ReviewRefreshKey) parent() ReviewRefreshKey { return key }

func (key ReviewRefreshKey) ensure(ctx context.Context, tx transaction.Tx) error {
	return tx.Queries.EnsureReviewRefresh(ctx, sqlcdb.EnsureReviewRefreshParams{
		AppID:          int64(key.AppID),
		InstallationID: int64(key.InstallationID),
		RepositoryID:   int64(key.Subject.RepositoryID),
		SubjectKey:     key.Subject.Key,
	})
}

func githubReviewParent(ctx context.Context, q *sqlcdb.Queries, key ReviewRefreshKey) (int64, bool, error) {
	reviewParentRow, err := q.ReviewParent(ctx, int64(key.Subject.RepositoryID), key.Subject.Key)
	return reviewParentRow.Generation, reviewParentRow.Present, err
}

func invalidateGitHubReviewForPullRequest(ctx context.Context, tx transaction.Tx, repositoryID int64, number int64) error {
	return tx.Queries.InvalidateReview(ctx, repositoryID, strconv.FormatInt(number, 10))
}

func invalidateOtherGitHubReviewRefreshes(ctx context.Context, tx transaction.Tx, appID, installationID,
	repositoryID, number int64,
) error {
	return tx.Queries.InvalidateOtherReviews(ctx, sqlcdb.InvalidateOtherReviewsParams{
		AppID:          int64(appID),
		InstallationID: int64(installationID),
		RepositoryID:   int64(repositoryID),
		SubjectKey:     strconv.FormatInt(number, 10),
	})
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
	pullRequestNumber, entityID int64, event githubmodel.EventName, payload *storagepb.Observation, position int64,
) (prObservation, error) {
	wire, encoded, err := storagecodec.EncodeObservation(payload)
	if err != nil {
		return prObservation{}, err
	}
	var sameState bool
	var pollThrough int64
	var previousState, previousAction string
	var current sqlcdb.UpsertPRStateParams
	switch event {
	case githubmodel.EventPullRequest:
		lifecycle := payload.GetLifecycle()
		current.Action = lifecycle.Action
		current.PrState = lifecycle.State
		current.HeadSha = lifecycle.HeadSha
		current.BaseRef = lifecycle.BaseRef
		var currentPRRow sqlcdb.CurrentPRRow
		currentPRRow, err = tx.Queries.CurrentPR(ctx, sqlcdb.CurrentPRParams{
			AppID:             int64(appID),
			InstallationID:    int64(installationID),
			RepositoryID:      int64(repositoryID),
			PullRequestNumber: int64(pullRequestNumber),
			Event:             string(event),
			EntityID:          int64(entityID),
			PrState:           current.PrState,
			HeadSha:           current.HeadSha,
			BaseRef:           current.BaseRef,
		})
		previousState = stringValue(currentPRRow.PrState)
		pollThrough = currentPRRow.PollThroughPosition
		sameState = currentPRRow.SameState.Bool
		previousAction = currentPRRow.Action
	case githubmodel.EventPullRequestReview:
		review := payload.GetReview()
		current.Action = review.Action
		current.ReviewerID = sql.NullInt64{Int64: review.Reviewer.GetId(), Valid: true}
		current.ReviewState = review.State
		current.CommitSha = review.CommitSha
		var currentReviewRow sqlcdb.CurrentReviewRow
		currentReviewRow, err = tx.Queries.CurrentReview(ctx, sqlcdb.CurrentReviewParams{
			AppID:             int64(appID),
			InstallationID:    int64(installationID),
			RepositoryID:      int64(repositoryID),
			PullRequestNumber: int64(pullRequestNumber),
			Event:             string(event),
			EntityID:          int64(entityID),
			ReviewerID:        current.ReviewerID,
			ReviewState:       current.ReviewState,
			CommitSha:         current.CommitSha,
		})
		previousState = stringValue(currentReviewRow.ReviewState)
		pollThrough = currentReviewRow.PollThroughPosition
		sameState = currentReviewRow.SameState.Bool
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
	if found && event == githubmodel.EventPullRequestReview && previousState == string(observation.ReviewDismissed) &&
		payload.GetReview().GetState() != string(observation.ReviewDismissed) {
		return prObservation{}, nil
	}
	if found && sameState {
		return prObservation{action: previousAction}, nil
	}
	// Only the first open poll is quiet. An explicit opening action creates a transition.
	lifecycle := payload.GetLifecycle()
	baseline := !found && lifecycle != nil && lifecycle.GetState() == string(observation.PullRequestOpen) && lifecycle.Action == nil
	var sequence int64
	if !baseline {
		insertPREventRow, err := tx.Queries.InsertPREvent(ctx, sqlcdb.InsertPREventParams{
			AppID:             int64(appID),
			InstallationID:    int64(installationID),
			RepositoryID:      int64(repositoryID),
			PullRequestNumber: int64(pullRequestNumber),
			Event:             string(event),
			Payload:           encoded, PayloadProto: wire, Action: current.Action,
		})
		sequence = insertPREventRow
		if err != nil {
			return prObservation{}, err
		}
	}
	result := prObservation{changed: !baseline}
	current.AppID = appID
	current.InstallationID = installationID
	current.RepositoryID = repositoryID
	current.PullRequestNumber = pullRequestNumber
	current.Event = string(event)
	current.EntityID = entityID
	current.LastSequence = sequence
	current.Payload = encoded
	current.PayloadProto = wire
	result.action, err = tx.Queries.UpsertPRState(ctx, current)
	return result, err
}

func observeGitHubPRReview(ctx context.Context, tx transaction.Tx, appID, installationID, repositoryID,
	pullRequestNumber int64, review observation.Review, at time.Time, position int64,
) (prObservation, error) {
	var err error
	review, err = observation.NormalizeReview(review)
	if err != nil {
		return prObservation{}, err
	}
	value := storagecodec.Review(pullRequestNumber, review)
	value.ObservedAt = storagecodec.Timestamp(at)
	return observeGitHubPRState(ctx, tx, appID, installationID, repositoryID, pullRequestNumber,
		review.ID, githubmodel.EventPullRequestReview,
		&storagepb.Observation{Value: &storagepb.Observation_Review{Review: value}}, position)
}

func observeGitHubPRLifecycle(ctx context.Context, tx transaction.Tx, appID, installationID, repositoryID int64,
	snapshot observation.PRLifecycle, at time.Time, position int64,
) (prObservation, error) {
	var err error
	snapshot, err = observation.NormalizePRLifecycle(snapshot)
	if err != nil {
		return prObservation{}, err
	}
	value := storagecodec.Lifecycle(snapshot)
	value.ObservedAt = storagecodec.Timestamp(at)
	payload := &storagepb.Observation{Value: &storagepb.Observation_Lifecycle{Lifecycle: value}}
	result, err := observeGitHubPRState(ctx, tx, appID, installationID, repositoryID, snapshot.PullRequestNumber,
		snapshot.PullRequestNumber, githubmodel.EventPullRequest, payload, position)
	if err != nil || !result.changed {
		return result, err
	}
	if err := tx.Queries.WakeSubject(ctx, int64(repositoryID), strconv.FormatInt(snapshot.PullRequestNumber, 10)); err != nil {
		return prObservation{}, err
	}
	if err := invalidateGitHubReviewForPullRequest(ctx, tx, repositoryID, snapshot.PullRequestNumber); err != nil {
		return prObservation{}, err
	}
	return result, nil
}

func PRNumber(subject SubjectKey) int64 {
	number, _ := strconv.ParseInt(subject.Key, 10, 64)
	return number
}
