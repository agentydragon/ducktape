package sessionstore

import (
	"bytes"
	"context"
	"database/sql"
	"strings"
	"testing"

	"github.com/agentydragon/ducktape/agentplane/journal/eventblock"
	eventpb "github.com/agentydragon/ducktape/agentplane/proto/event"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/eventcodec"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/sqlcdb"
)

func appendAPBTestJournalThrough(t *testing.T, store *Store, id string, through uint64) {
	t.Helper()
	shareable := []byte(strings.Repeat("shared event evidence ", 28))
	if err := store.transaction(t.Context(), "sampler.test_fixture", func(ctx context.Context, tx *sql.Tx) error {
		_, session, err := lockSessionHeader(ctx, tx, id)
		if err != nil {
			return err
		}
		for session.Cursor < through {
			payload := shareable
			if session.Cursor%2 == 0 {
				payload = shareable[:64]
			}
			if _, err := store.appendEvent(ctx, tx, session, &eventpb.Event{Observation: &eventpb.Event_BoundaryRecord{
				BoundaryRecord: &eventpb.BoundaryRecord{Payload: payload, MediaType: "text/plain", CorrelationId: "fixture"},
			}}); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

func eventFrames(t *testing.T, store *Store, sessionID string, first, last uint64) [][]byte {
	t.Helper()
	stored, err := journalFrames(t.Context(), blockReadLimits{}, store.DB(), sessionID, first, last)
	if err != nil {
		t.Fatal(err)
	}
	frames := make([][]byte, len(stored))
	for i, frame := range stored {
		frames[i], err = eventcodec.Uncompress(frame.wire)
		if err != nil {
			t.Fatal(err)
		}
	}
	return frames
}

func replaceRowsWithBlock(t *testing.T, store *Store, sessionID string, first, last uint64) {
	t.Helper()
	frames := eventFrames(t, store, sessionID, first, last)
	packer, err := eventblock.NewPacker(eventblock.Profile{TargetBytes: 64 << 10, TargetEntries: eventblock.MaxEntries, Level: 3})
	if err != nil {
		t.Fatal(err)
	}
	payload, err := packer.Encode(frames)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.transaction(t.Context(), "sampler.test_fixture", func(ctx context.Context, tx *sql.Tx) error {
		if _, err := tx.ExecContext(ctx, `DELETE FROM sampler_event WHERE session_id=$1 AND sequence BETWEEN $2 AND $3`, sessionID, first, last); err != nil {
			return err
		}
		return sqlcdb.New(tx).InsertJournalBlock(ctx, sqlcdb.InsertJournalBlockParams{
			SessionID: sessionID, FirstSequence: int32(first), LastSequence: int32(last), Payload: payload,
		})
	}); err != nil {
		t.Fatal(err)
	}
}

func assertFramesEqual(t *testing.T, got, want [][]byte) {
	t.Helper()
	if len(got) != len(want) {
		t.Fatalf("frame count=%d, want %d", len(got), len(want))
	}
	for i := range want {
		if !bytes.Equal(got[i], want[i]) {
			t.Fatalf("frame %d changed", i)
		}
	}
}

func appendOneJournalEvent(ctx context.Context, store *Store, sessionID string) error {
	return store.transaction(ctx, "sampler.test_fixture", func(ctx context.Context, tx *sql.Tx) error {
		_, session, err := lockSessionHeader(ctx, tx, sessionID)
		if err != nil {
			return err
		}
		_, err = store.appendEvent(ctx, tx, session, &eventpb.Event{Observation: &eventpb.Event_BoundaryRecord{
			BoundaryRecord: &eventpb.BoundaryRecord{Payload: []byte("appended while repacking"), MediaType: "text/plain", CorrelationId: "concurrent"},
		}})
		return err
	})
}

// packJournalSuffix packs the Session's standalone rows after its last block into one block.
func packJournalSuffix(t *testing.T, store *Store, sessionID string) {
	t.Helper()
	var first, last uint64
	if err := store.DB().QueryRowContext(t.Context(), `SELECT
		coalesce((SELECT max(last_sequence) FROM sampler_event_block WHERE session_id=$1), 0) + 1,
		coalesce((SELECT max(sequence) FROM sampler_event WHERE session_id=$1), 0)`, sessionID).Scan(&first, &last); err != nil {
		t.Fatal(err)
	}
	if first > last {
		t.Fatal("no standalone rows to pack")
	}
	replaceRowsWithBlock(t, store, sessionID, first, last)
}
