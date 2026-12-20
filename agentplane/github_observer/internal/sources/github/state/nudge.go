package state

import (
	"context"
	"database/sql"
	"errors"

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
		err := tx.QueryRowContext(ctx, `
 SELECT r.repository_id FROM github_repository r
 WHERE lower(r.full_name)=lower($1) AND EXISTS (
 SELECT 1 FROM subscription s WHERE s.github_app_id=$2 AND s.github_repository_id=r.repository_id
 AND s.github_subject_kind=$3 AND s.github_subject_key=$4 AND s.expires_at>now())
 ORDER BY r.repository_id DESC LIMIT 1`, repository, appID, kind, key).Scan(&id)
		if errors.Is(err, sql.ErrNoRows) {
			return nil
		}
		if err != nil {
			return err
		}
		const eligible = ` AND error IS NULL AND claim IS NULL AND api_wait_since IS NULL
 AND (next_attempt IS NULL OR next_attempt>now())`
		var result sql.Result
		switch feedback {
		case "":
			result, err = tx.ExecContext(ctx, `UPDATE github_subject SET next_attempt=now()
 WHERE repository_id=$1 AND kind=$2 AND subject_key=$3`+eligible, id, kind, key)
		case "pull_request_review":
			result, err = tx.ExecContext(ctx, `UPDATE github_review_refresh SET next_attempt=now()
 WHERE repository_id=$1 AND subject_kind=$2 AND subject_key=$3 AND app_id=$4`+eligible, id, kind, key, appID)
		default:
			result, err = tx.ExecContext(ctx, `UPDATE github_comment_refresh SET next_attempt=now()
 WHERE repository_id=$1 AND subject_kind=$2 AND subject_key=$3 AND app_id=$4 AND event=$5`+eligible, id, kind, key, appID, feedback)
		}
		if err != nil {
			return err
		}
		if changed, err := result.RowsAffected(); err != nil || changed == 0 {
			return err
		}
		// Hints have exact targets even when webhook fan-out is configured app-wide.
		return (publication.Adapter{Mode: "targeted"}).Publish(ctx, tx, appID, publication.ForSubject(publication.Subject{RepositoryID: id, Kind: kind, Key: key}))
	})
}
