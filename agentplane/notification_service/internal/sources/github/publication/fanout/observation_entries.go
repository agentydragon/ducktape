package fanout

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"

	"github.com/agentydragon/ducktape/agentplane/notification_service/internal/sourceadapter"
	githubfilters "github.com/agentydragon/ducktape/agentplane/notification_service/internal/sources/github/filters"
	githubmodel "github.com/agentydragon/ducktape/agentplane/notification_service/internal/sources/github/model" // Distinguishes GitHub-owned types from common notification model types.
	githubstate "github.com/agentydragon/ducktape/agentplane/notification_service/internal/sources/github/state" // Distinguishes GitHub persistence from local state values.
	"github.com/agentydragon/ducktape/agentplane/notification_service/internal/transaction"
	"github.com/google/uuid"
)

// readPending reads the stored filters and all source boundaries once under
// the subscription lock. Each source has its own page and checkpoint.
func (r *Recording) readPending(ctx context.Context, tx transaction.Tx) (page, error) {
	if r.Subject.Kind != "branch" && r.Subject.Kind != "pull_request" {
		return page{}, nil
	}
	var creation []byte
	var provider, key string
	var mergeAfter, commitAfter, prAfter int64
	var initialized bool
	if err := tx.QueryRowContext(ctx, `SELECT creation_proto, source_provider, idempotency_key,
		github_mergeability_after_sequence, github_mergeability_initialized,
		github_commit_after_sequence, github_pr_state_after_sequence
		FROM subscription WHERE id = $1`, r.SubscriptionID).Scan(
		&creation, &provider, &key, &mergeAfter, &initialized, &commitAfter, &prAfter); err != nil {
		return page{}, err
	}
	body, err := sourceadapter.DecodeStoredSubscriptionCreation(r.SubscriptionID, creation, provider, key)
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
	return pending, nil
}

func (r *Recording) readCommitObservations(ctx context.Context, tx transaction.Tx, source githubmodel.Source, after int64) (page, error) {
	selection := source.CommitObservationSelection()
	if !selection.CheckRuns && !selection.CommitStatuses {
		return page{}, nil
	}
	return r.readObservations(ctx, tx, "github_commit", after,
		[]any{r.Subject.RepositoryID, r.Subject.Kind, r.Subject.Key},
		func(args *githubfilters.Args) string {
			selected := args.CommitObservationClause("e", selection)
			return selected + ` AND EXISTS (SELECT 1 FROM github_subject_revision r
				WHERE r.repository_id = $7 AND r.kind = $8 AND r.subject_key = $9
				AND r.head_repository_id = e.repository_id AND r.sha = e.head_sha)`
		})
}

func (r *Recording) readPRState(ctx context.Context, tx transaction.Tx, source githubmodel.Source, after int64) (page, error) {
	selected := false
	for _, filter := range source.Filters() {
		if filter.Event == githubmodel.EventPullRequest || filter.Event == githubmodel.EventPullRequestReview {
			selected = true
			break
		}
	}
	if !selected {
		return page{}, nil
	}
	return r.readObservations(ctx, tx, "github_pr_state", after,
		[]any{r.Subject.RepositoryID, githubstate.PRNumber(r.Subject)},
		func(args *githubfilters.Args) string {
			return args.PRStateClause("e", source) + " AND e.repository_id = $7 AND e.pull_request_number = $8"
		})
}

// readObservations drains creation snapshots before transitions in the same
// sequence space. The two callers supply literal table prefixes.
func (r *Recording) readObservations(ctx context.Context, tx transaction.Tx, prefix string, after int64, subjectArgs []any, match func(*githubfilters.Args) string) (page, error) {
	table := prefix + "_subscription_snapshot"
	key := r.Fence.Key
	snapshotArgs := githubfilters.Args{
		r.SubscriptionID,
		key.AppID,
		key.InstallationID,
		key.RepositoryID,
		DeliveryPageSize,
	}
	snapshots, err := r.queryObservations(ctx, tx, table, "e.subscription_id = $1", snapshotArgs)
	if err != nil {
		return page{}, err
	}
	var result page
	for _, item := range snapshots {
		result.entries = append(result.entries, item.entry())
		result.commits = append(result.commits, func(ctx context.Context, tx transaction.Tx) error {
			if _, err := tx.ExecContext(ctx, `DELETE FROM `+table+` WHERE subscription_id = $1 AND sequence = $2`,
				r.SubscriptionID, item.identity.Sequence); err != nil {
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
	args := githubfilters.Args{
		r.SubscriptionID,
		key.AppID,
		key.InstallationID,
		key.RepositoryID,
		remaining + 1,
		after,
	}
	args = append(args, subjectArgs...)
	where := match(&args) + ` AND e.sequence > $6
		AND NOT EXISTS (SELECT 1 FROM github_subscription_observation given
			WHERE given.subscription_id = $1
			AND given.event = e.event AND given.sequence = e.sequence)`
	events, err := r.queryObservations(ctx, tx, prefix+"_event", where, args)
	if err != nil {
		return page{}, err
	}
	result.more = len(events) > remaining
	for _, item := range events[:min(len(events), remaining)] {
		result.entries = append(result.entries, item.entry())
		result.commits = append(result.commits, func(ctx context.Context, tx transaction.Tx) error {
			return recordObserved(ctx, tx, r.SubscriptionID, item)
		})
	}
	return result, nil
}

// recordObserved marks an observation as given to the subscription.
func recordObserved(ctx context.Context, tx transaction.Tx, subscriptionID uuid.UUID, item githubObservation) error {
	_, err := tx.ExecContext(ctx, `INSERT INTO github_subscription_observation (subscription_id, event, sequence)
		VALUES ($1, $2, $3) ON CONFLICT DO NOTHING`, subscriptionID, string(item.identity.Event), item.identity.Sequence)
	return err
}

// Both snapshots and transitions require a current App, installation and repository grant.
func (r *Recording) queryObservations(ctx context.Context, tx transaction.Tx, table, where string, args githubfilters.Args) ([]githubObservation, error) {
	rows, err := tx.QueryContext(ctx, `SELECT e.app_id, e.repository_id, e.event, e.sequence, e.payload
		FROM `+table+` e WHERE (e.app_id = $2 AND e.installation_id = $3 AND e.repository_id = $4) AND `+where+`
		ORDER BY e.sequence LIMIT $5`, args...)
	if err != nil {
		return nil, err
	}
	var observations []githubObservation
	for rows.Next() {
		var item githubObservation
		if err := rows.Scan(&item.identity.AppID, &item.identity.RepositoryID,
			&item.identity.Event, &item.identity.Sequence, &item.payload); err != nil {
			rows.Close()
			return nil, err
		}
		observations = append(observations, item)
	}
	return observations, errors.Join(rows.Err(), rows.Close())
}

type githubObservation struct {
	identity githubmodel.ObservationEvent
	payload  json.RawMessage
}

func (o githubObservation) entry() entry {
	return entry{key: o.identity.SourceEventKey(), payload: o.payload}
}
