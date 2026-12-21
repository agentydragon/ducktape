package state

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/agentydragon/ducktape/agentplane/github_observer/internal/sqlcdb"

	"github.com/agentydragon/ducktape/agentplane/github_observer/internal/sources/github/publication"

	"github.com/agentydragon/ducktape/agentplane/github_observer/internal/transaction"
	githubmodel "github.com/agentydragon/ducktape/agentplane/notifications/github/model" // Distinguishes GitHub-owned types from common notification model types.
)

// Only the access refresh itself runs without a preexisting grant.
func checkRefreshAccess(ctx context.Context, tx transaction.Tx, fence *AccessFence) error {
	if fence == nil {
		return nil
	}
	valid, err := fence.ValidTx(ctx, tx)
	if err != nil {
		return err
	}
	if !valid {
		return &RefreshDeferredError{Until: now()}
	}
	return nil
}

// completeRefresh validates the lease and grant in the same transaction as its writes.
func (g *State) completeRefresh(ctx context.Context, lease RefreshLease, fence *AccessFence, write func(transaction.Tx) error) error {
	return g.runner.RunNamed(ctx, transaction.OperationRefreshComplete, func(tx transaction.Tx) error {
		if err := Lock(ctx, tx); err != nil {
			return err
		}
		if _, err := leased(ctx, tx, lease); err != nil {
			return err
		}
		if err := checkRefreshAccess(ctx, tx, fence); err != nil {
			return err
		}
		if err := write(tx); err != nil {
			return err
		}
		if err := fenceRefreshLease(ctx, tx, lease); err != nil {
			return err
		}
		if err := checkRefreshAccess(ctx, tx, fence); err != nil {
			return err
		}
		return releaseRefresh(ctx, tx, lease)
	})
}

// CompleteCheckRuns commits a successful check-run read, including an empty result.
func (g *State) CompleteCheckRuns(ctx context.Context, lease RefreshLease, fence AccessFence, runs []githubmodel.CheckRun) error {
	return completeCommit(ctx, g, lease, fence, githubmodel.EventCheckRun, runs,
		func(run githubmodel.CheckRun) (publication.Revision, int64) {
			return publication.Revision{RepositoryID: run.RepositoryID, SHA: run.HeadSHA}, run.ID
		}, func(run githubmodel.CheckRun) *time.Time {
			if run.CompletedAt != nil {
				return run.CompletedAt
			}
			return run.StartedAt
		}, observeGitHubCheckRun)
}

// CompleteCommitStatuses commits a successful commit-status read, including an empty result.
func (g *State) CompleteCommitStatuses(ctx context.Context, lease RefreshLease, fence AccessFence, statuses []githubmodel.CommitStatus) error {
	return completeCommit(ctx, g, lease, fence, githubmodel.EventStatus, statuses,
		func(status githubmodel.CommitStatus) (publication.Revision, int64) {
			return publication.Revision{RepositoryID: status.RepositoryID, SHA: status.SHA}, 0
		}, func(status githubmodel.CommitStatus) *time.Time { return status.UpdatedAt }, observeGitHubCommitStatus)
}

func completeCommit[T any](ctx context.Context, g *State, lease RefreshLease, fence AccessFence, event githubmodel.EventName,
	observations []T, revision func(T) (publication.Revision, int64), changedAt func(T) *time.Time,
	record func(context.Context, transaction.Tx, int64, int64, T, time.Time, int64) (bool, error),
) error {
	var tally repairTally
	err := g.completeRefresh(ctx, lease, &fence, func(tx transaction.Tx) error {
		commit, ok := lease.Key.(CommitRefreshKey)
		if !ok || commit.Event != event {
			return errors.New("commit refresh lease does not match its observation resource")
		}
		if !fence.matches(commit.AppID, commit.InstallationID, commit.Subject) {
			return errors.New("a commit observation refresh requires its pull request repository access fence")
		}
		// leased already checked the parent generation and SHA under the GitHub lock.
		at := now()
		if err := settleRefresh(ctx, tx, lease.Key, at); err != nil || len(observations) == 0 {
			return err
		}
		var err error
		if tally, err = newRepairTally(ctx, tx, string(event), lease, commit.AppID, commit.InstallationID, commit.Subject); err != nil {
			return err
		}
		var changed bool
		var ids []int64
		for _, observation := range observations {
			head, checkID := revision(observation)
			if head.RepositoryID != commit.Subject.RepositoryID || head.SHA != lease.HeadSHA {
				return &RefreshDeferredError{Until: now()}
			}
			appended, err := record(ctx, tx, commit.AppID, commit.InstallationID, observation, at, 0)
			if err != nil {
				return err
			}
			tally.observe(appended, changedAt(observation), at)
			if lease.pendingThrough > 0 && checkID != 0 {
				ids = append(ids, checkID)
			}
			changed = changed || appended
		}
		// Advance even unchanged checks, but only the exact attempts returned by this poll.
		if len(ids) != 0 {
			if err := tx.Queries.CompleteCommitStatuses(ctx, sqlcdb.CompleteCommitStatusesParams{
				PollThroughPosition: int64(lease.pendingThrough),
				Column2:             ids,
				AppID:               int64(commit.AppID),
				InstallationID:      int64(commit.InstallationID),
				RepositoryID:        int64(commit.Subject.RepositoryID),
				HeadSha:             lease.HeadSHA,
			}); err != nil {
				return err
			}
		}
		if changed {
			return g.publication.Publish(ctx, tx, commit.AppID, publication.Changes{
				CIEvent: event, Revisions: []publication.Revision{{RepositoryID: commit.Subject.RepositoryID, SHA: lease.HeadSHA}},
			})
		}
		return nil
	})
	if err == nil {
		tally.record(ctx)
	}
	return err
}

func (f AccessFence) matches(appID, installationID int64, subject SubjectKey) bool {
	return f.Key == (AccessKey{AppID: appID, InstallationID: installationID, RepositoryID: subject.RepositoryID})
}

// settleRefresh records a successful refresh of the row at `at`, clearing its failure and retry.
func settleRefresh(ctx context.Context, tx transaction.Tx, key RefreshKey, at time.Time) error {
	q := tx.Queries
	switch k := key.(type) {
	case SubjectKey:
		return q.SettleSubjectRefresh(ctx, sqlcdb.SettleSubjectRefreshParams{RepositoryID: k.RepositoryID, Kind: k.Kind, SubjectKey: k.Key, At: at})
	case ReviewRefreshKey:
		return q.SettleReviewRefresh(ctx, sqlcdb.SettleReviewRefreshParams{AppID: k.AppID, InstallationID: k.InstallationID, RepositoryID: k.Subject.RepositoryID, SubjectKind: k.Subject.Kind, SubjectKey: k.Subject.Key, At: at})
	case CommentRefreshKey:
		return q.SettleCommentRefresh(ctx, sqlcdb.SettleCommentRefreshParams{AppID: k.AppID, InstallationID: k.InstallationID, RepositoryID: k.Subject.RepositoryID, SubjectKind: k.Subject.Kind, SubjectKey: k.Subject.Key, Event: string(k.Event), At: at})
	case CommitRefreshKey:
		return q.SettleCommitRefresh(ctx, sqlcdb.SettleCommitRefreshParams{AppID: k.AppID, InstallationID: k.InstallationID, RepositoryID: k.Subject.RepositoryID, SubjectKind: k.Subject.Kind, SubjectKey: k.Subject.Key, Event: string(k.Event), At: at})
	}
	panic("unknown refresh key")
}

// CompleteReviews commits the current submitted and dismissed reviews under their independent refresh lease.
func (g *State) CompleteReviews(ctx context.Context, lease RefreshLease, fence AccessFence, reviews []githubmodel.ReviewObservation) error {
	var tally repairTally
	err := g.completeRefresh(ctx, lease, &fence, func(tx transaction.Tx) error {
		review, ok := lease.Key.(ReviewRefreshKey)
		if !ok {
			return errors.New("reviews require a review refresh lease")
		}
		if !fence.matches(review.AppID, review.InstallationID, review.Subject) {
			return errors.New("a review refresh requires its pull request repository access fence")
		}
		at := now()
		var err error
		if tally, err = newRepairTally(ctx, tx, string(githubmodel.EventPullRequestReview), lease,
			review.AppID, review.InstallationID, review.Subject); err != nil {
			return err
		}
		changed := false
		for _, observation := range reviews {
			result, err := observeGitHubPRReview(ctx, tx, review.AppID, review.InstallationID,
				review.Subject.RepositoryID, PRNumber(review.Subject), observation, at, 0)
			if err != nil {
				return err
			}
			tally.observe(result.changed, observation.SubmittedAt, at)
			changed = changed || result.changed
		}
		if lease.pendingThrough > 0 && len(reviews) > 0 {
			ids := make([]int64, len(reviews))
			for i, r := range reviews {
				ids[i] = r.ID
			}
			if err := lease.markPRPoll(ctx, tx, review.AppID, review.InstallationID, review.Subject, githubmodel.EventPullRequestReview, ids); err != nil {
				return err
			}
		}
		if changed {
			if err := invalidateOtherGitHubReviewRefreshes(ctx, tx, review.AppID, review.InstallationID,
				review.Subject.RepositoryID, PRNumber(review.Subject)); err != nil {
				return err
			}
		}
		if err := settleRefresh(ctx, tx, lease.Key, at); err != nil {
			return err
		}
		if changed {
			return g.publication.Publish(ctx, tx, review.AppID, publication.ForSubject(publication.Subject(review.Subject)))
		}
		return nil
	})
	if err == nil {
		tally.record(ctx)
	}
	return err
}

func (lease RefreshLease) markPRPoll(ctx context.Context, tx transaction.Tx, app, installation int64, subject SubjectKey, event githubmodel.EventName, ids []int64) error {
	err := tx.Queries.MarkPRPoll(ctx, sqlcdb.MarkPRPollParams{
		PollThroughPosition: int64(lease.pendingThrough),
		AppID:               int64(app),
		InstallationID:      int64(installation),
		RepositoryID:        int64(subject.RepositoryID),
		PullRequestNumber:   int64(PRNumber(subject)),
		Event:               string(event),
		Column7:             ids,
	})
	return err
}

// SubjectObservation holds the state returned by a successful subject refresh.
type SubjectObservation struct {
	PullRequest *githubmodel.PullRequestObservation
	Branch      *BranchObservation
}

// A fixed commit is its own revision. Deleted branches and issues have none.
func (o SubjectObservation) revision(subject SubjectKey) string {
	switch {
	case o.PullRequest != nil:
		return o.PullRequest.HeadSHA
	case o.Branch != nil && o.Branch.Found:
		return o.Branch.SHA
	case subject.Kind == "commit":
		return subject.Key
	default:
		return ""
	}
}

// CompleteSubject commits a subject read and its PR observation together under the subject lease.
func (g *State) CompleteSubject(ctx context.Context, lease RefreshLease, fence AccessFence, observation SubjectObservation) error {
	var branchChange *branchChange
	var tally *repairTally
	err := g.completeRefresh(ctx, lease, &fence, func(tx transaction.Tx) error {
		branchChange = nil
		tally = nil
		subject, ok := lease.Key.(SubjectKey)
		if !ok {
			return errors.New("subject observations require a subject refresh lease")
		}
		if fence.Key.RepositoryID != subject.RepositoryID {
			return errors.New("subject refresh requires access to its repository")
		}
		var changed bool
		if sha := observation.revision(subject); sha != "" {
			var err error
			changed, err = AddRevisionTx(ctx, tx, subject, sha)
			if err != nil {
				return err
			}
		}
		at := now()
		if observation.Branch != nil {
			if subject.Kind != "branch" {
				return errors.New("a branch observation requires a branch subject")
			}
			var err error
			branchChange, err = observeBranch(ctx, tx, subject, fence.Key, *observation.Branch, at)
			if err != nil {
				return err
			}
		}
		if err := settleRefresh(ctx, tx, lease.Key, at); err != nil {
			return err
		}
		if observation.PullRequest != nil {
			tally = &repairTally{
				resource: string(githubmodel.EventPullRequest), prState: pullRequestStateLabel(observation.PullRequest.State),
				first: lease.firstRefresh, queued: lease.receiptsQueued,
			}
			if err := lease.observePullRequest(ctx, tx, g.mergeability, subject, fence.Key, *observation.PullRequest, at, &changed, tally); err != nil {
				return err
			}
		}
		if !changed && branchChange == nil {
			return nil
		}
		changes := publication.ForSubject(publication.Subject(subject))
		if branchChange != nil {
			if err := invalidateBasePullRequests(ctx, tx, subject); err != nil {
				return err
			}
			changes.Bases = changes.Subjects
		}
		return g.publication.Publish(ctx, tx, fence.Key.AppID, changes)
	})
	if err == nil && tally != nil {
		tally.record(ctx)
	}
	if err == nil && branchChange != nil {
		countBranchObservation(ctx, branchChange.webhookSeen)
		slog.InfoContext(ctx, "GitHub branch head observed", "repository", branchChange.repository,
			"branch", branchChange.branch, "previous_head", branchLogValue(branchChange.previous),
			"head", branchLogValue(branchChange.head), "webhook_seen", branchLogValue(branchChange.webhookSeen))
	}
	return err
}

// CompleteAccess validates repository access. A nil name retains the already stored name.
func (g *State) CompleteAccess(ctx context.Context, lease RefreshLease, repositoryName *string) error {
	return g.completeRefresh(ctx, lease, nil, func(tx transaction.Tx) error {
		if _, ok := lease.Key.(AccessKey); !ok {
			return errors.New("access observations require an access refresh lease")
		}
		key := lease.Key.(AccessKey)
		at := now()
		if lease.InstallationGeneration == nil {
			return errors.New("an access lease holds the installation generation it was claimed under")
		}
		if repositoryName != nil {
			result, err := tx.Queries.CompleteAccess(ctx, sqlcdb.CompleteAccessParams{
				RepositoryID: lease.Key.(AccessKey).RepositoryID,
				FullName:     *repositoryName,
			})
			if err != nil {
				return err
			}
			if updated := result; updated != 1 {
				return fmt.Errorf("github_repository %v: %d rows renamed", key.RepositoryID, updated)
			}
		}
		return tx.Queries.ValidateGrant(ctx, sqlcdb.ValidateGrantParams{AppID: key.AppID, InstallationID: key.InstallationID, RepositoryID: key.RepositoryID, Observed: optionalTime(&at), Expires: at.Add(g.freshness), ValidatedInstallationGeneration: sql.NullInt64{Int64: *lease.InstallationGeneration, Valid: true}})
	})
}
