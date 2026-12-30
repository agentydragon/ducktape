package projection

import (
	"context"
	"database/sql"
	"testing"

	historypb "github.com/agentydragon/ducktape/agentplane/history_service/api/history_servicepb"
	historytesting "github.com/agentydragon/ducktape/agentplane/history_service/testing"
	eventpb "github.com/agentydragon/ducktape/agentplane/proto/event"
	eventlogpb "github.com/agentydragon/ducktape/agentplane/proto/event_log"
	"github.com/google/uuid"
	"google.golang.org/protobuf/proto"
)

const (
	testSource = "test-runner"
	testEpoch  = "test-epoch"
)

func entry(cursor uint64, observation *eventpb.Event, sourceSequences ...uint64) *eventlogpb.EventEntry {
	observation.SourceSequences = sourceSequences
	return &eventlogpb.EventEntry{
		Cursor: cursor,
		Origin: &eventlogpb.EventOrigin{SourceId: testSource, Sequence: cursor},
		Event:  observation,
	}
}

func native(cursor uint64) *eventlogpb.EventEntry {
	return entry(cursor, &eventpb.Event{Observation: &eventpb.Event_Native{Native: &eventpb.Native{Line: "{}"}}})
}

func pageOf(entries ...*eventlogpb.EventEntry) *historypb.ReadSessionEventsResponse {
	return &historypb.ReadSessionEventsResponse{Entries: entries, LastCursor: entries[len(entries)-1].Cursor}
}

func withTx(t *testing.T, db *sql.DB, f func(tx *sql.Tx) error) error {
	t.Helper()
	tx, err := db.BeginTx(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := f(tx); err != nil {
		tx.Rollback()
		return err
	}
	return tx.Commit()
}

func record(t *testing.T, db *sql.DB, sessionID uuid.UUID, page *historypb.ReadSessionEventsResponse) error {
	t.Helper()
	return withTx(t, db, func(tx *sql.Tx) error {
		return RecordSessionFold(context.Background(), tx, sessionID, testSource, page, testEpoch)
	})
}

func mustRecord(t *testing.T, db *sql.DB, sessionID uuid.UUID, page *historypb.ReadSessionEventsResponse) {
	t.Helper()
	if err := record(t, db, sessionID, page); err != nil {
		t.Fatal(err)
	}
}

type storedEntity struct {
	kind, id         string
	cursor, revision uint64
	index            uint64
	pending          bool
	textRef          *historypb.SessionViewPayloadReference
	state            []byte
}

func entities(t *testing.T, db *sql.DB, sessionID uuid.UUID) map[string]storedEntity {
	t.Helper()
	rows, err := db.Query(`SELECT entity_kind, entity_id, cursor, revision_cursor, entity_index, pending, state
		FROM session_view_entity WHERE session_id = $1`, sessionID)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	found := map[string]storedEntity{}
	for rows.Next() {
		var entity storedEntity
		var state []byte
		if err := rows.Scan(&entity.kind, &entity.id, &entity.cursor, &entity.revision, &entity.index, &entity.pending, &state); err != nil {
			t.Fatal(err)
		}
		entity.state = state
		if entity.kind == "item" {
			item := &historypb.SessionViewItem{}
			if err := proto.Unmarshal(state, item); err != nil {
				t.Fatal(err)
			}
			entity.textRef = item.TextRef
		}
		found[entity.kind+"/"+entity.id] = entity
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return found
}

// bodyOf reads the text a reference spans, straight from the chunk table.
func bodyOf(t *testing.T, db *sql.DB, sessionID uuid.UUID, reference historypb.SessionViewPayloadReference) string {
	t.Helper()
	field, err := payloadFieldSQLName(reference.Field)
	if err != nil {
		t.Fatal(err)
	}
	return historytesting.PayloadText(t, db, sessionID, &reference, field)
}
