package migrations

import (
	"context"
	"database/sql"
	"errors"
	"testing"

	"github.com/agentydragon/ducktape/agentplane/history_service/internal/storage"
	"github.com/agentydragon/ducktape/agentplane/journal/eventblock"
	"github.com/agentydragon/ducktape/agentplane/postgres/background"
	eventpb "github.com/agentydragon/ducktape/agentplane/proto/event"
	eventlogpb "github.com/agentydragon/ducktape/agentplane/proto/event_log"
	"github.com/agentydragon/ducktape/agentplane/testing/postgres"
	"github.com/google/uuid"
	"github.com/lib/pq"
	"google.golang.org/protobuf/proto"
)

const (
	fullResponse    = `{"id":"resp_fixture","status":"completed","instructions":"echoed instructions","output":[{"type":"message"}],"usage":{"total_tokens":17}}`
	summaryResponse = `{"id":"resp_fixture","status":"completed","usage":{"total_tokens":17}}`
	createdEvent    = `{"response":` + fullResponse + `,"sequence_number":0,"type":"response.created"}`
	itemEvent       = `{"item":{"instructions":"item field","type":"message"},"sequence_number":1,"type":"response.output_item.done"}`
	completedEvent  = `{"response":` + fullResponse + `,"sequence_number":2,"type":"response.completed"}`
	failureResult   = `{"reason":"fixture failure","response":` + fullResponse + `}`
)

var (
	sessionA = uuid.MustParse("00000000-0000-0000-0000-00000000000a")
	sessionB = uuid.MustParse("00000000-0000-0000-0000-00000000000b")
)

func TestResponseSummariesRewriteStoredResponses(t *testing.T) {
	db, history := responseSummaryDB(t)
	// A Session without boundary records sorts first.
	appendEvents(t, history, uuid.MustParse("00000000-0000-0000-0000-000000000001"),
		&eventpb.Event{Observation: &eventpb.Event_HarnessStarted{HarnessStarted: &eventpb.HarnessStarted{}}})
	for _, session := range []uuid.UUID{sessionA, sessionB} {
		appendEvents(t, history, session,
			boundaryEvent("provider", "received", createdEvent), boundaryEvent("provider", "received", itemEvent),
			boundaryEvent("sampling", "result", `{"response":`+fullResponse+`}`), boundaryEvent("sampling", "result", failureResult),
			boundaryEvent("provider", "received", completedEvent))
		seal(t, db, session, 1, 3)
		seal(t, db, session, 4, 4)
	}

	// Pages of one entry cross from one Session into the next.
	paged := background.Set{Table: Background.Table, Migrations: []background.Migration{
		background.New("response_summary_rows", responseSummaryRows(1)),
		background.New("response_summary_blocks", responseSummaryBlocks(1)),
	}}
	for _, migration := range paged.Migrations {
		if err := paged.RequireFinished(migration.Name, testOptions)(t.Context(), db); err != nil {
			t.Fatal(err)
		}
	}

	want := []string{
		`{"response":` + summaryResponse + `,"sequence_number":0,"type":"response.created"}`,
		itemEvent,
		`{"response":` + summaryResponse + `}`,
		failureResult,
		`{"response":` + summaryResponse + `,"sequence_number":2,"type":"response.completed"}`,
	}
	for _, session := range []uuid.UUID{sessionA, sessionB} {
		// History reads the rewritten blocks through their cursor and size index.
		page, err := history.ReadPage(t.Context(), session, 0, 10)
		if err != nil {
			t.Fatal(err)
		}
		if len(page.Entries) != len(want) {
			t.Fatalf("%s holds %d entries; want %d", session, len(page.Entries), len(want))
		}
		for index, entry := range page.Entries {
			if got := string(entry.GetEvent().GetBoundaryRecord().GetPayload()); got != want[index] {
				t.Errorf("%s cursor %d\n got %s\nwant %s", session, entry.GetCursor(), got, want[index])
			}
		}
	}
}

func TestResponseSummaryBlocksStopAtABusySession(t *testing.T) {
	db, history := responseSummaryDB(t)
	for _, session := range []uuid.UUID{sessionA, sessionB} {
		appendEvents(t, history, session, boundaryEvent("provider", "received", createdEvent))
		seal(t, db, session, 1, 1)
	}
	writer, err := db.BeginTx(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer writer.Rollback()
	if _, err := writer.ExecContext(t.Context(), `SELECT 1 FROM session_history WHERE id=$1 FOR UPDATE`, sessionB); err != nil {
		t.Fatal(err)
	}
	batch := responseSummaryBlocks(8)
	step := runBatch(t, db, func(ctx context.Context, tx *sql.Tx) (background.Step[sessionKey], error) { return batch(ctx, tx, nil) })
	if step.Next == nil || *step.Next != (sessionKey{SessionID: sessionB}) || step.Rows != 1 || step.Skipped != 0 {
		t.Fatalf("step=%+v next=%+v; want the batch to end before the busy Session", step, step.Next)
	}
	// A batch that starts at the busy Session waits for it, within the lock timeout.
	_, err = postgresBatch(t.Context(), db, func(ctx context.Context, tx *sql.Tx) (background.Step[sessionKey], error) {
		return batch(ctx, tx, step.Next)
	})
	var pqErr *pq.Error
	if !errors.As(err, &pqErr) || pqErr.Code != "55P03" {
		t.Fatalf("batch at the busy Session error=%v; want a lock timeout", err)
	}
	if err := writer.Rollback(); err != nil {
		t.Fatal(err)
	}
	if step := runBatch(t, db, func(ctx context.Context, tx *sql.Tx) (background.Step[sessionKey], error) {
		return batch(ctx, tx, step.Next)
	}); step.Rows != 1 || step.Next != nil {
		t.Fatalf("step=%+v; want the freed Session's block rewritten and the pass ended", step)
	}
}

func responseSummaryDB(t *testing.T) (*sql.DB, *storage.Store) {
	t.Helper()
	db := baselineDB(t)
	if err := testSchema.Up(t.Context(), db); err != nil {
		t.Fatal(err)
	}
	return db, storage.NewStore(db, storage.Options{}).WithReadScope(storage.AllSessions())
}

func boundaryEvent(boundary, direction, payload string) *eventpb.Event {
	return &eventpb.Event{Observation: &eventpb.Event_BoundaryRecord{BoundaryRecord: &eventpb.BoundaryRecord{
		Boundary: boundary, Direction: direction, MediaType: "application/json", FragmentCount: 1, Payload: []byte(payload),
	}}}
}

// appendEvents stores events as a new Session's journal rows from cursor 1.
func appendEvents(t *testing.T, history *storage.Store, session uuid.UUID, events ...*eventpb.Event) {
	t.Helper()
	if _, err := history.BindWriter(t.Context(), session, storage.ServiceAccountWriter{Namespace: "fixture", Name: "fixture-writer", UID: "fixture-uid"}, ""); err != nil {
		t.Fatal(err)
	}
	var entries []*eventlogpb.EventEntry
	for index, event := range events {
		cursor := uint64(index + 1)
		entries = append(entries, &eventlogpb.EventEntry{Cursor: cursor, Origin: &eventlogpb.EventOrigin{SourceId: "fixture-source", Sequence: cursor}, Event: event})
	}
	if _, err := history.Append(t.Context(), session, entries); err != nil {
		t.Fatal(err)
	}
}

// seal moves the boundary-record rows first through last of session into one block, as ingress seals them.
func seal(t *testing.T, db *sql.DB, session uuid.UUID, first, last int) {
	t.Helper()
	var stored pq.ByteaArray
	if err := db.QueryRowContext(t.Context(), `SELECT array_agg(payload ORDER BY cursor) FROM session_event
		WHERE session_id=$1 AND cursor BETWEEN $2 AND $3`, session, first, last).Scan(&stored); err != nil {
		t.Fatal(err)
	}
	var cursors pq.Int64Array
	var sizes pq.Int32Array
	for _, frame := range stored {
		entry := new(eventlogpb.EventEntry)
		if err := proto.Unmarshal(frame, entry); err != nil {
			t.Fatal(err)
		}
		cursors = append(cursors, int64(entry.GetCursor()))
		sizes = append(sizes, int32(proto.Size(entry)))
	}
	packer, err := eventblock.NewPacker(eventblock.DefaultProfile(eventblock.MaxEntries))
	if err != nil {
		t.Fatal(err)
	}
	payload, err := packer.Encode(stored)
	if err != nil {
		t.Fatal(err)
	}
	postgres.Exec(t, db, `DELETE FROM session_event WHERE session_id=$1 AND cursor BETWEEN $2 AND $3`, session, first, last)
	postgres.Exec(t, db, `INSERT INTO session_event_block(session_id,first_cursor,last_cursor,kind,cursors,sizes,payload)
		VALUES ($1,$2,$3,$4,$5,$6,$7)`, session, first, last, boundaryRecords, cursors, sizes, payload)
}

func runBatch(t *testing.T, db *sql.DB, batch func(context.Context, *sql.Tx) (background.Step[sessionKey], error)) background.Step[sessionKey] {
	t.Helper()
	step, err := postgresBatch(t.Context(), db, batch)
	if err != nil {
		t.Fatal(err)
	}
	return step
}

// postgresBatch commits one batch with a short lock timeout, as the Runner sets one.
func postgresBatch(ctx context.Context, db *sql.DB, batch func(context.Context, *sql.Tx) (background.Step[sessionKey], error)) (background.Step[sessionKey], error) {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return background.Step[sessionKey]{}, err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `SET LOCAL lock_timeout = '100ms'`); err != nil {
		return background.Step[sessionKey]{}, err
	}
	step, err := batch(ctx, tx)
	if err != nil {
		return step, err
	}
	return step, tx.Commit()
}
