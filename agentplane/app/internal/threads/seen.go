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

func (s *Store) ThreadSeen(ctx context.Context, operator Operator, ids []uuid.UUID) (map[string]int64, error) {
	rows, err := sqlcdb.New(s.db).ThreadSeen(ctx, operator.Issuer, operator.Subject, ids)
	if err != nil {
		return nil, err
	}
	seen := make(map[string]int64, len(rows))
	for _, row := range rows {
		seen[row.ThreadID.String()] = row.SeenChange
	}
	return seen, nil
}
