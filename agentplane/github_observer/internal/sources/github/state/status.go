package state

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/agentydragon/ducktape/agentplane/github_observer/internal/sqlcdb"

	"github.com/google/uuid"

	githubmodel "github.com/agentydragon/ducktape/agentplane/subscriptions/github/model" // Distinguishes GitHub-owned types from common subscription model types.

	"github.com/agentydragon/ducktape/agentplane/subscriptions/model"
)

// RefreshStatus is the refresh state of a shared row, which every subscription reading through it sees.
type RefreshStatus struct {
	LastSuccessAt *time.Time
	// Failure is the current failure of the row's refresh, nil when the last one succeeded.
	Failure *model.SourceFailure
	// RetryAt is when a failed refresh or pending mergeability computation is next tried.
	RetryAt *time.Time
	// RefreshingUntil is when the lease of a refresh in flight runs out.
	RefreshingUntil *time.Time
}

// AccessStatus is the state of one installation's access to one repository.
type AccessStatus struct {
	RefreshStatus
	Key        AccessKey
	CheckedAt  *time.Time
	ValidUntil *time.Time
	// CurrentlyValid says the access is known good now: no failure, not expired, and validated under the
	// installation's current generation.
	CurrentlyValid bool
}

// SubjectStatus is the state of a followed subject.
type SubjectStatus struct {
	RefreshStatus
	Key SubjectKey
}

// Status reports the bound installation's access and the shared subject and resource state.
type Status struct {
	Access         []AccessStatus
	Subject        SubjectStatus
	CheckRuns      *RefreshStatus
	CommitStatuses *RefreshStatus
	Reviews        *RefreshStatus
	IssueComments  *RefreshStatus
	ReviewComments *RefreshStatus
}

// LoadStatus returns the shared source state read within q's snapshot. The caller supplies the binding stored on
// the generic subscription; all GitHub-owned row reads stay behind this package boundary.
func LoadStatus(ctx context.Context, q *sqlcdb.Queries, appID, installationID int64, subject SubjectKey) (Status, error) {
	key := AccessKey{AppID: appID, InstallationID: installationID, RepositoryID: subject.RepositoryID}
	grant, err := loadRefresh(ctx, q, key)
	if err != nil {
		return Status{}, err
	}
	refresh, err := grant.status()
	if err != nil {
		return Status{}, err
	}
	access := AccessStatus{RefreshStatus: refresh, Key: key, CurrentlyValid: grant.accessValid(now())}
	if grant.CheckedAt.Valid {
		access.CheckedAt = utc(grant.CheckedAt.Time)
	}
	if grant.ValidUntil.Valid {
		access.ValidUntil = utc(grant.ValidUntil.Time)
	}
	status := Status{Subject: SubjectStatus{Key: subject}, Access: []AccessStatus{access}}
	row, err := loadRefresh(ctx, q, subject)
	if err != nil {
		return Status{}, err
	}
	if status.Subject.RefreshStatus, err = row.status(); err != nil {
		return Status{}, err
	}
	if subject.Kind == "pull_request" {
		commit := CommitRefreshKey{AppID: appID, InstallationID: installationID, Subject: subject, Event: githubmodel.EventCheckRun}
		if status.CheckRuns, err = loadResourceStatus(ctx, q, commit); err != nil {
			return Status{}, err
		}
		commit.Event = githubmodel.EventStatus
		if status.CommitStatuses, err = loadResourceStatus(ctx, q, commit); err != nil {
			return Status{}, err
		}
		review := ReviewRefreshKey{AppID: appID, InstallationID: installationID, Subject: subject}
		if status.Reviews, err = loadResourceStatus(ctx, q, review); err != nil {
			return Status{}, err
		}
		comment := CommentRefreshKey{ReviewRefreshKey: review, Event: githubmodel.EventIssueComment}
		if status.IssueComments, err = loadResourceStatus(ctx, q, comment); err != nil {
			return Status{}, err
		}
		comment.Event = githubmodel.EventPullRequestReviewComment
		if status.ReviewComments, err = loadResourceStatus(ctx, q, comment); err != nil {
			return Status{}, err
		}
	}
	return status, nil
}

// ResourceKey identifies one independently refreshed pull request resource.
type ResourceKey interface {
	RefreshKey
	validate() error
}

// ResourceStatus returns nil until the resource has a refresh row.
func (g *State) ResourceStatus(ctx context.Context, key ResourceKey) (*RefreshStatus, error) {
	if err := key.validate(); err != nil {
		return nil, err
	}
	return loadResourceStatus(ctx, g.queries, key)
}

func loadResourceStatus(ctx context.Context, q *sqlcdb.Queries, key ResourceKey) (*RefreshStatus, error) {
	row, err := loadRefresh(ctx, q, key)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	status, err := row.status()
	if err != nil {
		return nil, err
	}
	return &status, nil
}

func (row refreshRow) status() (RefreshStatus, error) {
	status := RefreshStatus{}
	if row.LastSuccessAt.Valid {
		status.LastSuccessAt = utc(row.LastSuccessAt.Time)
	}
	if row.Error.Valid {
		kind, err := model.ParseSourceFailureKind(row.ErrorKind.String)
		if err != nil {
			return RefreshStatus{}, err
		}
		status.Failure = &model.SourceFailure{
			Kind: kind, Message: row.Error.String, Since: row.ErrorSince.Time.UTC(), ObservedAt: row.ErrorObservedAt.Time.UTC(),
		}
	}
	if row.NextAttempt.Valid {
		status.RetryAt = utc(row.NextAttempt.Time)
	}
	if row.Claim != nil && row.ClaimUntil.Valid {
		status.RefreshingUntil = utc(row.ClaimUntil.Time)
	}
	return status, nil
}

func LoadSubscriptionStatus(ctx context.Context, q *sqlcdb.Queries, id uuid.UUID) (Status, error) {
	subject := SubjectKey{}
	subscriptionStatusRow, err := q.SubscriptionStatus(ctx, id)
	app := subscriptionStatusRow.GithubAppID.Int64
	installation := subscriptionStatusRow.GithubInstallationID.Int64
	repository := subscriptionStatusRow.GithubRepositoryID.Int64
	subject.Kind = subscriptionStatusRow.GithubSubjectKind.String
	subject.Key = subscriptionStatusRow.GithubSubjectKey.String
	if err != nil {
		return Status{}, fmt.Errorf("subscription %s GitHub binding: %w", id, err)
	}
	subject.RepositoryID = repository
	return LoadStatus(ctx, q, app, installation, subject)
}
