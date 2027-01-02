package codestore

import (
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"errors"
	"os"
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/code_mode/codemodepb"
	"github.com/agentydragon/ducktape/agentplane/postgres/lease"
	"github.com/agentydragon/ducktape/agentplane/sampler/migrations"
	"github.com/agentydragon/ducktape/agentplane/testing/postgres"
	"github.com/google/uuid"
	"google.golang.org/protobuf/proto"
)

var database *postgres.Database

func TestMain(m *testing.M) {
	os.Exit(postgres.RunIntegrationTests(m.Run, migrations.Up, &database))
}

func seedSession(t testing.TB, db *sql.DB, session string, cells ...string) {
	t.Helper()
	postgres.Exec(t, db, `WITH c AS (
		INSERT INTO sampler_conversation(id,api) VALUES (gen_random_uuid(),'responses') RETURNING id
	) INSERT INTO sampler_session(id,conversation_id,service_spiffe_id,configuration,model,effort,source_id)
	SELECT $1,id,'spiffe://agentplane/fixture-sessions','','fixture-model','medium','fixture-source' FROM c`, session)
	sum := sha256.Sum256([]byte("[]"))
	digest := hex.EncodeToString(sum[:])
	postgres.Exec(t, db, `INSERT INTO code_mode_catalog(digest,tools) VALUES ($1,'[]') ON CONFLICT DO NOTHING`, digest)
	for _, cell := range cells {
		start, err := proto.Marshal(&codemodepb.CellStart{
			Source: `text("fixture")`, CatalogDigest: digest,
			Limits: &codemodepb.CellLimits{UnreadOutputBytes: 4, StoreValueBytes: 24, StoreSessionKeys: 1, StoreSessionBytes: 32},
		})
		if err != nil {
			t.Fatal(err)
		}
		postgres.Exec(t, db, `WITH origin AS (
				INSERT INTO sampler_intent(id,conversation_id,generation,effect_kind,request_proto,result_proto)
				SELECT gen_random_uuid(),conversation_id,0,'cell','','' FROM sampler_session WHERE id=$1 RETURNING id
			) INSERT INTO code_mode_cell(session_id,cell_id,origin_intent_id,catalog_digest,start_proto)
			SELECT $1,$2,id,$3,$4 FROM origin`, session, cell, digest, start)
	}
}

func TestSupervisorsShareSessionLimit(t *testing.T) {
	db := postgres.Open(t, database.Clone(t))
	seedSession(t, db, "fixture-session", "fixture-cell-one", "fixture-cell-two")
	const leaseTime = time.Minute
	type result struct {
		cell *Cell
		err  error
	}
	results := make(chan result, 2)
	begin := make(chan struct{})
	for range 2 {
		go func() {
			<-begin
			cell, err := New(db).Claim(t.Context(), uuid.New(), 1, 4, leaseTime)
			results <- result{cell, err}
		}()
	}
	close(begin)
	var claimed *Cell
	for range 2 {
		r := <-results
		if r.err != nil {
			t.Fatal(r.err)
		}
		if r.cell != nil {
			if claimed != nil {
				t.Fatal("both supervisors exceeded the shared Session limit")
			}
			claimed = r.cell
		}
	}
	if claimed == nil || claimed.ID != "fixture-cell-one" || claimed.Start.GetSource() != `text("fixture")` || string(claimed.Tools) != "[]" {
		t.Fatalf("claim did not include the oldest cell and its input: %+v", claimed)
	}

	seedSession(t, db, "fixture-other-session", "fixture-other-cell")
	other, err := New(db).Claim(t.Context(), uuid.New(), 1, 1, leaseTime)
	if err != nil || other == nil || other.ID != "fixture-other-cell" {
		t.Fatalf("full Session blocked another Session's claim: %+v, %v", other, err)
	}
}

func TestExpiredCellIsNotClaimedAgain(t *testing.T) {
	db := postgres.Open(t, database.Clone(t))
	seedSession(t, db, "fixture-session", "fixture-cell")
	store := New(db)
	const leaseTime = time.Minute
	cell, err := store.Claim(t.Context(), uuid.New(), 1, 1, leaseTime)
	if err != nil || cell == nil {
		t.Fatalf("claim = %+v, %v", cell, err)
	}
	postgres.Exec(t, db, `UPDATE code_mode_cell SET lease_until = clock_timestamp() - interval '1 second'
		WHERE session_id = $1 AND cell_id = $2`, cell.SessionID, cell.ID)

	if err := store.Renew(t.Context(), cell, leaseTime); !errors.Is(err, lease.ErrLost) {
		t.Fatalf("expired renewal = %v; want lost lease", err)
	}
	replay, err := New(db).Claim(t.Context(), uuid.New(), 1, 1, leaseTime)
	if err != nil || replay != nil {
		t.Fatalf("expired cell was eligible for replay: %+v, %v", replay, err)
	}
}

func TestSavedValueCommitsBeforeCellFinishes(t *testing.T) {
	db := postgres.Open(t, database.Clone(t))
	seedSession(t, db, "fixture-session", "fixture-cell-one", "fixture-cell-two")
	first, second := New(db), New(db)
	const leaseTime = time.Minute
	writer, err := first.Claim(t.Context(), uuid.New(), 2, 2, leaseTime)
	if err != nil || writer == nil {
		t.Fatalf("writer claim = %+v, %v", writer, err)
	}
	reader, err := second.Claim(t.Context(), uuid.New(), 2, 2, leaseTime)
	if err != nil || reader == nil {
		t.Fatalf("reader claim = %+v, %v", reader, err)
	}
	const key = "fixture\x00"
	if value, err := second.LoadValue(t.Context(), reader, key); err != nil || value != nil {
		t.Fatalf("missing value = %q, %v", value, err)
	}
	if err := first.StoreValue(t.Context(), writer, key, []byte("null")); err != nil {
		t.Fatal(err)
	}
	if value, err := second.LoadValue(t.Context(), reader, key); err != nil || string(value) != "null" {
		t.Fatalf("committed null = %q, %v", value, err)
	}
	if err := second.StoreValue(t.Context(), reader, "fixture-other", []byte("true")); !errors.Is(err, ErrStoreLimit) {
		t.Fatalf("second key = %v; want quota error", err)
	}
	const opaque = `"\u0000\ud800"`
	if err := second.StoreValue(t.Context(), reader, key, []byte(opaque)); err != nil {
		t.Fatal(err)
	}
	postgres.Exec(t, db, `UPDATE code_mode_cell SET lease_until = clock_timestamp() - interval '1 second'
		WHERE session_id = $1 AND cell_id = $2`, writer.SessionID, writer.ID)
	if err := first.StoreValue(t.Context(), writer, key, []byte("false")); !errors.Is(err, lease.ErrLost) {
		t.Fatalf("stale store = %v; want lost lease", err)
	}
	if value, err := second.LoadValue(t.Context(), reader, key); err != nil || string(value) != opaque {
		t.Fatalf("value after lease loss = %q, %v", value, err)
	}
}

func TestOutputBackpressureAndFinish(t *testing.T) {
	db := postgres.Open(t, database.Clone(t))
	seedSession(t, db, "fixture-session", "fixture-cell")
	store := New(db)
	cell, err := store.Claim(t.Context(), uuid.New(), 1, 1, time.Minute)
	if err != nil || cell == nil {
		t.Fatalf("claim = %+v, %v", cell, err)
	}
	output := &codemodepb.CellEvent{Payload: &codemodepb.CellEvent_Output{Output: &codemodepb.Output{
		Content: &codemodepb.Output_Text{Text: "hi"},
	}}}
	const maxEventBytes = 1024
	if _, err := store.Append(t.Context(), cell, []*codemodepb.CellEvent{output, output, output}, maxEventBytes); !errors.Is(err, ErrOutputBackpressure) {
		t.Fatalf("oversize batch = %v; want backpressure", err)
	}
	yield := &codemodepb.CellEvent{Payload: &codemodepb.CellEvent_YieldSignal{YieldSignal: &codemodepb.Yield{}}}
	seq, err := store.Append(t.Context(), cell, []*codemodepb.CellEvent{output, output, yield}, maxEventBytes)
	if err != nil || len(seq) != 3 || seq[0] != 1 || seq[1] != 2 || seq[2] != 3 {
		t.Fatalf("accepted batch = %v, %v; want [1 2 3]", seq, err)
	}
	if _, err := store.Append(t.Context(), cell, []*codemodepb.CellEvent{output}, maxEventBytes); !errors.Is(err, ErrOutputBackpressure) {
		t.Fatalf("append at capacity = %v; want backpressure", err)
	}
	finish := &codemodepb.Finished{Status: codemodepb.Finished_STATUS_SUCCEEDED}
	if err := store.Finish(t.Context(), cell, finish, maxEventBytes); err != nil {
		t.Fatal(err)
	}
	if err := store.Finish(t.Context(), cell, finish, maxEventBytes); !errors.Is(err, lease.ErrLost) {
		t.Fatalf("second finish = %v; want lost lease", err)
	}
	rows, err := db.QueryContext(t.Context(), `SELECT kind, event_proto FROM code_mode_cell_event
		WHERE session_id = $1 AND cell_id = $2 ORDER BY seq`, cell.SessionID, cell.ID)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	want := []*codemodepb.CellEvent{output, output, yield, {Payload: &codemodepb.CellEvent_Finished{Finished: finish}}}
	for i, kind := range []string{"output", "output", "yield", "finished"} {
		if !rows.Next() {
			t.Fatalf("committed events ended before sequence %d: %v", i+1, rows.Err())
		}
		var data []byte
		var gotKind string
		if err := rows.Scan(&gotKind, &data); err != nil {
			t.Fatal(err)
		}
		event := new(codemodepb.CellEvent)
		if err := proto.Unmarshal(data, event); err != nil || gotKind != kind || !proto.Equal(event, want[i]) {
			t.Fatalf("committed event %d = %q, %v, %v; want %q, %v", i+1, gotKind, event, err, kind, want[i])
		}
	}
	if rows.Next() || rows.Err() != nil {
		t.Fatalf("unexpected result after final event: %v", rows.Err())
	}
}

func TestMediaOutputUsesUnreadBudget(t *testing.T) {
	db := postgres.Open(t, database.Clone(t))
	seedSession(t, db, "fixture-session", "fixture-media-cell")
	store := New(db)
	cell, err := store.Claim(t.Context(), uuid.New(), 1, 1, time.Minute)
	if err != nil || cell == nil {
		t.Fatalf("claim = %+v, %v", cell, err)
	}
	media := &codemodepb.GeneratedImage{Image: &codemodepb.Image{DataUrl: "data:image/png;base64,AQID"}, OutputHint: "fixture hint"}
	cell.Start.Limits.UnreadOutputBytes = uint64(proto.Size(media))
	event := &codemodepb.CellEvent{Payload: &codemodepb.CellEvent_Output{Output: &codemodepb.Output{
		Content: &codemodepb.Output_GeneratedImage{GeneratedImage: media},
	}}}
	if _, err := store.Append(t.Context(), cell, []*codemodepb.CellEvent{event}, 1024); err != nil {
		t.Fatalf("append at the media budget: %v", err)
	}
	if _, err := store.Append(t.Context(), cell, []*codemodepb.CellEvent{event}, 1024); !errors.Is(err, ErrOutputBackpressure) {
		t.Fatalf("appending beyond the media budget = %v; want backpressure", err)
	}
}

func TestCellInputIsBoundToItsClaim(t *testing.T) {
	db := postgres.Open(t, database.Clone(t))
	seedSession(t, db, "fixture-session", "fixture-cell")
	store := New(db)
	cell, err := store.Claim(t.Context(), uuid.New(), 1, 1, time.Minute)
	if err != nil || cell == nil {
		t.Fatalf("claim = %+v, %v", cell, err)
	}
	call := &codemodepb.CellEvent{Payload: &codemodepb.CellEvent_Call{Call: &codemodepb.Call{
		Request: &codemodepb.Call_Notify{Notify: &codemodepb.Notify{Text: "fixture-notice"}},
	}}}
	seq, err := store.Append(t.Context(), cell, []*codemodepb.CellEvent{call}, 1024)
	if err != nil || len(seq) != 1 {
		t.Fatalf("call append = %v, %v", seq, err)
	}
	if got, err := store.ReadCallResult(t.Context(), cell, seq[0]); err != nil || got != nil {
		t.Fatalf("unanswered call = %v, %v", got, err)
	}
	want := &codemodepb.CallResult{Result: &codemodepb.CallResult_Committed{Committed: &codemodepb.Committed{}}}
	payload, err := proto.Marshal(want)
	if err != nil {
		t.Fatal(err)
	}
	postgres.Exec(t, db, `INSERT INTO code_mode_call_result(session_id, cell_id, seq, result_proto)
		VALUES ($1,$2,$3,$4)`, cell.SessionID, cell.ID, seq[0], payload)
	postgres.Exec(t, db, `UPDATE code_mode_cell SET cancel_requested = true
		WHERE session_id = $1 AND cell_id = $2`, cell.SessionID, cell.ID)
	if got, err := store.ReadCallResult(t.Context(), cell, seq[0]); err != nil || !proto.Equal(got, want) {
		t.Fatalf("call result = %v, %v; want %v", got, err, want)
	}
	if cancelled, err := store.CancelRequested(t.Context(), cell); err != nil || !cancelled {
		t.Fatalf("cell cancellation = %v, %v", cancelled, err)
	}
	postgres.Exec(t, db, `UPDATE code_mode_cell SET lease_until = clock_timestamp() - interval '1 second'
		WHERE session_id = $1 AND cell_id = $2`, cell.SessionID, cell.ID)
	if _, err := store.ReadCallResult(t.Context(), cell, seq[0]); !errors.Is(err, lease.ErrLost) {
		t.Fatalf("stale read = %v; want lost lease", err)
	}
}
