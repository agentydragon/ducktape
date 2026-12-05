package fanout

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/agentydragon/ducktape/agentplane/notification_service/internal/sourceadapter"
	githubmodel "github.com/agentydragon/ducktape/agentplane/notification_service/internal/sources/github/model" // Distinguishes GitHub-owned types from common notification model types.
	githubstate "github.com/agentydragon/ducktape/agentplane/notification_service/internal/sources/github/state" // Distinguishes GitHub persistence from local state values.
	"github.com/agentydragon/ducktape/agentplane/notification_service/internal/transaction"
	"github.com/google/uuid"
)

// readObservationSnapshots reads a page of the subscription's pending snapshots. table is a literal snapshot
// table name at each call site. Consuming the page deletes the snapshots and records them as given, in the
// checkpoint transaction. A full page leaves transition replay for the next attempt, even without a lookahead row.
func (c *Coordinator) readObservationSnapshots(ctx context.Context, tx transaction.Tx,
	subscriptionID uuid.UUID, fences []githubstate.AccessFence, table string,
) (page, error) {
	if len(fences) == 0 {
		return page{}, nil
	}
	args := argList{subscriptionID}
	accessible := observationAccessClause(&args, fences)
	limit := args.add(githubmodel.DeliveryPageSize + 1)
	rows, err := tx.QueryContext(ctx, `SELECT e.app_id, e.installation_id, e.repository_id, e.event, e.sequence, e.payload
		FROM `+table+` e WHERE e.subscription_id = $1 AND (`+accessible+`)
		ORDER BY e.sequence LIMIT `+limit, args...)
	if err != nil {
		return page{}, err
	}
	snapshots, err := readGitHubObservations(rows)
	if err != nil {
		return page{}, err
	}
	if len(snapshots) > githubmodel.DeliveryPageSize {
		snapshots = snapshots[:githubmodel.DeliveryPageSize]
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
func observationAccessClause(args *argList, fences []githubstate.AccessFence) string {
	clauses := make([]string, len(fences))
	for i, fence := range fences {
		key := fence.Key
		clauses[i] = fmt.Sprintf("(e.app_id = %s AND e.installation_id = %s AND e.repository_id = %s)",
			args.add(key.AppID), args.add(key.InstallationID), args.add(key.RepositoryID))
	}
	return strings.Join(clauses, " OR ")
}

// notRecorded is the condition that the subscription has not been given the observation event aliased e.
func notRecorded(args *argList, subscriptionID uuid.UUID) string {
	return `NOT EXISTS (SELECT 1 FROM github_subscription_observation given
			WHERE given.subscription_id = ` + args.add(subscriptionID) + `
				AND given.event = e.event AND given.sequence = e.sequence)`
}

// githubSourceOf reads the GitHub source a subscription was created with, and into dests the further columns of its
// row that the caller names.
func githubSourceOf(ctx context.Context, tx transaction.Tx, subscriptionID uuid.UUID, columns string, dests ...any) (sourceadapter.GitHubSource, error) {
	var creationProto []byte
	var sourceProvider, idempotencyKey string
	if err := tx.QueryRowContext(ctx, `SELECT creation_proto, source_provider, idempotency_key, `+columns+`
		FROM subscription WHERE id = $1`, subscriptionID).
		Scan(append([]any{&creationProto, &sourceProvider, &idempotencyKey}, dests...)...); err != nil {
		return sourceadapter.GitHubSource{}, err
	}
	body, err := sourceadapter.DecodeStoredSubscriptionCreation(subscriptionID, creationProto, sourceProvider, idempotencyKey)
	if err != nil {
		return sourceadapter.GitHubSource{}, err
	}
	source, ok := body.Source.(sourceadapter.GitHubSource)
	if !ok {
		return sourceadapter.GitHubSource{}, fmt.Errorf("subscription %s is not a GitHub subscription", subscriptionID)
	}
	return source, nil
}

// readObservationPage reads up to what a page has left after snapshotCount entries; consuming it records each
// observation as given.
func readObservationPage(rows *sql.Rows, subscriptionID uuid.UUID, snapshotCount int) (page, error) {
	events, err := readGitHubObservations(rows)
	if err != nil {
		return page{}, err
	}
	remaining := githubmodel.DeliveryPageSize - snapshotCount
	result := page{more: len(events) > remaining}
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
		var installation int64
		if err := rows.Scan(&item.identity.AppID, &installation, &item.identity.RepositoryID,
			&item.identity.Event, &item.identity.Sequence, &item.payload); err != nil {
			rows.Close()
			return nil, err
		}
		observations = append(observations, item)
	}
	return observations, errors.Join(rows.Err(), rows.Close())
}

type githubObservation struct {
	identity sourceadapter.GitHubObservationEvent
	payload  json.RawMessage
}

func (o githubObservation) entry() entry {
	return entry{key: o.identity.SourceEventKey(), payload: o.payload}
}
