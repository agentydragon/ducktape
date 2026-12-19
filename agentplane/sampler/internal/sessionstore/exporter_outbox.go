package sessionstore

import (
	"context"
	"database/sql"
	"errors"
	"log/slog"
	"time"

	"github.com/agentydragon/ducktape/agentplane/eventblock"
	"github.com/agentydragon/ducktape/agentplane/postgres"
	"github.com/agentydragon/ducktape/agentplane/sampler/historyexport"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/exportmetrics"
	"github.com/agentydragon/ducktape/agentplane/sampler/protocol"
)

// HistoryExportBacklog returns aggregate journal backlog without exposing
// Session IDs as metric labels. Each Sampler replica reads the same database,
// so consumers must deduplicate these gauges across replicas.
func (s *Store) HistoryExportBacklog(ctx context.Context, target string) (exportmetrics.Backlog, error) {
	if target == "" {
		return exportmetrics.Backlog{}, nil
	}
	ctx, cancel := context.WithTimeout(ctx, s.operationTimeout)
	defer cancel()
	// Timestamps live inside EventEntry. Fetch just checkpoint+1 per pending
	// Session in the same snapshot as the counts, even when that cursor is
	// inside a packed block. Bound both lookups by their primary keys.
	rows, err := s.db.QueryContext(ctx, `WITH pending AS (
		SELECT ss.id, ss.cursor - COALESCE(cp.cursor, 0) AS depth, COALESCE(cp.cursor, 0) + 1 AS next_seq
		FROM sampler_session ss
		LEFT JOIN sampler_export_checkpoint cp ON cp.session_id = ss.id AND cp.destination = $1
		WHERE ss.cursor > COALESCE(cp.cursor, 0)
	)
	SELECT p.depth, p.next_seq, head.first_seq, head.last_seq, head.payload
	FROM pending p LEFT JOIN LATERAL (
		SELECT sequence, sequence, entry FROM sampler_event
		WHERE session_id = p.id AND sequence = p.next_seq
		UNION ALL
		SELECT first_sequence, last_sequence, payload FROM sampler_event_block
		WHERE session_id = p.id AND first_sequence BETWEEN p.next_seq - $2 AND p.next_seq
			AND last_sequence >= p.next_seq
		LIMIT 1
	) head(first_seq, last_seq, payload) ON true`, target, eventblock.MaxEntries-1)
	if err != nil {
		return exportmetrics.Backlog{}, err
	}
	defer rows.Close()
	var backlog exportmetrics.Backlog
	var ageErr error
	for rows.Next() {
		var pending int64
		var cursor uint64
		var first, last sql.NullInt64
		var wire []byte
		if err := rows.Scan(&pending, &cursor, &first, &last, &wire); err != nil {
			return exportmetrics.Backlog{}, err
		}
		backlog.PendingSessions++
		backlog.PendingEntries += pending
		if ageErr == nil {
			var at time.Time
			at, ageErr = exportHeadTime(cursor, first, last, wire)
			if backlog.OldestPendingAt.IsZero() || at.Before(backlog.OldestPendingAt) {
				backlog.OldestPendingAt = at
			}
		}
	}
	if ageErr != nil {
		// Keep the depth gauges available, but never present a partial minimum.
		slog.WarnContext(ctx, "cannot sample oldest History export age", "error", ageErr)
		backlog.OldestPendingAt = time.Time{}
	}
	return backlog, rows.Err()
}

func exportHeadTime(cursor uint64, first, last sql.NullInt64, wire []byte) (time.Time, error) {
	if !first.Valid {
		return time.Time{}, errors.New("missing journal entry at export head")
	}
	if first.Int64 != last.Int64 || eventblock.IsBlock(wire) {
		frames, _, err := decodeJournalBlock(wire, uint64(first.Int64), uint64(last.Int64))
		if err != nil {
			return time.Time{}, err
		}
		wire = frames[cursor-uint64(first.Int64)]
	}
	entry, err := decodeJournalEvent(wire, cursor)
	if err != nil {
		return time.Time{}, err
	}
	at := entry.GetEvent().GetAt()
	if err := at.CheckValid(); err != nil {
		return time.Time{}, err
	}
	return at.AsTime(), nil
}

// PendingSessions also checks idle reclaimed Sessions during reconciliation.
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
			OR ($4 AND EXISTS (SELECT 1 FROM sampler_journal_protection p WHERE p.session_id=ss.id AND p.reclaimed_through>0)))
		ORDER BY ss.id LIMIT $3`, target, after, limit, reconcile)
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
				result.ProtectionOnly = true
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
