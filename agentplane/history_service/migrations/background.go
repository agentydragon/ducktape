package migrations

import (
	"context"
	"database/sql"

	"github.com/agentydragon/ducktape/agentplane/postgres/background"
	"github.com/google/uuid"
)

// Background holds the History database's background migrations. Every serving replica runs them.
var Background = background.Set{
	Table: "history_service_background_migration",
	Migrations: []background.Migration{
		background.New("event_block_metadata", eventBlockMetadata(1000)),
		background.New("response_summary_rows", responseSummaryRows(64)),
		background.New("response_summary_blocks", responseSummaryBlocks(4)),
		background.New("feed_placement_uid", placementBatch(feedPlacement, 32)),
		background.New("summary_placement_uid", placementBatch(summaryPlacement, 32)),
	},
}

// eventBlockKey is a session_event_block primary key.
type eventBlockKey struct {
	SessionID   uuid.UUID `json:"session_id"`
	FirstCursor int64     `json:"first_cursor"`
}

// eventBlockMetadata classifies blocks stored before block_format and uncompressed_bytes existed, visiting page
// keys per batch.
func eventBlockMetadata(page int) background.Batch[eventBlockKey] {
	return func(ctx context.Context, tx *sql.Tx, after *eventBlockKey) (background.Step[eventBlockKey], error) {
		// first_cursor is positive, so the zero key precedes every block.
		var start eventBlockKey
		if after != nil {
			start = *after
		}
		var lastSession uuid.NullUUID
		var lastCursor sql.NullInt64
		var step background.Step[eventBlockKey]
		// Setting block_format fires set_block_metadata, which derives both columns from the payload.
		err := tx.QueryRowContext(ctx, `
			WITH page AS MATERIALIZED (
				SELECT session_id, first_cursor FROM session_event_block
				WHERE (session_id, first_cursor) > ($1, $2) ORDER BY session_id, first_cursor LIMIT $3
			), pending AS MATERIALIZED (
				SELECT b.session_id, b.first_cursor FROM session_event_block b JOIN page USING (session_id, first_cursor)
				WHERE b.block_format IS NULL
			), ready AS MATERIALIZED (
				SELECT b.session_id, b.first_cursor FROM session_event_block b JOIN pending USING (session_id, first_cursor)
				WHERE b.block_format IS NULL FOR UPDATE OF b SKIP LOCKED
			), updated AS (
				UPDATE session_event_block b SET block_format = NULL FROM ready
				WHERE b.session_id = ready.session_id AND b.first_cursor = ready.first_cursor RETURNING 1
			), last AS (
				SELECT session_id, first_cursor FROM page ORDER BY session_id DESC, first_cursor DESC LIMIT 1
			)
			SELECT (SELECT session_id FROM last), (SELECT first_cursor FROM last), (SELECT count(*) FROM updated),
				(SELECT count(*) FROM pending) - (SELECT count(*) FROM updated)`,
			start.SessionID, start.FirstCursor, page,
		).Scan(&lastSession, &lastCursor, &step.Rows, &step.Skipped)
		if lastSession.Valid {
			step.Next = &eventBlockKey{SessionID: lastSession.UUID, FirstCursor: lastCursor.Int64}
		}
		return step, err
	}
}
