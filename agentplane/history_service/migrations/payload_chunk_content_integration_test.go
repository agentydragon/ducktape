package migrations

import (
	"bytes"
	"database/sql"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/postgres/background"
	"github.com/agentydragon/ducktape/agentplane/testing/postgres"
	"github.com/google/uuid"
)

var testBackgroundOptions = background.Options{
	Lease: time.Minute, LockTimeout: time.Second, Poll: time.Second, MaxRetainedWAL: 1 << 40,
}

// Texts whose JSON encodings stress the decoding: U+0000 next to escaped backslashes and literal `\u0000`.
var chunkTexts = []string{
	"plain", "a\x00b", "\x00", "\x00\x00", `\u0000`, "\\\x00", `\\u0000`, "\\\\\x00", "\x00a\x00\x00b\x00",
	"é😀 <&> \u2028", "\x01\x1f\t\n\"", `\`, strings.Repeat("large ", 2000),
}

// jsonText is the `text` History's previous writer stored: a JSON string with HTML characters left literal.
func jsonText(t *testing.T, text string) string {
	t.Helper()
	var encoded strings.Builder
	encoder := json.NewEncoder(&encoded)
	encoder.SetEscapeHTML(false)
	if err := encoder.Encode(text); err != nil {
		t.Fatal(err)
	}
	return strings.TrimSuffix(encoded.String(), "\n")
}

func insertTextChunk(t *testing.T, db *sql.DB, session uuid.UUID, index int, text string) {
	t.Helper()
	postgres.Exec(t, db, `INSERT INTO session_view_payload_chunk
		(session_id, projection_epoch, owner_cursor, owner_id, field, generation, chunk_index, text)
		VALUES ($1, 'history-v1', 1, 'test-item', 'output', 1, $2, $3::json)`, session, index, text)
}

func chunkContents(t *testing.T, db *sql.DB, session uuid.UUID) [][]byte {
	t.Helper()
	var contents [][]byte
	postgres.Scan(t, db, func(rows *sql.Rows) error {
		var content []byte
		if err := rows.Scan(&content); err != nil {
			return err
		}
		contents = append(contents, content)
		return nil
	}, `SELECT content FROM session_view_payload_chunk WHERE session_id = $1 ORDER BY chunk_index`, session)
	return contents
}

func requireContents(t *testing.T, db *sql.DB, session uuid.UUID, want []string) {
	t.Helper()
	got := chunkContents(t, db, session)
	if len(got) != len(want) {
		t.Fatalf("%d chunks, want %d", len(got), len(want))
	}
	for i := range want {
		if !bytes.Equal(got[i], []byte(want[i])) {
			t.Errorf("chunk %d content %q, want %q", i, got[i], want[i])
		}
	}
}

func TestOlderWritersChunksGetContent(t *testing.T) {
	db := baselineDB(t)
	if err := Schema().Up(t.Context(), db); err != nil {
		t.Fatal(err)
	}
	session := uuid.New()
	for i, text := range chunkTexts {
		insertTextChunk(t, db, session, i, jsonText(t, text))
	}
	requireContents(t, db, session, chunkTexts)
}

func TestPayloadChunkContentFillsChunksStoredWithoutIt(t *testing.T) {
	db := baselineDB(t)
	if err := Schema().Up(t.Context(), db); err != nil {
		t.Fatal(err)
	}
	want := append([]string{"already filled", "é😀"}, chunkTexts...)
	sessions := []uuid.UUID{uuid.New(), uuid.New()}
	postgres.Exec(t, db, `ALTER TABLE session_view_payload_chunk DISABLE TRIGGER session_view_payload_chunk_content`)
	for _, session := range sessions {
		insertTextChunk(t, db, session, 0, jsonText(t, "already filled"))
		// An earlier release's encoder escaped non-ASCII, surrogate pairs included.
		insertTextChunk(t, db, session, 1, `"\u00e9\ud83d\ude00"`)
		for i, text := range chunkTexts {
			insertTextChunk(t, db, session, i+2, jsonText(t, text))
		}
		postgres.Exec(t, db, `UPDATE session_view_payload_chunk SET content = 'already filled' WHERE session_id = $1 AND chunk_index = 0`, session)
	}
	postgres.Exec(t, db, `ALTER TABLE session_view_payload_chunk ENABLE TRIGGER session_view_payload_chunk_content`)
	// Pages of three keys, cut after the first key past 100 stored bytes, cross from one Session into the next.
	paged := background.Set{
		Table:      Background.Table,
		Migrations: []background.Migration{background.New("payload_chunk_content", payloadChunkContent(3, 100))},
	}
	if err := paged.RequireFinished("payload_chunk_content", testBackgroundOptions)(t.Context(), db); err != nil {
		t.Fatal(err)
	}
	for _, session := range sessions {
		requireContents(t, db, session, want)
	}
	if n := postgres.Count(t, db, `SELECT count(*) FROM history_service_background_migration
		WHERE name = 'payload_chunk_content' AND finished_at IS NOT NULL AND rows_done = $1`, 2*(len(want)-1)); n != 1 {
		t.Fatal("payload_chunk_content did not finish having filled every chunk without content")
	}
}
