package store

import (
	"context"
)

const SessionNotifyChannel = "agentplane_dispatcher_session"

func (s *Store) SessionsAfter(ctx context.Context, version int64, caller Caller) ([]*Session, error) {
	scope := ScopeOf(caller)
	rows, err := s.q.SessionsAfterVersion(ctx, version, scope.Privileged, scope.UIDs)
	if err != nil {
		return nil, err
	}
	return sessionsFrom(rows)
}

// SessionsWatchVersion is the highest Session version a watch may report.
func (s *Store) SessionsWatchVersion(ctx context.Context) (int64, error) {
	return s.q.SessionsWatchVersion(ctx)
}
