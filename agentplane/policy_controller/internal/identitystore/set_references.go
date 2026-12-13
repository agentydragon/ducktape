package identitystore

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"

	"github.com/agentydragon/ducktape/agentplane/postgres"
)

// Migration 22 copies pins, never the current occupant of a name. Preserve the
// previous fields until all deployed writers and rollback images know field 5.
func backfillSetReferences(ctx context.Context, tx *sql.Tx) error {
	if _, err := tx.ExecContext(ctx, "SELECT revision FROM identity_revision FOR UPDATE"); err != nil {
		return err
	}
	writer := &PolicyTx{ctx: ctx, tx: tx}
	for _, kind := range []PolicyKind{Binding, Grant} {
		records, err := policies(ctx, tx, kind)
		if err != nil {
			return err
		}
		for _, record := range records {
			object, err := addSetReferences(record)
			if err != nil {
				return fmt.Errorf("convert %s %q: %w", kind, record.Name, err)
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

func addSetReferences(record PolicyRecord) (json.RawMessage, error) {
	prefix := "policySet"
	if record.Kind == Grant {
		prefix = "roleSet"
	}
	var object, spec rawPolicyObject
	if err := json.Unmarshal(record.Object, &object); err != nil {
		return nil, err
	}
	if err := object.decodeField("spec", &spec); err != nil {
		return nil, err
	}
	field := prefix + "Refs"
	if _, exists := spec[field]; exists {
		return nil, nil
	}
	var names []string
	var pins map[string]string
	if err := spec.decodeField(prefix+"s", &names); err != nil || len(names) == 0 {
		return nil, err
	}
	if err := spec.decodeField(prefix+"Uids", &pins); err != nil {
		return nil, err
	}
	refs := make([]map[string]string, len(names))
	for i, name := range names {
		if pins[name] == "" {
			return nil, fmt.Errorf("missing UID for %s %q", prefix, name)
		}
		refs[i] = map[string]string{"name": name, "uid": pins[name]}
	}
	spec[field], _ = json.Marshal(refs)
	object["spec"] = spec.encode()
	return object.encode(), nil
}
