package state

import (
	"context"
	"database/sql"
	"errors"
	"strconv"
	"time"

	"github.com/agentydragon/ducktape/agentplane/github_observer/storagepb"

	"github.com/agentydragon/ducktape/agentplane/github_observer/internal/sources/github/observation"
	"github.com/agentydragon/ducktape/agentplane/github_observer/internal/sources/github/storagecodec"
	"github.com/agentydragon/ducktape/agentplane/github_observer/internal/sqlcdb"
	"github.com/agentydragon/ducktape/agentplane/github_observer/internal/transaction"
	"github.com/agentydragon/ducktape/agentplane/protosettings/backoff"
	githubmodel "github.com/agentydragon/ducktape/agentplane/subscriptions/github/model" // Distinguishes GitHub-owned types from common subscription model types.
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
func (lease RefreshLease) observePullRequest(ctx context.Context, tx transaction.Tx, rechecks backoff.Backoff, subject SubjectKey, access AccessKey, snapshot observation.PullRequest, at time.Time, changed *bool, tally *repairTally) error {
	if subject.Kind != "pull_request" {
		return errors.New("a pull request observation requires a pull request subject")
	}
	number, err := strconv.ParseInt(subject.Key, 10, 64)
	if err != nil {
		return err
	}
	if err := snapshot.Validate(); err != nil {
		return err
	}
	var mergeCommitSHA *string
	if proof := snapshot.MergeCommit; proof != nil {
		mergeCommitSHA = &proof.SHA
	}
	previousHead, err := tx.Queries.PreviousHead(ctx, int64(subject.RepositoryID), int64(number))
	headChanged := err == nil && previousHead != snapshot.HeadSHA
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	lifecycleRow, err := tx.Queries.PreviousPR(ctx, sqlcdb.PreviousPRParams{
		AppID:             int64(access.AppID),
		InstallationID:    int64(access.InstallationID),
		RepositoryID:      int64(subject.RepositoryID),
		PullRequestNumber: int64(number),
	})
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	previousLifecycleFound := err == nil
	var lifecycleAction *string
	if previousLifecycleFound {
		previousState := observation.PullRequestState(stringValue(lifecycleRow.PrState))
		action := ""
		switch {
		case previousState == observation.PullRequestOpen && snapshot.State != observation.PullRequestOpen:
			action = "closed"
		case previousState != observation.PullRequestOpen && snapshot.State == observation.PullRequestOpen:
			action = "reopened"
		case stringValue(lifecycleRow.HeadSha) != snapshot.HeadSHA:
			action = "synchronize"
		case stringValue(lifecycleRow.BaseRef) != snapshot.BaseRef:
			action = "edited"
		}
		if action != "" {
			lifecycleAction = &action
		}
	}
	previous := observation.MergeabilityUnknown
	// attempt walks the delays for one observed result; headRechecks counts every recheck of the head. Neither
	// restarts when only base_sha moves.
	settledMergeabilityRow, err := tx.Queries.SettledMergeability(ctx, sqlcdb.SettledMergeabilityParams{
		RepositoryID: int64(subject.RepositoryID),
		Number:       int64(number),
		BaseRef:      snapshot.BaseRef,
		HeadSha:      snapshot.HeadSHA,
		State:        string(snapshot.State),
		Mergeability: string(snapshot.Mergeability),
	})
	if err == nil {
		previous = observation.MergeableState(settledMergeabilityRow.LastSettledMergeability)
	}
	attempt := int(settledMergeabilityRow.Attempt)
	headRechecks := int(settledMergeabilityRow.HeadRechecks)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	pending := snapshot.State == observation.PullRequestOpen && snapshot.Mergeability == observation.MergeabilityUnknown
	var recheckAt *time.Time
	unknownRetryPending := pending && attempt < unknownRechecks
	conflictRetryPending := snapshot.State == observation.PullRequestOpen &&
		snapshot.Mergeability == observation.Conflicting && attempt < conflictRechecks
	if _, allowed := rechecks.Attempt(headRechecks); (unknownRetryPending || conflictRetryPending) && allowed {
		delay, _ := rechecks.Attempt(attempt)
		next := at.Add(delay)
		recheckAt = &next
		attempt++
		headRechecks++
	} else if snapshot.State != observation.PullRequestOpen || snapshot.Mergeability == observation.Mergeable {
		attempt = 0
	}
	settled := previous
	if snapshot.State == observation.PullRequestOpen && snapshot.Mergeability != observation.MergeabilityUnknown {
		settled = snapshot.Mergeability
		// Unlike last_settled_mergeability and the retry budget, evidence belongs to this exact pair.
		row := settledMergeabilityRow
		switch {
		case row.State != string(observation.PullRequestOpen) || row.BaseRef != snapshot.BaseRef ||
			row.BaseSha != snapshot.BaseSHA || row.HeadSha != snapshot.HeadSHA:
			tally.mergeabilityLag = new(time.Duration)
		case row.MergeabilityPendingSince != nil:
			tally.mergeabilityLag = new(max(time.Duration(0), at.Sub(*row.MergeabilityPendingSince)))
		}
	}
	if err := tx.Queries.UpsertPR(ctx, sqlcdb.UpsertPRParams{
		RepositoryID:               int64(subject.RepositoryID),
		Number:                     int64(number),
		BaseRef:                    snapshot.BaseRef,
		HeadSha:                    snapshot.HeadSHA,
		BaseSha:                    snapshot.BaseSHA,
		State:                      string(snapshot.State),
		Mergeability:               string(snapshot.Mergeability),
		LastSettledMergeability:    string(settled),
		ObservedAt:                 at,
		MergeCommitSha:             mergeCommitSHA,
		MergeabilityRecheckAttempt: int32(attempt),
		MergeabilityHeadRechecks:   int32(headRechecks),
	}); err != nil {
		return err
	}
	if headChanged {
		if err := invalidateGitHubCommitForPullRequest(ctx, tx, subject.RepositoryID, subject.Key, nil); err != nil {
			return err
		}
	}
	lifecycle, err := observeGitHubPRLifecycle(ctx, tx, access.AppID, access.InstallationID,
		subject.RepositoryID, observation.PRLifecycle{
			PullRequestNumber: number, State: snapshot.State, HeadSHA: snapshot.HeadSHA,
			BaseRef: snapshot.BaseRef, Action: lifecycleAction,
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
	if pending || snapshot.State != observation.PullRequestOpen || previous == settled || (previous == observation.MergeabilityUnknown && settled == observation.Mergeable) {
		return nil
	}
	repository, err := tx.Queries.RepositoryName(ctx, int64(subject.RepositoryID))
	if err != nil {
		return err
	}
	value := &storagepb.Mergeability{
		Repository: &repository, PullRequestNumber: &number, BaseRef: &snapshot.BaseRef,
		HeadSha: &snapshot.HeadSHA, BaseSha: &snapshot.BaseSHA, PreviousMergeability: new(string(previous)),
		Mergeability: new(string(settled)), ObservedAt: storagecodec.Timestamp(at),
	}
	if proof := snapshot.MergeCommit; proof != nil {
		value.MergeCommit = &storagepb.MergeCommit{Sha: &proof.SHA, HeadSha: &proof.HeadSHA, BaseSha: &proof.BaseSHA}
	}
	wire, payload, err := storagecodec.EncodeObservation(&storagepb.Observation{Value: &storagepb.Observation_Mergeability{Mergeability: value}})
	if err != nil {
		return err
	}
	if err := tx.Queries.InsertMergeabilityEvent(ctx, sqlcdb.InsertMergeabilityEventParams{
		AppID:             int64(access.AppID),
		InstallationID:    int64(access.InstallationID),
		RepositoryID:      int64(subject.RepositoryID),
		PullRequestNumber: int64(number),
		Payload:           payload, PayloadProto: wire,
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
			result, err := tx.Queries.InvalidateSubject(ctx, int64(subject.RepositoryID), subject.Kind, subject.Key)
			if err != nil {
				return err
			}
			tx.AddPRRowsChanged(result)
			if ingest.HeadSHA != nil {
				currentHead, err := tx.Queries.ChangedHead(ctx, int64(subject.RepositoryID), subject.Key)

				if err != nil && !errors.Is(err, sql.ErrNoRows) {
					return err
				}
				if err == nil && currentHead != *ingest.HeadSHA {
					if err := invalidateGitHubCommitForPullRequest(ctx, tx, subject.RepositoryID, subject.Key, &ingest.AppID); err != nil {
						return err
					}
				}
			}
		case subject.Kind == "branch" && githubmodel.EventName(ingest.Event).IsRef():
			// Ref events also invalidate the branch's own current-head read. Preserve an existing error
			// backoff; periodic repair remains responsible for webhooks that never arrive.
			if err := tx.Queries.InvalidateRevision(ctx, int64(subject.RepositoryID), subject.Key); err != nil {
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
	result, err := tx.Queries.InvalidateBase(ctx, int64(subject.RepositoryID), subject.Key)
	if err != nil {
		return err
	}
	tx.AddPRRowsChanged(result)
	return nil
}
