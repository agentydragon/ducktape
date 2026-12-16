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

// Closed detached Sessions cannot reopen. Their claims expire at the next sync.
// Live Environments retain claims even across a reversible close.
const holdsClaim = "(environment_deleted_at IS NULL OR (retain_detached_input AND closed_at IS NULL))"

func (s *Store) ListOpenSessionClaims(ctx context.Context) ([]SessionClaim, error) {
	return s.sessionClaims(ctx, "WHERE "+holdsClaim)
}

// ListSandboxSessionClaims lists only Sessions that no longer need their claim. Call it after
// EndSandbox to release the claims of the Sessions that call ended.
func (s *Store) ListSandboxSessionClaims(ctx context.Context, sandboxUID string) ([]SessionClaim, error) {
	return s.sessionClaims(ctx, "WHERE sandbox_uid=$1 AND NOT "+holdsClaim, sandboxUID)
}

func (s *Store) sessionClaims(ctx context.Context, where string, args ...any) ([]SessionClaim, error) {
	rows, err := s.DB.QueryContext(ctx, `SELECT session_id, execution_identity_name, execution_identity_uid::text FROM session `+where, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var claims []SessionClaim
	for rows.Next() {
		claim := SessionClaim{Identity: &identitypb.Identity{}}
		if err := rows.Scan(&claim.SessionID, &claim.Identity.Name, &claim.Identity.Uid); err != nil {
			return nil, err
		}
		claims = append(claims, claim)
	}
	return claims, rows.Err()
}
