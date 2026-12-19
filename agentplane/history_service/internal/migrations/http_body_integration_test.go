package migrations

import (
	"crypto/sha256"
	"strings"
	"testing"

	"github.com/agentydragon/ducktape/agentplane/history_service/internal/storage"
	"github.com/agentydragon/ducktape/agentplane/postgres/migrate/migratetest"
	eventpb "github.com/agentydragon/ducktape/agentplane/proto/event"
	eventlogpb "github.com/agentydragon/ducktape/agentplane/proto/event_log"
	"github.com/agentydragon/ducktape/agentplane/testing/postgres"
	"github.com/google/uuid"
	"google.golang.org/protobuf/proto"
)

func TestRetireHTTPBodyPreservesDigestAndReplay(t *testing.T) {
	ctx := t.Context()
	db := baselineDB(t)
	migratetest.UpTo(t, db, schema, 36)
	id := uuid.New()
	store := storage.NewStore(db, storage.Options{}).WithReadScope(storage.AllSessions())
	if _, err := store.BindWriter(ctx, id, storage.ServiceAccountWriter{Namespace: "fixture", Name: "writer", UID: "fixture-uid"}, ""); err != nil {
		t.Fatal(err)
	}
	payload := []byte("fixture")
	digest := sha256.Sum256(payload)
	entry := &eventlogpb.EventEntry{
		Cursor: 1, Origin: &eventlogpb.EventOrigin{SourceId: "fixture", Sequence: 1},
		Event: &eventpb.Event{Observation: &eventpb.Event_BoundaryRecord{BoundaryRecord: &eventpb.BoundaryRecord{
			Boundary: "provider_wire", Direction: "received", HttpBodySha256: digest[:],
		}}},
	}
	if _, err := store.Append(ctx, id, []*eventlogpb.EventEntry{entry}); err != nil {
		t.Fatal(err)
	}
	postgres.Exec(t, db, `INSERT INTO session_http_body(session_id,cursor,payload,captured_at) VALUES($1,1,$2,now())`, id, payload)
	if err := Up(ctx, db); err == nil || !strings.Contains(err.Error(), "session_http_body still contains") {
		t.Fatalf("expected nonempty table to block retirement, got %v", err)
	}
	if postgres.Count(t, db, `SELECT count(*) FROM session_http_body WHERE session_id=$1 AND payload=$2`, id, payload) != 1 {
		t.Fatal("failed retirement lost a body")
	}
	postgres.Exec(t, db, `DELETE FROM session_http_body WHERE session_id=$1`, id)
	migratetest.UpTo(t, db, schema, 37)
	if postgres.Count(t, db, `SELECT count(*) FROM pg_class WHERE oid=to_regclass('session_http_body')`) != 0 {
		t.Fatal("empty detached table survived retirement")
	}
	if err := migratetest.Through(t, schema, 36).Up(ctx, db); err != nil {
		t.Fatalf("capture-free rollback failed: %v", err)
	}
	page, err := store.ReadPage(ctx, id, 0, 10)
	if err != nil || len(page.Entries) != 1 || !proto.Equal(page.Entries[0], entry) {
		t.Fatalf("digest entry changed after retirement: %v, %v", page, err)
	}
	if cursor, err := store.Append(ctx, id, []*eventlogpb.EventEntry{entry}); err != nil || cursor != 1 {
		t.Fatalf("replay after retirement: cursor %d, err %v", cursor, err)
	}
}
