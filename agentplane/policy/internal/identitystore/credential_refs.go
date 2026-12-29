package identitystore

import (
	"context"
	"database/sql"
	"errors"
	"fmt"

	"github.com/agentydragon/ducktape/agentplane/canonicaluuid"
	resourcepb "github.com/agentydragon/ducktape/agentplane/policy/api/resourcev1"
	"github.com/agentydragon/ducktape/agentplane/policy/grants"
	recordspb "github.com/agentydragon/ducktape/agentplane/policy/internal/identitystore/records"
	"github.com/pressly/goose/v3"
)

var ErrCredentialReference = errors.New("EgressCredential reference could not be resolved")

// CheckPolicySetCredentials checks new UIDs under the transaction protecting the
// catalog. A retained pin can remain stale; a same-name replacement never satisfies it.
func (p *PolicyTx) CheckPolicySetCredentials(spec, previous *resourcepb.PolicySetSpec) error {
	checked := make(map[string]bool)
	for _, rule := range previous.GetGrants() {
		if ref := grants.Credential(rule); ref != nil {
			checked[ref.Uid] = true
		}
	}
	for _, rule := range spec.GetGrants() {
		ref := grants.Credential(rule)
		if ref == nil {
			continue
		}
		uid, err := canonicaluuid.ParseCanonical(ref.Uid)
		if err != nil {
			return fmt.Errorf("%w: invalid UID", ErrCredentialReference)
		}
		key := ref.Uid
		if checked[key] {
			continue
		}
		_, err = p.PolicyByUID(Credential, uid)
		if err != nil && !errors.Is(err, ErrPolicyNotFound) {
			return err
		}
		if err != nil {
			return fmt.Errorf("%w: UID %s is not current", ErrCredentialReference, ref.Uid)
		}
		checked[key] = true
	}
	return nil
}

var credentialUIDs = goose.NewGoMigration(45, &goose.GoFunc{RunTx: migrateCredentialUIDs}, nil)

// Remove only the retired name. Never infer a UID from a live name: even a
// deleted or unresolved pin must stay unavailable after migration.
func migrateCredentialUIDs(ctx context.Context, tx *sql.Tx) error {
	rows, err := tx.QueryContext(ctx, "SELECT uid::text, name FROM policy_object WHERE kind='EgressCredential' FOR SHARE")
	if err != nil {
		return err
	}
	defer rows.Close()
	live := map[string]string{}
	for rows.Next() {
		var uid, name string
		if err := rows.Scan(&uid, &name); err != nil {
			return err
		}
		live[uid] = name
	}
	if err := rows.Err(); err != nil {
		return err
	}
	return rewritePolicySets(ctx, tx, func(set *recordspb.PolicySet) (bool, error) {
		changed := false
		for _, rule := range set.GetSpec().GetGrants() {
			ref := grants.Credential(rule)
			if ref == nil || len(ref.ProtoReflect().GetUnknown()) == 0 {
				continue
			}
			fields, err := retiredFields(ref.ProtoReflect().GetUnknown(), 1)
			if err != nil || len(fields[1]) != 1 {
				return false, errors.New("unexpected credential reference fields")
			}
			if name, ok := live[ref.Uid]; ok && name != fields[1][0] {
				return false, errors.New("credential name contradicts pinned UID")
			}
			ref.ProtoReflect().SetUnknown(nil)
			changed = true
		}
		return changed, nil
	})
}
