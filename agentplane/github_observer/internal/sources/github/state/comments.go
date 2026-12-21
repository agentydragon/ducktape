package state

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"time"

	"github.com/agentydragon/ducktape/agentplane/github_observer/internal/sqlcdb"

	"github.com/agentydragon/ducktape/agentplane/github_observer/internal/sources/github/publication"
	"github.com/agentydragon/ducktape/agentplane/github_observer/internal/transaction"
	githubmodel "github.com/agentydragon/ducktape/agentplane/notifications/github/model" // Distinguishes GitHub observations from common notification types.
	"github.com/agentydragon/ducktape/agentplane/notifications/model"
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
	err := tx.Queries.EnsureCommentRefresh(ctx, sqlcdb.EnsureCommentRefreshParams{
		AppID:          int64(key.AppID),
		InstallationID: int64(key.InstallationID),
		RepositoryID:   int64(key.Subject.RepositoryID),
		SubjectKind:    key.Subject.Kind,
		SubjectKey:     key.Subject.Key,
		Event:          string(key.Event),
	})
	return err
}

// CommentSince caps the first read at the oldest live subscription. Subsequent
// reads overlap the previous successful poll by one repair interval to cover
// page movement, timestamp granularity and comments written during the read.
// Failed or interrupted reads never advance last_success_at.
func (g *State) CommentSince(ctx context.Context, key CommentRefreshKey, overlap time.Duration) (time.Time, error) {
	var since time.Time
	commentSinceRow, err := sqlcdb.New(g.db).CommentSince(ctx, sqlcdb.CommentSinceParams{
		GithubAppID:          sql.NullInt64{Int64: key.AppID, Valid: true},
		GithubInstallationID: sql.NullInt64{Int64: key.InstallationID, Valid: true},
		GithubRepositoryID:   sql.NullInt64{Int64: key.Subject.RepositoryID, Valid: true},
		GithubSubjectKind:    sql.NullString{String: key.Subject.Kind, Valid: true},
		GithubSubjectKey:     sql.NullString{String: key.Subject.Key, Valid: true},
		Event:                string(key.Event),
		Secs:                 overlap.Seconds(),
	})
	since = commentSinceRow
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
	recordCommentWebhookRow, err := tx.Queries.RecordCommentWebhook(ctx, sqlcdb.RecordCommentWebhookParams{
		AppID:             int64(ingest.AppID),
		InstallationID:    int64(ingest.InstallationID),
		RepositoryID:      int64(subject.RepositoryID),
		PullRequestNumber: int64(PRNumber(subject)),
		Event:             ingest.Event,
		CommentID:         int64(body.Comment.ID),
		UpdatedAt:         updated,
		BodyDigest:        digest[:],
	})
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	covered = &recordCommentWebhookRow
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
		rows, err := tx.Queries.CompleteComments(ctx, sqlcdb.CompleteCommentsParams{
			AppID:             int64(key.AppID),
			InstallationID:    int64(key.InstallationID),
			RepositoryID:      int64(key.Subject.RepositoryID),
			PullRequestNumber: int64(number),
			Event:             string(key.Event),
			Column6:           ids,
			Column7:           times,
			Column8:           digests,
			Column9:           payloads,
		})
		if err != nil {
			return err
		}

		for _, completeCommentsRow := range rows {
			var updated time.Time
			updated = completeCommentsRow
			tally.observe(true, &updated, at)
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
