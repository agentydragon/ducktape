package migrations

import (
	"context"
	"database/sql"
	"time"

	"github.com/lib/pq"
)

// ArchivedInboxReport describes the archived Session snapshot and its Notification rows.
type ArchivedInboxReport struct {
	SessionCount int
	InboxCount   int
	DeletedCount int
}

// DeleteArchivedInboxes snapshots App-archived Session IDs and, when apply is true, permanently
// deletes their Notification Service inboxes. The snapshot table makes retries idempotent and
// records which Session IDs were selected for the destructive cutover.
func DeleteArchivedInboxes(ctx context.Context, appDB, notificationDB *sql.DB, apply bool) (ArchivedInboxReport, error) {
	if _, err := notificationDB.ExecContext(ctx, `CREATE TABLE IF NOT EXISTS archived_inbox_migration (
		session_id varchar PRIMARY KEY,
		snapshotted_at timestamptz NOT NULL,
		deleted_at timestamptz
	)`); err != nil {
		return ArchivedInboxReport{}, err
	}
	rows, err := appDB.QueryContext(ctx, `SELECT id::text FROM thread WHERE archived = true ORDER BY id`)
	if err != nil {
		return ArchivedInboxReport{}, err
	}
	defer rows.Close()
	var sessions []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return ArchivedInboxReport{}, err
		}
		sessions = append(sessions, id)
	}
	if err := rows.Err(); err != nil {
		return ArchivedInboxReport{}, err
	}
	if len(sessions) == 0 {
		return ArchivedInboxReport{}, nil
	}
	tx, err := notificationDB.BeginTx(ctx, nil)
	if err != nil {
		return ArchivedInboxReport{}, err
	}
	defer tx.Rollback()
	for _, sessionID := range sessions {
		if _, err := tx.ExecContext(ctx, `INSERT INTO archived_inbox_migration (session_id, snapshotted_at)
			VALUES ($1, $2) ON CONFLICT (session_id) DO NOTHING`, sessionID, time.Now().UTC()); err != nil {
			return ArchivedInboxReport{}, err
		}
	}
	var inboxCount int
	if err := tx.QueryRowContext(ctx, `SELECT count(*) FROM inbox WHERE session_id = ANY($1)`, pq.Array(sessions)).Scan(&inboxCount); err != nil {
		return ArchivedInboxReport{}, err
	}
	report := ArchivedInboxReport{SessionCount: len(sessions), InboxCount: inboxCount}
	if apply {
		if _, err := tx.ExecContext(ctx, `DELETE FROM inbox WHERE session_id = ANY($1)`, pq.Array(sessions)); err != nil {
			return ArchivedInboxReport{}, err
		}
		report.DeletedCount = inboxCount
		if _, err := tx.ExecContext(ctx, `UPDATE archived_inbox_migration SET deleted_at = $2
			WHERE session_id = ANY($1) AND deleted_at IS NULL`, pq.Array(sessions), time.Now().UTC()); err != nil {
			return ArchivedInboxReport{}, err
		}
	}
	if err := tx.Commit(); err != nil {
		return ArchivedInboxReport{}, err
	}
	return report, nil
}
