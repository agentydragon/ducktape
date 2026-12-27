package migrations

import (
	"encoding/json"
	"testing"

	"github.com/agentydragon/ducktape/agentplane/postgres/migrate/migratetest"
	"github.com/agentydragon/ducktape/agentplane/testing/postgres"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/anypb"
)

func envelope(t *testing.T, name string, wire string) []byte {
	t.Helper()
	data, err := proto.Marshal(&anypb.Any{TypeUrl: "type.googleapis.com/" + name, Value: []byte(wire)})
	if err != nil {
		t.Fatal(err)
	}
	return data
}

func TestResultConversion(t *testing.T) {
	db := cloneDatabase(t)
	migratetest.UpTo(t, db, schema, 31)
	seed(t, db)
	// Old EnvironmentHostedPlacement.environment with name "a", uid "b".
	data := envelope(t, "agentplane.proto.EnvironmentHostedPlacement", "\x0a\x06\x0a\x01a\x12\x01b")
	postgres.Exec(t, db, `INSERT INTO action_execution(id, request_id, state, created_at, result_proto, result_field)
		SELECT gen_random_uuid(), id, 'succeeded', now(), $1, 'placement' FROM action_request`, data)
	batch := func(changed, skipped int64) {
		t.Helper()
		tx, err := db.Begin()
		if err != nil {
			t.Fatal(err)
		}
		defer tx.Rollback()
		step, err := convertResults(t.Context(), tx, nil)
		if err != nil || step.Rows != changed || step.Skipped != skipped || step.Next == nil {
			t.Fatalf("step = %+v, err = %v", step, err)
		}
		if err := tx.Commit(); err != nil {
			t.Fatal(err)
		}
	}
	lock, err := db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Rollback()
	if _, err := lock.Exec("SELECT id FROM action_execution FOR UPDATE"); err != nil {
		t.Fatal(err)
	}
	batch(0, 1)
	if err := lock.Rollback(); err != nil {
		t.Fatal(err)
	}
	batch(1, 0)
	batch(0, 0)
	if postgres.Count(t, db, `SELECT count(*) FROM action_execution
		WHERE result_proto IS NULL AND result_field IS NULL AND state = 'succeeded'
		AND result::jsonb = '{"placement":{"environment":{"name":"a","uid":"b"}}}'::jsonb`) != 1 {
		t.Fatal("lost historical placement or wrapper")
	}
}

func TestRejectLossyResult(t *testing.T) {
	// Unknown field 100 inside the retired EnvironmentBinding.
	data := envelope(t, "agentplane.environments.v1.EnvironmentConfiguration", "\x32\x03\xa0\x06\x01")
	if _, err := resultJSON(data, ""); err == nil {
		t.Fatal("accepted a lossy conversion")
	}
}

func TestRestoreEnvironmentResults(t *testing.T) {
	// A bootstrap script, an empty status object and an executor UID.
	for _, test := range []struct{ name, wire, key string }{
		{"agentplane.environments.v1.EnvironmentConfiguration", "\x32\x03\x12\x01a", "binding"},
		{"agentplane.environments.v1.KubernetesDiagnostics", "\x0a\x00", "record_status"},
		{"agentplane.proto.CentralSamplerV1Placement", "\x0a\x03\x12\x01b", "executor_environment"},
	} {
		got, err := resultJSON(envelope(t, test.name, test.wire), "")
		if err != nil {
			t.Fatal(err)
		}
		var fields map[string]json.RawMessage
		if err := json.Unmarshal(got, &fields); err != nil || fields[test.key] == nil {
			t.Fatalf("missing %s in %s", test.key, got)
		}
	}
}

func TestLateBinaryWriteBlocksJSONOnlyReader(t *testing.T) {
	db := cloneDatabase(t)
	migratetest.UpTo(t, db, schema, 32)
	seed(t, db)
	postgres.Exec(t, db, `INSERT INTO action_execution(id, request_id, state, created_at, result_proto)
		SELECT gen_random_uuid(), id, 'succeeded', now(), $1 FROM action_request`,
		envelope(t, "agentplane.thread_service.api.threads.ReadThreadResponse", ""))
	if err := Up(t.Context(), db); err == nil {
		t.Fatal("allowed a JSON-only reader with an unconverted execution")
	}
}
