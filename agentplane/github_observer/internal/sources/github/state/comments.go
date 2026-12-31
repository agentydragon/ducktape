package state

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"time"

	"github.com/agentydragon/ducktape/agentplane/github_observer/internal/sources/github/storagecodec"
	"github.com/agentydragon/ducktape/agentplane/github_observer/storagepb"

	"github.com/agentydragon/ducktape/agentplane/github_observer/internal/sources/github/observation"
	"github.com/agentydragon/ducktape/agentplane/github_observer/internal/sqlcdb"

	"github.com/agentydragon/ducktape/agentplane/github_observer/internal/sources/github/publication"
	"github.com/agentydragon/ducktape/agentplane/github_observer/internal/transaction"
	"github.com/agentydragon/ducktape/agentplane/postgres/lease"
	githubmodel "github.com/agentydragon/ducktape/agentplane/subscriptions/github/model" // Distinguishes GitHub observations from common notification types.
	"github.com/agentydragon/ducktape/agentplane/subscriptions/model"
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
	return tx.Queries.EnsureCommentRefresh(ctx, sqlcdb.EnsureCommentRefreshParams{
		AppID:          int64(key.AppID),
		InstallationID: int64(key.InstallationID),
		RepositoryID:   int64(key.Subject.RepositoryID),
		SubjectKind:    key.Subject.Kind,
		SubjectKey:     key.Subject.Key,
		Event:          string(key.Event),
	})
}

// CommentSince caps the first read at the oldest live subscription. Subsequent
// reads overlap the previous successful poll by one repair interval to cover
// page movement, timestamp granularity and comments written during the read.
// Failed or interrupted reads never advance last_success_at.
func (g *State) CommentSince(ctx context.Context, key CommentRefreshKey, overlap time.Duration) (time.Time, error) {
	since, err := g.queries.CommentSince(ctx, sqlcdb.CommentSinceParams{
		GithubAppID:          sql.NullInt64{Int64: key.AppID, Valid: true},
		GithubInstallationID: sql.NullInt64{Int64: key.InstallationID, Valid: true},
		GithubRepositoryID:   sql.NullInt64{Int64: key.Subject.RepositoryID, Valid: true},
		GithubSubjectKind:    sql.NullString{String: key.Subject.Kind, Valid: true},
		GithubSubjectKey:     sql.NullString{String: key.Subject.Key, Valid: true},
		Event:                string(key.Event),
		Secs:                 overlap.Seconds(),
	})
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

// CompleteComments publishes only versions that no receipt or earlier poll has
// covered. A failed page cannot publish a partial list or advance the cursor.
func (g *State) CompleteComments(ctx context.Context, lease RefreshLease, fence AccessFence, since time.Time, comments []observation.Comment) error {
	key, ok := lease.Key.(CommentRefreshKey)
	if !ok || !fence.matches(key.AppID, key.InstallationID, key.Subject) {
		return errors.New("comment refresh requires its own lease and repository access fence")
	}
	at := now()
	number := PRNumber(key.Subject)
	params := sqlcdb.CompleteCommentsParams{AppID: key.AppID, InstallationID: key.InstallationID, RepositoryID: key.Subject.RepositoryID, PullRequestNumber: int64(number), Event: string(key.Event)}
	for _, comment := range comments {
		if comment.UpdatedAt.Before(since) {
			continue
		}
		wire, payload, err := storagecodec.EncodeObservation(&storagepb.Observation{Value: &storagepb.Observation_Comment{Comment: storagecodec.Comment(number, comment, at)}})
		if err != nil {
			return err
		}
		digest := sha256.Sum256([]byte(comment.Body))
		params.CommentIds = append(params.CommentIds, comment.ID)
		params.Times = append(params.Times, comment.UpdatedAt)
		params.Digests = append(params.Digests, digest[:])
		params.Protos = append(params.Protos, wire)
		params.Payloads = append(params.Payloads, string(payload))
	}
	var tally repairTally
	err := g.completeRefresh(ctx, lease, &fence, func(tx transaction.Tx) error {
		if err := settleRefresh(ctx, tx.Queries, key, at); err != nil || len(params.CommentIds) == 0 {
			return err
		}
		var err error
		if tally, err = newRepairTally(ctx, tx, string(key.Event), lease, key.AppID, key.InstallationID, key.Subject); err != nil {
			return err
		}
		rows, err := tx.Queries.CompleteComments(ctx, params)
		if err != nil {
			return err
		}

		for _, updated := range rows {
			tally.observe(true, &updated, at)
		}

		tally.unchanged = int64(len(params.CommentIds)) - tally.changed
		if tally.changed == 0 {
			return nil
		}
		return publication.Publish(ctx, tx, key.AppID, publication.ForSubject(publication.Subject(key.Subject)))
	})
	if err == nil {
		tally.record(ctx)
	}
	return err
}
