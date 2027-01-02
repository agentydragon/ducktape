package session

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/code_mode/codemodepb"

	"github.com/agentydragon/ducktape/agentplane/sampler/internal/executor"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/intentrecord"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/sessionstore"
	samplersettings "github.com/agentydragon/ducktape/agentplane/sampler/internal/settings"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/storetest"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/testsupport"

	"github.com/agentydragon/ducktape/agentplane/sampler/protocol"
	"github.com/agentydragon/ducktape/agentplane/sampler/providers/responses"
	"github.com/agentydragon/ducktape/agentplane/sampler/testing/wiretest"
	"github.com/agentydragon/ducktape/agentplane/testing/eventually"
	"github.com/agentydragon/ducktape/agentplane/testing/postgres"
	"google.golang.org/protobuf/proto"
)

func TestNestedToolJSONDoesNotBlockTurn(t *testing.T) {
	for _, payload := range []string{`{"text":"a\u0000b"}`, `{"text":"a\ud800b"}`} {
		t.Run(payload, func(t *testing.T) {
			call := protocol.ToolInvocation{Encoding: protocol.ExecEncodingJSON, Name: "exec", CallID: "exec-call", Input: `{"code":"text(await tools.exec_command({cmd:'fixture'}))","yield_time_ms":0}`}
			store, session, owner, runtime, code := newPoolAdvanceFixture(t, call)
			ctx := t.Context()
			startTurnForStore(t, store, session, owner, "turn-1")
			requests := serveToolContinuation(t, runtime, false)
			invocations := make(chan string, 2)
			code.invokeTool = func(_ context.Context, name string, input json.RawMessage) (any, error) {
				invocations <- name + ":" + string(input)
				return json.RawMessage(payload), nil
			}
			intent, callbacks := beginFixturePoolExec(t, runtime, code)
			reply := callbacks.settle(t, &codemodepb.InvokeTool{Name: "exec_command", ArgumentsJson: []byte(payload)})
			if string(reply.GetToolResultJson()) != payload {
				t.Fatalf("nested result = %v, want %s", reply, payload)
			}
			// Echo as a JSON string, as text() does for a tool object.
			callbacks.finishWithText(t, payload)
			session, err := store.GetSessionForConversation(ctx, owner)
			if err != nil {
				t.Fatal(err)
			}
			if resumed, err := runtime.resumePoolExec(ctx, owner, intent); err != nil || !resumed {
				t.Fatalf("resume = %v, %v", resumed, err)
			}
			turnResult, err := advanceFixture(t, runtime, owner, session)
			if err != nil || turnResult != sessionstore.TurnSample || requests.Load() != 1 {
				t.Fatalf("advance = %q, %v, requests=%d", turnResult, err, requests.Load())
			}
			assertToolResultSucceeded(t, store, owner, call.CallID, true)

			intents := storetest.ToolIntents(t, store, owner.ConversationID)
			if len(intents) != 1 || string(intents[0].Request.GetInput()) != payload || string(intents[0].Result.GetOutput()) != payload {
				t.Fatalf("durable tool intents = %v, want input and output %s", intents, payload)
			}
			events, err := store.Events(t.Context(), session.ID, 0, 1024)
			if err != nil {
				t.Fatal(err)
			}
			matching := 0
			for _, entry := range events {
				record := entry.GetEvent().GetBoundaryRecord()
				if record.GetCorrelationId() == intents[0].ID && record.GetDirection() == "result" {
					matching++
					recorded := &intentrecord.ToolResult{}
					if err := proto.Unmarshal(record.GetPayload(), recorded); err != nil || string(recorded.GetOutput()) != payload {
						t.Fatalf("boundary payload = %v, err = %v; want output %s", recorded, err, payload)
					}
				}
			}
			if matching != 1 {
				t.Fatalf("result boundary records = %d, want one", matching)
			}
			storetest.AssertNoUnresolvedNestedIntents(t, store, owner)
			if err := store.FinishCommand(t.Context(), owner, session.ID, "turn-1", "done"); err != nil {
				t.Fatal(err)
			}
			startTurnForStore(t, store, session, owner, "turn-2")
			if got := len(invocations); got != 1 {
				t.Fatalf("nested tool was invoked %d times, want one", got)
			}
			if got := <-invocations; got != "exec_command:"+payload {
				t.Fatalf("dispatched %s, want exact input %s", got, payload)
			}
		})
	}
}

func TestBindExecutorDoesNotReadTranscript(t *testing.T) {
	store, session, owner := storetest.ClaimedSession(t, integrationDatabase)
	if err := store.AppendInput(t.Context(), owner, "retained input"); err != nil {
		t.Fatal(err)
	}
	driver := &Driver{store: store, settings: fixtureSettings(), newExecutor: executor.New}
	// Executor setup runs on the resident context, without the turn's transcript checkpoint.
	if _, err := store.DB().ExecContext(t.Context(), `ALTER TABLE sampler_content RENAME TO unavailable_content`); err != nil {
		t.Fatal(err)
	}
	exec, closeTransport, err := driver.bindExecutor(t.Context(), owner, session)
	if err != nil {
		t.Fatal(err)
	}
	if err := closeTransport(); err != nil {
		t.Fatal(err)
	}
	if exec == nil {
		t.Fatal("expected executor")
	}
}

func TestModelFacingCodeModeOutputUsesConfiguredBudgetUnlessOverridden(t *testing.T) {
	for _, test := range []struct {
		name, input    string
		wantTruncation bool
	}{
		{"configured default", `{"code":"text('fixture result')","yield_time_ms":20000}`, true},
		{"explicit override", `{"code":"text('fixture result')","yield_time_ms":20000,"max_output_tokens":100}`, false},
	} {
		t.Run(test.name, func(t *testing.T) {
			call := protocol.ToolInvocation{Encoding: protocol.ExecEncodingJSON, Name: "exec", CallID: "budget-test", Input: test.input}
			store, session, owner, runtime, tools := newPoolAdvanceFixture(t, call)
			runtime.settings.ToolBudgets.CodeModeDefaultOutputTokens = new(int32(5))
			rawText := strings.Repeat("fixture output ", 15)
			result, err := advanceWithPoolWorker(t, runtime, owner, session, func() {
				claimFixtureAdvanceCell(t, runtime, tools).finishWithText(t, rawText)
			})
			if err != nil || result != sessionstore.TurnCell {
				t.Fatalf("advance=(%q, %v), want completed tool output", result, err)
			}
			item := lastFixtureToolOutput(t, store, owner)
			if !item.IsToolOutput() || item.CallID != call.CallID || len(item.Output) != 2 {
				t.Fatalf("unexpected tool output: %+v", item)
			}
			if actual := item.Output[1].Text; test.wantTruncation {
				if !strings.Contains(actual, "Warning: truncated output") || strings.Contains(actual, rawText) {
					t.Fatalf("configured default did not truncate pool output: %q", actual)
				}
			} else if actual != rawText {
				t.Fatalf("per-call override changed output: %q", actual)
			}
		})
	}
}

func TestRejectedPoolExecPreservesLiveWorkAndNextExec(t *testing.T) {
	ctx := t.Context()
	call := protocol.ToolInvocation{
		Encoding: protocol.ExecEncodingJSON, Name: "exec", CallID: "rejected-call", Input: `{"code":""}`,
	}
	store, session, owner, runtime, tools := newPoolAdvanceFixture(t, call)
	background := newFixturePoolTools(t, tools)
	if err := background.worker.StoreValue(ctx, background.claim, "retained", []byte(`"retained"`)); err != nil {
		t.Fatal(err)
	}
	assertRejectedPoolCall(t, runtime, owner, session, call.CallID, "Error:")
	if count := postgres.Count(t, store.DB(), `SELECT count(*) FROM code_mode_cell WHERE session_id=$1`, session.ID); count != 1 {
		t.Fatalf("rejected exec scheduled a worker: %d cells, want only the background cell", count)
	}
	assertFixtureCellStillLive(t, store, owner, background.handle)

	next := protocol.ToolInvocation{
		Encoding: protocol.ExecEncodingJSON, Name: "exec", CallID: "next-call",
		Input: `{"code":"text(load('retained'))","yield_time_ms":20000}`,
	}
	storetest.AppendModelToolCall(t, store, owner, next)
	result, err := advanceWithPoolWorker(t, runtime, owner, session, func() {
		cell := claimFixtureAdvanceCell(t, runtime, tools)
		value, err := cell.worker.LoadValue(ctx, cell.claim, "retained")
		if err != nil || string(value) != `"retained"` {
			t.Fatalf("next worker read saved value %s, %v", value, err)
		}
		text, err := strconv.Unquote(string(value))
		if err != nil {
			t.Fatal(err)
		}
		cell.finishWithText(t, text)
	})
	if err != nil || result != sessionstore.TurnCell {
		t.Fatalf("next exec advance=(%q, %v), want successful tool output", result, err)
	}
	if output := lastFixtureToolOutput(t, store, owner); output.CallID != next.CallID || len(output.Output) < 2 || output.Output[len(output.Output)-1].Text != "retained" {
		t.Fatalf("next exec did not use the same Session's stored value: %+v", output)
	}
	assertToolResultSucceeded(t, store, owner, next.CallID, true)
	assertFixtureCellStillLive(t, store, owner, background.handle)
}

func TestPoolWaitAndTerminateRejectUnknownCellWithoutChangingOtherWork(t *testing.T) {
	for _, terminate := range []bool{false, true} {
		t.Run(fmt.Sprintf("terminate=%t", terminate), func(t *testing.T) {
			call := protocol.ToolInvocation{
				Encoding: protocol.ExecEncodingJSON, Name: "exec", CallID: "wait-call",
				Input: fmt.Sprintf(`{"cell_id":"unknown-cell","terminate":%t}`, terminate),
			}
			store, session, owner, runtime, tools := newPoolAdvanceFixture(t, call)
			background := newFixturePoolTools(t, tools)
			assertRejectedPoolCall(t, runtime, owner, session, call.CallID, "cell_id is unknown or expired")
			assertFixtureCellStillLive(t, store, owner, background.handle)
			if err := background.worker.Renew(t.Context(), background.claim, time.Minute); err != nil {
				t.Fatalf("unrelated cell lost its worker claim: %v", err)
			}
		})
	}
}

func assertRejectedPoolCall(t *testing.T, runtime *Driver, owner sessionstore.Owner, session *sessionstore.Session, callID, message string) {
	t.Helper()
	result, err := advanceFixture(t, runtime, owner, session)
	if err != nil || result != sessionstore.TurnCell {
		t.Fatalf("rejected call advance=(%q, %v), want model-visible tool output", result, err)
	}
	output := lastFixtureToolOutput(t, runtime.store, owner)
	if !output.IsToolOutput() || output.CallID != callID || len(output.Output) != 1 || !strings.Contains(output.Output[0].Text, message) {
		t.Fatalf("rejected call output=%+v, want %q", output, message)
	}
	assertToolResultSucceeded(t, runtime.store, owner, callID, false)
	var matches int
	for _, intent := range storetest.CellIntents(t, runtime.store, owner.ConversationID) {
		if intent.Request.GetCall().GetCallId() != callID {
			continue
		}
		matches++
		evidence := intent.Result.GetOutput()
		if evidence == nil || evidence.Dispatched == nil || evidence.GetDispatched() {
			t.Fatalf("rejected call made an unverified dispatch claim: %v", evidence)
		}
	}
	if matches != 1 {
		t.Fatalf("rejected call %q has %d cell intents, want 1", callID, matches)
	}
}

func lastFixtureToolOutput(t *testing.T, store *sessionstore.Store, owner sessionstore.Owner) responses.Item {
	t.Helper()
	conversation, err := store.Read(t.Context(), owner)
	if err != nil {
		t.Fatal(err)
	}
	items := testsupport.ResponsesItems(t, conversation.Transcript)
	if conversation.Pending != nil || len(items) < 2 {
		t.Fatalf("advance left pending work or no output: pending=%+v items=%+v", conversation.Pending, items)
	}
	return items[len(items)-1]
}

func assertFixtureCellStillLive(t *testing.T, store *sessionstore.Store, owner sessionstore.Owner, handle string) {
	t.Helper()
	state, err := store.ReadCodeModeCell(t.Context(), owner, handle, 1)
	if err != nil || state.Finished || state.Expired || state.Collected || state.ReadSeq != 0 {
		t.Fatalf("unrelated cell %q changed lifecycle or cursor: %+v, %v", handle, state, err)
	}
}

func TestCodeModeOperationalFailuresDoNotBecomeToolOutputs(t *testing.T) {
	for _, name := range []string{"observation cancelled", "malformed durable event", "owner lost during observation"} {
		t.Run(name, func(t *testing.T) {
			ctx := t.Context()
			call := protocol.ToolInvocation{Encoding: protocol.ExecEncodingJSON, Name: "exec", CallID: "exec-call", Input: `{"code":"text(1)","yield_time_ms":20000}`}
			store, session, owner, runtime, tools := newPoolAdvanceFixture(t, call)
			var check func(error) bool
			advanceCtx, cancel := context.WithCancel(ctx)
			defer cancel()
			var result sessionstore.TurnResult
			var advanceErr error
			done := make(chan struct{})
			go func() {
				defer close(done)
				result, advanceErr = runtime.advanceWithoutInterrupts(advanceCtx, owner, session)
			}()
			cell := claimFixtureAdvanceCell(t, runtime, tools)
			switch name {
			case "observation cancelled":
				check = func(err error) bool { return errors.Is(err, context.Canceled) }
				cancel()
			case "malformed durable event":
				check = func(err error) bool { return errors.As(err, new(*sessionstore.CodeModeEventDecodeError)) }
				cell.appendText(t, "fixture output")
				tx, err := store.DB().BeginTx(ctx, nil)
				if err != nil {
					t.Fatal(err)
				}
				defer tx.Rollback()
				if _, err := tx.ExecContext(ctx, `UPDATE code_mode_cell_event SET event_proto=$3 WHERE session_id=$1 AND cell_id=$2`, session.ID, cell.handle, []byte{0xff}); err != nil {
					t.Fatal(err)
				}
				if _, err := tx.ExecContext(ctx, `SELECT pg_notify('code_mode_cell_activity', $1)`, session.ID); err != nil {
					t.Fatal(err)
				}
				if err := tx.Commit(); err != nil {
					t.Fatal(err)
				}
			case "owner lost during observation":
				check = func(err error) bool { return errors.As(err, new(*sessionstore.LostOwnershipError)) }
				if err := store.Release(ctx, owner); err != nil {
					t.Fatal(err)
				}
				cell.finishWithText(t, "still owned by the pool")
			}
			select {
			case <-done:
				if !check(advanceErr) || result != "" {
					t.Fatalf("operational failure became a tool output: advance=(%q, %v)", result, advanceErr)
				}
			case <-time.After(10 * time.Second):
				t.Fatal("advance did not return after the operational failure")
			}
			if count := postgres.Count(t, store.DB(), `SELECT count(*) FROM sampler_conversation c
				JOIN sampler_intent i ON i.id=c.pending_intent_id
				WHERE c.id=$1 AND i.effect_kind='cell' AND i.result_proto IS NULL`, owner.ConversationID); count != 1 {
				t.Fatal("operational failure cleared or settled the cell intent")
			}
		})
	}
}

func assertToolResultSucceeded(t *testing.T, store *sessionstore.Store, owner sessionstore.Owner, callID string, want bool) {
	t.Helper()
	var sessionID string
	if err := store.DB().QueryRowContext(t.Context(), `SELECT id FROM sampler_session WHERE conversation_id=$1`, owner.ConversationID).Scan(&sessionID); err != nil {
		t.Fatal(err)
	}
	entries, err := store.Events(t.Context(), sessionID, 0, 1024)
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		completed := entry.GetEvent().GetItemCompleted()
		if completed == nil || completed.GetItemId() != callID {
			continue
		}
		if len(entry.GetEvent().GetSourceSequences()) == 0 {
			t.Fatalf("tool result for %q has no cell result evidence", callID)
		}
		if completed.GetTool() == nil || completed.GetTool().GetSucceeded() != want {
			t.Fatalf("tool result for %q = %+v, want succeeded=%t", callID, completed.GetOutcome(), want)
		}
		return
	}
	t.Fatalf("no completed tool result for %q", callID)
}

func TestOnePoolAdvanceSamplesExecutesAndResamples(t *testing.T) {
	ctx := t.Context()
	store, session, owner, runtime, tools := newPoolAdvanceFixture(t, protocol.ToolInvocation{})
	admitProviderCommand(t, store, owner, session.ID, "turn", false)
	runtime.settings.Models[session.Model].ExecToolEncoding = testsupport.ExecToolEncoding(protocol.ExecEncodingFreeform)
	requests := serveToolContinuation(t, runtime, true)
	session, err := store.GetSessionForConversation(ctx, owner)
	if err != nil {
		t.Fatal(err)
	}
	result, err := advanceWithPoolWorker(t, runtime, owner, session, func() {
		claimFixtureAdvanceCell(t, runtime, tools).finishWithText(t, "output-from-execution")
	})
	if err != nil || result != sessionstore.TurnSample || requests.Load() != 2 {
		t.Fatalf("advance=%q err=%v requests=%d; want both provider requests in one advance", result, err, requests.Load())
	}
	conversation, err := store.Read(ctx, owner)
	if err != nil || conversation.Pending != nil || !conversation.Transcript.TurnComplete() {
		t.Fatalf("expected complete turn after resampling: %v", err)
	}
	assertToolResultSucceeded(t, store, owner, "first", true)
}

func TestPoolCellJournalsResultWithoutStdioFrames(t *testing.T) {
	ctx := t.Context()
	call := protocol.ToolInvocation{Encoding: protocol.ExecEncodingJSON, Name: "exec", CallID: "journal-call", Input: `{"code":"text(1)","yield_time_ms":20000}`}
	store, session, owner, runtime, tools := newPoolAdvanceFixture(t, call)
	var handle string
	if result, err := advanceWithPoolWorker(t, runtime, owner, session, func() {
		cell := claimFixtureAdvanceCell(t, runtime, tools)
		handle = cell.handle
		cell.finishWithText(t, "durable output")
	}); err != nil || result != sessionstore.TurnCell {
		t.Fatalf("advance=(%q, %v), want completed tool output", result, err)
	}
	entries, err := store.Events(ctx, session.ID, 0, 1024)
	if err != nil {
		t.Fatal(err)
	}
	cellRecords := 0
	for _, entry := range entries {
		switch entry.GetEvent().GetBoundaryRecord().GetBoundary() {
		case "javascript":
			t.Fatal("pool cell wrote a stdio frame")
		case "cell":
			cellRecords++
		}
	}
	if cellRecords == 0 {
		t.Fatal("pool cell did not write a cell boundary")
	}
	assertToolResultSucceeded(t, store, owner, call.CallID, true)
	if count := postgres.Count(t, store.DB(), `SELECT count(*) FROM code_mode_cell
		WHERE session_id=$1 AND cell_id=$2 AND read_event_seq=2`, session.ID, handle); count != 1 {
		t.Fatal("tool result did not acknowledge both durable worker events")
	}
}

type settlementDrainSlot struct {
	testSlot
	lockConversation func()
	drain            chan struct{}
}

func (slot settlementDrainSlot) Drain() <-chan struct{} {
	slot.lockConversation()
	return slot.drain
}

func TestDrainWhileToolSettlementWaitsForConversation(t *testing.T) {
	for _, keepLive := range []bool{false, true} {
		t.Run(fmt.Sprintf("live=%t", keepLive), func(t *testing.T) {
			ctx := t.Context()
			call := protocol.ToolInvocation{Encoding: protocol.ExecEncodingJSON, Name: "exec", CallID: "exec-call", Input: `{"code":"text(1)","yield_time_ms":20000}`}
			store, session, owner, runtime, tools := newPoolAdvanceFixture(t, call)
			const command = "drain-turn"
			startTurnForStore(t, store, session, owner, command)
			session, err := store.GetSessionForConversation(ctx, owner)
			if err != nil {
				t.Fatal(err)
			}
			if keepLive {
				newFixturePoolTools(t, tools)
			}
			requests := serveToolContinuation(t, runtime, false)

			// Take the row lock when the driver checks the drain channel after the pool
			// observation, so the worker events can commit first.
			gate, err := store.DB().BeginTx(ctx, nil)
			if err != nil {
				t.Fatal(err)
			}
			defer gate.Rollback()
			blocker := postgres.BackendPID(t, ctx, gate)
			drain := make(chan struct{})
			runtime.slot = settlementDrainSlot{drain: drain, lockConversation: sync.OnceFunc(func() {
				if _, err := gate.ExecContext(ctx, `SELECT id FROM sampler_conversation WHERE id=$1 FOR UPDATE`, owner.ConversationID); err != nil {
					t.Error(err)
				}
			})}
			result, err := advanceWithPoolWorker(t, runtime, owner, session, func() {
				claimFixtureAdvanceCell(t, runtime, tools).finishWithText(t, "output-from-execution")
				eventually.Within(t, 10*time.Second, func() (bool, string) {
					var blocked bool
					if err := store.DB().QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM pg_stat_activity WHERE application_name='sampler.finish' AND $1=ANY(pg_blocking_pids(pid)))`, blocker).Scan(&blocked); err != nil {
						t.Fatal(err)
					}
					return blocked, "tool settlement did not reach the conversation lock"
				})
				close(drain)
				if err := gate.Commit(); err != nil {
					t.Fatal(err)
				}
			})
			if err != nil || result != sessionstore.TurnCell || requests.Load() != 0 {
				t.Fatalf("advance=%q err=%v requests=%d, want settled cell only", result, err, requests.Load())
			}
			assertToolResultSucceeded(t, store, owner, call.CallID, true)
			release, err := runtime.drainReleases(ctx, session.ID, owner, new(command), new(bool))
			if err != nil || release == keepLive {
				t.Fatalf("release=%t, live=%t err=%v", release, keepLive, err)
			}
		})
	}
}

// A standalone call only needs its continuation. With issueCall the same
// server also supplies the original model request to execute the tool.
func serveToolContinuation(t *testing.T, runtime *Driver, issueCall bool) *atomic.Int32 {
	t.Helper()
	var requests atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := requests.Add(1)
		body, err := io.ReadAll(r.Body)
		if err != nil {
			t.Error(err)
			return
		}
		item := `{"type":"custom_tool_call","id":"ctc_1","status":"completed","call_id":"first","name":"exec","input":"// @exec: {\"yield_time_ms\":20000}\ntext(1)"}`
		if !issueCall || n > 1 {
			if issueCall && (n != 2 || strings.Count(string(body), "output-from-execution") != 1) {
				t.Errorf("request %d should contain one result: %s", n, body)
			}
			item = `{"type":"message","id":"msg_2","status":"completed","role":"assistant","content":[{"type":"output_text","text":"done"}]}`
		}
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = io.WriteString(w, wiretest.SSEEventStream(
			fmt.Sprintf(`{"type":"response.output_item.done","output_index":0,"item":%s}`, item),
			fmt.Sprintf(`{"type":"response.completed","response":{"id":"resp_%d","status":"completed","output":[%s]}}`, n, item),
		))
	}))
	t.Cleanup(server.Close)

	runtime.settings.Connections["provider"].BaseUrl = proto.String(server.URL)
	runtime.providerClients = samplersettings.NewProviderClients(runtime.settings.Connections)
	return &requests
}
