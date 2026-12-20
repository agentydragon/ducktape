package identitystore

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"fmt"

	"github.com/agentydragon/ducktape/agentplane/postgres"
	"github.com/google/uuid"
)

// Migration 25 handles the old generated grant shape only. A wrong name can
// make a live UID inert, so check every pair under the policy writer lock.
func retireGrantNames(ctx context.Context, tx *sql.Tx) error {
	return migrateGrantNames(ctx, tx, false)
}

// Migration 26 keeps the original name and UID of a missing set. Its live
// siblings still grant independently, so they can shed their verified names.
func retireMixedGrantNames(ctx context.Context, tx *sql.Tx) error {
	return migrateGrantNames(ctx, tx, true)
}

func migrateGrantNames(ctx context.Context, tx *sql.Tx, mixed bool) error {
	if _, err := tx.ExecContext(ctx, "SELECT revision FROM identity_revision FOR UPDATE"); err != nil {
		return err
	}
	query := `SELECT ` + policyColumns + ` FROM policy_object p
		WHERE p.kind = 'PolicyBinding' AND p.identity_owned
		  AND p.identity_uid <> '00000000-0000-0000-0000-000000000000'
		  AND p.object #>> '{metadata,labels,agentplane.allegedly.works/identity-uid}' = p.identity_uid::text
		  AND p.object #>> '{spec,subject,identity,uid}' = p.identity_uid::text
		  AND EXISTS (SELECT FROM identity i WHERE i.uid = p.identity_uid AND i.deleted_at IS NULL
		              AND i.name = p.object #>> '{spec,subject,identity,name}')
		  AND NOT EXISTS (SELECT FROM policy_create_key k WHERE k.record_uid = p.uid)
		  AND json_array_length(p.object #> '{spec,policySetRefs}') > 0`
	var sets, names map[string]string
	if mixed {
		live, err := referenceCatalog(ctx, tx)
		if err != nil {
			return err
		}
		sets = live[Set]
		names = make(map[string]string, len(sets))
		for name, uid := range sets {
			names[uid] = name
		}
	} else {
		query += ` AND NOT EXISTS (
		      SELECT FROM json_array_elements(p.object #> '{spec,policySetRefs}') ref
		      WHERE NOT EXISTS (
		          SELECT FROM policy_object s WHERE s.kind = 'PolicySet'
		            AND s.name = ref->>'name' AND s.uid::text = ref->>'uid'
		            AND s.uid <> '00000000-0000-0000-0000-000000000000'
		      )
		  )`
	}
	return rewritePolicies(ctx, tx, query, func(doc json.RawMessage) (json.RawMessage, error) {
		return withoutGrantNames(doc, sets, names)
	})
}

func rewritePolicies(ctx context.Context, tx *sql.Tx, query string, rewrite func(json.RawMessage) (json.RawMessage, error)) error {
	rows, err := tx.QueryContext(ctx, query)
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
		doc, err := rewrite(record.Object)
		if err != nil {
			return fmt.Errorf("rewrite policy %q: %w", record.Name, err)
		}
		if doc == nil {
			continue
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

func withoutGrantNames(raw json.RawMessage, sets, names map[string]string) (json.RawMessage, error) {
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
	var refs []json.RawMessage
	if err := spec.decodeField("policySetRefs", &refs); err != nil {
		return nil, err
	}
	encoded := make([][]byte, len(refs))
	var verified int
	for i, raw := range refs {
		var ref rawPolicyObject
		if err := json.Unmarshal(raw, &ref); err != nil {
			return nil, err
		}
		if sets != nil {
			var name, pin string
			if err := ref.decodeField("name", &name); err != nil {
				return nil, err
			}
			if err := ref.decodeField("uid", &pin); err != nil {
				return nil, err
			}
			uid, err := uuid.Parse(pin)
			if name == "" || err != nil || uid == uuid.Nil || uid.String() != pin {
				return nil, nil
			}
			if sets[name] != pin {
				// Skip conflicting pairs, including same-name replacements.
				if sets[name] != "" || names[pin] != "" {
					return nil, nil
				}
				encoded[i] = raw
				continue
			}
		}
		verified++
		delete(ref, "name")
		encoded[i] = ref.encode()
	}
	if sets != nil && (verified == 0 || verified == len(refs)) {
		return nil, nil
	}
	spec["policySetRefs"] = append(append([]byte{'['}, bytes.Join(encoded, []byte(","))...), ']')
	object["spec"] = spec.encode()
	return object.encode(), nil
}

// Migration 27 prunes only the missing, still-named references left by 26.
// Keep conflicting pins for review and never empty a grant.
func pruneMissingGrantSets(ctx context.Context, tx *sql.Tx) error {
	if _, err := tx.ExecContext(ctx, "SELECT revision FROM identity_revision FOR UPDATE"); err != nil {
		return err
	}
	live, err := referenceCatalog(ctx, tx)
	if err != nil {
		return err
	}
	names := make(map[string]string, len(live[Set]))
	for name, uid := range live[Set] {
		names[uid] = name
	}
	return rewritePolicies(ctx, tx, `SELECT `+policyColumns+` FROM policy_object p
		WHERE p.kind = 'PolicyBinding' AND p.identity_owned
		  AND p.object #>> '{metadata,labels,agentplane.allegedly.works/identity-uid}' = p.identity_uid::text
		  AND p.object #>> '{spec,subject,identity,uid}' = p.identity_uid::text
		  AND p.object #> '{spec,subject,identity,name}' IS NULL
		  AND EXISTS (SELECT FROM identity i WHERE i.uid = p.identity_uid AND i.deleted_at IS NULL)
		  AND NOT EXISTS (SELECT FROM policy_create_key k WHERE k.record_uid = p.uid)`,
		func(raw json.RawMessage) (json.RawMessage, error) {
			var object, spec rawPolicyObject
			if err := json.Unmarshal(raw, &object); err != nil {
				return nil, err
			}
			if err := object.decodeField("spec", &spec); err != nil {
				return nil, err
			}
			var refs []json.RawMessage
			if err := spec.decodeField("policySetRefs", &refs); err != nil {
				return nil, err
			}
			var keep [][]byte
			for _, data := range refs {
				var ref struct{ Name, UID string }
				if err := json.Unmarshal(data, &ref); err != nil {
					return nil, err
				}
				uid, err := uuid.Parse(ref.UID)
				if err != nil || uid == uuid.Nil || uid.String() != ref.UID {
					return nil, nil
				}
				if ref.Name == "" && names[ref.UID] != "" {
					keep = append(keep, data)
				} else if ref.Name == "" || names[ref.UID] != "" || live[Set][ref.Name] != "" {
					return nil, nil
				}
			}
			if len(keep) == 0 || len(keep) == len(refs) {
				return nil, nil
			}
			spec["policySetRefs"] = append(append([]byte{'['}, bytes.Join(keep, []byte(","))...), ']')
			object["spec"] = spec.encode()
			return object.encode(), nil
		})
}

// Migration 28 skips an entire set if removing any session name could
// activate a mismatched target. Keep unknown fields and rule order.
func retireSessionTargetNames(ctx context.Context, tx *sql.Tx) error {
	if _, err := tx.ExecContext(ctx, "SELECT revision FROM identity_revision FOR UPDATE"); err != nil {
		return err
	}
	// Decode rules in Go: unrelated schemas can contain escapes that
	// PostgreSQL's JSON extraction operators cannot represent as text.
	query := `SELECT ` + policyColumns + ` FROM policy_object WHERE kind = 'PolicySet'`
	return rewritePolicies(ctx, tx, query, func(raw json.RawMessage) (json.RawMessage, error) {
		var obj, spec rawPolicyObject
		if err := json.Unmarshal(raw, &obj); err != nil {
			return nil, err
		}
		if err := obj.decodeField("spec", &spec); err != nil {
			return nil, err
		}
		var rules []rawPolicyObject
		if err := spec.decodeField("rules", &rules); err != nil {
			return nil, err
		}
		changed := false
		encoded := make([][]byte, len(rules))
		for i, rule := range rules {
			var ref rawPolicyObject
			if err := rule.decodeField("targetIdentity", &ref); err != nil {
				return nil, err
			}
			var name, uid, kind string
			if err := ref.decodeField("name", &name); err != nil {
				return nil, err
			}
			if name != "" {
				if err := ref.decodeField("uid", &uid); err != nil {
					return nil, err
				}
				if err := rule.decodeField("type", &kind); err != nil {
					return nil, err
				}
				if kind != "session_access" || uid == "" || uid == uuid.Nil.String() {
					return nil, nil
				}
				var live bool
				if err := tx.QueryRowContext(ctx, `SELECT EXISTS (SELECT FROM identity
					WHERE name = $1 AND uid::text = $2 AND deleted_at IS NULL)`, name, uid).Scan(&live); err != nil {
					return nil, err
				}
				if !live {
					return nil, nil
				}
				changed = true
				delete(ref, "name")
				rule["targetIdentity"] = ref.encode()
			}
			encoded[i] = rule.encode()
		}
		if !changed {
			return nil, nil
		}
		spec["rules"] = append(append([]byte{'['}, bytes.Join(encoded, []byte(","))...), ']')
		obj["spec"] = spec.encode()
		return obj.encode(), nil
	})
}

// Drop only names that agree with a live role set. A mismatch must stay
// inert even if its UID points at a different, live set.
func retireRoleSetNames(ctx context.Context, tx *sql.Tx) error {
	if _, err := tx.ExecContext(ctx, "SELECT revision FROM identity_revision FOR UPDATE"); err != nil {
		return err
	}
	live, err := referenceCatalog(ctx, tx)
	if err != nil {
		return err
	}
	query := `SELECT ` + policyColumns + ` FROM policy_object WHERE kind = 'ServiceAccountGrant'`
	return rewritePolicies(ctx, tx, query, func(raw json.RawMessage) (json.RawMessage, error) {
		var obj, spec rawPolicyObject
		if err := json.Unmarshal(raw, &obj); err != nil {
			return nil, err
		}
		if err := obj.decodeField("spec", &spec); err != nil {
			return nil, err
		}
		var refs []rawPolicyObject
		if err := spec.decodeField("roleSetRefs", &refs); err != nil {
			return nil, err
		}
		changed := false
		encoded := make([][]byte, len(refs))
		for i, ref := range refs {
			var name, pin string
			if err := ref.decodeField("name", &name); err != nil {
				return nil, err
			}
			if err := ref.decodeField("uid", &pin); err != nil {
				return nil, err
			}
			if name != "" && pin != "" && pin != uuid.Nil.String() && live[RoleSet][name] == pin {
				delete(ref, "name")
				changed = true
			}
			encoded[i] = ref.encode()
		}
		if !changed {
			return nil, nil
		}
		spec["roleSetRefs"] = append(append([]byte{'['}, bytes.Join(encoded, []byte(","))...), ']')
		obj["spec"] = spec.encode()
		return obj.encode(), nil
	})
}
