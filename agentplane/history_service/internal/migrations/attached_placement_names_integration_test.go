package migrations

import (
	"testing"

	"github.com/agentydragon/ducktape/agentplane/postgres/migrate/migratetest"
	sessionpb "github.com/agentydragon/ducktape/agentplane/proto/session"
	"github.com/agentydragon/ducktape/agentplane/proto/sessionplacement"
	"github.com/agentydragon/ducktape/agentplane/testing/postgres"
	"github.com/google/uuid"
	"google.golang.org/protobuf/encoding/protojson"
)

func TestAttachedPlacementNamesAreStripped(t *testing.T) {
	db := baselineDB(t)
	migratetest.UpTo(t, db, schema, 32)
	hosted, central, unattached := uuid.New(), uuid.New(), uuid.New()
	postgres.Exec(t, db, `INSERT INTO thread_history_summary(thread_id, attached) VALUES ($1, $4), ($2, $5), ($3, NULL)`,
		hosted, central, unattached,
		`{"sessionId":"fixture-session","spec":{"model":"fixture-model","placement":{"environmentHosted":{"environment":{"name":"fixture-environment","uid":"fixture-environment-uid"},"harness":"HARNESS_CODEX"}}}}`,
		`{"sessionId":"fixture-session","spec":{"placement":{"centralSamplerV1":{"executorEnvironment":{"name":"fixture-executor","uid":"fixture-executor-uid"}}}}}`)
	if err := Up(t.Context(), db); err != nil {
		t.Fatal(err)
	}
	for id, uid := range map[uuid.UUID]string{hosted: "fixture-environment-uid", central: "fixture-executor-uid"} {
		var stored []byte
		if err := db.QueryRowContext(t.Context(), `SELECT attached FROM thread_history_summary WHERE thread_id=$1`, id).Scan(&stored); err != nil {
			t.Fatal(err)
		}
		attached := &sessionpb.Attached{}
		if err := protojson.Unmarshal(stored, attached); err != nil {
			t.Fatalf("strict read of migrated attachment %s: %v", stored, err)
		}
		if target := sessionplacement.Target(attached.GetSpec().GetPlacement()); target.GetName() != "" || target.GetUid() != uid {
			t.Errorf("migrated placement target = %v, want only UID %q", target, uid)
		}
		if id == hosted && (attached.GetSpec().GetModel() != "fixture-model" ||
			attached.GetSpec().GetPlacement().GetEnvironmentHosted().GetHarness() != sessionpb.Harness_HARNESS_CODEX) {
			t.Errorf("migration changed other attachment fields: %s", stored)
		}
	}
	if postgres.Count(t, db, `SELECT count(*) FROM thread_history_summary WHERE thread_id=$1 AND attached IS NULL`, unattached) != 1 {
		t.Error("migration wrote an attachment for a summary without one")
	}
}
