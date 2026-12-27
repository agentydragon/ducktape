package migrations

import (
	"testing"

	historypb "github.com/agentydragon/ducktape/agentplane/history_service/api/history_servicepb"
	"github.com/agentydragon/ducktape/agentplane/postgres/migrate/migratetest"
	sessionpb "github.com/agentydragon/ducktape/agentplane/proto/session"
	"github.com/agentydragon/ducktape/agentplane/proto/sessionplacement"
	"github.com/agentydragon/ducktape/agentplane/testing/postgres"
	"github.com/google/uuid"
	"google.golang.org/protobuf/proto"
)

func TestHistoryPlacementRewrite(t *testing.T) {
	db := baselineDB(t)
	ctx := t.Context()
	migratetest.UpTo(t, db, testSchema, 48)
	encode := func(m proto.Message) []byte {
		t.Helper()
		b, err := proto.Marshal(m)
		if err != nil {
			t.Fatal(err)
		}
		return b
	}
	id := uuid.New()
	host, previous := uuid.NewString(), uuid.NewString()
	snapshot := func(uid string, legacy bool) *sessionpb.Attached {
		p := sessionplacement.ForHarness(sessionpb.Harness_HARNESS_CODEX, uid)
		if legacy {
			h := p.GetEnvironmentHosted()
			h.EnvironmentUid = ""
			// Reserved field 1 contained a name (1) and 36-byte UID (2).
			h.ProtoReflect().SetUnknown([]byte("\x0a\x2b\x0a\x03box\x12\x24" + uid))
		}
		a := &sessionpb.Attached{SessionId: id.String(), LastCursor: 17, Spec: &sessionpb.SessionSpec{Placement: p}}
		a.ProtoReflect().SetUnknown([]byte("\x80\x06\x01"))
		return a
	}
	feed := func(uid string, legacy bool) []byte {
		return encode(&historypb.SessionFeedState{Attached: snapshot(uid, legacy)})
	}
	postgres.Exec(t, db, "INSERT INTO session_history(id,last_cursor,environment_uid,feed_state) VALUES ($1,17,$2,$3)", id, host, feed(host, true))
	postgres.Exec(t, db, "INSERT INTO thread_history_summary(thread_id,attached) VALUES ($1,$2)", id, encode(snapshot(previous, true)))
	blank := encode(&historypb.SessionFeedState{Attached: &sessionpb.Attached{LastCursor: 31}})
	postgres.Exec(t, db, "INSERT INTO session_history(id,last_cursor,feed_state) VALUES ($1,31,$2)", uuid.New(), blank)
	if err := testSchema.Up(ctx, db); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"feed_placement_uid", "summary_placement_uid"} {
		if err := Background.RequireFinished(name, testOptions)(ctx, db); err != nil {
			t.Fatal(err)
		}
	}
	if postgres.Count(t, db, "SELECT count(*) FROM session_history WHERE id=$1 AND feed_state=$2 AND last_cursor=17 AND environment_uid=$3", id, feed(host, false), host) != 1 {
		t.Fatal("feed lost its placement or other fields")
	}
	if postgres.Count(t, db, "SELECT count(*) FROM thread_history_summary WHERE thread_id=$1 AND attached=$2", id, encode(snapshot(previous, false))) != 1 {
		t.Fatal("lagging summary must keep its own UID")
	}
	if postgres.Count(t, db, "SELECT count(*) FROM session_history WHERE feed_state=$1 AND environment_uid IS NULL", blank) != 1 {
		t.Fatal("changed pre-placement feed")
	}
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	batch := placementBatch(feedPlacement, 32)
	if step, err := batch(ctx, tx, nil); err != nil || step.Rows != 0 {
		t.Fatalf("repeat pass: %+v, %v", step, err)
	}
	if _, err := tx.ExecContext(ctx, "UPDATE session_history SET feed_state=$1 WHERE id=$2", feed(previous, true), id); err != nil {
		t.Fatal(err)
	}
	if _, err := batch(ctx, tx, nil); err == nil {
		t.Fatal("accepted a placement conflicting with the journal UID")
	}
}
