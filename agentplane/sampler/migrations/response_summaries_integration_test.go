package migrations

import (
	"context"
	"database/sql"
	"errors"
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/journal/eventblock"
	"github.com/agentydragon/ducktape/agentplane/postgres/background"
	eventpb "github.com/agentydragon/ducktape/agentplane/proto/event"
	eventlogpb "github.com/agentydragon/ducktape/agentplane/proto/event_log"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/eventcodec"
	"github.com/agentydragon/ducktape/agentplane/testing/postgres"
	"github.com/lib/pq"
	"google.golang.org/protobuf/proto"
)

var testOptions = background.Options{Lease: time.Minute, LockTimeout: time.Second, Poll: time.Second, MaxRetainedWAL: 1 << 30}

const (
	fullResponse    = `{"id":"resp_fixture","status":"completed","instructions":"echoed instructions","output":[{"type":"message"}],"usage":{"total_tokens":17}}`
	summaryResponse = `{"id":"resp_fixture","status":"completed","usage":{"total_tokens":17}}`
	createdEvent    = `{"response":` + fullResponse + `,"sequence_number":0,"type":"response.created"}`
	itemEvent       = `{"item":{"instructions":"item field","type":"message"},"sequence_number":1,"type":"response.output_item.done"}`
	completedEvent  = `{"response":` + fullResponse + `,"sequence_number":2,"type":"response.completed"}`
	failureResult   = `{"reason":"fixture failure","response":` + fullResponse + `}`
)

func TestResponseSummariesRewriteStoredResponses(t *testing.T) {
	db := migratedDB(t)
	conversation := insertSession(t, db, "session-a")
	insertSession(t, db, "session-b")
	for _, session := range []string{"session-a", "session-b"} {
		insertBlock(t, db, session, 1,
			record("provider", "received", createdEvent), record("provider", "received", itemEvent), record("sampling", "result", `{"response":`+fullResponse+`}`))
		insertBlock(t, db, session, 4, record("sampling", "result", failureResult))
		insertStandalone(t, db, session, 5, record("provider", "received", completedEvent))
	}
	insertIntent(t, db, conversation, "00000000-0000-0000-0000-00000000000a", "sampling", `{"response":`+fullResponse+`}`)
	insertIntent(t, db, conversation, "00000000-0000-0000-0000-00000000000b", "compaction", failureResult)
	insertIntent(t, db, conversation, "00000000-0000-0000-0000-00000000000c", "cell", `{"response":`+fullResponse+`}`)

	// Pages of one key cross from one Session into the next.
	paged := background.Set{Table: Background.Table, Migrations: []background.Migration{
		background.New("response_summary_events", responseSummaryEvents(1)),
		background.New("response_summary_blocks", responseSummaryBlocks(1)),
		background.New("response_summary_intents", responseSummaryIntents(1)),
	}}
	for _, migration := range paged.Migrations {
		if err := paged.RequireFinished(migration.Name, testOptions)(t.Context(), db); err != nil {
			t.Fatal(err)
		}
	}

	for _, session := range []string{"session-a", "session-b"} {
		want := []string{
			`{"response":` + summaryResponse + `,"sequence_number":0,"type":"response.created"}`,
			itemEvent,
			`{"response":` + summaryResponse + `}`,
			failureResult,
			`{"response":` + summaryResponse + `,"sequence_number":2,"type":"response.completed"}`,
		}
		for cursor, payload := range journalPayloads(t, db, session) {
			if payload != want[cursor-1] {
				t.Errorf("%s cursor %d\n got %s\nwant %s", session, cursor, payload, want[cursor-1])
			}
		}
	}
	for id, want := range map[string]string{
		"00000000-0000-0000-0000-00000000000a": `{"response":` + summaryResponse + `}`,
		"00000000-0000-0000-0000-00000000000b": failureResult,
		"00000000-0000-0000-0000-00000000000c": `{"response":` + fullResponse + `}`,
	} {
		var got string
		if err := db.QueryRowContext(t.Context(), `SELECT result_json::text FROM sampler_intent WHERE id=$1`, id).Scan(&got); err != nil {
			t.Fatal(err)
		}
		if got != want {
			t.Errorf("intent %s result\n got %s\nwant %s", id, got, want)
		}
	}
}

func TestResponseSummaryBlocksStopAtABusySession(t *testing.T) {
	db := migratedDB(t)
	for _, session := range []string{"session-a", "session-b"} {
		insertSession(t, db, session)
		insertBlock(t, db, session, 1, record("provider", "received", createdEvent))
	}
	writer, err := db.BeginTx(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer writer.Rollback()
	if _, err := writer.ExecContext(t.Context(), `SELECT 1 FROM sampler_session WHERE id='session-b' FOR UPDATE`); err != nil {
		t.Fatal(err)
	}
	batch := responseSummaryBlocks(8)
	step := runBatch(t, db, func(ctx context.Context, tx *sql.Tx) (background.Step[journalKey], error) { return batch(ctx, tx, nil) })
	if step.Next == nil || *step.Next != (journalKey{SessionID: "session-a", Sequence: 1}) || step.Rows != 1 || step.Skipped != 0 {
		t.Fatalf("step=%+v next=%+v; want the page to end after session-a's block", step, step.Next)
	}
	// A page that starts at the busy Session waits for it, within the lock timeout.
	_, err = postgresBatch(t.Context(), db, func(ctx context.Context, tx *sql.Tx) (background.Step[journalKey], error) {
		return batch(ctx, tx, step.Next)
	})
	if !isLockTimeout(err) {
		t.Fatalf("batch at the busy Session error=%v; want a lock timeout", err)
	}
	if err := writer.Rollback(); err != nil {
		t.Fatal(err)
	}
	if step := runBatch(t, db, func(ctx context.Context, tx *sql.Tx) (background.Step[journalKey], error) {
		return batch(ctx, tx, step.Next)
	}); step.Rows != 1 {
		t.Fatalf("step=%+v; want session-b's block rewritten once it is free", step)
	}
}

func migratedDB(t *testing.T) *sql.DB {
	t.Helper()
	db := postgres.Open(t, integrationDatabase.Clone(t))
	if err := Up(t.Context(), db); err != nil {
		t.Fatal(err)
	}
	return db
}

func insertSession(t *testing.T, db *sql.DB, session string) string {
	t.Helper()
	var conversation string
	if err := db.QueryRowContext(t.Context(), `WITH c AS (
		INSERT INTO sampler_conversation(id,api) VALUES(gen_random_uuid(),'responses') RETURNING id
	) INSERT INTO sampler_session(id,conversation_id,account_uid,configuration,model,effort,source_id,cursor)
	SELECT $1,id,'owner','','model','medium','source',5 FROM c RETURNING conversation_id`, session).Scan(&conversation); err != nil {
		t.Fatal(err)
	}
	return conversation
}

// insertIntent inserts an intent; a sampling or compaction one gets the step and first attempt that its
// deferred constraints require.
func insertIntent(t *testing.T, db *sql.DB, conversation, id, kind, result string) {
	t.Helper()
	tx, err := db.BeginTx(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	exec := func(query string, args ...any) {
		if _, err := tx.ExecContext(t.Context(), query, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec(`INSERT INTO sampler_intent(id,conversation_id,generation,effect_kind,request_json,result_json) VALUES ($1,$2,1,$3,'{}',$4)`,
		id, conversation, kind, result)
	if kind == "sampling" || kind == "compaction" {
		exec(`INSERT INTO sampler_model_step(step_id,conversation_id,kind,budget) VALUES ($1,$2,$3,1)`, id, conversation, kind)
		exec(`INSERT INTO sampler_provider_attempt(intent_id,step_id,conversation_id,attempt_no,lease_until) VALUES ($1,$1,$2,1,now())`,
			id, conversation)
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
}

func record(boundary, direction, payload string) *eventpb.BoundaryRecord {
	return &eventpb.BoundaryRecord{Boundary: boundary, Direction: direction, MediaType: "application/json", FragmentCount: 1, Payload: []byte(payload)}
}

func entries(t *testing.T, first int, records ...*eventpb.BoundaryRecord) [][]byte {
	t.Helper()
	var frames [][]byte
	for index, boundary := range records {
		frame, err := proto.Marshal(&eventlogpb.EventEntry{Cursor: uint64(first + index), Event: &eventpb.Event{
			Observation: &eventpb.Event_BoundaryRecord{BoundaryRecord: boundary},
		}})
		if err != nil {
			t.Fatal(err)
		}
		frames = append(frames, frame)
	}
	return frames
}

func insertBlock(t *testing.T, db *sql.DB, session string, first int, records ...*eventpb.BoundaryRecord) {
	t.Helper()
	packer, err := eventblock.NewPacker(eventblock.DefaultProfile(eventblock.MaxEntries))
	if err != nil {
		t.Fatal(err)
	}
	payload, err := packer.Encode(entries(t, first, records...))
	if err != nil {
		t.Fatal(err)
	}
	postgres.Exec(t, db, `INSERT INTO sampler_event_block(session_id,first_sequence,last_sequence,payload) VALUES ($1,$2,$3,$4)`,
		session, first, first+len(records)-1, payload)
}

func insertStandalone(t *testing.T, db *sql.DB, session string, cursor int, boundary *eventpb.BoundaryRecord) {
	t.Helper()
	entry, err := eventcodec.Encode(entries(t, cursor, boundary)[0])
	if err != nil {
		t.Fatal(err)
	}
	postgres.Exec(t, db, `INSERT INTO sampler_event(session_id,sequence,entry) VALUES ($1,$2,$3)`, session, cursor, entry)
}

// journalPayloads maps each stored cursor of session to its boundary record's payload.
func journalPayloads(t *testing.T, db *sql.DB, session string) map[int]string {
	t.Helper()
	payloads := map[int]string{}
	add := func(frames [][]byte) {
		for _, frame := range frames {
			entry := new(eventlogpb.EventEntry)
			if err := proto.Unmarshal(frame, entry); err != nil {
				t.Fatal(err)
			}
			payloads[int(entry.GetCursor())] = string(entry.GetEvent().GetBoundaryRecord().GetPayload())
		}
	}
	var blocks pq.ByteaArray
	if err := db.QueryRowContext(t.Context(), `SELECT array_agg(payload) FROM sampler_event_block WHERE session_id=$1`, session).Scan(&blocks); err != nil {
		t.Fatal(err)
	}
	for _, block := range blocks {
		frames, err := eventblock.Decode(block)
		if err != nil {
			t.Fatal(err)
		}
		add(frames)
	}
	var standalone pq.ByteaArray
	if err := db.QueryRowContext(t.Context(), `SELECT array_agg(entry) FROM sampler_event WHERE session_id=$1`, session).Scan(&standalone); err != nil {
		t.Fatal(err)
	}
	for _, stored := range standalone {
		frame, err := eventcodec.Uncompress(stored)
		if err != nil {
			t.Fatal(err)
		}
		add([][]byte{frame})
	}
	if len(payloads) != 5 {
		t.Fatalf("%s holds cursors %v; want 1 through 5", session, payloads)
	}
	return payloads
}

func runBatch(t *testing.T, db *sql.DB, batch func(context.Context, *sql.Tx) (background.Step[journalKey], error)) background.Step[journalKey] {
	t.Helper()
	step, err := postgresBatch(t.Context(), db, batch)
	if err != nil {
		t.Fatal(err)
	}
	return step
}

// postgresBatch commits one batch with a short lock timeout, as the Runner sets one.
func postgresBatch(ctx context.Context, db *sql.DB, batch func(context.Context, *sql.Tx) (background.Step[journalKey], error)) (background.Step[journalKey], error) {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return background.Step[journalKey]{}, err
	}
	defer tx.Rollback()
	if _, err := tx.ExecContext(ctx, `SET LOCAL lock_timeout = '100ms'`); err != nil {
		return background.Step[journalKey]{}, err
	}
	step, err := batch(ctx, tx)
	if err != nil {
		return step, err
	}
	return step, tx.Commit()
}

func isLockTimeout(err error) bool {
	var pqErr *pq.Error
	return errors.As(err, &pqErr) && pqErr.Code == "55P03"
}
