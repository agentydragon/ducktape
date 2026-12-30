package sessionfold

import (
	"testing"

	historypb "github.com/agentydragon/ducktape/agentplane/history_service/api/history_servicepb"
	eventpb "github.com/agentydragon/ducktape/agentplane/proto/event"
	"github.com/google/uuid"
	"google.golang.org/protobuf/proto"
)

func TestStoredEntitiesRoundTrip(t *testing.T) {
	const cursor uint64 = 1<<53 + 7
	ref := &historypb.SessionViewPayloadReference{ProjectionEpoch: "epoch", OwnerCursor: cursor, OwnerId: "id", Field: historypb.SessionViewPayloadField_SESSION_VIEW_PAYLOAD_FIELD_TEXT, RevisionCursor: cursor + 1, Generation: cursor, ChunkCount: 2}
	examples := []struct {
		kind    EntityKind
		entity  *historypb.SessionViewEntity
		pending bool
	}{
		{KindViewState, &historypb.SessionViewEntity{Entity: &historypb.SessionViewEntity_ViewState{ViewState: &historypb.SessionViewState{Controls: &historypb.SessionViewControls{}, Operational: &historypb.SessionViewOperational{Status: historypb.SessionViewFeedStatus_SESSION_VIEW_FEED_STATUS_ACTIVE}}}}, false},
		{KindItem, &historypb.SessionViewEntity{Entity: &historypb.SessionViewEntity_Item{Item: &historypb.SessionViewItem{Kind: eventpb.ItemKind_ITEM_KIND_ASSISTANT_TEXT, TextRef: ref, Completion: &historypb.SessionViewItem_Tool{Tool: &historypb.SessionViewItemToolCompletion{Succeeded: false}}}}}, false},
		{KindConfirmedInput, &historypb.SessionViewEntity{Entity: &historypb.SessionViewEntity_ConfirmedInput{ConfirmedInput: &historypb.SessionViewConfirmedInput{HarnessMessageId: "message", InputRef: &historypb.SessionViewPayloadReference{ProjectionEpoch: "epoch", OwnerCursor: cursor, OwnerId: "message", Field: historypb.SessionViewPayloadField_SESSION_VIEW_PAYLOAD_FIELD_CONFIRMED_INPUT, RevisionCursor: cursor, Generation: cursor}}}}, false},
		{KindLifecycle, &historypb.SessionViewEntity{Entity: &historypb.SessionViewEntity_Lifecycle{Lifecycle: &historypb.SessionViewLifecycle{Event: &eventpb.Event{Observation: &eventpb.Event_HarnessStarted{HarnessStarted: &eventpb.HarnessStarted{}}}}}}, false},
		{KindCommand, &historypb.SessionViewEntity{Entity: &historypb.SessionViewEntity_Command{Command: &historypb.SessionViewCommand{Outcome: historypb.SessionViewCommandOutcome_SESSION_VIEW_COMMAND_OUTCOME_PENDING, OutcomeCursor: proto.Uint64(cursor)}}}, true},
	}
	for _, example := range examples {
		t.Run(string(example.kind), func(t *testing.T) {
			original := example.entity
			original.SessionId = "session"
			original.ProjectionEpoch = "epoch"
			original.EntityId = "id"
			original.Cursor = cursor
			original.RevisionCursor = cursor + 1
			original.EntityIndex = cursor
			state, err := EntityState(original)
			if err != nil {
				t.Fatal(err)
			}
			encoded, err := proto.Marshal(state)
			if err != nil {
				t.Fatal(err)
			}
			decoded := &historypb.SessionViewEntity{SessionId: original.SessionId, ProjectionEpoch: original.ProjectionEpoch, EntityId: original.EntityId, Cursor: original.Cursor, RevisionCursor: original.RevisionCursor, EntityIndex: original.EntityIndex}
			if err := ParseEntity(decoded, example.kind, example.pending, encoded); err != nil {
				t.Fatal(err)
			}
			if !proto.Equal(original, decoded) {
				t.Fatalf("round trip: got %v, want %v", decoded, original)
			}
		})
	}
}

func TestStoredEntityRejectsInvalidState(t *testing.T) {
	entity := &historypb.SessionViewEntity{EntityId: "id"}
	if err := ParseEntity(entity, KindCommand, true, []byte(`{"outcome":"SESSION_VIEW_COMMAND_OUTCOME_FAILED"}`)); err == nil {
		t.Fatal("pending index disagrees with outcome")
	}
	if err := ParseEntity(entity, KindItem, false, []byte{0xff}); err == nil {
		t.Fatal("malformed state accepted")
	}
	if err := ParseEntity(entity, EntityKind("bad"), false, []byte(`{}`)); err == nil {
		t.Fatal("unknown kind accepted")
	}
}

func TestOrderedEntityRowsRejectsUnknownPayloadFields(t *testing.T) {
	for _, field := range []historypb.SessionViewPayloadField{historypb.SessionViewPayloadField_SESSION_VIEW_PAYLOAD_FIELD_UNSPECIFIED, 99} {
		ref := PayloadRef{Field: field}
		batch := ProjectionBatch{ItemUpserts: []Item{{Text: &ref}}}
		if _, err := OrderedEntityRows(uuid.Nil, batch, map[PayloadRef]uint64{ref: 1}, nil); err == nil {
			t.Errorf("accepted payload field %d", field)
		}
	}
}

func TestToolOutputEncodingSurvivesReload(t *testing.T) {
	const body = `[{"text":"before"},{"png":"data"}]`
	for _, structured := range []bool{false, true} {
		store := newMemory(t)
		completion := toolCompleted(2, "read", body, true)
		completion.GetEvent().GetItemCompleted().GetTool().OutputPartsJson = structured
		batch := store.apply(t, itemStarted(1, "read", eventpb.ItemKind_ITEM_KIND_TOOL_CALL, "Read"), completion)
		rows, err := OrderedEntityRows(uuid.Nil, batch, map[PayloadRef]uint64{*store.items["read"].Output: 1}, nil)
		if err != nil {
			t.Fatal(err)
		}
		for _, row := range rows {
			if row.GetItem() != nil {
				item, err := ItemFromEntity(row)
				if err != nil || item.OutputPartsJSON != structured || store.payloads[*item.Output] != body {
					t.Fatalf("reloaded item: %+v, err: %v", item, err)
				}
			}
		}
	}
}
