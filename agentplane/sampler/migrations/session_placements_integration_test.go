package migrations

import (
	"context"
	"database/sql"
	"testing"

	"github.com/agentydragon/ducktape/agentplane/postgres/background"
	identitypb "github.com/agentydragon/ducktape/agentplane/proto/identity"
	sessionpb "github.com/agentydragon/ducktape/agentplane/proto/session"
	"github.com/agentydragon/ducktape/agentplane/proto/sessionplacement"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/sessionconfig"
	"github.com/agentydragon/ducktape/agentplane/testing/postgres"
	"google.golang.org/protobuf/encoding/protowire"
	"google.golang.org/protobuf/proto"
)

const executorUID = "11111111-1111-4111-8111-111111111111"

func placementConfiguration(id string) *sessionconfig.Configuration {
	p := sessionplacement.ForHarness(sessionpb.Harness_HARNESS_CENTRAL_SAMPLER, "")
	p.GetCentralSamplerV1().ProtoReflect().SetUnknown(nestedExecutor("worker", executorUID, nil))
	return &sessionconfig.Configuration{
		SessionId: id, Spec: &sessionpb.SessionSpec{Placement: p, Cwd: "/workspace", Instructions: "retain exactly\n"},
		Executor:               &identitypb.SandboxDestination{Target: &identitypb.EnvironmentTarget{Name: "worker", Uid: executorUID}},
		ExecutionIdentity:      &identitypb.Identity{Name: "agent", Uid: "identity-uid"},
		ExpectedIncarnationUid: "first", SetupScript: proto.String(""),
	}
}

func nestedExecutor(name, uid string, extra []byte) []byte {
	target := protowire.AppendString(protowire.AppendTag(nil, 1, protowire.BytesType), name)
	target = protowire.AppendString(protowire.AppendTag(target, 2, protowire.BytesType), uid)
	return protowire.AppendBytes(protowire.AppendTag(nil, 1, protowire.BytesType), append(target, extra...))
}

func placementWire(t *testing.T, c *sessionconfig.Configuration) []byte {
	t.Helper()
	wire, err := proto.MarshalOptions{Deterministic: true}.Marshal(c)
	if err != nil {
		t.Fatal(err)
	}
	return wire
}

func TestPlacementUIDsSkipLockedAndRevisitLatestConfiguration(t *testing.T) {
	db := migratedDB(t)
	ctx := t.Context()
	for _, id := range []string{"a", "b", "c"} {
		insertSession(t, db, id)
		postgres.Exec(t, db, "UPDATE sampler_session SET configuration=$2 WHERE id=$1", id, placementWire(t, placementConfiguration(id)))
	}
	writer, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer writer.Rollback()
	b := placementConfiguration("b")
	b.ExpectedIncarnationUid = "replacement"
	if _, err := writer.ExecContext(ctx, "UPDATE sampler_session SET configuration=$1 WHERE id='b'", placementWire(t, b)); err != nil {
		t.Fatal(err)
	}
	page := func(after *string) background.Step[string] {
		t.Helper()
		return runBatch(t, db, func(ctx context.Context, tx *sql.Tx) (background.Step[string], error) {
			return placementUIDs(2)(ctx, tx, after)
		})
	}
	first := page(nil)
	if first.Next == nil || *first.Next != "b" || first.Rows != 1 || first.Skipped != 1 {
		t.Fatalf("first page = %+v, want one update and one busy row through b", first)
	}
	second := page(first.Next)
	if second.Next == nil || *second.Next != "c" || second.Rows != 1 || second.Skipped != 0 || page(second.Next).Next != nil {
		t.Fatalf("second page = %+v, want only c then end of pass", second)
	}
	if err := writer.Commit(); err != nil {
		t.Fatal(err)
	}
	if step := page(nil); step.Rows != 1 || step.Skipped != 0 {
		t.Fatalf("second pass = %+v, want only b", step)
	}
	// A busy Session that already has a UID must not force another pass.
	busy, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer busy.Rollback()
	if _, err := busy.ExecContext(ctx, "SELECT id FROM sampler_session WHERE id='a' FOR UPDATE"); err != nil {
		t.Fatal(err)
	}
	if step := page(nil); step.Next == nil || *step.Next != "b" || step.Rows != 0 || step.Skipped != 0 {
		t.Fatalf("repeat with a locked current placement = %+v, want no writes or skips through b", step)
	}
	var stored []byte
	if err := db.QueryRowContext(ctx, "SELECT configuration FROM sampler_session WHERE id='b'").Scan(&stored); err != nil {
		t.Fatal(err)
	}
	b.Spec.Placement = sessionplacement.ForHarness(sessionpb.Harness_HARNESS_CENTRAL_SAMPLER, executorUID)
	var got sessionconfig.Configuration
	if err := proto.Unmarshal(stored, &got); err != nil || !proto.Equal(&got, b) {
		t.Fatalf("lost concurrent rebind or admission: %v, %v", &got, err)
	}
}

func TestPlacementUIDsInvalidRowBlocksCompletion(t *testing.T) {
	db := migratedDB(t)
	for _, id := range []string{"a", "b"} {
		insertSession(t, db, id)
	}
	valid := placementWire(t, placementConfiguration("a"))
	postgres.Exec(t, db, "UPDATE sampler_session SET configuration=$1 WHERE id='a'", valid)
	// b still has an empty configuration. The pass must not advance over it.
	finish := Background.RequireFinished(placementUIDsName, testOptions)
	if err := finish(t.Context(), db); err == nil {
		t.Fatal("finished despite an invalid configuration")
	}
	if n := postgres.Count(t, db, `SELECT count(*) FROM central_sampler_background_migration
		WHERE name=$1 AND finished_at IS NULL AND cursor IS NULL AND rows_done=0 AND last_error IS NOT NULL`, placementUIDsName); n != 1 {
		t.Fatal("failed batch did not retain its cursor and error")
	}
	if n := postgres.Count(t, db, "SELECT count(*) FROM sampler_session WHERE id='a' AND configuration=$1", valid); n != 1 {
		t.Fatal("committed part of a failed batch")
	}
	postgres.Exec(t, db, "UPDATE sampler_session SET configuration=$1 WHERE id='b'", placementWire(t, placementConfiguration("b")))
	if err := finish(t.Context(), db); err != nil {
		t.Fatal(err)
	}
	if n := postgres.Count(t, db, `SELECT count(*) FROM central_sampler_background_migration
		WHERE name=$1 AND finished_at IS NOT NULL AND rows_done=2 AND last_error IS NULL`, placementUIDsName); n != 1 {
		t.Fatal("corrected batch did not finish exactly once")
	}
}

func TestMigratePlacementRejectsAmbiguousConfiguration(t *testing.T) {
	extra := protowire.AppendVarint(protowire.AppendTag(nil, 99, protowire.VarintType), 1)
	duplicate := protowire.AppendString(protowire.AppendTag(nil, 1, protowire.BytesType), "worker")
	for _, tc := range []struct {
		name string
		edit func(*sessionconfig.Configuration, *sessionpb.CentralSamplerV1Placement)
	}{
		{"wrong key", func(c *sessionconfig.Configuration, _ *sessionpb.CentralSamplerV1Placement) { c.SessionId = "other" }},
		{"missing placement", func(c *sessionconfig.Configuration, _ *sessionpb.CentralSamplerV1Placement) { c.Spec.Placement = nil }},
		{"hosted", func(c *sessionconfig.Configuration, _ *sessionpb.CentralSamplerV1Placement) {
			c.Spec.Placement = sessionplacement.ForHarness(sessionpb.Harness_HARNESS_CODEX, executorUID)
		}},
		{"owner mismatch", func(c *sessionconfig.Configuration, _ *sessionpb.CentralSamplerV1Placement) {
			c.Executor.Target.Namespace = "orphan"
		}},
		{"executor name mismatch", func(c *sessionconfig.Configuration, _ *sessionpb.CentralSamplerV1Placement) {
			c.Executor.Target.Name = "other"
		}},
		{"executor UID mismatch", func(c *sessionconfig.Configuration, _ *sessionpb.CentralSamplerV1Placement) {
			c.Executor.Target.Uid = "22222222-2222-4222-8222-222222222222"
		}},
		{"noncanonical UID", func(c *sessionconfig.Configuration, p *sessionpb.CentralSamplerV1Placement) {
			c.Executor.Target.Uid = "bad"
			p.ProtoReflect().SetUnknown(nestedExecutor("worker", "bad", nil))
		}},
		{"mixed", func(_ *sessionconfig.Configuration, p *sessionpb.CentralSamplerV1Placement) {
			p.ExecutorEnvironmentUid = executorUID
		}},
		{"unknown executor", func(c *sessionconfig.Configuration, _ *sessionpb.CentralSamplerV1Placement) {
			c.Executor.ProtoReflect().SetUnknown(extra)
		}},
		{"unknown placement", func(c *sessionconfig.Configuration, _ *sessionpb.CentralSamplerV1Placement) {
			c.Spec.Placement.ProtoReflect().SetUnknown(extra)
		}},
		{"unknown central", func(_ *sessionconfig.Configuration, p *sessionpb.CentralSamplerV1Placement) {
			p.ProtoReflect().SetUnknown(append(p.ProtoReflect().GetUnknown(), extra...))
		}},
		{"unknown nested", func(_ *sessionconfig.Configuration, p *sessionpb.CentralSamplerV1Placement) {
			p.ProtoReflect().SetUnknown(nestedExecutor("worker", executorUID, extra))
		}},
		{"duplicate name", func(_ *sessionconfig.Configuration, p *sessionpb.CentralSamplerV1Placement) {
			p.ProtoReflect().SetUnknown(nestedExecutor("worker", executorUID, duplicate))
		}},
		{"malformed nested", func(_ *sessionconfig.Configuration, p *sessionpb.CentralSamplerV1Placement) {
			p.ProtoReflect().SetUnknown([]byte{10, 1, 255})
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := placementConfiguration("a")
			tc.edit(c, c.Spec.Placement.GetCentralSamplerV1())
			if wire, err := migratePlacement("a", placementWire(t, c)); err == nil || wire != nil {
				t.Fatalf("unsafe configuration accepted: %v", err)
			}
		})
	}
	valid := placementWire(t, placementConfiguration("a"))
	duplicateKey := protowire.AppendString(protowire.AppendTag(nil, 1, protowire.BytesType), "a")
	for _, wire := range [][]byte{valid[:len(valid)-1], append(valid, duplicateKey...)} {
		if _, err := migratePlacement("a", wire); err == nil {
			t.Fatal("accepted truncated or duplicate configuration")
		}
	}
}
