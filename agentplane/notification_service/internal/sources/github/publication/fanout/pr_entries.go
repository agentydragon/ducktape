package fanout

import (
	"context"

	githubfilters "github.com/agentydragon/ducktape/agentplane/notification_service/internal/sources/github/filters"
	githubmodel "github.com/agentydragon/ducktape/agentplane/notification_service/internal/sources/github/model" // Distinguishes GitHub-owned types from common notification model types.
	githubstate "github.com/agentydragon/ducktape/agentplane/notification_service/internal/sources/github/state" // Distinguishes GitHub persistence from local state values.
	"github.com/agentydragon/ducktape/agentplane/notification_service/internal/transaction"
)

func (r *Recording) readPRState(ctx context.Context, tx transaction.Tx, source githubmodel.Source, after int64) (page, error) {
	subscriptionID, subject, fences := r.SubscriptionID, r.Subject, r.Fences
	var args githubfilters.Args
	selected := args.PRStateClause("e", source)
	if selected == "" || len(fences) == 0 {
		return page{}, nil
	}
	result, err := readObservationSnapshots(ctx, tx, subscriptionID, fences, "github_pr_state_subscription_snapshot")
	if err != nil {
		return page{}, err
	}
	if result.more {
		return result, nil
	}
	accessible := observationAccessClause(&args, fences)
	repository, number, afterSequence := args.Add(subject.RepositoryID), args.Add(githubstate.PRNumber(subject)), args.Add(after)
	limit := args.Add(githubmodel.DeliveryPageSize - len(result.entries) + 1)
	query := `SELECT e.app_id, e.repository_id, e.event, e.sequence, e.payload
		FROM github_pr_state_event e WHERE (` + accessible + `) AND ` + selected + `
		AND e.repository_id = ` + repository + ` AND e.pull_request_number = ` + number + ` AND e.sequence > ` + afterSequence + `
		AND ` + notRecorded(&args, subscriptionID) + `
		ORDER BY e.sequence LIMIT ` + limit
	return result.withTransitions(ctx, tx, subscriptionID, query, args)
}
