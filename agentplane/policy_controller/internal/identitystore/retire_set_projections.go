package identitystore

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"

	"github.com/agentydragon/ducktape/agentplane/postgres"
	"github.com/google/uuid"
)

// Migration 23 runs after all controllers have stopped writing projections.
// Check the old representation under the same lock that guards grant edits.
// Never resolve a name against the live catalog during this conversion.
func retireSetProjections(ctx context.Context, tx *sql.Tx) error {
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
			doc, err := withoutSetProjections(record)
			if err != nil {
				return fmt.Errorf("retire projections on %s %q: %w", kind, record.Name, err)
			}
			if doc == nil {
				continue
			}
			record.Object = doc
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

func withoutSetProjections(record PolicyRecord) (json.RawMessage, error) {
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
	namesKey, pinsKey := prefix+"s", prefix+"Uids"
	var refs []struct{ Name, UID string }
	if err := spec.decodeField(prefix+"Refs", &refs); err != nil {
		return nil, err
	}
	if len(refs) == 0 {
		return nil, fmt.Errorf("missing direct references")
	}
	var names []string
	var pins map[string]string
	if err := spec.decodeField(namesKey, &names); err != nil {
		return nil, err
	}
	if err := spec.decodeField(pinsKey, &pins); err != nil {
		return nil, err
	}
	projected := spec[namesKey] != nil || spec[pinsKey] != nil
	if projected && len(names) != len(refs) {
		return nil, fmt.Errorf("reference count differs from name list")
	}
	seen := make(map[string]string, len(refs))
	for i, ref := range refs {
		if _, err := uuid.Parse(ref.UID); err != nil || ref.Name == "" {
			return nil, fmt.Errorf("invalid direct reference at index %d", i)
		}
		if previous, ok := seen[ref.Name]; ok && previous != ref.UID {
			return nil, fmt.Errorf("conflicting pins at index %d", i)
		}
		seen[ref.Name] = ref.UID
		if projected && (names[i] != ref.Name || pins[ref.Name] != ref.UID) {
			return nil, fmt.Errorf("projection differs at index %d", i)
		}
	}
	if !projected {
		return nil, nil
	}
	if len(pins) != len(seen) {
		return nil, fmt.Errorf("unreferenced pin in UID map")
	}
	delete(spec, namesKey)
	delete(spec, pinsKey)
	object["spec"] = spec.encode()
	return object.encode(), nil
}
