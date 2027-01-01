package session

import (
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/code_mode/codemodepb"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/codemodepool"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/codestore"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/storetest"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/testsupport"
	"github.com/agentydragon/ducktape/agentplane/sampler/protocol"
	"github.com/agentydragon/ducktape/agentplane/testing/postgres"
	"github.com/google/uuid"
	"google.golang.org/protobuf/types/known/durationpb"
)

func TestModelWaitUsesPoolHandleWithLegacyHostPresent(t *testing.T) {
	ctx := t.Context()
	const handle = "fixture-opaque-pool-handle"
	const partial = "fixture durable output"
	call := protocol.ToolInvocation{
		Name: "exec", Encoding: protocol.ExecEncodingJSON, CallID: "fixture-pool-wait",
		Input: fmt.Sprintf(`{"cell_id":%q,"yield_time_ms":0}`, handle),
	}
	store, owner, runtime, live, _, _ := newCodeModeAdvanceFixture(t, call)
	session, err := store.GetSessionForConversation(ctx, owner)
	if err != nil {
		t.Fatal(err)
	}
	observer := codemodepool.NewObserver(store, nil, 4)
	runtime.poolRead = &CodeModePoolReader{Observer: observer, MaxEventWindow: 8}
	originIntent := uuid.NewString()
	postgres.Exec(t, store.DB(), `INSERT INTO sampler_intent
		(id, conversation_id, generation, effect_kind, request_proto, result_proto)
		VALUES ($1,$2,$3,'cell','','')`, originIntent, owner.ConversationID, owner.Generation)
	if err := store.ScheduleCodeModeCell(ctx, owner, handle, originIntent, &codemodepb.CellStart{
		Source: "text('fixture')",
		Limits: &codemodepb.CellLimits{
			HeapBytes: 1024, ExternalBytes: 1024, RunTime: durationpb.New(time.Minute),
			UnreadOutputBytes: 512, StoreValueBytes: 64, StoreSessionKeys: 4, StoreSessionBytes: 128, CallResultBytes: 512,
		},
	}, []byte("[]")); err != nil {
		t.Fatal(err)
	}
	worker := codestore.New(store.DB())
	claim, err := worker.Claim(ctx, uuid.New(), 1, 1, time.Minute)
	if err != nil || claim == nil {
		t.Fatalf("claim = %+v, %v", claim, err)
	}
	if _, err := worker.Append(ctx, claim, []*codemodepb.CellEvent{
		{Payload: &codemodepb.CellEvent_Output{Output: &codemodepb.Output{Content: &codemodepb.Output_Text{Text: partial}}}},
	}, 512); err != nil {
		t.Fatal(err)
	}
	if err := worker.Finish(ctx, claim, &codemodepb.Finished{Status: codemodepb.Finished_STATUS_SUCCEEDED}, 512); err != nil {
		t.Fatal(err)
	}

	if result, err := advanceFixture(t, runtime, owner, live, session); err != nil || result != "cell" {
		t.Fatalf("advance = %q, %v; want committed tool reply", result, err)
	}
	conversation, err := store.Read(ctx, owner)
	if err != nil {
		t.Fatal(err)
	}
	items := testsupport.ResponsesItems(t, conversation.Transcript)
	reply := items[len(items)-1]
	if reply.CallID != call.CallID || len(reply.Output) < 2 ||
		!strings.Contains(reply.Output[0].Text, "Script completed") || !strings.Contains(reply.Output[1].Text, partial) {
		t.Fatalf("pool reply = %+v", reply)
	}
	if count := postgres.Count(t, store.DB(), `SELECT count(*) FROM code_mode_cell
		WHERE session_id=$1 AND cell_id=$2 AND unread_output_bytes=0 AND read_event_seq=2`, session.ID, handle); count != 1 {
		t.Fatal("committing the tool reply did not advance the pool cursor and free its output credit")
	}
}

func TestPoolWaitDoesNotFallBackWhenSessionIsMissing(t *testing.T) {
	ctx := t.Context()
	store := storetest.New(t, integrationDatabase)
	conversationID := uuid.NewString()
	postgres.Exec(t, store.DB(), `INSERT INTO sampler_conversation(id,api) VALUES ($1,'responses')`, conversationID)
	owner, err := store.Claim(ctx, conversationID, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	runtime := Driver{store: store, poolRead: &CodeModePoolReader{
		Observer: codemodepool.NewObserver(store, nil, 1), MaxEventWindow: 1,
	}}
	call := protocol.ToolInvocation{
		Encoding: protocol.ExecEncodingJSON, Name: "exec", CallID: "fixture-missing-session",
		Input: `{"cell_id":"fixture-unknown-handle","yield_time_ms":0}`,
	}
	// No legacy host should be consulted when the Session lookup itself failed.
	if _, err := runtime.invokeCodeMode(ctx, owner, nil, call); !errors.Is(err, protocol.ErrMissing) {
		t.Fatalf("wait for missing Session = %v, want missing", err)
	}
}
