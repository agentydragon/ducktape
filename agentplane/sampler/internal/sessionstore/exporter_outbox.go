package sessionstore

import (
	"context"
	"database/sql"

	"github.com/agentydragon/ducktape/agentplane/postgres"

	"github.com/agentydragon/ducktape/agentplane/sampler/historyexport"
	"github.com/agentydragon/ducktape/agentplane/sampler/protocol"
)

// ExportBacklog is the number of Sessions and journal entries still awaiting
// a completed History snapshot for one destination.
type ExportBacklog struct {
	PendingSessions int64
	PendingEntries  int64
}

// HistoryExportBacklog returns aggregate journal backlog without exposing
// Session IDs as metric labels. Each Sampler replica reads the same database,
// so consumers must deduplicate these gauges across replicas.
func (s *Store) HistoryExportBacklog(ctx context.Context, target string) (ExportBacklog, error) {
	if target == "" {
		return ExportBacklog{}, nil
	}
	ctx, cancel := context.WithTimeout(ctx, s.operationTimeout)
	defer cancel()
	var backlog ExportBacklog
	err := s.db.QueryRowContext(ctx, `SELECT
		COUNT(*) FILTER (WHERE pending_entries > 0), COALESCE(SUM(pending_entries), 0)::bigint
		FROM (
			SELECT GREATEST(ss.cursor - COALESCE(cp.cursor, 0), 0)::bigint AS pending_entries
			FROM sampler_session ss
			LEFT JOIN sampler_export_checkpoint cp ON cp.session_id=ss.id AND cp.destination=$1
		) pending`, target).Scan(&backlog.PendingSessions, &backlog.PendingEntries)
	return backlog, err
}

// PendingSessions includes outstanding handoffs even when a peer has completed the snapshot.
func (s *Store) PendingSessions(ctx context.Context, target, after string, limit int, reconcile bool) ([]historyexport.PendingSession, error) {
	ctx, cancel := context.WithTimeout(ctx, s.operationTimeout)
	defer cancel()
	if limit <= 0 || limit > 4096 {
		return nil, protocol.ErrInvalid
	}
	rows, err := s.db.QueryContext(ctx, `SELECT ss.id, GREATEST(ss.cursor - COALESCE(cp.cursor, 0), 0),
		    CASE WHEN cp.cursor > 0 AND NOT ss.blocked THEN COALESCE(ss.active_turn, '') ELSE '' END
		FROM sampler_session ss
		LEFT JOIN sampler_export_checkpoint cp ON cp.session_id=ss.id AND cp.destination=$1
		WHERE ss.id>$2 AND (cp.cursor IS NULL OR cp.cursor<ss.cursor
			OR ($5 AND EXISTS (SELECT 1 FROM sampler_journal_protection p WHERE p.session_id=ss.id AND p.reclaimed_through>0))
			OR ($4 AND EXISTS (SELECT 1 FROM sampler_http_body b WHERE b.session_id=ss.id AND b.destination=$1)))
		ORDER BY ss.id LIMIT $3`, target, after, limit, target == s.httpBodyReleaseTarget && target != "", reconcile)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var sessions []historyexport.PendingSession
	for rows.Next() {
		var session historyexport.PendingSession
		if err := rows.Scan(&session.ID, &session.Entries, &session.CoalesceTurn); err != nil {
			return nil, err
		}
		sessions = append(sessions, session)
	}
	return sessions, rows.Err()
}

func (s *Store) ExportSnapshot(ctx context.Context, sessionID string) (historyexport.Snapshot, error) {
	ctx, cancel := context.WithTimeout(ctx, s.operationTimeout)
	defer cancel()
	var result historyexport.Snapshot
	err := postgres.ReadTransaction(ctx, s.db, postgres.SnapshotOptions(), func(tx *sql.Tx) error {
		session, err := getSession(ctx, tx, sessionID, "")
		if err != nil {
			return err
		}
		description, err := Describe(session)
		if err != nil {
			return err
		}
		bounds, err := readJournalBounds(ctx, tx, sessionID)
		if err != nil {
			return err
		}
		result = historyexport.Snapshot{Description: description, SourceID: session.SourceID, Cursor: session.Cursor, ReclaimedThrough: bounds.floor}
		if bounds.floor > 0 {
			var destination string
			if err := tx.QueryRowContext(ctx, `SELECT destination FROM sampler_journal_protection WHERE session_id=$1`, sessionID).Scan(&destination); err != nil {
				return err
			}
			state, err := readJournalProtectionState(ctx, tx, sessionID, destination)
			if err != nil {
				return err
			}
			if err := state.validate(destination); err != nil {
				return err
			}
			result.Pin = &historyexport.JournalPin{Destination: destination, StoreID: state.storeID.UUID.String(), Binding: state.binding}
			if state.checkpoint == session.Cursor {
				// Reconciliation of an idle Session needs only the service identity.
				err := tx.QueryRowContext(ctx, `SELECT NOT EXISTS (SELECT FROM sampler_http_body WHERE session_id=$1 AND destination=$2)`,
					sessionID, destination).Scan(&result.ProtectionOnly)
				if err != nil {
					return err
				}
			}
		}
		return nil
	})
	return result, err
}

func (s *Store) CurrentCursor(ctx context.Context, sessionID string) (uint64, error) {
	session, err := s.GetSession(ctx, sessionID, "")
	if err != nil {
		return 0, err
	}
	return session.Cursor, nil
}
