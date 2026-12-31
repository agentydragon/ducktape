package fanout

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	"github.com/agentydragon/ducktape/agentplane/github_observer/internal/sources/github/storagecodec"

	"github.com/agentydragon/ducktape/agentplane/github_observer/internal/sqlcdb"

	"github.com/agentydragon/ducktape/agentplane/github_observer/internal/sourceadapter"
	githubfilters "github.com/agentydragon/ducktape/agentplane/github_observer/internal/sources/github/filters"
	"github.com/agentydragon/ducktape/agentplane/github_observer/internal/sources/github/observation"
	githubstate "github.com/agentydragon/ducktape/agentplane/github_observer/internal/sources/github/state" // Distinguishes GitHub persistence from local state values.
	"github.com/agentydragon/ducktape/agentplane/github_observer/internal/transaction"
	githubmodel "github.com/agentydragon/ducktape/agentplane/subscriptions/github/model" // Distinguishes GitHub-owned types from common subscription model types.
	"github.com/google/uuid"
)

// readPending reads the stored filters and all source boundaries once under
// the subscription lock. Each source has its own page and checkpoint.
func (r *Recording) readPending(ctx context.Context, tx transaction.Tx) (page, error) {
	if r.Subject.Kind != "branch" && r.Subject.Kind != "pull_request" {
		return page{}, nil
	}
	readPendingRow, err := tx.Queries.ReadPending(ctx, r.SubscriptionID)
	if err != nil {
		return page{}, err
	}
	body, err := sourceadapter.DecodeStoredSubscriptionCreation(r.SubscriptionID, readPendingRow.CreationProto, readPendingRow.SourceProvider)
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

	pending, err := r.readMergeability(ctx, tx, source.Source, readPendingRow.GithubMergeabilityAfterSequence, readPendingRow.GithubMergeabilityInitialized)
	if err != nil {
		return page{}, err
	}
	commits, err := r.readCommitObservations(ctx, tx, source.Source, readPendingRow.GithubCommitAfterSequence)
	if err != nil {
		return page{}, err
	}
	pending.add(commits)
	pr, err := r.readPRState(ctx, tx, source.Source, readPendingRow.GithubPrStateAfterSequence)
	if err != nil {
		return page{}, err
	}
	pending.add(pr)
	if selected := source.CommentEvents(); len(selected) != 0 {
		names := make([]string, len(selected))
		for i, event := range selected {
			names[i] = string(event)
		}
		comments, err := r.readComments(ctx, tx, names, readPendingRow.GithubCommentsSince)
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
		payload, err := storagecodec.ReadObservation(v.PayloadProto, v.Body)
		if err != nil {
			return page{}, err
		}
		snapshots = append(snapshots, newObservation(v.AppID, v.RepositoryID, v.Event, v.Sequence, payload))
	}
	return r.readObservations(snapshots, func(ctx context.Context, tx transaction.Tx, sequence int64) error {
		return tx.Queries.DeleteCommitSnapshot(ctx, r.SubscriptionID, sequence)
	}, func(limit int) ([]githubObservation, error) {
		events, err := tx.Queries.ReadCommitTransitions(ctx, sqlcdb.ReadCommitTransitionsParams{SubscriptionID: r.SubscriptionID, AppID: r.Fence.Key.AppID, InstallationID: r.Fence.Key.InstallationID, RepositoryID: r.Fence.Key.RepositoryID, CheckRuns: selection.CheckRuns, CompletedOnly: selection.CompletedCheckRunsOnly, Statuses: selection.CommitStatuses, Kind: r.Subject.Kind, SubjectKey: r.Subject.Key, AfterSequence: after, PageSize: int32(limit)})
		var entries []githubObservation
		for _, v := range events {
			payload, err := storagecodec.ReadObservation(v.PayloadProto, v.Body)
			if err != nil {
				return nil, err
			}
			entries = append(entries, newObservation(v.AppID, v.RepositoryID, v.Event, v.Sequence, payload))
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
		payload, err := storagecodec.ReadObservation(v.PayloadProto, v.Body)
		if err != nil {
			return page{}, err
		}
		snapshots = append(snapshots, newObservation(v.AppID, v.RepositoryID, v.Event, v.Sequence, payload))
	}
	return r.readObservations(snapshots, func(ctx context.Context, tx transaction.Tx, sequence int64) error {
		return tx.Queries.DeletePRSnapshot(ctx, r.SubscriptionID, sequence)
	}, func(limit int) ([]githubObservation, error) {
		events, err := tx.Queries.ReadPRTransitions(ctx, sqlcdb.ReadPRTransitionsParams{SubscriptionID: r.SubscriptionID, AppID: r.Fence.Key.AppID, InstallationID: r.Fence.Key.InstallationID, RepositoryID: r.Fence.Key.RepositoryID, Events: selection.Events, ActionEvents: selection.ActionEvents, Actions: selection.Actions, PrNumber: githubstate.PRNumber(r.Subject), AfterSequence: after, PageSize: int32(limit)})
		var entries []githubObservation
		for _, v := range events {
			payload, err := storagecodec.ReadObservation(v.PayloadProto, v.Body)
			if err != nil {
				return nil, err
			}
			entries = append(entries, newObservation(v.AppID, v.RepositoryID, v.Event, v.Sequence, payload))
		}
		return entries, err
	})
}

func (r *Recording) readComments(ctx context.Context, tx transaction.Tx, names []string, commentsSince time.Time) (page, error) {
	limit := DeliveryPageSize + 1
	events, err := tx.Queries.ReadCommentTransitions(ctx, sqlcdb.ReadCommentTransitionsParams{SubscriptionID: r.SubscriptionID, AppID: r.Fence.Key.AppID, InstallationID: r.Fence.Key.InstallationID, RepositoryID: r.Fence.Key.RepositoryID, PrNumber: githubstate.PRNumber(r.Subject), Names: names, Since: commentsSince, PageSize: int32(limit)})
	var entries []githubObservation
	for _, v := range events {
		payload, err := storagecodec.ReadObservation(v.PayloadProto, v.Body)
		if err != nil {
			return page{}, err
		}
		entries = append(entries, newObservation(v.AppID, v.RepositoryID, v.Event, v.Sequence, payload))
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
	return tx.Queries.RecordObserved(ctx, subscriptionID, string(item.identity.Event), int64(item.identity.Sequence))
}

func newObservation(app, repo int64, event string, seq int64, payload json.RawMessage) githubObservation {
	return githubObservation{identity: githubmodel.ObservationEvent{AppID: app, RepositoryID: repo, Event: githubmodel.EventName(event), Sequence: seq}, payload: payload}
}

type githubObservation struct {
	identity githubmodel.ObservationEvent
	payload  json.RawMessage
}

func (o githubObservation) entry() entry {
	return entry{key: o.identity.SourceEventKey(), payload: o.payload, batchable: routineCI(o.identity.Event, o.payload)}
}

// Webhook facts nest the run under the event name. Normalized observations
// and commit statuses already carry the fields at the top level.
func routineWebhook(event githubmodel.EventName, fact json.RawMessage) bool {
	switch event {
	case githubmodel.EventCheckRun, githubmodel.EventWorkflowRun, githubmodel.EventCheckSuite, githubmodel.EventWorkflowJob:
		var body map[string]json.RawMessage
		if json.Unmarshal(fact, &body) != nil {
			return false
		}
		fact = body[string(event)]
	}
	return routineCI(event, fact)
}

// Only known progress and benign outcomes opt in. A new failure mode must
// not silently inherit the longer wait.
func routineCI(event githubmodel.EventName, payload json.RawMessage) bool {
	switch event {
	case githubmodel.EventStatus:
		var status observation.CommitStatus
		return json.Unmarshal(payload, &status) == nil && (status.State == observation.CommitStatusPending || status.State == observation.CommitStatusSuccess)
	case githubmodel.EventCheckRun, githubmodel.EventWorkflowRun, githubmodel.EventCheckSuite, githubmodel.EventWorkflowJob:
		var run observation.CheckRun
		if json.Unmarshal(payload, &run) != nil || !run.Status.Valid() {
			return false
		}
		if run.Status != observation.CheckRunCompleted {
			return run.Conclusion == nil
		}
		if run.Conclusion != nil {
			switch *run.Conclusion {
			case "success", "neutral", "skipped":
				return true
			}
		}
	}
	return false
}
