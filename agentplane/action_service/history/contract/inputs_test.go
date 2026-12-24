package contract

import (
	"encoding/json"
	"maps"
	"reflect"
	"slices"
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/action_service/testing/executortest"
)

func TestHistoryInputsUseApprovedActionNamesAndSchemas(t *testing.T) {
	inputs, err := NewInputs(time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if GroupHistory != "history" {
		t.Fatalf("history group = %q", GroupHistory)
	}
	actions := inputs.HistoryActions()
	if got, want := slices.Sorted(maps.Keys(actions)), []string{"get_session_summary", "list_session_turns", "read_session_events", "read_turns", "wait_for_turn"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("history actions = %v, want %v", got, want)
	}
	executortest.AssertProperties(t, inputs.GetSessionSummary.Definition().InputSchema, []string{"session_id"}, []string{"session_id"})
	executortest.AssertProperties(t, inputs.ReadTurns.Definition().InputSchema,
		[]string{"count", "page_cursor", "session_id"}, []string{"count", "session_id"})
	executortest.AssertProperties(t, inputs.WaitForTurn.Definition().InputSchema,
		[]string{"after_cursor", "session_id", "wait_seconds"}, []string{"session_id", "wait_seconds"})
	executortest.AssertProperties(t, inputs.ReadSessionEvents.Definition().InputSchema,
		[]string{"after_cursor", "before_cursor", "commands", "items", "kinds", "limit", "session_id", "turns", "view"}, []string{"limit", "session_id"})
	executortest.AssertProperties(t, inputs.ListSessionTurns.Definition().InputSchema,
		[]string{"before_turn_id", "limit", "session_id"}, []string{"limit", "session_id"})
}

func TestReadSessionEventsAcceptsLosslessUint64CursorStringsAndBoundsThePage(t *testing.T) {
	inputs, err := NewInputs(time.Second)
	if err != nil {
		t.Fatal(err)
	}
	const arguments = `{"session_id":"11111111-1111-4111-8111-111111111111","after_cursor":"18446744073709551615","limit":1000}`
	got, err := inputs.ReadSessionEvents.Decode(t.Context(), json.RawMessage(arguments))
	if err != nil {
		t.Fatal(err)
	}
	if got.AfterCursor == nil || *got.AfterCursor != "18446744073709551615" || got.Limit != 1000 {
		t.Fatalf("read arguments = %+v; cursor must remain an exact string", got)
	}
	withoutCursor, err := inputs.ReadSessionEvents.Decode(t.Context(), json.RawMessage(
		`{"session_id":"11111111-1111-4111-8111-111111111111","limit":1}`,
	))
	if err != nil || withoutCursor.AfterCursor != nil {
		t.Fatalf("omitted cursor = %+v, error = %v; the request defaults to zero", withoutCursor, err)
	}
	for _, invalid := range []string{
		`{"session_id":"11111111-1111-4111-8111-111111111111","after_cursor":18446744073709551615,"limit":1}`,
		`{"session_id":"11111111-1111-4111-8111-111111111111","after_cursor":"01","limit":1}`,
		`{"session_id":"11111111-1111-4111-8111-111111111111","after_cursor":"0","limit":0}`,
		`{"session_id":"11111111-1111-4111-8111-111111111111","after_cursor":"0","limit":1001}`,
		`{"session_id":"11111111-1111-4111-8111-111111111111","kinds":["EVENT_KIND_UNSPECIFIED"],"limit":1}`,
		`{"session_id":"11111111-1111-4111-8111-111111111111","view":{"bodies":[{"field":"BODY_FIELD_TEXT","item_kinds":["EVENT_KIND_TURN_STARTED"],"max_bytes":1,"prefix_bytes":0}]},"limit":1}`,
		`{"session_id":"11111111-1111-4111-8111-111111111111","view":{"follow_items":[{"item_id":"followed-item","held_through_cursor":"3"}]},"limit":1}`,
	} {
		if _, err := inputs.ReadSessionEvents.Decode(t.Context(), json.RawMessage(invalid)); err == nil {
			t.Errorf("ReadSessionEvents.Decode(%s) unexpectedly succeeded", invalid)
		}
	}
}
