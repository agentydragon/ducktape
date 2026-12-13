package fanout

import (
	"context"

	githubfilters "github.com/agentydragon/ducktape/agentplane/notification_service/internal/sources/github/filters"
	githubmodel "github.com/agentydragon/ducktape/agentplane/notification_service/internal/sources/github/model" // Distinguishes GitHub-owned types from common notification model types.
	"github.com/agentydragon/ducktape/agentplane/notification_service/internal/transaction"
)

// readCommitObservations reads current-state snapshots then transitions after the immutable creation boundary.
func (r *Recording) readCommitObservations(ctx context.Context, tx transaction.Tx, source githubmodel.Source, after int64) (page, error) {
	subscriptionID, subject, fences := r.SubscriptionID, r.Subject, r.Fences
	var args githubfilters.Args
	selected := args.CommitObservationClause("e", source.CommitObservationSelection())
	if selected == "" || len(fences) == 0 {
		return page{}, nil
	}
	result, err := readObservationSnapshots(ctx, tx, subscriptionID, fences, "github_commit_subscription_snapshot")
	if err != nil {
		return page{}, err
	}
	if result.more {
		return result, nil
	}
	accessible := observationAccessClause(&args, fences)
	repository := args.Add(subject.RepositoryID)
	kind := args.Add(subject.Kind)
	key := args.Add(subject.Key)
	sequence := args.Add(after)
	limit := args.Add(githubmodel.DeliveryPageSize - len(result.entries) + 1)
	query := `SELECT e.app_id, e.repository_id, e.event, e.sequence, e.payload
		FROM github_commit_event e
		WHERE (` + accessible + `) AND ` + selected + `
			AND EXISTS (SELECT 1 FROM github_subject_revision r
				WHERE r.repository_id = ` + repository + ` AND r.kind = ` + kind + ` AND r.subject_key = ` + key + `
					AND r.head_repository_id = e.repository_id AND r.sha = e.head_sha)
			AND e.sequence > ` + sequence + `
			AND ` + notRecorded(&args, subscriptionID) + `
		ORDER BY e.sequence LIMIT ` + limit
	return result.withTransitions(ctx, tx, subscriptionID, query, args)
}
