package identitystore

import "github.com/google/uuid"

// IsOperatorIdentity reads the exact subject in the policy write transaction.
func (p *PolicyTx) IsOperatorIdentity(uid uuid.UUID) (bool, error) {
	row, err := p.q.LockIdentityByUID(p.ctx, uid)
	record, err := liveRecord(Record(row), err)
	return record.OidcIssuer != nil, err
}

// HasIneligibleAdminBinding checks every binding that names the set while policy changes are serialized.
func (p *PolicyTx) HasIneligibleAdminBinding(setUID uuid.UUID) (bool, error) {
	return p.q.HasIneligibleAdminBinding(p.ctx, setUID)
}
