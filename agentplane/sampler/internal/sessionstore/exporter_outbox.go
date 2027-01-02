package sessionstore

import (
	"context"
	"database/sql"

	"github.com/agentydragon/ducktape/agentplane/postgres"
	"github.com/agentydragon/ducktape/agentplane/sampler/historyexport"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/sqlcdb"
	"github.com/agentydragon/ducktape/agentplane/sampler/protocol"
)

// ExportBacklog is the number of Sessions and journal entries still awaiting
// a completed History snapshot for one destination.
type ExportBacklog struct {
	PendingSessions int64
	PendingEntries  int64
}

// PendingSessionsByID checks only the committed Sessions named by wakeups.
func (s *Store) PendingSessionsByID(ctx context.Context, target string, ids []string) ([]historyexport.PendingSession, error) {
	ctx, cancel := context.WithTimeout(ctx, s.operationTimeout)
	defer cancel()
	rows, err := sqlcdb.New(s.db).PendingExportSessionsByID(ctx, target, ids)
	if err != nil {
		return nil, err
	}
	sessions := make([]historyexport.PendingSession, 0, len(rows))
	for _, row := range rows {
		sessions = append(sessions, historyexport.PendingSession{ID: row.ID, Entries: int(row.Entries), CoalesceTurn: row.CoalesceTurn})
	}
	return sessions, nil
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
	row, err := sqlcdb.New(s.db).ExportBacklog(ctx, target)
	backlog.PendingSessions, backlog.PendingEntries = row.PendingSessions, row.PendingEntries
	return backlog, err
}

// PendingSessions also checks idle reclaimed Sessions during reconciliation.
func (s *Store) PendingSessions(ctx context.Context, target, after string, limit int, reconcile bool) ([]historyexport.PendingSession, error) {
	ctx, cancel := context.WithTimeout(ctx, s.operationTimeout)
	defer cancel()
	if limit <= 0 || limit > 4096 {
		return nil, protocol.ErrInvalid
	}
	rows, err := sqlcdb.New(s.db).PendingExportSessions(ctx, sqlcdb.PendingExportSessionsParams{
		Destination: target, After: after, Reconcile: reconcile, RowLimit: int32(limit),
	})
	if err != nil {
		return nil, err
	}
	var sessions []historyexport.PendingSession
	for _, row := range rows {
		sessions = append(sessions, historyexport.PendingSession{ID: row.ID, Entries: int(row.Entries), CoalesceTurn: row.CoalesceTurn})
	}
	return sessions, nil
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
			destination, err := sqlcdb.New(tx).JournalProtectionDestination(ctx, sessionID)
			if err != nil {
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
