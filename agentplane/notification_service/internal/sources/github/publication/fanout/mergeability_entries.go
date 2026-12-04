package fanout

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strconv"

	githubmodel "github.com/agentydragon/ducktape/agentplane/notification_service/internal/sources/github/model" // Distinguishes GitHub-owned types from common notification model types.
	githubstoragecodec "github.com/agentydragon/ducktape/agentplane/notification_service/internal/sources/github/storagecodec"

	githubstate "github.com/agentydragon/ducktape/agentplane/notification_service/internal/sources/github/state" // Distinguishes GitHub persistence from local state values.
	"github.com/agentydragon/ducktape/agentplane/notification_service/internal/transaction"
	"github.com/google/uuid"
)

// readMergeability runs under current access and subject fences.
// Each subscription has its own boundary, so a new subscriber can receive an already-observed conflict
// without replaying historical transitions or changing what existing subscribers receive. Consuming the page
// moves that boundary.
func (c *Coordinator) readMergeability(ctx context.Context, tx transaction.Tx, subscriptionID uuid.UUID, subject githubstate.SubjectKey, fences []githubstate.AccessFence) (page, error) {
	if subject.Kind != "pull_request" {
		return page{}, nil
	}
	var after int64
	var initialized bool
	source, err := githubSourceOf(ctx, tx, subscriptionID,
		"github_mergeability_after_sequence, github_mergeability_initialized", &after, &initialized)
	if err != nil {
		return page{}, err
	}
	selected := false
	for _, filter := range source.Filters() {
		if filter.Event == githubmodel.EventMergeabilityChanged {
			selected = true
		}
	}
	if !selected {
		return page{}, nil
	}
	number, err := strconv.ParseInt(subject.Key, 10, 64)
	if err != nil {
		return page{}, err
	}
	var version int64
	var state githubmodel.PullRequestState
	var snapshot githubstoragecodec.MergeabilityPayload
	snapshot.PullRequestNumber = number
	snapshot.PreviousMergeability = githubmodel.MergeabilityUnknown
	err = tx.QueryRowContext(ctx, `SELECT p.snapshot_version, p.state, p.mergeability,
		p.base_ref, p.head_sha, p.base_sha, p.observed_at, r.full_name
		FROM github_pull_request p JOIN github_repository r USING (repository_id)
		WHERE p.repository_id = $1 AND p.number = $2`, subject.RepositoryID, number).
		Scan(&version, &state, &snapshot.Mergeability, &snapshot.BaseRef, &snapshot.HeadSHA,
			&snapshot.BaseSHA, &snapshot.ObservedAt, &snapshot.Repository)
	if errors.Is(err, sql.ErrNoRows) {
		return page{}, nil
	}
	if err != nil {
		return page{}, err
	}
	var access *githubstate.AccessKey
	for _, fence := range fences {
		if fence.Key.RepositoryID == subject.RepositoryID {
			key := fence.Key
			access = &key
			break
		}
	}
	if access == nil {
		return page{}, errors.New("mergeability recording needs its repository access")
	}
	rows, err := tx.QueryContext(ctx, `SELECT sequence, payload FROM github_mergeability_event
		WHERE app_id = $1 AND installation_id = $2 AND repository_id = $3 AND pull_request_number = $4
			AND sequence > $5 ORDER BY sequence LIMIT $6`,
		access.AppID, access.InstallationID, subject.RepositoryID, number, after, githubmodel.DeliveryPageSize)
	if err != nil {
		return page{}, err
	}
	type event struct {
		sequence int64
		payload  json.RawMessage
	}
	var events []event
	for rows.Next() {
		var e event
		if err := rows.Scan(&e.sequence, &e.payload); err != nil {
			rows.Close()
			return page{}, err
		}
		events = append(events, e)
	}
	if err := errors.Join(rows.Err(), rows.Close()); err != nil {
		return page{}, err
	}
	result := page{more: len(events) == githubmodel.DeliveryPageSize}
	for _, e := range events {
		identity := githubmodel.MergeabilityEvent{AppID: access.AppID, RepositoryID: access.RepositoryID, PullRequestNumber: number, Sequence: e.sequence}
		result.entries = append(result.entries, entry{key: identity.SourceEventKey(), payload: e.payload})
		after = max(after, e.sequence)
	}
	if !initialized && len(events) == 0 && state == githubmodel.PullRequestOpen && snapshot.Mergeability == githubmodel.Conflicting {
		payload, err := json.Marshal(snapshot)
		if err != nil {
			return page{}, err
		}
		identity := githubmodel.MergeabilitySnapshotEvent{
			AppID: access.AppID, RepositoryID: access.RepositoryID, PullRequestNumber: number, Version: version,
		}
		result.entries = append(result.entries, entry{key: identity.SourceEventKey(), payload: payload})
	}
	initialized = initialized || len(result.entries) > 0 || state != githubmodel.PullRequestOpen || snapshot.Mergeability != githubmodel.MergeabilityUnknown
	result.commits = append(result.commits, func(ctx context.Context, tx transaction.Tx) error {
		_, err := tx.ExecContext(ctx, `UPDATE subscription SET github_mergeability_after_sequence = $2,
			github_mergeability_initialized = $3 WHERE id = $1`, subscriptionID, after, initialized)
		return err
	})
	return result, nil
}
