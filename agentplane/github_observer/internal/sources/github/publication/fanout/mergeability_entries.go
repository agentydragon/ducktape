package fanout

import (
	"context"
	"database/sql"
	"errors"
	"strconv"

	"github.com/agentydragon/ducktape/agentplane/github_observer/storagepb"

	"github.com/agentydragon/ducktape/agentplane/github_observer/internal/sources/github/observation"
	"github.com/agentydragon/ducktape/agentplane/github_observer/internal/sqlcdb"

	"github.com/agentydragon/ducktape/agentplane/github_observer/internal/sources/github/storagecodec"
	githubmodel "github.com/agentydragon/ducktape/agentplane/subscriptions/github/model" // Distinguishes GitHub-owned types from common subscription model types.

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
	mergeabilityHeadRow, err := tx.Queries.MergeabilityHead(ctx, int64(subject.RepositoryID), int64(number))
	state := observation.PullRequestState(mergeabilityHeadRow.State)
	mergeability := observation.MergeableState(mergeabilityHeadRow.Mergeability)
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
		Sequence:          after,
		Limit:             int32(DeliveryPageSize),
	})
	if err != nil {
		return page{}, err
	}
	result := page{more: len(rows) == DeliveryPageSize}
	for _, row := range rows {
		payload, err := storagecodec.ReadObservation(row.PayloadProto, row.PayloadJson)
		if err != nil {
			return page{}, err
		}
		identity := githubmodel.MergeabilityEvent{AppID: access.AppID, RepositoryID: access.RepositoryID, PullRequestNumber: number, Sequence: row.Sequence}
		result.entries = append(result.entries, entry{key: identity.SourceEventKey(), payload: payload})
		after = max(after, row.Sequence)
	}
	if !initialized && len(rows) == 0 && state == observation.PullRequestOpen && mergeability == observation.Conflicting {
		payload, err := storagecodec.Mailbox(&storagepb.Mergeability{
			PullRequestNumber: &number, PreviousMergeability: new(string(observation.MergeabilityUnknown)),
			Mergeability: &mergeabilityHeadRow.Mergeability, BaseRef: &mergeabilityHeadRow.BaseRef,
			HeadSha: &mergeabilityHeadRow.HeadSha, BaseSha: &mergeabilityHeadRow.BaseSha,
			ObservedAt: storagecodec.Timestamp(mergeabilityHeadRow.ObservedAt), Repository: &mergeabilityHeadRow.FullName,
		})
		if err != nil {
			return page{}, err
		}
		identity := githubmodel.MergeabilitySnapshotEvent{
			AppID: access.AppID, RepositoryID: access.RepositoryID, PullRequestNumber: number, Version: mergeabilityHeadRow.SnapshotVersion,
		}
		result.entries = append(result.entries, entry{key: identity.SourceEventKey(), payload: payload})
	}
	initialized = initialized || len(result.entries) > 0 || state != observation.PullRequestOpen || mergeability != observation.MergeabilityUnknown
	result.commits = append(result.commits, func(ctx context.Context, tx transaction.Tx) error {
		return tx.Queries.AdvanceMergeability(ctx, subscriptionID, after, initialized)
	})
	return result, nil
}
