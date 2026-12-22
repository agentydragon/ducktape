package migrations

import (
	"context"
	"database/sql"
	"errors"

	"github.com/agentydragon/ducktape/agentplane/postgres/background"
)

const threadResultsName = "thread_results"

// Background owns the Action Service's resumable data migrations.
var Background = background.Set{
	Table:      "action_service_background_migration",
	Migrations: []background.Migration{background.New(threadResultsName, threadResults(64))},
}

// Page all execution keys first so even a sparse pass has bounded work. Keep
// pending keys separate from locked rows to count what needs another pass.
func threadResults(limit int) background.Batch[string] {
	return func(ctx context.Context, tx *sql.Tx, after *string) (background.Step[string], error) {
		var step background.Step[string]
		rows, err := tx.QueryContext(ctx, `
 WITH page AS MATERIALIZED (
    SELECT id FROM action_execution WHERE $1::uuid IS NULL OR id > $1 ORDER BY id LIMIT $2
 ), pending AS MATERIALIZED (
    SELECT e.id,r.action_name FROM page
    JOIN action_execution e USING(id)
    JOIN action_request r ON r.id=e.request_id
    WHERE r.action_group='threads' AND e.result IS NOT NULL
 ), ready AS (
    SELECT e.id,e.result FROM pending JOIN action_execution e USING(id)
    WHERE e.result IS NOT NULL FOR UPDATE OF e SKIP LOCKED
 )
 SELECT page.id::text,pending.action_name,ready.result FROM page
 LEFT JOIN pending USING(id) LEFT JOIN ready USING(id) ORDER BY page.id`, after, limit)
		if err != nil {
			return step, err
		}
		defer rows.Close()
		type update struct {
			id   string
			wire []byte
		}
		var updates []update
		var size int
		for rows.Next() {
			var id string
			var method sql.NullString
			var raw []byte
			if err := rows.Scan(&id, &method, &raw); err != nil {
				return step, err
			}
			step.Next = &id
			if !method.Valid {
				continue
			}
			if raw == nil {
				step.Skipped++
				continue
			}
			wire := verifiedReply(raw, threadResponse(method.String))
			if wire == nil {
				// The runner persists this error. Never include parser errors or authored data.
				return step, errors.New("Threads result failed binary replay verification")
			}
			updates = append(updates, update{id, wire})
			size += len(raw)
			if size >= 2<<20 {
				break
			}
		}
		if err := rows.Close(); err != nil {
			return step, err
		}
		if err := rows.Err(); err != nil {
			return step, err
		}
		for _, u := range updates {
			if _, err := tx.ExecContext(ctx, `UPDATE action_execution SET result=NULL,result_proto=$2 WHERE id=$1 AND result IS NOT NULL`, u.id, u.wire); err != nil {
				return step, err
			}
			step.Rows++
		}
		return step, nil
	}
}
