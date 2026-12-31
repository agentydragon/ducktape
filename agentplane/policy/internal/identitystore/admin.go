package identitystore

import (
	"context"

	"github.com/agentydragon/ducktape/agentplane/policy/internal/sqlcdb"
	"github.com/google/uuid"
)

// HasOIDCLogin checks the exact subject in the policy write transaction.
func (p *PolicyTx) HasOIDCLogin(uid uuid.UUID) (bool, error) {
	row, err := p.q.LockIdentityByUID(p.ctx, uid)
	record, err := liveRecord(identityRow(row), err)
	return record.OidcLogin != nil, err
}

// HasIneligibleAdminBinding checks every binding that names the set while policy changes are serialized.
func (p *PolicyTx) HasIneligibleAdminBinding(setUID uuid.UUID) (bool, error) {
	return p.q.HasIneligibleAdminBinding(p.ctx, setUID)
}

// ActiveOIDCIdentityPolicySets resolves the exact sets granted by live bindings to a live
// Identity with an OIDC login. One statement sees a consistent view without a policy watch.
func (s *Store) ActiveOIDCIdentityPolicySets(ctx context.Context, uid uuid.UUID) ([]PolicyRecord, error) {
	rows, err := sqlcdb.New(s.db).ActiveOIDCIdentityPolicySets(ctx, uid)
	return each(rows, err, setRecord)
}
