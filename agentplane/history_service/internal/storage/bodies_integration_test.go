package storage

import (
	"errors"
	"testing"

	historypb "github.com/agentydragon/ducktape/agentplane/history_service/api/history_servicepb"
	historytesting "github.com/agentydragon/ducktape/agentplane/history_service/testing"
	eventpb "github.com/agentydragon/ducktape/agentplane/proto/event"
	eventlogpb "github.com/agentydragon/ducktape/agentplane/proto/event_log"
	"github.com/google/uuid"
	"google.golang.org/protobuf/encoding/prototext"
	"google.golang.org/protobuf/proto"
)

func textDelta(cursor uint64, itemID, text string) *eventlogpb.EventEntry {
	delta := itemText(cursor, itemID)
	delta.Event.GetTextDelta().Text = text
	return delta
}

// appendBodyJournal holds a completed item whose deltas interleave with a running item's.
func appendBodyJournal(t *testing.T, store *Store, sessionID uuid.UUID) {
	t.Helper()
	completed := itemCompleted(6, "text-item")
	completed.Event.GetItemCompleted().Outcome = &eventpb.ItemCompleted_Text{Text: wideText}
	for _, journal := range []*eventlogpb.EventEntry{
		itemStarted(1, "text-item"), textDelta(2, "text-item", "ab"),
		itemStarted(3, "running-item"), textDelta(4, "running-item", "éa"),
		textDelta(5, "text-item", "cd"), completed,
		textDelta(7, "running-item", "éb"),
	} {
		appendEntries(t, store, sessionID, journal)
	}
}

func textRead(cursor uint64) *historypb.BodyRead {
	return &historypb.BodyRead{Cursor: cursor, Field: historypb.BodyField_BODY_FIELD_TEXT}
}

func textBody(cursor, offset uint64, text string, full uint64) *historypb.EventBody {
	return &historypb.EventBody{Cursor: cursor, Field: historypb.BodyField_BODY_FIELD_TEXT, Offset: offset, Text: text, FullBytes: full}
}

func TestBodyReadsReadOnFromACut(t *testing.T) {
	fromOffset := textRead(6)
	fromOffset.From = &historypb.BodyRead_Offset{Offset: 4}
	// 5 bytes from the end falls inside a character, so the read starts one byte later.
	lastBytes := textRead(6)
	lastBytes.From = &historypb.BodyRead_LastBytes{LastBytes: 5}
	full := uint64(len(wideText))
	for name, options := range map[string]Options{"singleton rows": {FollowLimits: testFollowLimits}, "packed blocks": {FollowLimits: testFollowLimits, EventPackers: historytesting.EventPackers(t, 2)}} {
		t.Run(name, func(t *testing.T) {
			store := NewStore(testDB(t), options)
			sessionID := opened(t, store)
			appendBodyJournal(t, store, sessionID)
			for _, test := range []struct {
				name     string
				reads    []*historypb.BodyRead
				maxBytes int
				want     []*historypb.EventBody
			}{
				{"completed bodies", []*historypb.BodyRead{textRead(6), fromOffset, lastBytes}, BodyBytesLimit, []*historypb.EventBody{
					textBody(6, 0, wideText, full), textBody(6, 4, wideText[4:], full), textBody(6, 36, "éé", full),
				}},
				// A delta's body runs through its field's completion, or the tail while the item runs.
				{"deltas", []*historypb.BodyRead{textRead(2), textRead(4), textRead(7)}, BodyBytesLimit, []*historypb.EventBody{
					textBody(2, 0, "abcd", 4), textBody(4, 0, "éaéb", 6), textBody(7, 0, "éb", 3),
				}},
				// The body the budget ends in comes cut, and later reads are left out.
				{"budget ends inside a body", []*historypb.BodyRead{textRead(6), textRead(2), textRead(4)}, int(full) + 2, []*historypb.EventBody{
					textBody(6, 0, wideText, full), textBody(2, 0, "ab", 4),
				}},
				{"budget ends inside a character", []*historypb.BodyRead{textRead(4)}, 1, []*historypb.EventBody{textBody(4, 0, "", 6)}},
				{"budget spent at a body's end", []*historypb.BodyRead{textRead(2), textRead(6)}, 4, []*historypb.EventBody{textBody(2, 0, "abcd", 4)}},
			} {
				response, err := store.ReadBodies(t.Context(), sessionID, test.reads, test.maxBytes)
				if err != nil {
					t.Fatalf("%s: %v", test.name, err)
				}
				if want := (&historypb.ReadEventBodiesResponse{Bodies: test.want}); !proto.Equal(response, want) {
					t.Errorf("%s:\n%s\nwant:\n%s", test.name, prototext.Format(response), prototext.Format(want))
				}
			}
		})
	}
}

func TestBodyReadsRejectReadsNamingNoBody(t *testing.T) {
	store := testStore(t)
	sessionID := opened(t, store)
	appendBodyJournal(t, store, sessionID)
	removeEntries(t, store.db, sessionID, 5)
	offCharacter := textRead(6)
	offCharacter.From = &historypb.BodyRead_Offset{Offset: 3}
	pastBody := textRead(6)
	pastBody.From = &historypb.BodyRead_Offset{Offset: uint64(len(wideText)) + 1}
	tooMany := make([]*historypb.BodyRead, BodyReadsLimit+1)
	for i := range tooMany {
		tooMany[i] = textRead(6)
	}
	for _, test := range []struct {
		name     string
		reads    []*historypb.BodyRead
		maxBytes int
		want     error
	}{
		{"no reads", nil, 1, ErrInvalidArgument},
		{"too many reads", tooMany, 1, ErrInvalidArgument},
		{"no budget", []*historypb.BodyRead{textRead(6)}, 0, ErrInvalidArgument},
		{"oversized budget", []*historypb.BodyRead{textRead(6)}, BodyBytesLimit + 1, ErrInvalidArgument},
		{"unspecified field", []*historypb.BodyRead{{Cursor: 6}}, 1, ErrInvalidArgument},
		{"another field", []*historypb.BodyRead{{Cursor: 6, Field: historypb.BodyField_BODY_FIELD_TOOL_OUTPUT}}, 1, ErrInvalidArgument},
		{"input of a delta", []*historypb.BodyRead{{Cursor: 4, Field: historypb.BodyField_BODY_FIELD_INPUT}}, 1, ErrInvalidArgument},
		{"entry without a body", []*historypb.BodyRead{textRead(1)}, 1, ErrInvalidArgument},
		{"offset inside a character", []*historypb.BodyRead{offCharacter}, 1, ErrInvalidArgument},
		{"offset past the body", []*historypb.BodyRead{pastBody}, 1, ErrInvalidArgument},
		{"cursor past the tail", []*historypb.BodyRead{textRead(8)}, 1, ErrInvalidArgument},
		{"removed entry", []*historypb.BodyRead{textRead(5)}, 1, ErrNotFound},
	} {
		if _, err := store.ReadBodies(t.Context(), sessionID, test.reads, test.maxBytes); !errors.Is(err, test.want) {
			t.Errorf("%s: %v, want %v", test.name, err, test.want)
		}
	}
	if _, err := store.ReadBodies(t.Context(), uuid.New(), []*historypb.BodyRead{textRead(6)}, 1); !errors.Is(err, ErrNotFound) {
		t.Errorf("missing Session: %v", err)
	}
}
