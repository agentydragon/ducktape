package fanout

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"

	"github.com/agentydragon/ducktape/agentplane/github_observer/internal/sqlcdb"

	"github.com/agentydragon/ducktape/agentplane/github_observer/internal/transaction"
	githubmodel "github.com/agentydragon/ducktape/agentplane/subscriptions/github/model"
)

// A branch-head observation is a current-state snapshot, not a reconstructed GitHub push. Per-subscription
// checkpoints let an idle follower converge, while the stable version makes mailbox retries idempotent.
func (r *Recording) readBranchHead(ctx context.Context, tx transaction.Tx) (page, error) {
	subscriptionID, subject, appID := r.SubscriptionID, r.Subject, r.Fence.Key.AppID
	row, err := tx.Queries.BranchHead(ctx, sqlcdb.BranchHeadParams{
		RepositoryID:   int64(subject.RepositoryID),
		BranchName:     subject.Key,
		SubscriptionID: subscriptionID,
		AppID:          int64(appID),
	})
	if errors.Is(err, sql.ErrNoRows) {
		return page{}, nil
	}
	if err != nil {
		return page{}, err
	}
	payload, err := json.Marshal(struct {
		Kind            string    `json:"kind"`
		Repository      string    `json:"repository"`
		Branch          string    `json:"branch"`
		HeadSHA         *string   `json:"headSha"`
		PreviousHeadSHA *string   `json:"previousHeadSha"`
		ObservedAt      time.Time `json:"observedAt"`
		WebhookSeen     *bool     `json:"webhookSeen"`
	}{"branch_head_observation", row.RepositoryName, row.BranchName, row.HeadSha, row.PreviousHeadSha, row.ObservedAt.UTC(), row.WebhookSeen})
	if err != nil {
		return page{}, err
	}
	identity := githubmodel.ObservationEvent{AppID: appID, RepositoryID: subject.RepositoryID, Event: "branch_head", Sequence: row.Version}
	return page{
		entries: []entry{{key: identity.SourceEventKey(), payload: payload}},
		commits: []func(context.Context, transaction.Tx) error{func(ctx context.Context, tx transaction.Tx) error {
			return tx.Queries.RecordBranch(ctx, subscriptionID, row.Version)
		}},
	}, nil
}
