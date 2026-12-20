package identitystore

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"fmt"

	"github.com/agentydragon/ducktape/agentplane/postgres"
)

// Migration 25 handles the old generated grant shape only. A wrong name can
// make a live UID inert, so check every pair under the policy writer lock.
func retireGrantNames(ctx context.Context, tx *sql.Tx) error {
	if _, err := tx.ExecContext(ctx, "SELECT revision FROM identity_revision FOR UPDATE"); err != nil {
		return err
	}
	rows, err := tx.QueryContext(ctx, `SELECT `+policyColumns+` FROM policy_object p
		WHERE p.kind = 'PolicyBinding' AND p.identity_owned
		  AND p.identity_uid <> '00000000-0000-0000-0000-000000000000'
		  AND p.object #>> '{metadata,labels,agentplane.allegedly.works/identity-uid}' = p.identity_uid::text
		  AND p.object #>> '{spec,subject,identity,uid}' = p.identity_uid::text
		  AND EXISTS (SELECT FROM identity i WHERE i.uid = p.identity_uid AND i.deleted_at IS NULL
		              AND i.name = p.object #>> '{spec,subject,identity,name}')
		  AND NOT EXISTS (SELECT FROM policy_create_key k WHERE k.record_uid = p.uid)
		  AND json_array_length(p.object #> '{spec,policySetRefs}') > 0
		  AND NOT EXISTS (
		      SELECT FROM json_array_elements(p.object #> '{spec,policySetRefs}') ref
		      WHERE NOT EXISTS (
		          SELECT FROM policy_object s WHERE s.kind = 'PolicySet'
		            AND s.name = ref->>'name' AND s.uid::text = ref->>'uid'
		            AND s.uid <> '00000000-0000-0000-0000-000000000000'
		      )
		  )`)
	if err != nil {
		return err
	}
	defer rows.Close()
	var grants []PolicyRecord
	for rows.Next() {
		record, err := scanPolicy(rows)
		if err != nil {
			return err
		}
		grants = append(grants, record)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	writer := &PolicyTx{ctx: ctx, tx: tx}
	for _, record := range grants {
		doc, err := withoutGrantNames(record.Object)
		if err != nil {
			return fmt.Errorf("remove names from grant %q: %w", record.Name, err)
		}
		record.Object = doc
		if err := writer.Update(&record); err != nil {
			return err
		}
	}
	if writer.revision != 0 {
		return postgres.Notify(ctx, tx, PoliciesChannel, "")
	}
	return nil
}

func withoutGrantNames(raw json.RawMessage) (json.RawMessage, error) {
	var object, spec, subject, identity rawPolicyObject
	if err := json.Unmarshal(raw, &object); err != nil {
		return nil, err
	}
	if err := object.decodeField("spec", &spec); err != nil {
		return nil, err
	}
	if err := spec.decodeField("subject", &subject); err != nil {
		return nil, err
	}
	if err := subject.decodeField("identity", &identity); err != nil {
		return nil, err
	}
	delete(identity, "name")
	subject["identity"] = identity.encode()
	spec["subject"] = subject.encode()
	var refs []rawPolicyObject
	if err := spec.decodeField("policySetRefs", &refs); err != nil {
		return nil, err
	}
	encoded := make([][]byte, len(refs))
	for i, ref := range refs {
		delete(ref, "name")
		encoded[i] = ref.encode()
	}
	spec["policySetRefs"] = append(append([]byte{'['}, bytes.Join(encoded, []byte(","))...), ']')
	object["spec"] = spec.encode()
	return object.encode(), nil
}
