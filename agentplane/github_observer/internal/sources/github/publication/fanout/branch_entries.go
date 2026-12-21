package fanout

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"

	"github.com/agentydragon/ducktape/agentplane/github_observer/internal/sqlcdb"

	"github.com/agentydragon/ducktape/agentplane/github_observer/internal/transaction"
	githubmodel "github.com/agentydragon/ducktape/agentplane/notifications/github/model"
)

// A branch-head observation is a current-state snapshot, not a reconstructed GitHub push. Per-subscription
// checkpoints let an idle follower converge, while the stable version makes mailbox retries idempotent.
func (r *Recording) readBranchHead(ctx context.Context, tx transaction.Tx) (page, error) {
	subscriptionID, subject, appID := r.SubscriptionID, r.Subject, r.Fence.Key.AppID
	var version int64
	var repository, branch string
	var head, previous sql.NullString
	var observedAt time.Time
	var webhookSeen sql.NullBool
	branchHeadRow, err := tx.Queries.BranchHead(ctx, sqlcdb.BranchHeadParams{
		RepositoryID:   int64(subject.RepositoryID),
		BranchName:     subject.Key,
		SubscriptionID: subscriptionID,
		AppID:          int64(appID),
	})
	version = branchHeadRow.Version
	repository = branchHeadRow.RepositoryName
	branch = branchHeadRow.BranchName
	head = optionalString(branchHeadRow.HeadSha)
	previous = optionalString(branchHeadRow.PreviousHeadSha)
	observedAt = branchHeadRow.ObservedAt
	webhookSeen = branchHeadRow.WebhookSeen
	if errors.Is(err, sql.ErrNoRows) {
		return page{}, nil
	}
	if err != nil {
		return page{}, err
	}
	var headValue, previousValue *string
	var seenValue *bool
	if head.Valid {
		headValue = &head.String
	}
	if previous.Valid {
		previousValue = &previous.String
	}
	if webhookSeen.Valid {
		seenValue = &webhookSeen.Bool
	}
	payload, err := json.Marshal(struct {
		Kind            string    `json:"kind"`
		Repository      string    `json:"repository"`
		Branch          string    `json:"branch"`
		HeadSHA         *string   `json:"headSha"`
		PreviousHeadSHA *string   `json:"previousHeadSha"`
		ObservedAt      time.Time `json:"observedAt"`
		WebhookSeen     *bool     `json:"webhookSeen"`
	}{"branch_head_observation", repository, branch, headValue, previousValue, observedAt.UTC(), seenValue})
	if err != nil {
		return page{}, err
	}
	identity := githubmodel.ObservationEvent{AppID: appID, RepositoryID: subject.RepositoryID, Event: "branch_head", Sequence: version}
	return page{
		entries: []entry{{key: identity.SourceEventKey(), payload: payload}},
		commits: []func(context.Context, transaction.Tx) error{func(ctx context.Context, tx transaction.Tx) error {
			err := tx.Queries.RecordBranch(ctx, sqlcdb.RecordBranchParams{
				SubscriptionID: subscriptionID,
				Version:        int64(version),
			})
			return err
		}},
	}, nil
}

func optionalString(p *string) sql.NullString {
	if p == nil {
		return sql.NullString{}
	}
	return sql.NullString{String: *p, Valid: true}
}
