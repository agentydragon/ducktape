package fanout

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strconv"

	"github.com/agentydragon/ducktape/agentplane/github_observer/internal/sqlcdb"

	githubstoragecodec "github.com/agentydragon/ducktape/agentplane/github_observer/internal/sources/github/storagecodec"
	githubmodel "github.com/agentydragon/ducktape/agentplane/notifications/github/model" // Distinguishes GitHub-owned types from common notification model types.

	"github.com/agentydragon/ducktape/agentplane/github_observer/internal/transaction"
)

// readMergeability runs under current access and subject fences.
// Each subscription has its own boundary, so a new subscriber can receive an already-observed conflict
// without replaying historical transitions or changing what existing subscribers receive. Consuming the page
// moves that boundary.
func (r *Recording) readMergeability(ctx context.Context, tx transaction.Tx, source githubmodel.Source, after int64, initialized bool) (page, error) {
	subscriptionID, subject, access := r.SubscriptionID, r.Subject, r.Fence.Key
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
	mergeabilityHeadRow, err := tx.Queries.MergeabilityHead(ctx, sqlcdb.MergeabilityHeadParams{
		RepositoryID: int64(subject.RepositoryID),
		Number:       int64(number),
	})
	version = mergeabilityHeadRow.SnapshotVersion
	state = githubmodel.PullRequestState(mergeabilityHeadRow.State)
	snapshot.Mergeability = githubmodel.MergeableState(mergeabilityHeadRow.Mergeability)
	snapshot.BaseRef = mergeabilityHeadRow.BaseRef
	snapshot.HeadSHA = mergeabilityHeadRow.HeadSha
	snapshot.BaseSHA = mergeabilityHeadRow.BaseSha
	snapshot.ObservedAt = mergeabilityHeadRow.ObservedAt
	snapshot.Repository = mergeabilityHeadRow.FullName
	if errors.Is(err, sql.ErrNoRows) {
		return page{}, nil
	}
	if err != nil {
		return page{}, err
	}
	rows, err := tx.Queries.MergeabilityEvents(ctx, sqlcdb.MergeabilityEventsParams{
		AppID:             int64(access.AppID),
		InstallationID:    int64(access.InstallationID),
		RepositoryID:      int64(subject.RepositoryID),
		PullRequestNumber: int64(number),
		Sequence:          int64(after),
		Limit:             int32(githubmodel.DeliveryPageSize),
	})
	if err != nil {
		return page{}, err
	}
	type event struct {
		sequence int64
		payload  json.RawMessage
	}
	var events []event
	for _, mergeabilityEventsRow := range rows {
		var e event
		e.sequence = mergeabilityEventsRow.Sequence
		e.payload = mergeabilityEventsRow.PayloadJson
		events = append(events, e)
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
		err := tx.Queries.AdvanceMergeability(ctx, sqlcdb.AdvanceMergeabilityParams{
			ID:                              subscriptionID,
			GithubMergeabilityAfterSequence: int64(after),
			GithubMergeabilityInitialized:   initialized,
		})
		return err
	})
	return result, nil
}
