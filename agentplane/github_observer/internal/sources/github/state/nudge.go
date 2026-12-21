package state

import (
	"context"
	"database/sql"
	"errors"

	"github.com/agentydragon/ducktape/agentplane/github_observer/internal/sqlcdb"

	"github.com/agentydragon/ducktape/agentplane/github_observer/internal/sources/github/publication"
	"github.com/agentydragon/ducktape/agentplane/github_observer/internal/transaction"
)

// Nudge advances a watched subject or feedback list's deadline. Only a normal
// reconciliation can change an observation. Keep incremental cursors, failures,
// in-flight reads and budget deferrals intact; coalesce work already due.
func (g *State) Nudge(ctx context.Context, appID int64, repository, kind, key, feedback string) error {
	return g.runner.Run(ctx, func(tx transaction.Tx) error {
		if err := Lock(ctx, tx); err != nil {
			return err
		}
		var id int64
		nudgeRepositoryRow, err := tx.Queries.NudgeRepository(ctx, sqlcdb.NudgeRepositoryParams{
			Lower:             repository,
			GithubAppID:       sql.NullInt64{Int64: appID, Valid: true},
			GithubSubjectKind: sql.NullString{String: kind, Valid: true},
			GithubSubjectKey:  sql.NullString{String: key, Valid: true},
		})
		id = nudgeRepositoryRow
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		var result int64
		switch feedback {
		case "":
			result, err = tx.Queries.NudgeSubject(ctx, sqlcdb.NudgeSubjectParams{RepositoryID: id, SubjectKey: key, Kind: kind})
		case "pull_request_review":
			result, err = tx.Queries.NudgeReview(ctx, sqlcdb.NudgeReviewParams{RepositoryID: id, SubjectKey: key, SubjectKind: kind, AppID: appID})
		default:
			result, err = tx.Queries.NudgeComment(ctx, sqlcdb.NudgeCommentParams{RepositoryID: id, SubjectKey: key, SubjectKind: kind, AppID: appID, Event: string(feedback)})
		}
		if err != nil {
			return err
		}
		if result == 0 {
			return err
		}
		// Hints have exact targets even when webhook fan-out is configured app-wide.
		return (publication.Adapter{Mode: "targeted"}).Publish(ctx, tx, appID, publication.ForSubject(publication.Subject{RepositoryID: id, Kind: kind, Key: key}))
	})
}
