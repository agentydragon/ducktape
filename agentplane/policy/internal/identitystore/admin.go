package identitystore

import "github.com/google/uuid"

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
