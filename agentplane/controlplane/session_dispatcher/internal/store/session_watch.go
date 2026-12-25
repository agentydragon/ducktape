package store

import (
	"context"

	"github.com/agentydragon/ducktape/agentplane/controlplane/session_dispatcher/internal/sqlcdb"
)

const SessionNotifyChannel = "agentplane_dispatcher_session"

func (s *Store) SessionsAfter(ctx context.Context, version int64, caller Caller) ([]*Session, error) {
	scope := ScopeOf(caller)
	rows, err := s.q.SessionsAfterVersion(ctx, sqlcdb.SessionsAfterVersionParams{
		AfterVersion: version, Privileged: scope.Privileged, OwnerNames: scope.Names, OwnerUids: scope.UIDs,
	})
	if err != nil {
		return nil, err
	}
	return sessionsFrom(rows)
}

// SessionsWatchVersion is the highest Session version a watch may report.
func (s *Store) SessionsWatchVersion(ctx context.Context) (int64, error) {
	return s.q.SessionsWatchVersion(ctx)
}
