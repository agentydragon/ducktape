package fanout

import (
	"context"
	"database/sql"
	"errors"

	"github.com/agentydragon/ducktape/agentplane/github_observer/internal/sources/github/storagecodec"
	"github.com/agentydragon/ducktape/agentplane/github_observer/storagepb"
	"google.golang.org/protobuf/types/known/wrapperspb"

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
	snapshot := &storagepb.BranchHead{
		Kind: new("branch_head_observation"), Repository: &row.RepositoryName, Branch: &row.BranchName, ObservedAt: storagecodec.Timestamp(row.ObservedAt.UTC()),
	}
	if row.HeadSha != nil {
		snapshot.HeadSha = wrapperspb.String(*row.HeadSha)
	}
	if row.PreviousHeadSha != nil {
		snapshot.PreviousHeadSha = wrapperspb.String(*row.PreviousHeadSha)
	}
	if row.WebhookSeen != nil {
		snapshot.WebhookSeen = wrapperspb.Bool(*row.WebhookSeen)
	}
	payload, err := storagecodec.Mailbox(snapshot)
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
