package fanout

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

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
	var args githubfilters.Args
	selected := args.CommitObservationClause("e", source.CommitObservationSelection())
	if selected == "" {
		return page{}, nil
	}
	// CI may run in a fork. Match the repository and SHA together.
	match := selected + ` AND EXISTS (SELECT 1 FROM github_subject_revision r
		WHERE r.repository_id = ` + args.Add(r.Subject.RepositoryID) + ` AND r.kind = ` + args.Add(r.Subject.Kind) + `
		AND r.subject_key = ` + args.Add(r.Subject.Key) + `
		AND r.head_repository_id = e.repository_id AND r.sha = e.head_sha)`
	return r.readObservations(ctx, tx, "github_commit", after, match, args)
}

func (r *Recording) readPRState(ctx context.Context, tx transaction.Tx, source githubmodel.Source, after int64) (page, error) {
	var args githubfilters.Args
	selected := args.PRStateClause("e", source)
	if selected == "" {
		return page{}, nil
	}
	match := selected + " AND e.repository_id = " + args.Add(r.Subject.RepositoryID) +
		" AND e.pull_request_number = " + args.Add(githubstate.PRNumber(r.Subject))
	return r.readObservations(ctx, tx, "github_pr_state", after, match, args)
}

// readObservations drains creation snapshots before transitions in the same
// sequence space. The two callers supply literal table prefixes.
func (r *Recording) readObservations(ctx context.Context, tx transaction.Tx, prefix string, after int64, match string, args githubfilters.Args) (page, error) {
	if len(r.Fences) == 0 {
		return page{}, nil
	}
	table := prefix + "_subscription_snapshot"
	snapshots, err := r.queryObservations(ctx, tx, table, "e.subscription_id = $1", githubfilters.Args{r.SubscriptionID}, DeliveryPageSize)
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
	where := match + " AND e.sequence > " + args.Add(after) + `
		AND NOT EXISTS (SELECT 1 FROM github_subscription_observation given
			WHERE given.subscription_id = ` + args.Add(r.SubscriptionID) + `
			AND given.event = e.event AND given.sequence = e.sequence)`
	events, err := r.queryObservations(ctx, tx, prefix+"_event", where, args, remaining+1)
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

// observationAccessClause matches an observation row aliased e by the full access tuple of any of the fences.
func observationAccessClause(args *githubfilters.Args, fences []githubstate.AccessFence) string {
	clauses := make([]string, len(fences))
	for i, fence := range fences {
		key := fence.Key
		clauses[i] = fmt.Sprintf("(e.app_id = %s AND e.installation_id = %s AND e.repository_id = %s)",
			args.Add(key.AppID), args.Add(key.InstallationID), args.Add(key.RepositoryID))
	}
	return strings.Join(clauses, " OR ")
}

// Both snapshots and transitions require a current App, installation and repository grant.
func (r *Recording) queryObservations(ctx context.Context, tx transaction.Tx, table, where string, args githubfilters.Args, limit int) ([]githubObservation, error) {
	accessible := observationAccessClause(&args, r.Fences)
	bound := args.Add(limit)
	rows, err := tx.QueryContext(ctx, `SELECT e.app_id, e.repository_id, e.event, e.sequence, e.payload
		FROM `+table+` e WHERE (`+accessible+`) AND `+where+`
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
