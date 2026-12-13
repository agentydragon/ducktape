package state

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"slices"
	"time"

	"github.com/agentydragon/ducktape/agentplane/notification_service/internal/sources/github/publication"

	githubmodel "github.com/agentydragon/ducktape/agentplane/notification_service/internal/sources/github/model" // Distinguishes GitHub-owned types from common notification model types.
	"github.com/agentydragon/ducktape/agentplane/notification_service/internal/transaction"
)

// completeRefresh validates the lease and access fences in the same transaction as its writes.
func (g *State) completeRefresh(ctx context.Context, lease RefreshLease, fences []AccessFence, write func(transaction.Tx) error) error {
	return g.runner.RunNamed(ctx, transaction.OperationRefreshComplete, func(tx transaction.Tx) error {
		if err := Lock(ctx, tx); err != nil {
			return err
		}
		if _, err := leased(ctx, tx, lease); err != nil {
			return err
		}
		valid, err := FencesValidTx(ctx, tx, fences)
		if err != nil {
			return err
		}
		if !valid {
			return &RefreshDeferredError{Until: now()}
		}
		if err := write(tx); err != nil {
			return err
		}
		if err := fenceRefreshLease(ctx, tx, lease); err != nil {
			return err
		}
		valid, err = FencesValidTx(ctx, tx, fences)
		if err != nil {
			return err
		}
		if !valid {
			return &RefreshDeferredError{Until: now()}
		}
		return releaseRefresh(ctx, tx, lease)
	})
}

// CompleteCheckRuns commits a successful check-run read, including an empty result.
func (g *State) CompleteCheckRuns(ctx context.Context, lease RefreshLease, fences []AccessFence, runs []githubmodel.CheckRun) error {
	return completeCommit(ctx, g, lease, fences, githubmodel.EventCheckRun, runs,
		func(run githubmodel.CheckRun) (publication.Revision, int64) {
			return publication.Revision{RepositoryID: run.RepositoryID, SHA: run.HeadSHA}, run.ID
		}, observeGitHubCheckRun)
}

// CompleteCommitStatuses commits a successful commit-status read, including an empty result.
func (g *State) CompleteCommitStatuses(ctx context.Context, lease RefreshLease, fences []AccessFence, statuses []githubmodel.CommitStatus) error {
	return completeCommit(ctx, g, lease, fences, githubmodel.EventStatus, statuses,
		func(status githubmodel.CommitStatus) (publication.Revision, int64) {
			return publication.Revision{RepositoryID: status.RepositoryID, SHA: status.SHA}, 0
		}, observeGitHubCommitStatus)
}

func completeCommit[T any](ctx context.Context, g *State, lease RefreshLease, fences []AccessFence, event githubmodel.EventName,
	observations []T, revision func(T) (publication.Revision, int64),
	record func(context.Context, transaction.Tx, int64, int64, T, time.Time, int64) (bool, error),
) error {
	return g.completeRefresh(ctx, lease, fences, func(tx transaction.Tx) error {
		commit, ok := lease.Key.(CommitRefreshKey)
		if !ok || commit.Event != event {
			return errors.New("commit refresh lease does not match its observation resource")
		}
		if !hasBaseFence(fences, commit.AppID, commit.InstallationID, commit.Subject) {
			return errors.New("a commit observation refresh requires its pull request repository access fence")
		}
		// leased already checked the parent generation and SHA under the GitHub lock.
		at := now()
		if err := settleRefresh(ctx, tx, lease.Key, at); err != nil || len(observations) == 0 {
			return err
		}
		targets, err := commitTargets(ctx, tx, commit.Subject)
		if err != nil {
			return err
		}
		current := make(map[publication.Revision]struct{}, len(targets))
		for _, target := range targets {
			current[publication.Revision{RepositoryID: target.Repository.ID, SHA: target.SHA}] = struct{}{}
		}
		var changes publication.Changes
		var repositories, installations, ids []int64
		for _, observation := range observations {
			head, checkID := revision(observation)
			if head.SHA != lease.HeadSHA {
				return &RefreshDeferredError{Until: now()}
			}
			installationID, ok := commit.InstallationFor(head.RepositoryID, fences)
			if !ok {
				return errors.New("commit observation repository has no matching access fence")
			}
			if _, ok := current[head]; !ok {
				return &RefreshDeferredError{Until: now()}
			}
			changed, err := record(ctx, tx, commit.AppID, installationID, observation, at, 0)
			if err != nil {
				return err
			}
			if lease.pendingThrough > 0 && checkID != 0 {
				repositories = append(repositories, head.RepositoryID)
				installations = append(installations, installationID)
				ids = append(ids, checkID)
			}
			if changed && !slices.Contains(changes.Revisions, head) {
				changes.Revisions = append(changes.Revisions, head)
			}
		}
		// Advance even unchanged checks, but only the exact attempts returned
		// by this poll. One update covers the base and any installed fork.
		if len(ids) != 0 {
			if _, err := tx.ExecContext(ctx, `UPDATE github_commit_current c SET poll_through_position = $1
				FROM unnest($2::bigint[], $3::bigint[], $4::bigint[]) AS seen(repo, installation, id)
				WHERE c.app_id = $5 AND c.installation_id = seen.installation AND c.repository_id = seen.repo
					AND c.head_sha = $6 AND c.event = 'check_run' AND c.entity_key = seen.id::text
					AND c.poll_through_position < $1`, lease.pendingThrough, repositories, installations, ids, commit.AppID, lease.HeadSHA); err != nil {
				return err
			}
		}
		if len(changes.Revisions) != 0 {
			return g.publication.Publish(ctx, tx, commit.AppID, changes)
		}
		return nil
	})
}

// hasBaseFence reports whether fences hold the installation's grant on the pull request's own repository, which
// every refresh of the pull request's CI and review facts reads through.
func hasBaseFence(fences []AccessFence, appID, installationID int64, subject SubjectKey) bool {
	key := AccessKey{AppID: appID, InstallationID: installationID, RepositoryID: subject.RepositoryID}
	return slices.ContainsFunc(fences, func(fence AccessFence) bool { return fence.Key == key })
}

// settleRefresh records a successful refresh of the row at `at`, clearing its failure and retry.
func settleRefresh(ctx context.Context, tx transaction.Tx, key RefreshKey, at time.Time) error {
	table, where, args := refreshWhere(key)
	_, err := tx.ExecContext(ctx, fmt.Sprintf(`UPDATE %s SET last_success_at = $%d, error_kind = NULL, error = NULL,
		error_since = NULL, error_observed_at = NULL, next_attempt = NULL WHERE %s`, table, len(args)+1, where), append(args, at)...)
	return err
}

// CompleteReviews commits the current submitted and dismissed reviews under their independent refresh lease.
func (g *State) CompleteReviews(ctx context.Context, lease RefreshLease, fences []AccessFence, reviews []githubmodel.ReviewObservation) error {
	return g.completeRefresh(ctx, lease, fences, func(tx transaction.Tx) error {
		review, ok := lease.Key.(ReviewRefreshKey)
		if !ok {
			return errors.New("reviews require a review refresh lease")
		}
		if !hasBaseFence(fences, review.AppID, review.InstallationID, review.Subject) {
			return errors.New("a review refresh requires its pull request repository access fence")
		}
		parentGeneration, exists, err := githubReviewParent(ctx, tx, review)
		if err != nil {
			return err
		}
		if !exists || lease.SubjectGeneration == nil || parentGeneration != *lease.SubjectGeneration {
			return &RefreshDeferredError{Until: now()}
		}
		at := now()
		changed := false
		for _, observation := range reviews {
			result, err := observeGitHubPRReview(ctx, tx, review.AppID, review.InstallationID,
				review.Subject.RepositoryID, PRNumber(review.Subject), observation, at, 0)
			if err != nil {
				return err
			}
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
}

func (lease RefreshLease) markPRPoll(ctx context.Context, tx transaction.Tx, app, installation int64, subject SubjectKey, event githubmodel.EventName, ids []int64) error {
	_, err := tx.ExecContext(ctx, `UPDATE github_pr_state_current SET poll_through_position = $1
		WHERE app_id = $2 AND installation_id = $3 AND repository_id = $4 AND pull_request_number = $5
			AND event = $6 AND entity_id = ANY($7::bigint[]) AND poll_through_position < $1`,
		lease.pendingThrough, app, installation, subject.RepositoryID, PRNumber(subject), string(event), ids)
	return err
}

// SubjectObservation is the revision association learned by one subject refresh.
// PullRequest is present only when the subject is a pull request.
type SubjectObservation struct {
	Revisions   []githubmodel.HeadRevision
	PullRequest *githubmodel.PullRequestObservation
	Branch      *BranchObservation
}

// CompleteSubject commits a subject read and its PR observation together under the subject lease.
func (g *State) CompleteSubject(ctx context.Context, lease RefreshLease, fences []AccessFence, observation SubjectObservation) error {
	var branchChange *branchChange
	err := g.completeRefresh(ctx, lease, fences, func(tx transaction.Tx) error {
		branchChange = nil
		subject, ok := lease.Key.(SubjectKey)
		if !ok {
			return errors.New("subject observations require a subject refresh lease")
		}
		changed, err := AddRevisionsTx(ctx, tx, subject, observation.Revisions)
		if err != nil {
			return err
		}
		at := now()
		if observation.Branch != nil {
			if subject.Kind != "branch" || len(fences) != 1 || fences[0].Key.RepositoryID != subject.RepositoryID {
				return errors.New("a branch observation requires its branch and repository access fence")
			}
			var err error
			branchChange, err = observeBranch(ctx, tx, subject, fences[0].Key, *observation.Branch, at)
			if err != nil {
				return err
			}
		}
		if err := settleRefresh(ctx, tx, lease.Key, at); err != nil {
			return err
		}
		if observation.PullRequest != nil {
			if err := lease.observePullRequest(ctx, tx, subject, fences, *observation.PullRequest, at, &changed); err != nil {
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
		for _, fence := range fences {
			if fence.Key.RepositoryID == subject.RepositoryID {
				return g.publication.Publish(ctx, tx, fence.Key.AppID, changes)
			}
		}
		return nil
	})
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
		table, where, args := refreshWhere(lease.Key)
		at := now()
		successPlaceholder := len(args) + 1
		settledArgs := append(append([]any(nil), args...), at)
		settled := fmt.Sprintf(`last_success_at = $%d, error_kind = NULL, error = NULL, error_since = NULL,
   error_observed_at = NULL, next_attempt = NULL`, successPlaceholder)
		if lease.InstallationGeneration == nil {
			return errors.New("an access lease holds the installation generation it was claimed under")
		}
		if repositoryName != nil {
			result, err := tx.ExecContext(ctx, `UPDATE github_repository SET full_name = $2 WHERE repository_id = $1`,
				args[2], *repositoryName)
			if err != nil {
				return err
			}
			if updated, err := result.RowsAffected(); err != nil || updated != 1 {
				return fmt.Errorf("github_repository %v: %d rows renamed: %w", args[2], updated, err)
			}
		}
		checkedPlaceholder := successPlaceholder + 1
		validUntilPlaceholder := checkedPlaceholder + 1
		installationGenerationPlaceholder := validUntilPlaceholder + 1
		query := fmt.Sprintf("UPDATE %s SET %s, checked_at = $%d, valid_until = $%d, "+
			"validated_installation_generation = $%d WHERE %s", table, settled, checkedPlaceholder,
			validUntilPlaceholder, installationGenerationPlaceholder, where)
		settledArgs = append(settledArgs, at, at.Add(g.freshness), *lease.InstallationGeneration)
		_, err := tx.ExecContext(ctx, query, settledArgs...)
		return err
	})
}
