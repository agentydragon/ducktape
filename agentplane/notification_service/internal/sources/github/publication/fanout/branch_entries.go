package fanout

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"time"

	githubmodel "github.com/agentydragon/ducktape/agentplane/notification_service/internal/sources/github/model"
	githubstate "github.com/agentydragon/ducktape/agentplane/notification_service/internal/sources/github/state"
	"github.com/agentydragon/ducktape/agentplane/notification_service/internal/transaction"
	"github.com/google/uuid"
)

// A branch-head observation is a current-state snapshot, not a reconstructed GitHub push. Per-subscription
// checkpoints let an idle follower converge, while the stable version makes mailbox retries idempotent.
func (c *Coordinator) readBranchHead(ctx context.Context, tx transaction.Tx, subscriptionID uuid.UUID, subject githubstate.SubjectKey, fences []githubstate.AccessFence) (page, error) {
	if subject.Kind != "branch" {
		return page{}, nil
	}
	var storedID uuid.UUID
	source, err := githubSourceOf(ctx, tx, subscriptionID, "id", &storedID)
	if err != nil || !source.Source.BranchHeadObservationsSelected() {
		return page{}, err
	}
	var appID int64
	for _, fence := range fences {
		if fence.Key.RepositoryID == subject.RepositoryID {
			appID = fence.Key.AppID
			break
		}
	}
	if appID == 0 {
		return page{}, errors.New("branch observation requires its repository access fence")
	}
	var version int64
	var repository, branch string
	var head, previous sql.NullString
	var observedAt time.Time
	var webhookSeen sql.NullBool
	err = tx.QueryRowContext(ctx, `SELECT b.version, b.repository_name, b.branch_name, b.head_sha,
		b.previous_head_sha, b.observed_at, b.webhook_seen
		FROM github_branch_observation b LEFT JOIN github_branch_subscription_checkpoint c ON c.subscription_id = $3
		WHERE b.repository_id = $1 AND b.branch_name = $2 AND b.app_id = $4 AND (c.version IS NULL OR c.version < b.version)`,
		subject.RepositoryID, subject.Key, subscriptionID, appID).Scan(&version, &repository, &branch, &head, &previous, &observedAt, &webhookSeen)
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
			_, err := tx.ExecContext(ctx, `INSERT INTO github_branch_subscription_checkpoint (subscription_id, version)
				VALUES ($1, $2) ON CONFLICT (subscription_id) DO UPDATE SET version = GREATEST(github_branch_subscription_checkpoint.version, EXCLUDED.version)`, subscriptionID, version)
			return err
		}},
	}, nil
}
