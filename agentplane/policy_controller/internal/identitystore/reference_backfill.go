package identitystore

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"maps"
	"slices"

	"github.com/agentydragon/ducktape/agentplane/postgres"
	"github.com/google/uuid"
)

func backfillPolicyReferenceUIDs(ctx context.Context, tx *sql.Tx) error {
	// Match PolicyTransaction's lock order so the source catalog and rewritten records agree.
	if _, err := tx.ExecContext(ctx, "SELECT revision FROM identity_revision FOR UPDATE"); err != nil {
		return err
	}
	live, err := referenceCatalog(ctx, tx)
	if err != nil {
		return err
	}
	writer := &PolicyTx{ctx: ctx, tx: tx}
	for _, kind := range []PolicyKind{Binding, Grant, Set} {
		records, err := policies(ctx, tx, kind)
		if err != nil {
			return err
		}
		for _, record := range records {
			object, err := pinPolicyReferences(record, live)
			if err != nil {
				return fmt.Errorf("backfill %s %q: %w", record.Kind, record.Name, err)
			}
			if object == nil {
				continue
			}
			record.Object = object
			if err := writer.Update(&record); err != nil {
				return err
			}
		}
	}
	if writer.revision != 0 {
		return postgres.Notify(ctx, tx, PoliciesChannel, "")
	}
	return nil
}

type policyReferenceCatalog map[PolicyKind]map[string]string

func referenceCatalog(ctx context.Context, tx *sql.Tx) (policyReferenceCatalog, error) {
	rows, err := tx.QueryContext(ctx, "SELECT kind, name, uid::text FROM policy_object WHERE kind IN ($1, $2, $3)", Set, RoleSet, Credential)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	live := policyReferenceCatalog{Set: {}, RoleSet: {}, Credential: {}}
	for rows.Next() {
		var kind PolicyKind
		var name, uid string
		if err := rows.Scan(&kind, &name, &uid); err != nil {
			return nil, err
		}
		live[kind][name] = uid
	}
	return live, rows.Err()
}

func lookupReferenceUID(live map[string]string, name string) string {
	if uid, found := live[name]; found {
		return uid
	}
	return uuid.Nil.String()
}

// rawPolicyObject keeps fields outside a rewritten container byte-for-byte. In particular,
// policy rule schemas may contain lone surrogate escapes, literal HTML and significant formatting.
type rawPolicyObject map[string]json.RawMessage

func (obj rawPolicyObject) encode() json.RawMessage {
	encoded := []byte{'{'}
	for _, key := range slices.Sorted(maps.Keys(obj)) {
		if len(encoded) > 1 {
			encoded = append(encoded, ',')
		}
		name, _ := json.Marshal(key)
		encoded = append(encoded, name...)
		encoded = append(encoded, ':')
		encoded = append(encoded, obj[key]...)
	}
	return append(encoded, '}')
}

func (obj rawPolicyObject) decodeField(key string, value any) error {
	if raw := obj[key]; len(raw) != 0 {
		if err := json.Unmarshal(raw, value); err != nil {
			return fmt.Errorf("decode %s: %w", key, err)
		}
	}
	return nil
}

func pinPolicyReferences(record PolicyRecord, live policyReferenceCatalog) (json.RawMessage, error) {
	var object, spec rawPolicyObject
	if err := json.Unmarshal(record.Object, &object); err != nil {
		return nil, err
	}
	if err := object.decodeField("spec", &spec); err != nil || spec == nil {
		return nil, err
	}
	var changed bool
	var err error
	switch record.Kind {
	case Binding:
		changed, err = pinReferenceList(spec, "policySets", "policySetUids", live[Set])
		if err != nil {
			return nil, err
		}
		identityChanged, err := pinBindingIdentity(spec, record.IdentityUID)
		if err != nil {
			return nil, err
		}
		changed = changed || identityChanged
	case Grant:
		changed, err = pinReferenceList(spec, "roleSets", "roleSetUids", live[RoleSet])
	case Set:
		changed, err = pinRuleCredentials(spec, live[Credential])
	}
	if err != nil || !changed {
		return nil, err
	}
	object["spec"] = spec.encode()
	return object.encode(), nil
}

func pinReferenceList(spec rawPolicyObject, namesField, pinsField string, live map[string]string) (bool, error) {
	var names []string
	if err := spec.decodeField(namesField, &names); err != nil || len(names) == 0 {
		return false, err
	}
	pins := make(map[string]string)
	if err := spec.decodeField(pinsField, &pins); err != nil {
		return false, err
	}
	if pins == nil {
		pins = make(map[string]string)
	}
	changed := false
	for _, name := range names {
		if pins[name] == "" {
			pins[name] = lookupReferenceUID(live, name)
			changed = true
		}
	}
	if changed {
		spec[pinsField], _ = json.Marshal(pins)
	}
	return changed, nil
}

func pinBindingIdentity(spec rawPolicyObject, stored uuid.NullUUID) (bool, error) {
	var subject, identity rawPolicyObject
	if err := spec.decodeField("subject", &subject); err != nil {
		return false, err
	}
	if err := subject.decodeField("identity", &identity); err != nil || identity == nil {
		return false, err
	}
	uid := uuid.Nil
	if stored.Valid {
		uid = stored.UUID
	}
	changed, err := pinReferenceObject(identity, uid.String())
	if changed {
		subject["identity"] = identity.encode()
		spec["subject"] = subject.encode()
	}
	return changed, err
}

func pinRuleCredentials(spec rawPolicyObject, live map[string]string) (bool, error) {
	var rules []json.RawMessage
	if err := spec.decodeField("rules", &rules); err != nil {
		return false, err
	}
	changed := false
	for i, raw := range rules {
		var rule, ref rawPolicyObject
		if err := json.Unmarshal(raw, &rule); err != nil {
			return false, fmt.Errorf("decode rules[%d]: %w", i, err)
		}
		if err := rule.decodeField("credentialRef", &ref); err != nil {
			return false, err
		}
		if ref == nil {
			continue
		}
		var name string
		if err := ref.decodeField("name", &name); err != nil {
			return false, err
		}
		pinned, err := pinReferenceObject(ref, lookupReferenceUID(live, name))
		if err != nil {
			return false, err
		}
		if pinned {
			rule["credentialRef"] = ref.encode()
			rules[i] = rule.encode()
			changed = true
		}
	}
	if changed {
		array := []byte{'['}
		for i, raw := range rules {
			if i != 0 {
				array = append(array, ',')
			}
			array = append(array, raw...)
		}
		spec["rules"] = append(array, ']')
	}
	return changed, nil
}

func pinReferenceObject(ref rawPolicyObject, uid string) (bool, error) {
	var existing string
	if err := ref.decodeField("uid", &existing); err != nil || existing != "" {
		return false, err
	}
	ref["uid"], _ = json.Marshal(uid)
	return true, nil
}
