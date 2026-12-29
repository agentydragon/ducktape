package sessionstore

import (
	"bytes"
	"compress/gzip"
	"strings"
	"testing"

	"github.com/agentydragon/ducktape/agentplane/journal/eventblock"
	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	sessionpb "github.com/agentydragon/ducktape/agentplane/proto/session"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/sessionconfig"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/sqlcdb"
	"github.com/agentydragon/ducktape/agentplane/sampler/protocol"
	"github.com/agentydragon/ducktape/agentplane/testing/postgres"
	"github.com/google/uuid"
)

func TestInventoryValidatesOwnerCoverageAndEncodingClasses(t *testing.T) {
	store := newTestStore(t)
	fixture := openSessionForStore(t, store, "")
	appendAPBTestJournalThrough(t, store, fixture.ID, 3)
	replaceRowsWithBlock(t, store, fixture.ID, 1, 2)
	rowFrames := eventFrames(t, store, fixture.ID, 3, 3)
	var compressed bytes.Buffer
	gzipWriter := gzip.NewWriter(&compressed)
	if _, err := gzipWriter.Write(rowFrames[0]); err != nil {
		t.Fatal(err)
	}
	if err := gzipWriter.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := store.DB().ExecContext(t.Context(), `UPDATE sampler_event SET entry=$3 WHERE session_id=$1 AND sequence=$2`,
		fixture.ID, 3, compressed.Bytes()); err != nil {
		t.Fatal(err)
	}

	anotherOwnerSession := func() *Session {
		t.Helper()
		session, err := openStoreSession(t, store, &sessionconfig.Configuration{
			SessionId: uuid.NewString(),
			Spec:      &sessionpb.SessionSpec{Cwd: "/fixture", Model: "fixture-model"},
		}, peertls.AppURI, protocol.APIStyleResponses)
		if err != nil {
			t.Fatal(err)
		}
		return session
	}
	current := anotherOwnerSession()
	appendAPBTestJournalThrough(t, store, current.ID, 1)
	replaceRowsWithBlock(t, store, current.ID, 1, 1)

	bad := anotherOwnerSession()
	appendAPBTestJournalThrough(t, store, bad.ID, 1)
	if _, err := store.DB().ExecContext(t.Context(), `UPDATE sampler_event SET entry=$3 WHERE session_id=$1 AND sequence=$2`, bad.ID, 1, []byte{0xff}); err != nil {
		t.Fatal(err)
	}

	unsupported := anotherOwnerSession()
	appendAPBTestJournalThrough(t, store, unsupported.ID, 4)
	postgres.Exec(t, store.DB(), `DELETE FROM sampler_event WHERE session_id=$1`, unsupported.ID)
	// Simulate a retained row predating the APB write guard.
	postgres.Exec(t, store.DB(), "ALTER TABLE sampler_event_block DISABLE TRIGGER set_block_metadata")
	if err := sqlcdb.New(store.DB()).InsertJournalBlock(t.Context(), sqlcdb.InsertJournalBlockParams{
		SessionID: unsupported.ID, FirstSequence: 1, LastSequence: 2, Payload: []byte("future-block"),
	}); err != nil {
		t.Fatal(err)
	}

	result, err := store.VerifyJournalInventory(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if len(result.Owners) != 2 || result.Owners[0].Owner != peertls.AppURI || result.Owners[1].Owner != peertls.SessionsURI {
		t.Fatalf("owner inventory order/coverage=%+v", result.Owners)
	}
	if result.Owners[0].Sessions != 3 || result.Owners[0].CurrentBlocks != 1 ||
		result.Owners[0].UnsupportedBlocks != 1 || result.Owners[0].InvalidRows != 1 {
		t.Fatalf("other-owner inventory=%+v", result.Owners[0])
	}
	if result.Owners[1].Sessions != 1 || result.Owners[1].CurrentBlocks != 1 || result.Owners[1].OrdinaryRows != 1 {
		t.Fatalf("fixture-owner inventory=%+v", result.Owners[1])
	}
	totals := result.Totals()
	if totals.CoverageGaps != 1 || totals.MissingSequences != 2 || result.Owners[0].MissingSequences != 2 {
		t.Fatalf("missing trailing cursors 3 and 4 for the App owner: %+v", result)
	}
	if totals.Sessions != 4 || totals.CurrentBlocks != 2 {
		t.Fatalf("inventory across owners=%+v", totals)
	}
	if err := totals.VerificationError(); err == nil ||
		!strings.Contains(err.Error(), "unsupported_records=1") || !strings.Contains(err.Error(), "invalid_records=1") {
		t.Fatalf("verification error=%v", err)
	}
}

func TestReplayAndInventoryRejectMisplacedSingleton(t *testing.T) {
	for _, misplaced := range []string{"APB in event row", "event in block row"} {
		t.Run(misplaced, func(t *testing.T) {
			store := newTestStore(t)
			session := openSessionForStore(t, store, "")
			appendAPBTestJournalThrough(t, store, session.ID, 3)
			if misplaced == "APB in event row" {
				replaceRowsWithBlock(t, store, session.ID, 2, 2)
				postgres.Exec(t, store.DB(), `WITH moved AS (
					DELETE FROM sampler_event_block WHERE session_id=$1 AND first_sequence=2 RETURNING payload)
					INSERT INTO sampler_event(session_id,sequence,entry) SELECT $1,2,payload FROM moved`, session.ID)
			} else {
				// Simulate a misplaced row predating the APB write guard.
				postgres.Exec(t, store.DB(), "ALTER TABLE sampler_event_block DISABLE TRIGGER set_block_metadata")
				postgres.Exec(t, store.DB(), `WITH moved AS (
					DELETE FROM sampler_event WHERE session_id=$1 AND sequence=2 RETURNING entry)
					INSERT INTO sampler_event_block(session_id,first_sequence,last_sequence,payload) SELECT $1,2,2,entry FROM moved`, session.ID)
			}
			inventory, err := store.VerifyJournalInventory(t.Context())
			if err != nil || len(inventory.Issues) != 1 || inventory.Issues[0].Classification != journalUnsupported || inventory.Issues[0].First != 2 {
				t.Fatalf("inventory: %+v, %v", inventory.Issues, err)
			}
			if _, err := journalFrames(t.Context(), blockReadLimits{}, store.DB(), session.ID, 1, 3); err == nil {
				t.Fatal("replayed a misplaced singleton")
			}
		})
	}
}

func TestLiveSealUnwrapsCompressedRows(t *testing.T) {
	store := newTestStore(t)
	session := openSessionForStore(t, store, "")
	appendAPBTestJournalThrough(t, store, session.ID, 3)
	want := eventFrames(t, store, session.ID, 1, 3)
	var compressed bytes.Buffer
	w := gzip.NewWriter(&compressed)
	if _, err := w.Write(want[2]); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	postgres.Exec(t, store.DB(), `UPDATE sampler_event SET entry=$3 WHERE session_id=$1 AND sequence=$2`, session.ID, 3, compressed.Bytes())
	store.eventBlockV2Writes = true
	store.eventBlockProfile = eventblock.DefaultProfile(4)
	if err := appendOneJournalEvent(t.Context(), store, session.ID); err != nil {
		t.Fatal(err)
	}
	var payload []byte
	if err := store.DB().QueryRowContext(t.Context(), `SELECT payload FROM sampler_event_block WHERE session_id=$1 AND first_sequence=1 AND last_sequence=4`, session.ID).Scan(&payload); err != nil {
		t.Fatal(err)
	}
	frames, err := eventblock.Decode(payload)
	if err != nil {
		t.Fatal(err)
	}
	assertFramesEqual(t, frames[:3], want)
}

func TestInventoryDistinguishesInvalidBlockFromUnsupportedBlock(t *testing.T) {
	if class, _ := classifyJournalBlock(blockReadLimits{}, []byte("APB\x01bad"), 1, 1); class != "invalid" {
		t.Fatalf("malformed supported block classified as %q", class)
	}
	if class, _ := classifyJournalBlock(blockReadLimits{}, []byte("APB\x02future"), 1, 1); class != "unsupported" {
		t.Fatalf("future APB block classified as %q", class)
	}
	if class, _ := classifyJournalBlock(blockReadLimits{}, []byte("not-a-block"), 1, 1); class != "unsupported" {
		t.Fatalf("unknown block classified as %q", class)
	}
}

func TestInventoryReportsOverlappingJournalStorage(t *testing.T) {
	store := newTestStore(t)
	session := openSessionForStore(t, store, "")
	appendAPBTestJournalThrough(t, store, session.ID, 2)
	frames := eventFrames(t, store, session.ID, 1, 1)
	packer, err := eventblock.NewPacker(eventblock.Profile{TargetBytes: 64 << 10, TargetEntries: 1, Level: 3})
	if err != nil {
		t.Fatal(err)
	}
	payload, err := packer.Encode(frames)
	if err != nil {
		t.Fatal(err)
	}
	if err := sqlcdb.New(store.DB()).InsertJournalBlock(t.Context(), sqlcdb.InsertJournalBlockParams{
		SessionID: session.ID, FirstSequence: 1, LastSequence: 1, Payload: payload,
	}); err != nil {
		t.Fatal(err)
	}
	inventory, err := store.VerifyJournalInventory(t.Context())
	if err != nil || len(inventory.Owners) != 1 || inventory.Owners[0].InvalidRanges != 1 {
		t.Fatalf("overlap inventory=%+v err=%v", inventory, err)
	}
	if err := inventory.Totals().VerificationError(); err == nil || !strings.Contains(err.Error(), "invalid_ranges=1") {
		t.Fatalf("overlap verification error=%v", err)
	}
}

func TestBlockInventoryColumns(t *testing.T) {
	store := newTestStore(t)
	session := openSessionForStore(t, store, "")
	const through = 32
	appendAPBTestJournalThrough(t, store, session.ID, through)
	frames := eventFrames(t, store, session.ID, 1, through)
	size := 4 * len(frames)
	for _, frame := range frames {
		size += len(frame)
	}
	replaceRowsWithBlock(t, store, session.ID, 1, through)
	if got := postgres.Count(t, store.DB(), `SELECT count(*) FROM sampler_event_block WHERE session_id=$1 AND block_format='apb_v1' AND uncompressed_bytes=$2`, session.ID, size); got != 1 {
		t.Fatal("APB block missing from format and size inventory")
	}
	// The old classifier inferred a size from the last four bytes of a gzip member.
	if _, err := store.DB().ExecContext(t.Context(), `UPDATE sampler_event_block SET payload=decode('1f8b080000000000000303000000000000000000','hex')
		WHERE session_id=$1 AND first_sequence=1`, session.ID); err == nil {
		t.Fatal("accepted gzip block")
	}
}
