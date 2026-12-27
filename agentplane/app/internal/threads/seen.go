package threads

import (
	"context"

	"github.com/agentydragon/ducktape/agentplane/app/internal/sqlcdb"
	"github.com/agentydragon/ducktape/agentplane/postgres"
)

const PreferenceChannel = "agentplane_thread_preferences"

// Notify only on a committed change, including when two tabs report the same checkpoint.
func (s *Store) writePreference(ctx context.Context, op Operator, write func(*sqlcdb.Queries) (int64, error)) error {
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	n, err := write(sqlcdb.New(tx))
	if err != nil {
		return err
	}
	if n != 0 {
		if err := postgres.Notify(ctx, tx, PreferenceChannel, OperatorKey(op)); err != nil {
			return err
		}
	}
	return tx.Commit()
}

// An older tab or a retried write must never move a reader backwards.
func (s *Store) AdvanceThreadSeen(ctx context.Context, scope OperatorScope, change int64) error {
	return s.writePreference(ctx, scope.Operator, func(q *sqlcdb.Queries) (int64, error) {
		return q.AdvanceThreadSeen(ctx, sqlcdb.AdvanceThreadSeenParams{
			OperatorIssuer: scope.Issuer, OperatorSubject: scope.Subject,
			ThreadID: scope.ThreadID, SeenChange: change,
		})
	})
}

type ThreadPreference struct {
	SeenChange int64
	Title      string
}

func (s *Store) SetThreadTitle(ctx context.Context, scope OperatorScope, title string) error {
	return s.writePreference(ctx, scope.Operator, func(q *sqlcdb.Queries) (int64, error) {
		return q.SetThreadTitle(ctx, sqlcdb.SetThreadTitleParams{
			OperatorIssuer: scope.Issuer, OperatorSubject: scope.Subject,
			ThreadID: scope.ThreadID, Title: title,
		})
	})
}

func (s *Store) ThreadPreferences(ctx context.Context, operator Operator) (map[string]ThreadPreference, error) {
	rows, err := sqlcdb.New(s.db).ThreadPreferences(ctx, operator.Issuer, operator.Subject)
	if err != nil {
		return nil, err
	}
	prefs := make(map[string]ThreadPreference, len(rows))
	for _, row := range rows {
		prefs[row.ThreadID.String()] = ThreadPreference{SeenChange: row.SeenChange, Title: row.Title}
	}
	return prefs, nil
}
