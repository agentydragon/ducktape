package sessionstore

import (
	"context"
	"database/sql"
	"errors"
	"log/slog"
	"time"

	"github.com/agentydragon/ducktape/agentplane/journal/eventblock"
	"github.com/agentydragon/ducktape/agentplane/postgres"
	"github.com/agentydragon/ducktape/agentplane/sampler/historyexport"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/exportmetrics"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/sqlcdb"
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
	rows, err := sqlcdb.New(s.db).ExportBacklog(ctx, int64(eventblock.MaxEntries-1), target)
	if err != nil {
		return exportmetrics.Backlog{}, err
	}
	var backlog exportmetrics.Backlog
	var ageErr error
	for _, row := range rows {
		backlog.PendingSessions++
		backlog.PendingEntries += row.Depth
		if ageErr == nil {
			at, err := exportHeadTime(s.eventBlockProfile.ReadLimits, uint64(row.NextSeq), row.FirstSeq, row.LastSeq, row.Payload)
			ageErr = err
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
	return backlog, nil
}

func exportHeadTime(readLimits blockReadLimits, cursor uint64, first, last int64, wire []byte) (time.Time, error) {
	if first == 0 || last == 0 || wire == nil {
		return time.Time{}, errors.New("missing journal entry at export head")
	}
	if first != last || eventblock.IsBlock(wire) {
		frames, _, err := decodeJournalBlock(readLimits, wire, uint64(first), uint64(last))
		if err != nil {
			return time.Time{}, err
		}
		wire = frames[cursor-uint64(first)]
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
