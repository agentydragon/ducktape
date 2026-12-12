package sessionstore

import (
	"bytes"
	"compress/gzip"
	"testing"

	"github.com/agentydragon/ducktape/agentplane/eventblock"
	"github.com/agentydragon/ducktape/agentplane/testing/postgres"
)

type liveTailQueryRow struct {
	sequence uint64
	wire     []byte
}

func queryLiveTail(t *testing.T, store *Store, sessionID string, through uint64, profile eventblock.Profile) []liveTailQueryRow {
	t.Helper()
	first := uint64(1)
	if through >= eventblock.MaxEntries {
		first = through - eventblock.MaxEntries + 1
	}
	rows, err := store.DB().QueryContext(t.Context(), liveJournalTailQuery,
		sessionID, first, through, eventblock.MaxEntries,
		profile.TargetBytes, profile.TargetEntries, eventblock.MaxBytes+(64<<10))
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var result []liveTailQueryRow
	for rows.Next() {
		var row liveTailQueryRow
		if err := rows.Scan(&row.sequence, &row.wire); err != nil {
			t.Fatal(err)
		}
		result = append(result, row)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return result
}

func TestLiveTailGuardReturnsNoPayloadForSmallTail(t *testing.T) {
	store := newTestStore(t)
	session := openSessionForStore(t, store, "")
	appendAPBTestJournalThrough(t, store, session.ID, 3)
	profile := eventblock.Profile{TargetBytes: 64 << 10, TargetEntries: 4, Level: 3}

	rows := queryLiveTail(t, store, session.ID, 3, profile)
	if len(rows) != 0 {
		t.Fatalf("small-tail query returned payload rows: %+v", rows)
	}
}

func TestLiveTailGuardFallsBackAtThresholdsAndUnknownBoundaries(t *testing.T) {
	tests := []struct {
		name   string
		mutate func(t *testing.T, store *Store, sessionID string, profile *eventblock.Profile)
	}{
		{
			name: "entry threshold",
			mutate: func(_ *testing.T, _ *Store, _ string, profile *eventblock.Profile) {
				profile.TargetEntries = 3
			},
		},
		{
			name: "byte threshold",
			mutate: func(t *testing.T, store *Store, sessionID string, profile *eventblock.Profile) {
				frames := eventFrames(t, store, sessionID, 1, 3)
				profile.TargetBytes = 0
				for _, frame := range frames {
					profile.TargetBytes += len(frame) + 4
				}
			},
		},
		{
			name: "gzip row",
			mutate: func(t *testing.T, store *Store, sessionID string, _ *eventblock.Profile) {
				frame := eventFrames(t, store, sessionID, 1, 1)[0]
				var compressed bytes.Buffer
				writer := gzip.NewWriter(&compressed)
				if _, err := writer.Write(frame); err != nil {
					t.Fatal(err)
				}
				if err := writer.Close(); err != nil {
					t.Fatal(err)
				}
				postgres.Exec(t, store.DB(), `UPDATE sampler_event SET entry=$3 WHERE session_id=$1 AND sequence=$2`, sessionID, 1, compressed.Bytes())
			},
		},
		{
			name: "sequence gap",
			mutate: func(t *testing.T, store *Store, sessionID string, _ *eventblock.Profile) {
				postgres.Exec(t, store.DB(), `DELETE FROM sampler_event WHERE session_id=$1 AND sequence=2`, sessionID)
			},
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			store := newTestStore(t)
			session := openSessionForStore(t, store, "")
			appendAPBTestJournalThrough(t, store, session.ID, 3)
			profile := eventblock.Profile{TargetBytes: 64 << 10, TargetEntries: 128, Level: 3}
			test.mutate(t, store, session.ID, &profile)

			rows := queryLiveTail(t, store, session.ID, 3, profile)
			if len(rows) == 0 {
				t.Fatal("fallback returned no rows")
			}
			if rows[0].wire == nil {
				t.Fatalf("fallback omitted the first bounded payload: %+v", rows)
			}
		})
	}
}

func TestLiveTailGuardPreservesCountSealAndReplay(t *testing.T) {
	store := newTestStore(t)
	session := openSessionForStore(t, store, "")
	appendAPBTestJournalThrough(t, store, session.ID, 3)
	wantPrefix := eventFrames(t, store, session.ID, 1, 3)
	store.eventBlockV2Writes = true
	store.eventBlockProfile = eventblock.Profile{TargetBytes: 64 << 10, TargetEntries: 5, Level: 3}

	if rows := queryLiveTail(t, store, session.ID, 3, store.eventBlockProfile); len(rows) != 0 {
		t.Fatalf("pre-threshold tail did not take fast path: %+v", rows)
	}
	if err := appendOneJournalEvent(t.Context(), store, session.ID); err != nil {
		t.Fatal(err)
	}
	if got := postgres.Count(t, store.DB(), `SELECT count(*) FROM sampler_event_block WHERE session_id=$1`, session.ID); got != 0 {
		t.Fatalf("below-threshold append installed %d blocks", got)
	}
	if err := appendOneJournalEvent(t.Context(), store, session.ID); err != nil {
		t.Fatal(err)
	}
	if got := postgres.Count(t, store.DB(), `SELECT count(*) FROM sampler_event_block WHERE session_id=$1 AND first_sequence=1 AND last_sequence=5`, session.ID); got != 1 {
		t.Fatalf("count threshold installed %d expected blocks", got)
	}
	got := eventFrames(t, store, session.ID, 1, 5)
	assertFramesEqual(t, got[:3], wantPrefix)
}

func TestLiveTailGuardPreservesByteCuts(t *testing.T) {
	store := newTestStore(t)
	session := openSessionForStore(t, store, "")
	appendAPBTestJournalThrough(t, store, session.ID, 4)
	wantPrefix := eventFrames(t, store, session.ID, 1, 4)
	profile := eventblock.Profile{TargetBytes: len(wantPrefix[0]) + len(wantPrefix[1]) + 8, TargetEntries: 10, Level: 3}
	store.eventBlockV2Writes = true
	store.eventBlockProfile = profile

	if err := appendOneJournalEvent(t.Context(), store, session.ID); err != nil {
		t.Fatal(err)
	}
	if got := postgres.Count(t, store.DB(), `SELECT count(*) FROM sampler_event_block WHERE session_id=$1 AND
		((first_sequence=1 AND last_sequence=2) OR (first_sequence=3 AND last_sequence=4))`, session.ID); got != 2 {
		t.Fatalf("byte threshold produced %d expected blocks", got)
	}
	if got := postgres.Count(t, store.DB(), `SELECT count(*) FROM sampler_event WHERE session_id=$1 AND sequence=5`, session.ID); got != 1 {
		t.Fatalf("partial tail row count=%d, want 1", got)
	}
	assertFramesEqual(t, eventFrames(t, store, session.ID, 1, 4), wantPrefix)
}

func TestLiveTailGuardPreservesRollbackOnMalformedCompressedRow(t *testing.T) {
	store := newTestStore(t)
	session := openSessionForStore(t, store, "")
	appendAPBTestJournalThrough(t, store, session.ID, 3)
	postgres.Exec(t, store.DB(), `UPDATE sampler_event SET entry=$3 WHERE session_id=$1 AND sequence=$2`, session.ID, 1, []byte{0x1f, 0x8b, 0xff})
	store.eventBlockV2Writes = true
	store.eventBlockProfile = eventblock.Profile{TargetBytes: 64 << 10, TargetEntries: 4, Level: 3}

	if err := appendOneJournalEvent(t.Context(), store, session.ID); err == nil {
		t.Fatal("append accepted an invalid compressed row")
	}
	if got := postgres.Count(t, store.DB(), `SELECT count(*) FROM sampler_event WHERE session_id=$1`, session.ID); got != 3 {
		t.Fatalf("failed append left %d rows, want 3", got)
	}
	if cursor, err := store.CurrentCursor(t.Context(), session.ID); err != nil || cursor != 3 {
		t.Fatalf("failed append cursor=%d err=%v, want cursor 3", cursor, err)
	}
}
