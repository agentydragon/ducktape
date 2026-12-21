package subscriptionstore

import (
	"context"
	"database/sql"
	"time"

	"github.com/agentydragon/ducktape/agentplane/github_observer/internal/sqlcdb"

	"github.com/agentydragon/ducktape/agentplane/github_observer/internal/transaction"
	"github.com/google/uuid"
)

// ScheduleSourceTx changes a subscription deadline, for reason, while its subscription is locked.
func (s *Store) ScheduleSourceTx(ctx context.Context, tx transaction.Tx, subscriptionID uuid.UUID, next *time.Time, reason DueReason) error {
	err := tx.Queries.ScheduleSource(ctx, sqlcdb.ScheduleSourceParams{
		ID:          subscriptionID,
		NextAttempt: scheduleTime(next),
		DueReason:   new(string(reason)),
	})
	return err
}

// GitHubSucceededTx projects the worker's effective CI filters in the existing checkpoint write.
func (s *Store) GitHubSucceededTx(ctx context.Context, tx transaction.Tx, subscriptionID uuid.UUID, next *time.Time, reason DueReason, at time.Time, drained bool, ciEvents []string) error {
	err := tx.Queries.GitHubSucceeded(ctx, sqlcdb.GitHubSucceededParams{
		ID:                    subscriptionID,
		NextAttempt:           scheduleTime(next),
		LastSuccessAt:         sql.NullTime{Time: at, Valid: true},
		GithubShadowCandidate: sql.NullBool{Bool: drained, Valid: true},
		GithubCiEvents:        ciEvents,
		DueReason:             new(string(reason)),
	})
	return err
}

func scheduleTime(p *time.Time) sql.NullTime {
	if p == nil {
		return sql.NullTime{}
	}
	return sql.NullTime{Time: *p, Valid: true}
}
