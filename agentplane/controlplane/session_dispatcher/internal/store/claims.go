package store

import (
	"context"

	identitypb "github.com/agentydragon/ducktape/agentplane/proto/identity"
)

// SessionClaim is a Session and the exact Identity incarnation it executes as: what PolicyService holds a claim on
// while the Session is open.
type SessionClaim struct {
	SessionID string
	Identity  *identitypb.Identity
}

// ListOpenSessionClaims lists the Sessions that hold a claim. Closed detached Sessions cannot reopen: their
// claims expire at the next sync. Live Environments retain claims even across a reversible close.
func (s *Store) ListOpenSessionClaims(ctx context.Context) ([]SessionClaim, error) {
	rows, err := s.q.ListOpenSessionClaims(ctx)
	if err != nil {
		return nil, err
	}
	var claims []SessionClaim
	for _, row := range rows {
		claims = append(claims, SessionClaim{SessionID: row.SessionID, Identity: &identitypb.Identity{Name: row.ExecutionIdentityName, Uid: row.ExecutionIdentityUID}})
	}
	return claims, nil
}

// ListEnvironmentSessionClaims lists only Sessions that no longer need their claim. Call it after
// EndEnvironment to release the claims of the Sessions that call ended.
func (s *Store) ListEnvironmentSessionClaims(ctx context.Context, environmentUID string) ([]SessionClaim, error) {
	rows, err := s.q.ListEnvironmentSessionClaims(ctx, environmentUID)
	if err != nil {
		return nil, err
	}
	var claims []SessionClaim
	for _, row := range rows {
		claims = append(claims, SessionClaim{SessionID: row.SessionID, Identity: &identitypb.Identity{Name: row.ExecutionIdentityName, Uid: row.ExecutionIdentityUID}})
	}
	return claims, nil
}
