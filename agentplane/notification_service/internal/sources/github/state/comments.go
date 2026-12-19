package state

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"time"

	githubmodel "github.com/agentydragon/ducktape/agentplane/notification_service/internal/sources/github/model" // Distinguishes GitHub observations from common notification types.
	"github.com/agentydragon/ducktape/agentplane/notification_service/internal/sources/github/publication"
	"github.com/agentydragon/ducktape/agentplane/notification_service/internal/transaction"
	"github.com/agentydragon/ducktape/agentplane/notification_service/model"
	"github.com/agentydragon/ducktape/agentplane/postgres/lease"
)

var commentRefresh = refreshTable("github_comment_refresh", "app_id", "installation_id", "repository_id", "subject_kind", "subject_key", "event")

// CommentRefreshKey leases the conversation and inline lists independently.
type CommentRefreshKey struct {
	ReviewRefreshKey
	Event githubmodel.EventName
}

func (k CommentRefreshKey) refresh() (lease.Table, []any) {
	_, args := k.ReviewRefreshKey.refresh()
	return commentRefresh, append(args, string(k.Event))
}

func (k CommentRefreshKey) validate() error {
	if k.Event != githubmodel.EventIssueComment && k.Event != githubmodel.EventPullRequestReviewComment {
		return model.Invalid("comment refresh requires a PR comment event")
	}
	return k.ReviewRefreshKey.validate()
}

func (key CommentRefreshKey) ensure(ctx context.Context, tx transaction.Tx) error {
	_, args := key.refresh()
	_, err := tx.ExecContext(ctx, `INSERT INTO github_comment_refresh
        (app_id, installation_id, repository_id, subject_kind, subject_key, event, generation)
        VALUES ($1,$2,$3,$4,$5,$6,0) ON CONFLICT DO NOTHING`, args...)
	return err
}

// CommentSince caps the first read at the oldest live subscription. Subsequent
// reads overlap the previous successful poll by one repair interval to cover
// page movement, timestamp granularity and comments written during the read.
// Failed or interrupted reads never advance last_success_at.
func (g *State) CommentSince(ctx context.Context, key CommentRefreshKey, overlap time.Duration) (time.Time, error) {
	_, args := key.refresh()
	var since time.Time
	err := g.db.QueryRowContext(ctx, `SELECT greatest(
        coalesce((SELECT min(github_comments_since) FROM subscription
            WHERE github_app_id = $1 AND github_installation_id = $2 AND github_repository_id = $3
                AND github_subject_kind = $4 AND github_subject_key = $5
                AND expires_at > now()), now()),
        last_success_at - make_interval(secs => $7))
        FROM github_comment_refresh WHERE app_id = $1 AND installation_id = $2
        AND repository_id = $3 AND subject_kind = $4 AND subject_key = $5 AND event = $6`,
		append(args, overlap.Seconds())...).Scan(&since)
	return since.UTC(), err
}

// The GitHub lock serializes both writers. The digest distinguishes two edits
// within GitHub's one-second timestamp resolution. URLs, logins and line
// positions can move independently of the text, so they are not version keys.
func recordCommentWebhook(ctx context.Context, tx transaction.Tx, ingest Ingest) (*time.Time, error) {
	if len(ingest.Subjects) != 1 || ingest.Subjects[0].Kind != "pull_request" || ingest.Action == nil ||
		(*ingest.Action != "created" && *ingest.Action != "edited") {
		return nil, nil
	}
	var body struct {
		Comment struct {
			ID        int64     `json:"id"`
			UpdatedAt time.Time `json:"updated_at"`
			Body      *string   `json:"body"`
		} `json:"comment"`
	}
	if json.Unmarshal(ingest.Fact, &body) != nil || body.Comment.ID <= 0 || body.Comment.UpdatedAt.IsZero() || body.Comment.Body == nil {
		// Incomplete activity still has a raw webhook identity.
		return nil, nil
	}
	subject := ingest.Subjects[0]
	// Match NormalizeComment before the database can round a fractional microsecond.
	updated := body.Comment.UpdatedAt.UTC().Truncate(time.Microsecond)
	digest := sha256.Sum256([]byte(*body.Comment.Body))
	var covered *time.Time
	err := tx.QueryRowContext(ctx, `WITH marker AS (
        INSERT INTO github_comment_event
            (app_id, installation_id, repository_id, pull_request_number, event, comment_id, updated_at, body_digest)
        VALUES ($1,$2,$3,$4,$5,$6,$7,$8) ON CONFLICT DO NOTHING
    )
    SELECT (SELECT least(created_at, updated_at) FROM github_comment_event WHERE app_id = $1 AND installation_id = $2
        AND repository_id = $3 AND pull_request_number = $4 AND event = $5 AND comment_id = $6
        AND updated_at = $7 AND body_digest = $8 AND payload IS NOT NULL)`,
		ingest.AppID, ingest.InstallationID, subject.RepositoryID, PRNumber(subject), ingest.Event, body.Comment.ID, updated, digest[:]).Scan(&covered)
	return covered, err
}

type commentPayload struct {
	PullRequestNumber int64 `json:"pullRequestNumber"`
	githubmodel.CommentObservation
	ObservedAt time.Time `json:"observedAt"`
}

// CompleteComments publishes only versions that no receipt or earlier poll has
// covered. A failed page cannot publish a partial list or advance the cursor.
func (g *State) CompleteComments(ctx context.Context, lease RefreshLease, fence AccessFence, since time.Time, comments []githubmodel.CommentObservation) error {
	key, ok := lease.Key.(CommentRefreshKey)
	if !ok || !fence.matches(key.AppID, key.InstallationID, key.Subject) {
		return errors.New("comment refresh requires its own lease and repository access fence")
	}
	at := now()
	number := PRNumber(key.Subject)
	var ids []int64
	var times []time.Time
	var digests [][]byte
	var payloads []string
	for _, comment := range comments {
		if comment.UpdatedAt.Before(since) {
			continue
		}
		payload, err := json.Marshal(commentPayload{number, comment, at})
		if err != nil {
			return err
		}
		digest := sha256.Sum256([]byte(comment.Body))
		ids = append(ids, comment.ID)
		times = append(times, comment.UpdatedAt)
		digests = append(digests, digest[:])
		payloads = append(payloads, string(payload))
	}
	var tally repairTally
	err := g.completeRefresh(ctx, lease, &fence, func(tx transaction.Tx) error {
		if err := settleRefresh(ctx, tx, key, at); err != nil || len(ids) == 0 {
			return err
		}
		var err error
		if tally, err = newRepairTally(ctx, tx, string(key.Event), lease, key.AppID, key.InstallationID, key.Subject); err != nil {
			return err
		}
		rows, err := tx.QueryContext(ctx, `INSERT INTO github_comment_event
            (app_id, installation_id, repository_id, pull_request_number, event, comment_id, updated_at, body_digest, payload)
            SELECT $1,$2,$3,$4,$5,c.id,c.updated_at,c.digest,c.payload::json
            FROM unnest($6::bigint[], $7::timestamptz[], $8::bytea[], $9::text[]) AS c(id, updated_at, digest, payload)
            ON CONFLICT DO NOTHING RETURNING updated_at`, key.AppID, key.InstallationID, key.Subject.RepositoryID, number, key.Event, ids, times, digests, payloads)
		if err != nil {
			return err
		}
		defer rows.Close()
		for rows.Next() {
			var updated time.Time
			if err := rows.Scan(&updated); err != nil {
				return err
			}
			tally.observe(true, &updated, at)
		}
		if err := rows.Err(); err != nil {
			return err
		}
		tally.unchanged = int64(len(ids)) - tally.changed
		if tally.changed == 0 {
			return nil
		}
		return g.publication.Publish(ctx, tx, key.AppID, publication.ForSubject(publication.Subject(key.Subject)))
	})
	if err == nil {
		tally.record(ctx)
	}
	return err
}
