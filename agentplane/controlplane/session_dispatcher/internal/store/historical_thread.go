package store

import (
	"context"
	"database/sql"
	"errors"

	"github.com/agentydragon/ducktape/agentplane/controlplane/session_dispatcher/internal/sqlcdb"
	"github.com/lib/pq"
)

type HistoricalThread struct {
	SessionID string
	Archived  bool
	Version   int64
}

var ErrThreadIDInUse = errors.New("session_id already in use")

func threadIDConflict(err error) bool {
	var violation *pq.Error
	return errors.As(err, &violation) && violation.Constraint == "dispatcher_thread_id_pkey"
}

func (s *Store) SetHistoricalThreadArchived(ctx context.Context, id string, archived bool) (*HistoricalThread, error) {
	var thread sqlcdb.HistoricalThread
	err := s.transaction(ctx, func(_ *sql.Tx, q *sqlcdb.Queries) error {
		if err := sessionLock(ctx, q, id); err != nil {
			return err
		}
		var err error
		thread, err = q.GetHistoricalThread(ctx, id)
		switch {
		case errors.Is(err, sql.ErrNoRows):
			if !archived {
				return ErrNotFound
			}
			thread, err = q.InsertArchivedHistoricalThread(ctx, id)
			if threadIDConflict(err) {
				return ErrThreadIDInUse
			}
			return err
		case err != nil || thread.Archived == archived:
			return err
		default:
			thread, err = q.SetHistoricalThreadArchived(ctx, id, archived)
			return err
		}
	})
	if err != nil {
		return nil, err
	}
	return &HistoricalThread{SessionID: thread.SessionID, Archived: thread.Archived, Version: thread.Version}, nil
}

func (s *Store) ListHistoricalThreads(ctx context.Context, after string, limit int) ([]HistoricalThread, error) {
	return historicalThreads(s.q.ListHistoricalThreads(ctx, after, int32(limit)))
}

func (s *Store) HistoricalThreadsAfter(ctx context.Context, version int64) ([]HistoricalThread, error) {
	return historicalThreads(s.q.HistoricalThreadsAfter(ctx, version))
}

// HistoricalThreadWatchVersion is the highest historical thread version a watch may report.
func (s *Store) HistoricalThreadWatchVersion(ctx context.Context) (int64, error) {
	return s.q.HistoricalThreadWatchVersion(ctx)
}

func historicalThreads(rows []sqlcdb.HistoricalThread, err error) ([]HistoricalThread, error) {
	if err != nil {
		return nil, err
	}
	var threads []HistoricalThread
	for _, row := range rows {
		threads = append(threads, HistoricalThread{SessionID: row.SessionID, Archived: row.Archived, Version: row.Version})
	}
	return threads, nil
}
