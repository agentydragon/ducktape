package migrations

import (
	"bytes"
	"context"
	"database/sql"
	"errors"

	"github.com/agentydragon/ducktape/agentplane/canonicaluuid"
	"github.com/agentydragon/ducktape/agentplane/postgres/background"
	"github.com/agentydragon/ducktape/agentplane/proto/sessionplacement"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/sessionconfig"
	"google.golang.org/protobuf/encoding/protowire"
	"google.golang.org/protobuf/proto"
)

const placementUIDsName = "session_placement_uids"

// New admissions already store UID placements. Incarnation changes read and write
// configuration under this same Session row lock. Page before locking so a busy
// Session counts towards the limit and the Runner revisits it on another pass.
func placementUIDs(limit int) background.Batch[string] {
	return func(ctx context.Context, tx *sql.Tx, after *string) (background.Step[string], error) {
		var step background.Step[string]
		rows, err := tx.QueryContext(ctx, `
			WITH page AS MATERIALIZED (
				SELECT id FROM sampler_session WHERE $1::varchar IS NULL OR id > $1 ORDER BY id LIMIT $2
			), locked AS (
				SELECT s.id, s.configuration FROM sampler_session s JOIN page USING (id)
				FOR UPDATE OF s SKIP LOCKED
			)
			SELECT page.id, locked.id IS NOT NULL, locked.configuration
			FROM page LEFT JOIN locked USING (id) ORDER BY page.id`, after, limit)
		if err != nil {
			return step, err
		}
		defer rows.Close()
		type update struct {
			id            string
			before, after []byte
		}
		var updates []update
		var size int
		for rows.Next() {
			var id string
			var locked bool
			var stored []byte
			if err := rows.Scan(&id, &locked, &stored); err != nil {
				return step, err
			}
			step.Next = &id
			if !locked {
				step.Skipped++
				continue
			}
			wire, err := migratePlacement(id, stored)
			if err != nil {
				return step, err
			}
			if wire != nil {
				updates = append(updates, update{id, stored, wire})
			}
			size += len(stored)
			if size >= 2<<20 {
				break
			}
		}
		if err := errors.Join(rows.Err(), rows.Close()); err != nil {
			return step, err
		}
		for _, u := range updates {
			result, err := tx.ExecContext(ctx, `UPDATE sampler_session SET configuration=$3
				WHERE id=$1 AND configuration=$2`, u.id, u.before, u.after)
			if err != nil {
				return step, err
			}
			if n, err := result.RowsAffected(); err != nil || n != 1 {
				return step, errors.New("sampler configuration changed during placement migration")
			}
			step.Rows++
		}
		return step, nil
	}
}

// checkedConfiguration verifies the complete retained admission before either
// backfill edits it. Errors reach migration status, so omit authored values.
func checkedConfiguration(id string, stored []byte) (*sessionconfig.Configuration, error) {
	var c sessionconfig.Configuration
	if err := proto.Unmarshal(stored, &c); err != nil || id == "" || c.SessionId != id {
		return nil, errors.New("invalid sampler configuration or Session key")
	}
	p := c.GetSpec().GetPlacement()
	central := p.GetCentralSamplerV1()
	uid := sessionplacement.TargetUID(p)
	target := c.GetExecutor().GetTarget()
	if central == nil || !canonicaluuid.Valid(uid) || !sessionplacement.ValidExecutor(c.Executor) || uid != target.GetUid() {
		return nil, errors.New("invalid central placement or conflicting executor")
	}
	if c.GetExecutionIdentity().GetName() == "" || c.GetExecutionIdentity().GetUid() == "" {
		return nil, errors.New("missing sampler execution Identity")
	}
	for _, m := range []proto.Message{&c, c.Spec, p, c.Executor, target, c.Executor.Owner, c.ExecutionIdentity} {
		if len(m.ProtoReflect().GetUnknown()) != 0 {
			return nil, errors.New("unknown sampler configuration fields")
		}
	}

	// Only the exact former ExactEnvironment{name: 1, uid: 2} is safe to
	// discard. Neither TargetUID nor SetTargetUID verifies its name or rules
	// out additional fields inside the retired message.
	var expected []byte
	if central.ExecutorEnvironmentUid == "" {
		if target.Name == "" {
			return nil, errors.New("missing retained executor name for nested placement")
		}
		legacy := protowire.AppendString(protowire.AppendTag(nil, 1, protowire.BytesType), target.Name)
		legacy = protowire.AppendString(protowire.AppendTag(legacy, 2, protowire.BytesType), uid)
		expected = protowire.AppendBytes(protowire.AppendTag(nil, 1, protowire.BytesType), legacy)
	}
	if !bytes.Equal(central.ProtoReflect().GetUnknown(), expected) {
		return nil, errors.New("unexpected central placement fields or executor name")
	}
	// Require a lossless round trip through the sampler's writer before any
	// edit. Unmarshal alone can merge repeated fields or hide a second oneof.
	encoder := proto.MarshalOptions{Deterministic: true}
	original, err := encoder.Marshal(&c)
	if err != nil || !bytes.Equal(original, stored) {
		return nil, errors.New("sampler configuration does not round-trip exactly")
	}
	return &c, nil
}

// migratePlacement returns nil for an already current configuration.
func migratePlacement(id string, stored []byte) ([]byte, error) {
	c, err := checkedConfiguration(id, stored)
	if err != nil || c.GetSpec().GetPlacement().GetCentralSamplerV1().GetExecutorEnvironmentUid() != "" {
		return nil, err
	}
	if !sessionplacement.SetTargetUID(c.Spec.Placement, c.Executor.Target.Uid) {
		return nil, errors.New("cannot normalize central placement")
	}
	return proto.MarshalOptions{Deterministic: true}.Marshal(c)
}
