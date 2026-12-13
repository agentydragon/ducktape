package fanout

import (
	"context"
	"database/sql"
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

// readObservationSnapshots reads a page of the subscription's pending snapshots. table is a literal snapshot
// table name at each call site. Consuming the page deletes the snapshots and records them as given, in the
// checkpoint transaction. A full page leaves transition replay for the next attempt, even without a lookahead row.
func readObservationSnapshots(ctx context.Context, tx transaction.Tx,
	subscriptionID uuid.UUID, fences []githubstate.AccessFence, table string,
) (page, error) {
	if len(fences) == 0 {
		return page{}, nil
	}
	args := githubfilters.Args{subscriptionID}
	accessible := observationAccessClause(&args, fences)
	limit := args.Add(githubmodel.DeliveryPageSize)
	rows, err := tx.QueryContext(ctx, `SELECT e.app_id, e.repository_id, e.event, e.sequence, e.payload
		FROM `+table+` e WHERE e.subscription_id = $1 AND (`+accessible+`)
		ORDER BY e.sequence LIMIT `+limit, args...)
	if err != nil {
		return page{}, err
	}
	snapshots, err := readGitHubObservations(rows)
	if err != nil {
		return page{}, err
	}
	result := page{more: len(snapshots) == githubmodel.DeliveryPageSize}
	for _, item := range snapshots {
		result.entries = append(result.entries, item.entry())
		result.commits = append(result.commits, func(ctx context.Context, tx transaction.Tx) error {
			if _, err := tx.ExecContext(ctx, `DELETE FROM `+table+` WHERE subscription_id = $1 AND sequence = $2`,
				subscriptionID, item.identity.Sequence); err != nil {
				return err
			}
			return recordObserved(ctx, tx, subscriptionID, item)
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

// notRecorded is the condition that the subscription has not been given the observation event aliased e.
func notRecorded(args *githubfilters.Args, subscriptionID uuid.UUID) string {
	return `NOT EXISTS (SELECT 1 FROM github_subscription_observation given
			WHERE given.subscription_id = ` + args.Add(subscriptionID) + `
				AND given.event = e.event AND given.sequence = e.sequence)`
}

// withTransitions fills the space left after the snapshots and records each transition on checkpoint.
func (result page) withTransitions(ctx context.Context, tx transaction.Tx, subscriptionID uuid.UUID, query string, args githubfilters.Args) (page, error) {
	rows, err := tx.QueryContext(ctx, query, args...)
	if err != nil {
		return page{}, err
	}
	events, err := readGitHubObservations(rows)
	if err != nil {
		return page{}, err
	}
	remaining := githubmodel.DeliveryPageSize - len(result.entries)
	result.more = len(events) > remaining
	for _, item := range events[:min(len(events), remaining)] {
		result.entries = append(result.entries, item.entry())
		result.commits = append(result.commits, func(ctx context.Context, tx transaction.Tx) error {
			return recordObserved(ctx, tx, subscriptionID, item)
		})
	}
	return result, nil
}

// readGitHubObservations drains and closes rows before any appends use the transaction's connection.
func readGitHubObservations(rows *sql.Rows) ([]githubObservation, error) {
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
