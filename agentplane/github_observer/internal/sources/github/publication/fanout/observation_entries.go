package fanout

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/agentydragon/ducktape/agentplane/github_observer/internal/sqlcdb"

	"github.com/agentydragon/ducktape/agentplane/github_observer/internal/sourceadapter"
	githubfilters "github.com/agentydragon/ducktape/agentplane/github_observer/internal/sources/github/filters"
	githubstate "github.com/agentydragon/ducktape/agentplane/github_observer/internal/sources/github/state" // Distinguishes GitHub persistence from local state values.
	"github.com/agentydragon/ducktape/agentplane/github_observer/internal/transaction"
	githubmodel "github.com/agentydragon/ducktape/agentplane/notifications/github/model" // Distinguishes GitHub-owned types from common notification model types.
	"github.com/google/uuid"
)

// readPending reads the stored filters and all source boundaries once under
// the subscription lock. Each source has its own page and checkpoint.
func (r *Recording) readPending(ctx context.Context, tx transaction.Tx) (page, error) {
	if r.Subject.Kind != "branch" && r.Subject.Kind != "pull_request" {
		return page{}, nil
	}
	var creation []byte
	var provider string
	var mergeAfter, commitAfter, prAfter int64
	var initialized bool
	var commentsSince time.Time
	readPendingRow, err := tx.Queries.ReadPending(ctx, r.SubscriptionID)
	creation = readPendingRow.CreationProto
	provider = readPendingRow.SourceProvider
	mergeAfter = readPendingRow.GithubMergeabilityAfterSequence
	initialized = readPendingRow.GithubMergeabilityInitialized
	commitAfter = readPendingRow.GithubCommitAfterSequence
	prAfter = readPendingRow.GithubPrStateAfterSequence
	commentsSince = readPendingRow.GithubCommentsSince
	if err != nil {
		return page{}, err
	}
	body, err := sourceadapter.DecodeStoredSubscriptionCreation(r.SubscriptionID, creation, provider)
	if err != nil {
		return page{}, err
	}
	source, ok := body.Source.(sourceadapter.GitHubSource)
	if !ok {
		return page{}, fmt.Errorf("subscription %s is not a GitHub subscription", r.SubscriptionID)
	}
	if r.Subject.Kind == "branch" {
		if !source.BranchHeadObservationsSelected() {
			return page{}, nil
		}
		return r.readBranchHead(ctx, tx)
	}

	pending, err := r.readMergeability(ctx, tx, source.Source, mergeAfter, initialized)
	if err != nil {
		return page{}, err
	}
	commits, err := r.readCommitObservations(ctx, tx, source.Source, commitAfter)
	if err != nil {
		return page{}, err
	}
	pending.add(commits)
	pr, err := r.readPRState(ctx, tx, source.Source, prAfter)
	if err != nil {
		return page{}, err
	}
	pending.add(pr)
	if selected := source.CommentEvents(); len(selected) != 0 {
		names := make([]string, len(selected))
		for i, event := range selected {
			names[i] = string(event)
		}
		comments, err := r.readComments(ctx, tx, names, commentsSince)
		if err != nil {
			return page{}, err
		}
		pending.add(comments)
	}
	return pending, nil
}

func (r *Recording) readCommitObservations(ctx context.Context, tx transaction.Tx, source githubmodel.Source, after int64) (page, error) {
	selection := source.CommitObservationSelection()
	if !selection.CheckRuns && !selection.CommitStatuses {
		return page{}, nil
	}
	rows, err := tx.Queries.ReadCommitSnapshots(ctx, sqlcdb.ReadCommitSnapshotsParams{SubscriptionID: r.SubscriptionID, AppID: r.Fence.Key.AppID, InstallationID: r.Fence.Key.InstallationID, RepositoryID: r.Fence.Key.RepositoryID, PageSize: DeliveryPageSize})
	if err != nil {
		return page{}, err
	}
	var snapshots []githubObservation
	for _, v := range rows {
		snapshots = append(snapshots, observation(v.AppID, v.RepositoryID, v.Event, v.Sequence, v.Body))
	}
	return r.readObservations(snapshots, func(ctx context.Context, tx transaction.Tx, sequence int64) error {
		return tx.Queries.DeleteCommitSnapshot(ctx, sqlcdb.DeleteCommitSnapshotParams{SubscriptionID: r.SubscriptionID, Sequence: sequence})
	}, func(limit int) ([]githubObservation, error) {
		events, err := tx.Queries.ReadCommitTransitions(ctx, sqlcdb.ReadCommitTransitionsParams{SubscriptionID: r.SubscriptionID, AppID: r.Fence.Key.AppID, InstallationID: r.Fence.Key.InstallationID, RepositoryID: r.Fence.Key.RepositoryID, CheckRuns: selection.CheckRuns, CompletedOnly: selection.CompletedCheckRunsOnly, Statuses: selection.CommitStatuses, Kind: r.Subject.Kind, SubjectKey: r.Subject.Key, AfterSequence: after, PageSize: int32(limit)})
		var entries []githubObservation
		for _, v := range events {
			entries = append(entries, observation(v.AppID, v.RepositoryID, v.Event, v.Sequence, v.Body))
		}
		return entries, err
	})
}

func (r *Recording) readPRState(ctx context.Context, tx transaction.Tx, source githubmodel.Source, after int64) (page, error) {
	selection := githubfilters.Select(source.Filters(), true)
	if len(selection.Events)+len(selection.Actions) == 0 {
		return page{}, nil
	}
	rows, err := tx.Queries.ReadPRSnapshots(ctx, sqlcdb.ReadPRSnapshotsParams{SubscriptionID: r.SubscriptionID, AppID: r.Fence.Key.AppID, InstallationID: r.Fence.Key.InstallationID, RepositoryID: r.Fence.Key.RepositoryID, PageSize: DeliveryPageSize})
	if err != nil {
		return page{}, err
	}
	var snapshots []githubObservation
	for _, v := range rows {
		snapshots = append(snapshots, observation(v.AppID, v.RepositoryID, v.Event, v.Sequence, v.Body))
	}
	return r.readObservations(snapshots, func(ctx context.Context, tx transaction.Tx, sequence int64) error {
		return tx.Queries.DeletePRSnapshot(ctx, sqlcdb.DeletePRSnapshotParams{SubscriptionID: r.SubscriptionID, Sequence: sequence})
	}, func(limit int) ([]githubObservation, error) {
		events, err := tx.Queries.ReadPRTransitions(ctx, sqlcdb.ReadPRTransitionsParams{SubscriptionID: r.SubscriptionID, AppID: r.Fence.Key.AppID, InstallationID: r.Fence.Key.InstallationID, RepositoryID: r.Fence.Key.RepositoryID, Events: selection.Events, ActionEvents: selection.ActionEvents, Actions: selection.Actions, PrNumber: githubstate.PRNumber(r.Subject), AfterSequence: after, PageSize: int32(limit)})
		var entries []githubObservation
		for _, v := range events {
			entries = append(entries, observation(v.AppID, v.RepositoryID, v.Event, v.Sequence, v.Body))
		}
		return entries, err
	})
}

func (r *Recording) readComments(ctx context.Context, tx transaction.Tx, names []string, commentsSince time.Time) (page, error) {
	limit := DeliveryPageSize + 1
	events, err := tx.Queries.ReadCommentTransitions(ctx, sqlcdb.ReadCommentTransitionsParams{SubscriptionID: r.SubscriptionID, AppID: r.Fence.Key.AppID, InstallationID: r.Fence.Key.InstallationID, RepositoryID: r.Fence.Key.RepositoryID, PrNumber: githubstate.PRNumber(r.Subject), Names: names, Since: commentsSince, PageSize: int32(limit)})
	var entries []githubObservation
	for _, v := range events {
		entries = append(entries, observation(v.AppID, v.RepositoryID, v.Event, v.Sequence, v.Body))
	}
	return r.transitions(entries, DeliveryPageSize), err
}

// Drain creation snapshots before reading transitions in the same sequence space.
func (r *Recording) readObservations(snapshots []githubObservation, remove func(context.Context, transaction.Tx, int64) error, load func(int) ([]githubObservation, error)) (page, error) {
	var result page
	for _, item := range snapshots {
		result.entries = append(result.entries, item.entry())
		result.commits = append(result.commits, func(ctx context.Context, tx transaction.Tx) error {
			if err := remove(ctx, tx, item.identity.Sequence); err != nil {
				return err
			}
			return recordObserved(ctx, tx, r.SubscriptionID, item)
		})
	}
	remaining := DeliveryPageSize - len(snapshots)
	if remaining == 0 {
		// We have not checked for transitions yet.
		result.more = true
		return result, nil
	}
	events, err := load(remaining + 1)
	if err != nil {
		return page{}, err
	}
	result.add(r.transitions(events, remaining))
	return result, nil
}

func (r *Recording) transitions(events []githubObservation, remaining int) page {
	var result page
	result.more = len(events) > remaining
	for _, item := range events[:min(len(events), remaining)] {
		result.entries = append(result.entries, item.entry())
		result.commits = append(result.commits, func(ctx context.Context, tx transaction.Tx) error {
			return recordObserved(ctx, tx, r.SubscriptionID, item)
		})
	}
	return result
}

// recordObserved marks an observation as given to the subscription.
func recordObserved(ctx context.Context, tx transaction.Tx, subscriptionID uuid.UUID, item githubObservation) error {
	err := tx.Queries.RecordObserved(ctx, sqlcdb.RecordObservedParams{
		SubscriptionID: subscriptionID,
		Event:          string(item.identity.Event),
		Sequence:       int64(item.identity.Sequence),
	})
	return err
}

func observation(app, repo int64, event string, seq int64, payload json.RawMessage) githubObservation {
	return githubObservation{identity: githubmodel.ObservationEvent{AppID: app, RepositoryID: repo, Event: githubmodel.EventName(event), Sequence: seq}, payload: payload}
}

type githubObservation struct {
	identity githubmodel.ObservationEvent
	payload  json.RawMessage
}

func (o githubObservation) entry() entry {
	return entry{key: o.identity.SourceEventKey(), payload: o.payload}
}
