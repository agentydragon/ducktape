package fanout

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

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
	if err := tx.QueryRowContext(ctx, `SELECT creation_proto, source_provider,
		github_mergeability_after_sequence, github_mergeability_initialized,
		github_commit_after_sequence, github_pr_state_after_sequence, github_comments_since
		FROM subscription WHERE id = $1`, r.SubscriptionID).Scan(
		&creation, &provider, &mergeAfter, &initialized, &commitAfter, &prAfter, &commentsSince); err != nil {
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
		args := r.observationArgs(githubstate.PRNumber(r.Subject), names, commentsSince)
		// Do not replay old threads, including for a follower joining while a
		// shared poll is in flight. Comments have no creation snapshots.
		comments, err := r.readTransitions(ctx, tx, "github_comment_event", `e.pull_request_number = $5
            AND e.event = ANY($6::text[]) AND e.payload IS NOT NULL
            AND least(e.updated_at, e.created_at) >= $7`,
			args, DeliveryPageSize)
		if err != nil {
			return page{}, err
		}
		pending.add(comments)
	}
	return pending, nil
}

// Both snapshots and transitions use the same first four bindings. Transition
// queries add the sequence boundary and subject before the variable event filters.
func (r *Recording) observationArgs(extra ...any) githubfilters.Args {
	key := r.Fence.Key
	return append(githubfilters.Args{r.SubscriptionID, key.AppID, key.InstallationID, key.RepositoryID}, extra...)
}

func (r *Recording) readCommitObservations(ctx context.Context, tx transaction.Tx, source githubmodel.Source, after int64) (page, error) {
	args := r.observationArgs(after, r.Subject.RepositoryID, r.Subject.Kind, r.Subject.Key)
	selected := args.CommitObservationClause("e", source.CommitObservationSelection())
	if selected == "" {
		return page{}, nil
	}
	match := selected + ` AND EXISTS (SELECT 1 FROM github_subject_revision r
		WHERE r.repository_id = $6 AND r.kind = $7 AND r.subject_key = $8
		AND r.sha = e.head_sha)`
	return r.readObservations(ctx, tx, "github_commit", match, args)
}

func (r *Recording) readPRState(ctx context.Context, tx transaction.Tx, source githubmodel.Source, after int64) (page, error) {
	args := r.observationArgs(after, r.Subject.RepositoryID, githubstate.PRNumber(r.Subject))
	selected := args.PRStateClause("e", source)
	if selected == "" {
		return page{}, nil
	}
	match := selected + " AND e.repository_id = $6 AND e.pull_request_number = $7"
	return r.readObservations(ctx, tx, "github_pr_state", match, args)
}

// readObservations drains creation snapshots before transitions in the same
// sequence space. The two callers supply literal table prefixes.
func (r *Recording) readObservations(ctx context.Context, tx transaction.Tx, prefix, match string, args githubfilters.Args) (page, error) {
	table := prefix + "_subscription_snapshot"
	snapshots, err := r.queryObservations(ctx, tx, table, "e.subscription_id = $1", r.observationArgs(), DeliveryPageSize)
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
	transitions, err := r.readTransitions(ctx, tx, prefix+"_event", match+" AND e.sequence > $5", args, remaining)
	if err != nil {
		return page{}, err
	}
	result.add(transitions)
	return result, nil
}

func (r *Recording) readTransitions(ctx context.Context, tx transaction.Tx, table, match string, args githubfilters.Args, remaining int) (page, error) {
	var result page
	where := match + `
		AND NOT EXISTS (SELECT 1 FROM github_subscription_observation given
			WHERE given.subscription_id = $1
			AND given.event = e.event AND given.sequence = e.sequence)`
	events, err := r.queryObservations(ctx, tx, table, where, args, remaining+1)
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
func (r *Recording) queryObservations(ctx context.Context, tx transaction.Tx, table, where string, args githubfilters.Args, limit int) ([]githubObservation, error) {
	bound := args.Add(limit)
	payload := "COALESCE(e.payload_json, e.payload::json)"
	if table == "github_comment_event" {
		payload = "e.payload"
	}
	rows, err := tx.QueryContext(ctx, `SELECT e.app_id, e.repository_id, e.event, e.sequence, `+payload+`
		FROM `+table+` e WHERE e.app_id = $2 AND e.installation_id = $3 AND e.repository_id = $4 AND `+where+`
		ORDER BY e.sequence LIMIT `+bound, args...)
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
