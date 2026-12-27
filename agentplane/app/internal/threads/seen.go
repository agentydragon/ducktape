package threads

import (
	"context"

	"github.com/agentydragon/ducktape/agentplane/app/internal/sqlcdb"
	"github.com/google/uuid"
)

// An older tab or a retried write must never move a reader backwards.
func (s *Store) AdvanceThreadSeen(ctx context.Context, scope OperatorScope, change int64) error {
	return sqlcdb.New(s.db).AdvanceThreadSeen(ctx, sqlcdb.AdvanceThreadSeenParams{
		OperatorIssuer: scope.Issuer, OperatorSubject: scope.Subject,
		ThreadID: scope.ThreadID, SeenChange: change,
	})
}

type ThreadPreference struct {
	SeenChange int64
	Title      string
}

func (s *Store) SetThreadTitle(ctx context.Context, scope OperatorScope, title string) error {
	return sqlcdb.New(s.db).SetThreadTitle(ctx, sqlcdb.SetThreadTitleParams{
		OperatorIssuer: scope.Issuer, OperatorSubject: scope.Subject,
		ThreadID: scope.ThreadID, Title: title,
	})
}

func (s *Store) ThreadPreferences(ctx context.Context, operator Operator, ids []uuid.UUID) (map[string]ThreadPreference, error) {
	rows, err := sqlcdb.New(s.db).ThreadPreferences(ctx, operator.Issuer, operator.Subject, ids)
	if err != nil {
		return nil, err
	}
	prefs := make(map[string]ThreadPreference, len(rows))
	for _, row := range rows {
		prefs[row.ThreadID.String()] = ThreadPreference{SeenChange: row.SeenChange, Title: row.Title}
	}
	return prefs, nil
}
