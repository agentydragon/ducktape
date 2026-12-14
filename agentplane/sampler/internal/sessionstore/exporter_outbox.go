package sessionstore

import (
	"context"

	"github.com/agentydragon/ducktape/agentplane/sampler/historyexport"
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

func (s *Store) ExportSnapshot(ctx context.Context, sessionID string) (historyexport.Snapshot, error) {
	session, err := s.GetSession(ctx, sessionID, "")
	if err != nil {
		return historyexport.Snapshot{}, err
	}
	description, err := Describe(session)
	if err != nil {
		return historyexport.Snapshot{}, err
	}
	return historyexport.Snapshot{Description: description, SourceID: session.SourceID, Cursor: session.Cursor}, nil
}

func (s *Store) CurrentCursor(ctx context.Context, sessionID string) (uint64, error) {
	session, err := s.GetSession(ctx, sessionID, "")
	if err != nil {
		return 0, err
	}
	return session.Cursor, nil
}
