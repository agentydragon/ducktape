package state

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"

	"github.com/agentydragon/ducktape/agentplane/github_observer/internal/sqlcdb"

	"github.com/agentydragon/ducktape/agentplane/protosettings"
)

// APIRequestDecision separates local pacing from a block signalled by GitHub.
type APIRequestDecision string

const (
	APIAdmitted      APIRequestDecision = "admitted"
	APILocalPacing   APIRequestDecision = "local_pacing"
	APIGitHubBackoff APIRequestDecision = "github_backoff"
)

// TakeAPIRequest charges one HTTP request against a shared pacing budget. The request
// clock advances by one request's worth of time for each charge. A fresh operation needs
// at least one request's credit. A continuation may use future credit so a collection
// larger than the burst can finish. GitHub's own backoff applies to both.
func (g *State) TakeAPIRequest(ctx context.Context, appID, installationID int64, spacing time.Duration, burst int, continuation bool) (APIRequestDecision, error) {
	credit := spacing * time.Duration(burst-1)
	_, err := sqlcdb.New(g.db).TakeRequest(ctx, sqlcdb.TakeRequestParams{
		AppID:          int64(appID),
		InstallationID: int64(installationID),
		Secs:           spacing.Seconds(),
		Secs_2:         credit.Seconds(),
		Column5:        continuation,
	})

	if !errors.Is(err, sql.ErrNoRows) {
		if err != nil {
			return "", fmt.Errorf("charge GitHub PR API budget: %w", err)
		}
		return APIAdmitted, nil
	}

	// Classify the same snapshot that supplies the retry deadline. GitHub's
	// explicit block takes precedence when both limits apply.
	var retryAt time.Time
	var blocked bool
	budgetDeadlineRow, err := sqlcdb.New(g.db).BudgetDeadline(ctx, sqlcdb.BudgetDeadlineParams{
		AppID:          int64(appID),
		InstallationID: int64(installationID),
		Secs:           credit.Seconds(),
		Column4:        continuation,
	})
	retryAt = budgetDeadlineRow.Deadline
	blocked = budgetDeadlineRow.Blocked
	if err != nil {
		return "", fmt.Errorf("read GitHub PR API budget deadline: %w", err)
	}
	decision := APILocalPacing
	if blocked {
		decision = APIGitHubBackoff
	}
	return decision, &RefreshDeferredError{Until: retryAt.UTC(), budgetInstallation: &installationID}
}

// BlockAPIRequests remembers a provider deadline across replicas, permission profiles and restarts.
// Installation zero is the separate App-authenticated bucket.
func (g *State) BlockAPIRequests(ctx context.Context, appID, installationID int64, until time.Time) error {
	err := sqlcdb.New(g.db).BlockRequests(ctx, sqlcdb.BlockRequestsParams{
		AppID:          int64(appID),
		InstallationID: int64(installationID),
		BlockedUntil:   sql.NullTime{Time: until, Valid: true},
	})
	if err != nil {
		return fmt.Errorf("record GitHub PR API backoff: %w", err)
	}
	return nil
}

type apiWaits struct {
	installation sql.NullTime
	app          sql.NullTime
}

// ReleaseDeferred starts the wait on the same write that releases the claim, and returns the deferral to report.
// For a budget denial that is the budget's next slot plus retry's delay for the wait so far: every denial in one
// instant gets the same next slot, so without that spread the turned-away refreshes wake together, one is admitted
// and the rest are turned away again. The wait lives on the shared row (api_wait_since), so the delay is a function
// of it rather than of a retry loop. Repeated denials keep
// the first timestamp, even across replicas. During a rolling upgrade an older writer can complete a refresh
// without clearing it.
func (g *State) ReleaseDeferred(ctx context.Context, held RefreshLease, deferred *RefreshDeferredError, retry protosettings.Backoff) (*RefreshDeferredError, error) {
	if deferred.budgetInstallation == nil {
		table, _ := held.Key.refresh()
		return deferred, table.Release(ctx, g.db, held.held)
	}
	waitedSeconds, err := releaseWaiting(ctx, sqlcdb.New(g.db), held.Key, held.held.Holder, *deferred.budgetInstallation == 0)
	if errors.Is(err, sql.ErrNoRows) {
		// The claim was taken over; its holder owns the wait.
		waitedSeconds = 0
	} else if err != nil {
		return nil, err
	}
	return &RefreshDeferredError{
		Until:              deferred.Until.Add(retry.AfterWait(time.Duration(waitedSeconds * float64(time.Second)))),
		budgetInstallation: deferred.budgetInstallation,
	}, nil
}

// FinishAPIWait consumes the first deferral once, only if this lease still owns
// it. The normal path without a previous denial needs no extra database call.
func (g *State) FinishAPIWait(ctx context.Context, held RefreshLease, installationID int64) (time.Duration, error) {
	since := held.waits.installation
	if installationID == 0 {
		since = held.waits.app
	}
	if !since.Valid {
		return 0, nil
	}
	admitted, err := admitWaiting(ctx, sqlcdb.New(g.db), held.Key, held.held.Holder, installationID == 0, since.Time)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	return admitted.Sub(since.Time), nil
}

// PRAPIBudgetLag is how far the App's furthest installation budget clock runs ahead of now, zero when none does.
func (g *State) PRAPIBudgetLag(ctx context.Context, appID int64) (time.Duration, error) {
	var seconds float64
	budgetLagRow, err := sqlcdb.New(g.db).BudgetLag(ctx, int64(appID))
	seconds = budgetLagRow
	return time.Duration(seconds * float64(time.Second)), err
}

func releaseWaiting(ctx context.Context, q *sqlcdb.Queries, key RefreshKey, holder uuid.UUID, app bool) (float64, error) {
	switch k := key.(type) {
	case AccessKey:
		if app {
			return q.WaitAccessRefreshApp(ctx, sqlcdb.WaitAccessRefreshAppParams{AppID: k.AppID, InstallationID: k.InstallationID, RepositoryID: k.RepositoryID, Holder: holder})
		}
		return q.WaitAccessRefresh(ctx, sqlcdb.WaitAccessRefreshParams{AppID: k.AppID, InstallationID: k.InstallationID, RepositoryID: k.RepositoryID, Holder: holder})
	case SubjectKey:
		return q.WaitSubjectRefresh(ctx, sqlcdb.WaitSubjectRefreshParams{RepositoryID: k.RepositoryID, Kind: k.Kind, SubjectKey: k.Key, Holder: holder})
	case ReviewRefreshKey:
		return q.WaitReviewRefresh(ctx, sqlcdb.WaitReviewRefreshParams{AppID: k.AppID, InstallationID: k.InstallationID, RepositoryID: k.Subject.RepositoryID, SubjectKind: k.Subject.Kind, SubjectKey: k.Subject.Key, Holder: holder})
	case CommentRefreshKey:
		return q.WaitCommentRefresh(ctx, sqlcdb.WaitCommentRefreshParams{AppID: k.AppID, InstallationID: k.InstallationID, RepositoryID: k.Subject.RepositoryID, SubjectKind: k.Subject.Kind, SubjectKey: k.Subject.Key, Event: string(k.Event), Holder: holder})
	case CommitRefreshKey:
		return q.WaitCommitRefresh(ctx, sqlcdb.WaitCommitRefreshParams{AppID: k.AppID, InstallationID: k.InstallationID, RepositoryID: k.Subject.RepositoryID, SubjectKind: k.Subject.Kind, SubjectKey: k.Subject.Key, Event: string(k.Event), Holder: holder})
	}
	panic("unknown refresh key")
}

func admitWaiting(ctx context.Context, q *sqlcdb.Queries, key RefreshKey, holder uuid.UUID, app bool, since time.Time) (time.Time, error) {
	switch k := key.(type) {
	case AccessKey:
		if app {
			return q.AdmitAccessRefreshApp(ctx, sqlcdb.AdmitAccessRefreshAppParams{AppID: k.AppID, InstallationID: k.InstallationID, RepositoryID: k.RepositoryID, Holder: holder, Since: since})
		}
		return q.AdmitAccessRefresh(ctx, sqlcdb.AdmitAccessRefreshParams{AppID: k.AppID, InstallationID: k.InstallationID, RepositoryID: k.RepositoryID, Holder: holder, Since: since})
	case SubjectKey:
		return q.AdmitSubjectRefresh(ctx, sqlcdb.AdmitSubjectRefreshParams{RepositoryID: k.RepositoryID, Kind: k.Kind, SubjectKey: k.Key, Holder: holder, Since: since})
	case ReviewRefreshKey:
		return q.AdmitReviewRefresh(ctx, sqlcdb.AdmitReviewRefreshParams{AppID: k.AppID, InstallationID: k.InstallationID, RepositoryID: k.Subject.RepositoryID, SubjectKind: k.Subject.Kind, SubjectKey: k.Subject.Key, Holder: holder, Since: since})
	case CommentRefreshKey:
		return q.AdmitCommentRefresh(ctx, sqlcdb.AdmitCommentRefreshParams{AppID: k.AppID, InstallationID: k.InstallationID, RepositoryID: k.Subject.RepositoryID, SubjectKind: k.Subject.Kind, SubjectKey: k.Subject.Key, Event: string(k.Event), Holder: holder, Since: since})
	case CommitRefreshKey:
		return q.AdmitCommitRefresh(ctx, sqlcdb.AdmitCommitRefreshParams{AppID: k.AppID, InstallationID: k.InstallationID, RepositoryID: k.Subject.RepositoryID, SubjectKind: k.Subject.Kind, SubjectKey: k.Subject.Key, Event: string(k.Event), Holder: holder, Since: since})
	}
	panic("unknown refresh key")
}
