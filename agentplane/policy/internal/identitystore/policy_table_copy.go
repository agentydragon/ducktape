package identitystore

// copyPolicyTables rebuilds the per-kind tables from policy_object. A replica from before migration 49 wrote only
// policy_object, so the tables can lack its records, or hold ones it changed or deleted since. The policy lock keeps
// writers out meanwhile, and every writer since migration 49 keeps both shapes, so the tables then stay whole.
func copyPolicyTables(p *PolicyTx) error {
	if err := p.q.ClearPolicyTables(p.ctx); err != nil {
		return err
	}
	for _, kind := range []PolicyKind{Set, Credential, Binding} {
		records, err := objectPolicies(p.ctx, p.tx, kind)
		if err != nil {
			return err
		}
		for _, record := range records {
			truncateToMicroseconds(record)
			if err := p.writeTable(record, true); err != nil {
				return err
			}
		}
	}
	return nil
}
