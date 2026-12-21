package state

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strconv"
	"time"

	"github.com/agentydragon/ducktape/agentplane/github_observer/internal/sqlcdb"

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
	var mergeCommitSHA sql.NullString
	if proof := observation.MergeCommit; proof != nil {
		mergeCommitSHA = optionalString(&proof.SHA)
	}
	var previousHead sql.NullString
	previousHeadRow, err := tx.Queries.PreviousHead(ctx, sqlcdb.PreviousHeadParams{
		RepositoryID: int64(subject.RepositoryID),
		Number:       int64(number),
	})
	previousHead = sql.NullString{String: previousHeadRow, Valid: true}
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	var previousLifecycle struct {
		state   githubmodel.PullRequestState
		headSHA string
		baseRef string
	}
	previousLifecycleFound := false
	previousPRRow, err := tx.Queries.PreviousPR(ctx, sqlcdb.PreviousPRParams{
		AppID:             int64(access.AppID),
		InstallationID:    int64(access.InstallationID),
		RepositoryID:      int64(subject.RepositoryID),
		PullRequestNumber: int64(number),
	})
	previousLifecycle.state = githubmodel.PullRequestState(stringValue(previousPRRow.PrState))
	previousLifecycle.headSHA = stringValue(previousPRRow.HeadSha)
	previousLifecycle.baseRef = stringValue(previousPRRow.BaseRef)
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
	settledMergeabilityRow, err := tx.Queries.SettledMergeability(ctx, sqlcdb.SettledMergeabilityParams{
		RepositoryID: int64(subject.RepositoryID),
		Number:       int64(number),
		BaseRef:      observation.BaseRef,
		BaseRef_2:    observation.HeadSHA,
		BaseRef_3:    string(observation.State),
		BaseRef_4:    string(observation.Mergeability),
	})
	if err == nil {
		previous = githubmodel.MergeableState(settledMergeabilityRow.LastSettledMergeability)
	}
	attempt = int(settledMergeabilityRow.Column2)
	headRechecks = int(settledMergeabilityRow.Column3)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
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
	if err := tx.Queries.UpsertPR(ctx, sqlcdb.UpsertPRParams{
		RepositoryID:               int64(subject.RepositoryID),
		Number:                     int64(number),
		BaseRef:                    observation.BaseRef,
		HeadSha:                    observation.HeadSHA,
		BaseSha:                    observation.BaseSHA,
		State:                      string(observation.State),
		Mergeability:               string(observation.Mergeability),
		LastSettledMergeability:    string(settled),
		ObservedAt:                 at,
		MergeCommitSha:             mergeCommitSHA,
		MergeabilityRecheckAttempt: int32(attempt),
		MergeabilityHeadRechecks:   int32(headRechecks),
	}); err != nil {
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
		err := tx.Queries.ScheduleSubject(ctx, sqlcdb.ScheduleSubjectParams{
			RepositoryID: int64(subject.RepositoryID),
			Kind:         subject.Kind,
			SubjectKey:   subject.Key,
			NextAttempt:  sql.NullTime{Time: *recheckAt, Valid: true},
		})
		if err != nil {
			return err
		}
	}
	if pending || observation.State != githubmodel.PullRequestOpen || previous == settled || (previous == githubmodel.MergeabilityUnknown && settled == githubmodel.Mergeable) {
		return nil
	}
	var repository string
	repositoryFullNameRow, err := tx.Queries.RepositoryFullName(ctx, int64(subject.RepositoryID))
	repository = repositoryFullNameRow
	if err != nil {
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
	if err := tx.Queries.InsertMergeabilityEvent(ctx, sqlcdb.InsertMergeabilityEventParams{
		AppID:             int64(access.AppID),
		InstallationID:    int64(access.InstallationID),
		RepositoryID:      int64(subject.RepositoryID),
		PullRequestNumber: int64(number),
		Column5:           payload,
	}); err != nil {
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
			result, err := tx.Queries.InvalidateSubject(ctx, sqlcdb.InvalidateSubjectParams{
				RepositoryID: int64(subject.RepositoryID),
				Kind:         subject.Kind,
				SubjectKey:   subject.Key,
			})
			if err != nil {
				return err
			}
			if err := addPRInvalidationRows(tx, result); err != nil {
				return err
			}
			if ingest.HeadSHA != nil {
				var currentHead sql.NullString
				changedHeadRow, err := tx.Queries.ChangedHead(ctx, sqlcdb.ChangedHeadParams{
					RepositoryID: int64(subject.RepositoryID),
					Column2:      subject.Key,
				})
				currentHead = sql.NullString{String: changedHeadRow, Valid: true}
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
			if err := tx.Queries.InvalidateRevision(ctx, sqlcdb.InvalidateRevisionParams{
				RepositoryID: int64(subject.RepositoryID),
				SubjectKey:   subject.Key,
			}); err != nil {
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
	result, err := tx.Queries.InvalidateBase(ctx, sqlcdb.InvalidateBaseParams{
		RepositoryID: int64(subject.RepositoryID),
		BaseRef:      subject.Key,
	})
	if err != nil {
		return err
	}
	return addPRInvalidationRows(tx, result)
}

func addPRInvalidationRows(tx transaction.Tx, rows int64) error {
	tx.AddPRRowsChanged(rows)
	return nil
}
