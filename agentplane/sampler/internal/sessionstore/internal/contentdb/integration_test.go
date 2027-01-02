package contentdb

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"reflect"
	"strings"
	"testing"

	"github.com/agentydragon/ducktape/agentplane/sampler/internal/content"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/providerrequest"
	"github.com/agentydragon/ducktape/agentplane/sampler/protocol"
	"github.com/agentydragon/ducktape/agentplane/sampler/providers/responses"
	"github.com/agentydragon/ducktape/agentplane/testing/postgres"
)

func TestContentAndContextShareHashesAndFollowCallerRollback(t *testing.T) {
	db := openTestDB(t)
	tx, err := db.BeginTx(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	store := New(t.Context(), tx, providerrequest.ContentReferences)

	instructions, err := store.PutContent(content.ContentText, json.RawMessage(`"fixture instructions"`))
	if err != nil {
		t.Fatal(err)
	}
	tool, err := store.PutContent(responses.ContentOpenAITool, json.RawMessage(`{"name":"fixture_tool"}`))
	if err != nil {
		t.Fatal(err)
	}
	profilePayload, err := json.Marshal(map[string]any{
		"instructions_ref": instructions,
		"tool_refs":        []content.ContentID{tool},
	})
	if err != nil {
		t.Fatal(err)
	}
	profile, err := store.PutContent(responses.ContentOpenAIRequest, profilePayload)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Save(); err != nil {
		t.Fatal(err)
	}
	reader := New(t.Context(), tx, providerrequest.ContentReferences)
	if err := reader.Prefetch([]content.ContentID{profile}); err != nil {
		t.Fatalf("prefetch provider references: %v", err)
	}
	for _, id := range []content.ContentID{instructions, tool} {
		if _, err := reader.GetContent(id); err != nil {
			t.Fatalf("load referenced content %s: %v", id, err)
		}
	}

	firstRoot, err := store.StoreContext(protocol.APIStyleResponses, []content.ContentID{instructions, tool})
	if err != nil {
		t.Fatal(err)
	}
	extra, err := store.PutContent(content.ContentText, json.RawMessage(`"later item"`))
	if err != nil {
		t.Fatal(err)
	}
	nextRoot, err := store.AppendContextIDs(protocol.APIStyleResponses, firstRoot, 2, []content.ContentID{extra})
	if err != nil {
		t.Fatal(err)
	}
	got, err := store.LoadContext(nextRoot)
	if err != nil {
		t.Fatal(err)
	}
	if want := []content.ContentID{instructions, tool, extra}; !reflect.DeepEqual(got, want) {
		t.Fatalf("LoadContext() = %v, want %v", got, want)
	}
	branch, err := store.AppendContextIDs(protocol.APIStyleResponses, firstRoot, 2, []content.ContentID{instructions})
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name          string
		current, base string
		want          bool
	}{
		{"extends", nextRoot, firstRoot, true},
		{"shorter", firstRoot, nextRoot, false},
		{"same depth, different branch", nextRoot, branch, false},
		{"missing base", nextRoot, "missing-context", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if extends, err := store.ContextExtends(tc.current, tc.base); err != nil || extends != tc.want {
				t.Errorf("ContextExtends() = %t, %v; want %t", extends, err, tc.want)
			}
		})
	}
	if count, err := store.ContextItemCount(nextRoot); err != nil || count != 3 {
		t.Fatalf("ContextItemCount(next) = %d, %v; want 3", count, err)
	}

	missingPayload := json.RawMessage(`{"instructions_ref":"missing-content"}`)
	missingRoot, err := store.PutContent(responses.ContentOpenAIRequest, missingPayload)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Save(); err != nil {
		t.Fatal(err)
	}
	if err := store.Prefetch([]content.ContentID{missingRoot}); err == nil || !strings.Contains(err.Error(), "missing provider content") {
		t.Fatalf("Prefetch(missing reference) error = %v, want missing provider content", err)
	}

	if err := tx.Rollback(); err != nil {
		t.Fatal(err)
	}
	for _, table := range []string{"sampler_content", "sampler_context"} {
		count := postgres.Count(t, db, `SELECT COUNT(*) FROM `+table)
		if count != 0 {
			t.Fatalf("%s rows after caller rollback = %d, want 0", table, count)
		}
	}
}

func TestLoadTranscriptAfterStopsBeforeCorruptedPrefix(t *testing.T) {
	db := openTestDB(t)
	tx, err := db.BeginTx(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	store := New(t.Context(), tx, providerrequest.ContentReferences)
	ids := make([]content.ContentID, 520)
	for index := range ids {
		id, err := store.PutContent(content.ContentText, json.RawMessage(fmt.Sprintf(`"context-%03d"`, index)))
		if err != nil {
			t.Fatal(err)
		}
		ids[index] = id
	}
	const api = protocol.APIStyleResponses
	root, err := store.StoreContext(api, ids)
	if err != nil {
		t.Fatal(err)
	}
	const boundaryCount = 400
	boundary := contextChain(api, "", ids)[boundaryCount]
	if _, err := tx.ExecContext(t.Context(), `UPDATE sampler_context SET content_id=$2 WHERE id=$1`, contextChain(api, "", ids)[1], ids[1]); err != nil {
		t.Fatal(err)
	}
	var cid string
	if err := tx.QueryRowContext(t.Context(), `INSERT INTO sampler_conversation(id,api,transcript_context_id)
		VALUES(gen_random_uuid(),$1,$2) RETURNING id`, api, root).Scan(&cid); err != nil {
		t.Fatal(err)
	}
	reader := New(t.Context(), tx, providerrequest.ContentReferences)
	got, err := reader.LoadTranscriptAfter(cid, api, root, boundary, boundaryCount)
	if err != nil || !reflect.DeepEqual(got, ids[boundaryCount:]) {
		t.Fatalf("LoadTranscriptAfter() = %d records, %v; want %d suffix records", len(got), err, len(ids)-boundaryCount)
	}
	got, err = reader.LoadTranscriptAfter(cid, api, boundary, boundary, boundaryCount)
	if err != nil || len(got) != 0 {
		t.Fatalf("LoadTranscriptAfter(head == boundary) = %v, %v; want empty suffix", got, err)
	}
	if got, err := reader.TranscriptRecord(cid, api, boundaryCount); err != nil || got != ids[boundaryCount-1] {
		t.Fatalf("point read = %s, %v", got, err)
	}
	if _, err := reader.LoadTranscriptAfter(cid, api, root, "", 0); err == nil || !strings.Contains(err.Error(), "invalid provider context") {
		t.Fatalf("LoadContext() error = %v, want corrupted prefix rejection", err)
	}
}

func TestLoadTranscriptAfterRejectsIncorrectBoundaryAndCount(t *testing.T) {
	db := openTestDB(t)
	tx, err := db.BeginTx(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	store := New(t.Context(), tx, providerrequest.ContentReferences)
	storeTexts := func(prefix string) []content.ContentID {
		t.Helper()
		ids := make([]content.ContentID, 6)
		for index := range ids {
			id, err := store.PutContent(content.ContentText, json.RawMessage(fmt.Sprintf(`"%s-%d"`, prefix, index)))
			if err != nil {
				t.Fatal(err)
			}
			ids[index] = id
		}
		return ids
	}
	const api = protocol.APIStyleResponses
	ids := storeTexts("first")
	root, err := store.StoreContext(api, ids)
	if err != nil {
		t.Fatal(err)
	}
	otherIDs := storeTexts("other")
	if _, err := store.StoreContext(api, otherIDs); err != nil {
		t.Fatal(err)
	}
	chain := contextChain(api, "", ids)
	otherChain := contextChain(api, "", otherIDs)
	var cid string
	if err := tx.QueryRowContext(t.Context(), `INSERT INTO sampler_conversation(id,api,transcript_context_id)
		VALUES(gen_random_uuid(),$1,$2) RETURNING id`, api, root).Scan(&cid); err != nil {
		t.Fatal(err)
	}
	reader := New(t.Context(), tx, providerrequest.ContentReferences)
	for _, check := range []struct {
		name          string
		boundary      string
		boundaryCount int
	}{
		{name: "not an ancestor", boundary: otherChain[3], boundaryCount: 3},
		{name: "incorrect count", boundary: chain[3], boundaryCount: 2},
		{name: "missing boundary", boundary: "missing-boundary", boundaryCount: 3},
	} {
		t.Run(check.name, func(t *testing.T) {
			if _, err := reader.LoadTranscriptAfter(cid, api, root, check.boundary, check.boundaryCount); err == nil {
				t.Fatalf("LoadTranscriptAfter(%q, %d) succeeded; want rejection", check.boundary, check.boundaryCount)
			}
		})
	}
	if _, err := tx.ExecContext(t.Context(), `DELETE FROM sampler_transcript_record WHERE conversation_id=$1 AND sequence=2`, cid); err != nil {
		t.Fatal(err)
	}
	if _, err := reader.LoadTranscriptAfter(cid, api, root, "", 0); err == nil {
		t.Fatal("accepted a missing occurrence")
	}
	if _, err := tx.ExecContext(t.Context(), `UPDATE sampler_context SET item_count=item_count+1 WHERE id=$1`, root); err != nil {
		t.Fatal(err)
	}
	if _, err := reader.LoadTranscriptAfter(cid, api, root, chain[3], 3); err == nil {
		t.Fatal("LoadTranscriptAfter() accepted a chain with an invalid head count")
	}
}

func TestContentReadsVerifyStoredHash(t *testing.T) {
	db := openTestDB(t)
	tx, err := db.BeginTx(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	store := New(t.Context(), tx, providerrequest.ContentReferences)
	id, err := store.PutContent(content.ContentText, json.RawMessage(`"original"`))
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Save(); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.ExecContext(t.Context(), `UPDATE sampler_content SET payload=$2 WHERE id=$1`, id, []byte(`"changed"`)); err != nil {
		t.Fatal(err)
	}
	reader := New(t.Context(), tx, providerrequest.ContentReferences)
	if err := reader.Prefetch([]content.ContentID{id}); err == nil || !strings.Contains(err.Error(), "content hash mismatch") {
		t.Fatalf("Prefetch() error = %v, want content hash mismatch", err)
	}
	// A failed prefetch must not leave an unverified row in the cache.
	if _, err := reader.GetContent(id); err == nil || !strings.Contains(err.Error(), "content hash mismatch") {
		t.Fatalf("GetContent() error = %v, want content hash mismatch", err)
	}
}

func TestContentAndContextAcrossBatches(t *testing.T) {
	db := openTestDB(t)
	tx, err := db.BeginTx(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	store := New(t.Context(), tx, providerrequest.ContentReferences)
	ids := make([]content.ContentID, batchSize+2)
	for index := range ids {
		id, err := store.PutContent(content.ContentText, json.RawMessage(fmt.Sprintf(`"value-%03d"`, index)))
		if err != nil {
			t.Fatal(err)
		}
		ids[index] = id
	}
	if err := store.Save(); err != nil {
		t.Fatal(err)
	}
	reader := New(t.Context(), tx, providerrequest.ContentReferences)
	var timing ReadTiming
	reader.SetReadTimingObserver(func(result ReadTiming) { timing = result })
	finish := reader.MeasureReads()
	if err := reader.Prefetch(ids); err != nil {
		t.Fatalf("Prefetch(%d roots): %v", len(ids), err)
	}

	finish()
	if timing.Queries != 2 || timing.Rows != int64(len(ids)) || timing.PayloadBytes != int64(len(ids)*len(`"value-000"`)) ||
		timing.Verification <= 0 || timing.Verification > timing.ContentFetch {
		t.Fatalf("batched prefetch timing = %+v", timing)
	}
	finish = reader.MeasureReads()
	if _, err := reader.GetContent(ids[0]); err != nil {
		t.Fatal(err)
	}
	finish()
	if timing.Queries != 0 || timing.Rows != 0 || timing.PayloadBytes != 0 || timing.ContentFetch != 0 || timing.Verification != 0 {
		t.Fatalf("cache hit performed a content fetch: %+v", timing)
	}

	const api = protocol.APIStyleResponses
	prefix, err := store.StoreContext(api, ids[:1])
	if err != nil {
		t.Fatal(err)
	}
	appended, err := store.AppendContextIDs(api, prefix, 1, ids[1:])
	if err != nil {
		t.Fatal(err)
	}
	complete, err := store.StoreContext(api, ids)
	if err != nil || complete != appended {
		t.Fatalf("full context root = %q, %v, want appended root %q", complete, err, appended)
	}
	// A second branch shares the first item and diverges across two batches.
	branch := append([]content.ContentID{ids[0]}, ids...)
	other, err := store.StoreContext(api, branch)
	if err != nil {
		t.Fatal(err)
	}
	for _, check := range []struct {
		root string
		want []content.ContentID
	}{{appended, ids}, {other, branch}} {
		got, err := reader.LoadContext(check.root)
		if err != nil || !reflect.DeepEqual(got, check.want) {
			t.Fatalf("LoadContext(%s) = %d records, %v, want %d in original order", check.root, len(got), err, len(check.want))
		}
	}
}

func TestVerifiedWorkingSetOwnsPayloadsAndRetainsOnlyCurrentRows(t *testing.T) {
	ctx := t.Context()
	db := openTestDB(t)
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	writer := New(ctx, tx, providerrequest.ContentReferences)
	selected, err := writer.PutContent(content.ContentText, json.RawMessage(`"kept"`))
	if err != nil {
		t.Fatal(err)
	}
	discarded, err := writer.PutContent(content.ContentText, json.RawMessage(`"old"`))
	if err != nil {
		t.Fatal(err)
	}
	added, err := writer.PutContent(content.ContentText, json.RawMessage(`"new"`))
	if err != nil {
		t.Fatal(err)
	}
	if err := writer.Save(); err != nil {
		t.Fatal(err)
	}
	if set, _ := writer.TakeWorkingSet(1<<20, 1024); set != nil {
		t.Fatal("write transaction was allowed to share uncommitted content")
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	read, err := db.BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		t.Fatal(err)
	}
	defer read.Rollback()

	reader := NewCachedReader(ctx, read, providerrequest.ContentReferences, nil)
	if err := reader.Prefetch([]content.ContentID{selected, discarded, selected}); err != nil {
		t.Fatal(err)
	}
	row, err := reader.GetContent(selected)
	if err != nil {
		t.Fatal(err)
	}
	row.Payload[1] = 'x'
	first, reads := reader.TakeWorkingSet(1<<20, 1024)
	if first == nil || reads != (WorkingSetReads{Fetched: 2}) {
		t.Fatalf("cold render counts: %+v, retained=%t", reads, first != nil)
	}

	reader = NewCachedReader(ctx, read, providerrequest.ContentReferences, first)
	row, err = reader.GetContent(selected)
	if err != nil || string(row.Payload) != `"kept"` {
		t.Fatalf("mutation before publication changed a verified payload: %q, %v", row.Payload, err)
	}
	row.Payload[1] = 'y'
	if err := reader.Prefetch([]content.ContentID{selected, added, added}); err != nil {
		t.Fatal(err)
	}
	latest, reads := reader.TakeWorkingSet(1<<20, 1024)
	if reads != (WorkingSetReads{Reused: 1, Fetched: 1, HadPrevious: true}) {
		t.Fatalf("extended render counts: %+v", reads)
	}
	if latest == nil || len(latest.rows) != 2 || string(latest.rows[selected].Payload) != `"kept"` || string(first.rows[selected].Payload) != `"kept"` || latest.rows[discarded].ID != "" {
		t.Fatal("a later render retained unused content or changed a shared payload")
	}
}

func TestVerifiedWorkingSetByteLimit(t *testing.T) {
	row, err := content.CanonicalContent(content.ContentText, json.RawMessage("1"))
	if err != nil {
		t.Fatal(err)
	}
	// Retention pins the backing array, even for a short slice.
	row.Payload = make([]byte, 1, 4096)
	row.Payload[0] = '1'
	budget := workingSetBytes + entryBytes + len(row.ID) + len(row.Kind) + cap(row.Payload)
	reader := NewCachedReader(t.Context(), nil, providerrequest.ContentReferences, nil)
	reader.cache[row.ID] = row
	if set, _ := reader.TakeWorkingSet(budget-1, 1); set != nil {
		t.Fatal("retained a payload exceeding the byte budget")
	}
	if set, _ := reader.TakeWorkingSet(budget, 1); set == nil {
		t.Fatal("rejected a working set exactly at both limits")
	}
}

func TestVerifiedWorkingSetEntryLimit(t *testing.T) {
	const maxWorkingSetEntries = 2
	reader := NewCachedReader(t.Context(), nil, providerrequest.ContentReferences, nil)
	for i := range maxWorkingSetEntries + 1 {
		row, err := content.CanonicalContent(content.ContentText, json.RawMessage(fmt.Sprintf("%d", i)))
		if err != nil {
			t.Fatal(err)
		}
		reader.cache[row.ID] = row
	}
	set, reads := reader.TakeWorkingSet(1<<20, maxWorkingSetEntries)
	if set != nil || reads != (WorkingSetReads{Fetched: maxWorkingSetEntries + 1}) {
		t.Fatalf("oversized render counts: %+v, retained=%t", reads, set != nil)
	}
}
