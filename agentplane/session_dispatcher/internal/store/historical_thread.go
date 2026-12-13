package store

import (
	"context"
	"database/sql"
	"errors"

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
	thread := HistoricalThread{SessionID: id}
	err := transaction(ctx, s.DB, func(tx *sql.Tx) error {
		if err := sessionLock(ctx, tx, id); err != nil {
			return err
		}
		err := tx.QueryRowContext(ctx, "SELECT archived, version FROM historical_thread WHERE session_id=$1", id).Scan(&thread.Archived, &thread.Version)
		switch {
		case errors.Is(err, sql.ErrNoRows):
			if !archived {
				return ErrNotFound
			}
			err = tx.QueryRowContext(ctx, "INSERT INTO historical_thread (session_id, archived) VALUES ($1, true) RETURNING archived, version", id).Scan(&thread.Archived, &thread.Version)
			if threadIDConflict(err) {
				return ErrThreadIDInUse
			}
			return err
		case err != nil || thread.Archived == archived:
			return err
		default:
			return tx.QueryRowContext(ctx, "UPDATE historical_thread SET archived=$2 WHERE session_id=$1 RETURNING archived, version", id, archived).Scan(&thread.Archived, &thread.Version)
		}
	})
	if err != nil {
		return nil, err
	}
	return &thread, nil
}

func (s *Store) ListHistoricalThreads(ctx context.Context, after string, limit int) ([]HistoricalThread, error) {
	return s.historicalThreads(ctx, "SELECT session_id, archived, version FROM historical_thread WHERE session_id > $1 ORDER BY session_id LIMIT $2", after, limit)
}

func (s *Store) HistoricalThreadsAfter(ctx context.Context, version int64) ([]HistoricalThread, error) {
	return s.historicalThreads(ctx, "SELECT session_id, archived, version FROM historical_thread WHERE version > $1 ORDER BY version LIMIT 100", version)
}

func (s *Store) historicalThreads(ctx context.Context, query string, args ...any) ([]HistoricalThread, error) {
	rows, err := s.DB.QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var threads []HistoricalThread
	for rows.Next() {
		var thread HistoricalThread
		if err := rows.Scan(&thread.SessionID, &thread.Archived, &thread.Version); err != nil {
			return nil, err
		}
		threads = append(threads, thread)
	}
	return threads, rows.Err()
}
