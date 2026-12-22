package migrations

import (
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/postgres/background"
	"github.com/agentydragon/ducktape/agentplane/testing/postgres"
	"github.com/google/uuid"
	"github.com/lib/pq"
)

func TestEventBlockMetadataClassifiesBlocksStoredWithoutIt(t *testing.T) {
	db := baselineDB(t)
	if err := Up(t.Context(), db); err != nil {
		t.Fatal(err)
	}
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
	options := background.Options{Lease: time.Minute, LockTimeout: time.Second, Poll: time.Second, MaxRetainedWAL: 1 << 30}
	if err := paged.RequireFinished("event_block_metadata", options)(t.Context(), db); err != nil {
		t.Fatal(err)
	}
	if n := postgres.Count(t, db, `SELECT count(*) FROM session_event_block WHERE block_format='apb_v1' AND uncompressed_bytes=16`); n != 2 {
		t.Errorf("%d APB v1 blocks classified, want 2", n)
	}
	if n := postgres.Count(t, db, `SELECT count(*) FROM session_event_block WHERE block_format='unknown'`); n != 4 {
		t.Errorf("%d unknown blocks classified, want 4", n)
	}
}
