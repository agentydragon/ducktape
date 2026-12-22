package migrations

import (
	"errors"
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/postgres/background"
	"github.com/agentydragon/ducktape/agentplane/postgres/migrate/migratetest"
	"github.com/agentydragon/ducktape/agentplane/testing/postgres"
	"github.com/google/uuid"
	"github.com/lib/pq"
)

var (
	testOptions = background.Options{Lease: time.Minute, LockTimeout: time.Second, Poll: time.Second, MaxRetainedWAL: 1 << 30}
	testSchema  = Schema(testOptions)
)

func TestEventBlockMetadataClassifiesBlocksStoredWithoutIt(t *testing.T) {
	db := baselineDB(t)
	migratetest.UpTo(t, db, testSchema, 42)
	sessions := pq.StringArray{uuid.NewString(), uuid.NewString()}
	postgres.Exec(t, db, `INSERT INTO session_history(id,last_cursor) SELECT unnest($1::uuid[]),0`, sessions)
	// Blocks stored before set_block_metadata existed carry no metadata.
	postgres.Exec(t, db, `ALTER TABLE session_event_block DISABLE TRIGGER set_block_metadata`)
	postgres.Exec(t, db, `INSERT INTO session_event_block(session_id,first_cursor,last_cursor,kind,cursors,sizes,payload)
 SELECT s,n,n,1,ARRAY[n],ARRAY[1],CASE WHEN n=2 THEN decode('4150420100000010','hex') ELSE decode('00','hex') END
 FROM unnest($1::uuid[]) AS s, generate_series(1,3) AS n`, sessions)
	postgres.Exec(t, db, `ALTER TABLE session_event_block ENABLE TRIGGER set_block_metadata`)
	// Pages of two keys cross from one Session's blocks into the next.
	paged := background.Set{
		Table:      Background.Table,
		Migrations: []background.Migration{background.New("event_block_metadata", eventBlockMetadata(2))},
	}
	if err := paged.RequireFinished("event_block_metadata", testOptions)(t.Context(), db); err != nil {
		t.Fatal(err)
	}
	if n := postgres.Count(t, db, `SELECT count(*) FROM session_event_block WHERE block_format='apb_v1' AND uncompressed_bytes=16`); n != 2 {
		t.Errorf("%d APB v1 blocks classified, want 2", n)
	}
	if n := postgres.Count(t, db, `SELECT count(*) FROM session_event_block WHERE block_format='unknown'`); n != 4 {
		t.Errorf("%d unknown blocks classified, want 4", n)
	}
}

func TestMetadataContractFinishesPendingScan(t *testing.T) {
	db := baselineDB(t)
	migratetest.UpTo(t, db, testSchema, 42)
	id := uuid.New()
	postgres.Exec(t, db, "INSERT INTO session_history(id,last_cursor) VALUES ($1,0)", id)
	postgres.Exec(t, db, "ALTER TABLE session_event_block DISABLE TRIGGER set_block_metadata")
	postgres.Exec(t, db, `INSERT INTO session_event_block(session_id,first_cursor,last_cursor,kind,cursors,sizes,payload)
 VALUES ($1,1,1,1,ARRAY[1],ARRAY[1],decode('00','hex'))`, id)
	postgres.Exec(t, db, "ALTER TABLE session_event_block ENABLE TRIGGER set_block_metadata")
	if err := testSchema.Up(t.Context(), db); err != nil {
		t.Fatal(err)
	}
	if n := postgres.Count(t, db, "SELECT count(*) FROM session_event_block WHERE block_format='unknown' AND uncompressed_bytes IS NULL"); n != 1 {
		t.Fatal("contract did not classify the retained block")
	}
	postgres.Exec(t, db, `UPDATE session_event_block SET payload=decode('1f8b080000000000000303000000000000000000','hex')`)
	if n := postgres.Count(t, db, "SELECT count(*) FROM session_event_block WHERE block_format='unknown' AND uncompressed_bytes IS NULL"); n != 1 {
		t.Fatal("gzip header was treated as supported block metadata")
	}
	// Simulate a writer bypassing the trigger. The constraint itself must reject both gaps.
	postgres.Exec(t, db, "ALTER TABLE session_event_block DISABLE TRIGGER set_block_metadata")
	for _, format := range []any{nil, "apb_v1", "legacy_gzip"} {
		_, err := db.ExecContext(t.Context(), "UPDATE session_event_block SET block_format=$1", format)
		var pgErr *pq.Error
		if !errors.As(err, &pgErr) || pgErr.Constraint != "session_event_block_metadata_present" {
			t.Fatalf("format %v without size: %v", format, err)
		}
	}
}
