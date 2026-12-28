package store

import (
	"context"
	"database/sql"
	"errors"

	"github.com/agentydragon/ducktape/agentplane/controlplane/session_dispatcher/internal/sqlcdb"
	"github.com/lib/pq"
)

type HistoricalSession struct {
	SessionID string
	Archived  bool
	Version   int64
}

var ErrSessionIDInUse = errors.New("session_id already in use")

func sessionIDConflict(err error) bool {
	var violation *pq.Error
	return errors.As(err, &violation) && violation.Constraint == "dispatcher_thread_id_pkey"
}

func (s *Store) SetHistoricalSessionArchived(ctx context.Context, id string, archived bool) (*HistoricalSession, error) {
	var session sqlcdb.HistoricalSession
	err := s.transaction(ctx, func(_ *sql.Tx, q *sqlcdb.Queries) error {
		if err := sessionLock(ctx, q, id); err != nil {
			return err
		}
		var err error
		session, err = q.GetHistoricalSession(ctx, id)
		switch {
		case errors.Is(err, sql.ErrNoRows):
			if !archived {
				return ErrNotFound
			}
			session, err = q.InsertArchivedHistoricalSession(ctx, id)
			if sessionIDConflict(err) {
				return ErrSessionIDInUse
			}
			return err
		case err != nil || session.Archived == archived:
			return err
		default:
			session, err = q.SetHistoricalSessionArchived(ctx, id, archived)
			return err
		}
	})
	if err != nil {
		return nil, err
	}
	return &HistoricalSession{SessionID: session.SessionID, Archived: session.Archived, Version: session.Version}, nil
}

func (s *Store) ListHistoricalSessions(ctx context.Context, after string, limit int) ([]HistoricalSession, error) {
	return historicalSessions(s.q.ListHistoricalSessions(ctx, after, int32(limit)))
}

func (s *Store) HistoricalSessionsAfter(ctx context.Context, version int64) ([]HistoricalSession, error) {
	return historicalSessions(s.q.HistoricalSessionsAfter(ctx, version))
}

// HistoricalSessionWatchVersion is the highest historical session version a watch may report.
func (s *Store) HistoricalSessionWatchVersion(ctx context.Context) (int64, error) {
	return s.q.HistoricalSessionWatchVersion(ctx)
}

func historicalSessions(rows []sqlcdb.HistoricalSession, err error) ([]HistoricalSession, error) {
	if err != nil {
		return nil, err
	}
	var sessions []HistoricalSession
	for _, row := range rows {
		sessions = append(sessions, HistoricalSession{SessionID: row.SessionID, Archived: row.Archived, Version: row.Version})
	}
	return sessions, nil
}
