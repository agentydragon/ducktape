package migrations

import (
	"context"
	"database/sql"
	"errors"

	"github.com/agentydragon/ducktape/agentplane/canonicaluuid"
	"github.com/agentydragon/ducktape/agentplane/postgres/background"
	sessionpb "github.com/agentydragon/ducktape/agentplane/proto/session"
	"github.com/agentydragon/ducktape/agentplane/proto/sessionplacement"
	"github.com/lib/pq"
	"google.golang.org/protobuf/encoding/protowire"
	"google.golang.org/protobuf/proto"
)

const placementMigration = "session_placement_uid"

// Background runs only after Dispatcher admission opens. Goose never scans Sessions.
var Background = background.Set{
	Table:      "dispatcher_background_migration",
	Migrations: []background.Migration{background.New(placementMigration, sessionPlacements(32))},
}

// Page before taking the same advisory locks as store.sessionLock. A separate
// statement then sees any handoff that committed before we acquired its lock.
// Skip busy Sessions in either lock domain and let the runner repeat the pass.
func sessionPlacements(limit int) background.Batch[string] {
	return func(ctx context.Context, tx *sql.Tx, after *string) (background.Step[string], error) {
		var step background.Step[string]
		rows, err := tx.QueryContext(ctx, `
WITH page AS MATERIALIZED (
    SELECT session_id FROM public.session
    WHERE $1::varchar IS NULL OR session_id > $1 ORDER BY session_id LIMIT $2
)
SELECT session_id, pg_try_advisory_xact_lock(hashtextextended('session:' || session_id, 0))
FROM page ORDER BY session_id`, after, limit)
		if err != nil {
			return step, err
		}
		defer rows.Close()
		var ids pq.StringArray
		for rows.Next() {
			var id string
			var locked bool
			if err := rows.Scan(&id, &locked); err != nil {
				return step, err
			}
			step.Next = &id
			if locked {
				ids = append(ids, id)
			} else {
				step.Skipped++
			}
		}
		if err := rows.Err(); err != nil {
			return step, err
		}
		if len(ids) == 0 {
			return step, nil
		}
		locked, err := tx.QueryContext(ctx, `
SELECT s.session_id, s.spec, s.sandbox_name, s.sandbox_uid::text,
       (p.environment_uid = s.sandbox_uid AND p.environment_name = s.sandbox_name) IS TRUE
FROM public.session s LEFT JOIN public.session_placement p USING (session_id)
WHERE s.session_id = ANY($1::varchar[]) FOR UPDATE OF s SKIP LOCKED`, ids)
		if err != nil {
			return step, err
		}
		defer locked.Close()
		step.Skipped += int64(len(ids))
		var changed pq.StringArray
		var before, afterSpecs pq.ByteaArray
		for locked.Next() {
			var id, name, uid string
			var raw []byte
			var matches bool
			if err := locked.Scan(&id, &raw, &name, &uid, &matches); err != nil {
				return step, err
			}
			step.Skipped--
			if !matches {
				return step, errors.New("Session placement disagrees with the SQL projection")
			}
			data, err := convertPlacement(raw, name, uid)
			if err != nil {
				return step, err
			}
			if data != nil {
				changed = append(changed, id)
				before = append(before, raw)
				afterSpecs = append(afterSpecs, data)
			}
		}
		if err := locked.Err(); err != nil || len(changed) == 0 {
			return step, err
		}
		// Take the shared watch counter lock only after all reads and validation.
		// Compare the bytes under the row lock and fail the page on a lost update.
		result, err := tx.ExecContext(ctx, `
UPDATE public.session s SET spec = batch.replacement
FROM unnest($1::varchar[], $2::bytea[], $3::bytea[]) AS batch(id, original, replacement)
WHERE s.session_id = batch.id AND s.spec = batch.original`, changed, before, afterSpecs)
		if err != nil {
			return step, err
		}
		if step.Rows, err = result.RowsAffected(); err != nil {
			return step, err
		}
		if step.Rows != int64(len(changed)) {
			return step, errors.New("Session changed during placement migration")
		}
		return step, nil
	}
}

// Protobuf decoding merges duplicate fields and keeps only the last oneof
// alternative. Check the original wire too, before removing any nested data.
// These messages contain only singular byte strings, except for the hosted
// harness enum. An invalid input returns nil, never a partial field map.
func placementFields(raw []byte, harness sessionpb.Harness) map[protowire.Number][]byte {
	fields := make(map[protowire.Number][]byte)
	for len(raw) != 0 {
		num, typ, n := protowire.ConsumeTag(raw)
		if n < 0 {
			return nil
		}
		raw = raw[n:]
		if _, exists := fields[num]; exists {
			return nil
		}
		if harness != 0 && num == 2 {
			value, n := protowire.ConsumeVarint(raw)
			if typ != protowire.VarintType || n < 0 || value != uint64(harness) {
				return nil
			}
			fields[num] = raw[:n]
			raw = raw[n:]
			continue
		}
		value, n := protowire.ConsumeBytes(raw)
		if typ != protowire.BytesType || n < 0 {
			return nil
		}
		fields[num] = value
		raw = raw[n:]
	}
	return fields
}

// convertPlacement returns nil for an already scalar placement. Do not put
// authored values, wire bytes or parser diagnostics in the runner's last_error.
func convertPlacement(raw []byte, name, uid string) ([]byte, error) {
	spec := new(sessionpb.SessionSpec)
	if proto.Unmarshal(raw, spec) != nil || len(spec.ProtoReflect().GetUnknown()) != 0 {
		return nil, errors.New("invalid or unknown Session spec fields")
	}
	p := spec.GetPlacement()
	if name == "" || !canonicaluuid.Valid(uid) || sessionplacement.TargetUID(p) != uid {
		return nil, errors.New("invalid or mismatched Session placement UID")
	}
	kinds := placementFields(placementFields(raw, 0)[7], 0)
	if len(kinds) != 1 {
		return nil, errors.New("ambiguous Session placement")
	}
	kind, scalar, count := protowire.Number(2), protowire.Number(2), 1
	var harness sessionpb.Harness
	if hosted := p.GetEnvironmentHosted(); hosted != nil {
		harness = hosted.GetHarness()
		if harness != sessionpb.Harness_HARNESS_CLAUDE && harness != sessionpb.Harness_HARNESS_CODEX {
			return nil, errors.New("invalid native Session harness")
		}
		kind, scalar, count = 1, 3, 2
	}
	fields := placementFields(kinds[kind], harness)
	if len(fields) != count {
		return nil, errors.New("unknown or mixed Session placement fields")
	}
	if string(fields[scalar]) == uid {
		return nil, nil
	}
	// Retired ExactEnvironment had exactly name (1) and UID (2). Never
	// erase a conflicting name, unknown field, or duplicate inside it.
	target := placementFields(fields[1], 0)
	if len(target) != 2 || string(target[1]) != name || string(target[2]) != uid {
		return nil, errors.New("invalid nested Session placement")
	}
	if !sessionplacement.SetTargetUID(p, uid) {
		return nil, errors.New("cannot convert Session placement")
	}
	return proto.MarshalOptions{Deterministic: true}.Marshal(spec)
}
