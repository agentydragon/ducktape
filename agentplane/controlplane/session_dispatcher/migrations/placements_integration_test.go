package migrations

import (
	"bytes"
	"context"
	"database/sql"
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/postgres/background"
	"github.com/agentydragon/ducktape/agentplane/postgres/migrate/migratetest"
	sessionpb "github.com/agentydragon/ducktape/agentplane/proto/session"
	"github.com/agentydragon/ducktape/agentplane/proto/sessionplacement"
	"github.com/agentydragon/ducktape/agentplane/testing/postgres"
	"google.golang.org/protobuf/encoding/protowire"
	"google.golang.org/protobuf/proto"
)

const placementUID = "00000000-0000-4000-8000-000000000123"

var placementOptions = background.Options{Lease: time.Minute, LockTimeout: time.Second, Poll: time.Second, MaxRetainedWAL: 1 << 30}

func field(num protowire.Number, value []byte) []byte {
	return protowire.AppendBytes(protowire.AppendTag(nil, num, protowire.BytesType), value)
}

func legacyEnvironment() []byte {
	return append(field(1, []byte("host")), field(2, []byte(placementUID))...)
}

// Write the original tag order, including hosted harness after the nested target.
func placementSpec(kind protowire.Number, payload []byte) []byte {
	return append(field(5, []byte("private instructions")), field(7, field(kind, payload))...)
}

func TestPlacementConversionRejectsUnverifiedWire(t *testing.T) {
	target := legacyEnvironment()
	central := field(1, target)
	uid := field(2, []byte(placementUID))
	legacy := placementSpec(2, central)
	for name, raw := range map[string][]byte{
		"truncated":             legacy[:len(legacy)-1],
		"missing target":        placementSpec(2, nil),
		"mixed":                 placementSpec(2, append(central, uid...)),
		"mixed empty scalar":    placementSpec(2, append(central, field(2, nil)...)),
		"duplicate scalar":      placementSpec(2, append(uid, uid...)),
		"duplicate target":      placementSpec(2, append(central, central...)),
		"duplicate uid":         placementSpec(2, field(1, append(target, uid...))),
		"duplicate placement":   append(legacy, field(7, field(2, central))...),
		"both kinds":            field(7, append(field(1, nil), field(2, central)...)),
		"wrong name":            placementSpec(2, field(1, append(field(1, []byte("other")), uid...))),
		"missing name":          placementSpec(2, field(1, uid)),
		"unknown target":        placementSpec(2, field(1, append(target, field(3, nil)...))),
		"unknown kind":          placementSpec(3, central),
		"unknown variant field": placementSpec(2, append(central, field(9, nil)...)),
		"unknown spec field":    append(legacy, field(100, nil)...),
		"unknown harness":       placementSpec(1, append(central, 0x10, 0x7f)),
		"central as native":     placementSpec(1, append(central, 0x10, byte(sessionpb.Harness_HARNESS_CENTRAL_SAMPLER))),
	} {
		t.Run(name, func(t *testing.T) {
			if got, err := convertPlacement(raw, "host", placementUID); err == nil || got != nil {
				t.Fatalf("unsafe conversion: %x, %v", got, err)
			}
		})
	}
	if _, err := convertPlacement(legacy, "host", "00000000-0000-4000-8000-000000000124"); err == nil {
		t.Fatal("accepted wrong projected UID")
	}
}

func seedPlacement(t *testing.T, db *sql.DB, id string, raw []byte) {
	t.Helper()
	postgres.Exec(t, db, `INSERT INTO public.session
(session_id,sandbox_name,sandbox_uid,spec,setup_script,created_at,updated_at,state_value)
VALUES ($1,'host',$2,$3,'unchanged',now(),now(),1)`, id, placementUID, raw)
}

func TestSessionPlacementMigrationSkipsWritersAndRepeats(t *testing.T) {
	ctx := t.Context()
	db := openMigrationDatabase(t)
	migratetest.UpTo(t, db, schema, 62)
	target := field(1, legacyEnvironment())
	native := placementSpec(1, append(target, 0x10, byte(sessionpb.Harness_HARNESS_CLAUDE)))
	central := placementSpec(2, target)
	seedPlacement(t, db, "a", native)
	seedPlacement(t, db, "b", central)
	seedPlacement(t, db, "c", central)
	postgres.Exec(t, db, "UPDATE session SET closed_at=now(),archived_at=now() WHERE session_id='b'")
	if err := Up(ctx, db); err != nil {
		t.Fatal(err)
	}
	if postgres.Count(t, db, "SELECT count(*) FROM session WHERE spec IN ($1,$2)", native, central) != 3 {
		t.Fatal("startup rewrote Sessions")
	}
	writer, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer writer.Rollback()
	if _, err := writer.ExecContext(ctx, `SELECT pg_advisory_xact_lock(hashtextextended('session:a',0));
SELECT session_id FROM session WHERE session_id='b' FOR UPDATE`); err != nil {
		t.Fatal(err)
	}
	// Hold both locks for one pass. Release them at its end, without racing a timer.
	batch := sessionPlacements(2)
	passes := 0
	paged := background.Set{Table: Background.Table, Migrations: []background.Migration{
		background.New(placementMigration, func(ctx context.Context, tx *sql.Tx, after *string) (background.Step[string], error) {
			step, err := batch(ctx, tx, after)
			if err == nil && step.Next == nil {
				passes++
				if passes == 1 {
					if postgres.Count(t, db, "SELECT count(*) FROM session WHERE spec IN ($1,$2)", native, central) != 2 {
						t.Error("did not leave both locked Sessions for a second pass")
					}
					err = writer.Rollback()
				}
			}
			return step, err
		}),
	}}
	if err := paged.RequireFinished(placementMigration, placementOptions)(ctx, db); err != nil {
		t.Fatal(err)
	}
	if passes != 2 || postgres.Count(t, db, "SELECT rows_done FROM dispatcher_background_migration WHERE finished_at IS NOT NULL") != 3 {
		t.Fatalf("expected two passes and three writes, got %d passes", passes)
	}
	for id, harness := range map[string]sessionpb.Harness{"a": sessionpb.Harness_HARNESS_CLAUDE, "b": sessionpb.Harness_HARNESS_CENTRAL_SAMPLER, "c": sessionpb.Harness_HARNESS_CENTRAL_SAMPLER} {
		var raw []byte
		if err := db.QueryRowContext(ctx, "SELECT spec FROM session WHERE session_id=$1 AND creation_spec IS NULL AND setup_script='unchanged'", id).Scan(&raw); err != nil {
			t.Fatal(err)
		}
		want := &sessionpb.SessionSpec{Instructions: "private instructions", Placement: sessionplacement.ForHarness(harness, placementUID)}
		got := new(sessionpb.SessionSpec)
		if err := proto.Unmarshal(raw, got); err != nil || !proto.Equal(got, want) {
			t.Fatalf("converted %s: %v, %v", id, got, err)
		}
		if changed, err := convertPlacement(raw, "host", placementUID); err != nil || changed != nil {
			t.Fatalf("repeat on %s: %x, %v", id, changed, err)
		}
	}
}

func TestSessionPlacementMigrationRollsBackBadPage(t *testing.T) {
	ctx := t.Context()
	db := openMigrationDatabase(t)
	if err := Up(ctx, db); err != nil {
		t.Fatal(err)
	}
	valid := placementSpec(2, field(1, legacyEnvironment()))
	seedPlacement(t, db, "a", valid)
	seedPlacement(t, db, "b", append(valid, field(100, nil)...))
	finish := Background.RequireFinished(placementMigration, placementOptions)
	for _, cause := range []string{"unknown field", "inconsistent projection"} {
		if err := finish(ctx, db); err == nil {
			t.Fatalf("migration passed with %s", cause)
		}
		var failure string
		if err := db.QueryRowContext(ctx, `SELECT last_error FROM dispatcher_background_migration
WHERE cursor IS NULL AND rows_done=0 AND finished_at IS NULL`).Scan(&failure); err != nil || bytes.Contains([]byte(failure), []byte("private instructions")) {
			t.Fatalf("unsafe failure record: %q, %v", failure, err)
		}
		if postgres.Count(t, db, "SELECT count(*) FROM session WHERE session_id='a' AND spec=$1", valid) != 1 {
			t.Fatal("failed batch committed a partial rewrite")
		}
		postgres.Exec(t, db, "UPDATE session SET spec=$1 WHERE session_id='b'", valid)
		postgres.Exec(t, db, "UPDATE session_placement SET environment_uid=gen_random_uuid() WHERE session_id='b'")
	}
	postgres.Exec(t, db, "UPDATE session_placement SET environment_uid=$1 WHERE session_id='b'", placementUID)
	if err := finish(ctx, db); err != nil {
		t.Fatal(err)
	}
}
