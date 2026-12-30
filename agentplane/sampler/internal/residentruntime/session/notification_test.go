package session

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	runtimetesting "github.com/agentydragon/ducktape/agentplane/sampler/internal/residentruntime/testing"

	"github.com/agentydragon/ducktape/agentplane/sampler/internal/executor"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/sessionconfig"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/sessionstore"
	samplersettings "github.com/agentydragon/ducktape/agentplane/sampler/internal/settings"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/storetest"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/testsupport"
	"github.com/agentydragon/ducktape/agentplane/testing/postgres"

	identitypb "github.com/agentydragon/ducktape/agentplane/proto/identity"

	sessionpb "github.com/agentydragon/ducktape/agentplane/proto/session"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/intentrecord"
	"github.com/agentydragon/ducktape/agentplane/sampler/protocol"
	"github.com/agentydragon/ducktape/agentplane/sampler/providers/anthropic"
	"github.com/agentydragon/ducktape/agentplane/sampler/providers/responses"
	"github.com/agentydragon/ducktape/agentplane/sampler/testing/wiretest"
	"github.com/google/uuid"
	"google.golang.org/protobuf/proto"
)

func startTurnForStore(t *testing.T, store *sessionstore.Store, session *sessionstore.Session, owner sessionstore.Owner, commandID string) {
	t.Helper()
	storetest.AdmitInput(t, store, session.ID, commandID, commandID)
	if command, err := store.NextCommand(t.Context(), owner, session.ID); err != nil || command == nil || command.ID != commandID {
		t.Fatalf("turn command=%v err=%v", command, err)
	}
}

func queuedNotifications(t *testing.T, store *sessionstore.Store, conversationID string) int {
	t.Helper()
	return postgres.Count(t, store.DB(), `SELECT count(*) FROM sampler_notification WHERE conversation_id=$1`, conversationID)
}

func outputTexts(items []responses.Item) []string {
	var texts []string
	for _, item := range items {
		if item.Type == responses.ItemCustomToolOutput {
			texts = append(texts, item.Output[0].Text)
		}
	}
	return texts
}

func TestNotificationFollowsStepOutputsAndTurnEnd(t *testing.T) {
	store, session, owner := storetest.ClaimedSession(t, integrationDatabase)
	if err := store.QueueNotification(t.Context(), owner, "exec-call", "cell", "idle"); !errors.Is(err, protocol.ErrPrecondition) {
		t.Fatalf("notification without an active turn: %v", err)
	}
	startTurnForStore(t, store, session, owner, "turn")
	sampling, _, err := store.Begin(t.Context(), owner, sessionstore.IntentPayload{Kind: sessionstore.PendingIntentSampling}, nil, storetest.AttemptPolicy())
	if err != nil {
		t.Fatal(err)
	}
	call := responses.Item{Type: responses.ItemCustomToolCall, CallID: "exec-call", Name: "exec", Input: "notify('progress')"}
	if err := store.Finish(t.Context(), owner, sampling, testsupport.ResponsesResult(), testsupport.NativeResponsesRecords(t, call), nil); err != nil {
		t.Fatal(err)
	}
	conversation, err := store.Read(t.Context(), owner)
	if err != nil {
		t.Fatal(err)
	}
	invocation, err := conversation.Transcript.FindCall("exec-call")
	if err != nil {
		t.Fatal(err)
	}
	cell, _, err := store.Begin(t.Context(), owner, sessionstore.IntentPayload{Kind: sessionstore.PendingIntentCell, Call: &invocation}, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := store.QueueNotification(t.Context(), owner, "exec-call", "cell", "progress"); err != nil {
		t.Fatal(err)
	}
	if _, err := store.DrainNotifications(t.Context(), owner); !errors.Is(err, protocol.ErrPrecondition) {
		t.Fatalf("drain before the step's own output was recorded: %v", err)
	}
	toolResult := sessionstore.ToolResult{Output: []protocol.ContentPart{{Type: "input_text", Text: "final"}}}
	if err := store.FinishTool(t.Context(), owner, cell, invocation, toolResult); err != nil {
		t.Fatal(err)
	}
	if drained, err := store.DrainNotifications(t.Context(), owner); err != nil || !drained {
		t.Fatalf("drained=%v err=%v", drained, err)
	}
	if err := store.QueueNotification(t.Context(), owner, "exec-call", "cell", "after last step"); err != nil {
		t.Fatal(err)
	}
	if err := store.FinishCommand(t.Context(), owner, session.ID, "turn", "done"); err != nil {
		t.Fatal(err)
	}
	conversation, err = store.Read(t.Context(), owner)
	if err != nil {
		t.Fatal(err)
	}
	items := testsupport.ResponsesItems(t, conversation.Transcript)
	if got, want := outputTexts(items), []string{"final", "progress", "after last step"}; !slices.Equal(got, want) {
		t.Fatalf("outputs=%q, want %q", got, want)
	}
	if err := conversation.Transcript.CheckSettled(); err != nil {
		t.Fatalf("notify outputs break call/output pairing: %v", err)
	}
	if count := queuedNotifications(t, store, session.ConversationID); count != 0 {
		t.Fatalf("turn end left %d notifications queued", count)
	}
}

func TestLostExecutorNoticeFollowsPendingToolResultForEachProvider(t *testing.T) {
	for _, incarnationChange := range []bool{false, true} {
		for _, api := range []protocol.APIStyle{protocol.APIStyleResponses, protocol.APIStyleAnthropicMessages} {
			name := string(api) + "/lost-session"
			if incarnationChange {
				name = string(api) + "/incarnation-change"
			}
			t.Run(name, func(t *testing.T) {
				store := storetest.New(t, integrationDatabase)
				request := &sessionconfig.Configuration{
					SessionId: uuid.NewString(),
					Executor: &identitypb.EnvironmentDestination{
						Target: &identitypb.EnvironmentTarget{Uid: "environment-uid"},
					},
					ExpectedIncarnationUid: "original",
					Spec:                   &sessionpb.SessionSpec{Cwd: "/fixture", Model: "fixture-model"},
				}
				session, err := storetest.CreateSession(t, store, request, peertls.SessionsURI, api)
				if err != nil {
					t.Fatal(err)
				}
				owner, err := store.Claim(t.Context(), session.ConversationID, time.Minute)
				if err != nil {
					t.Fatal(err)
				}
				if err := store.SetExecutorSession(t.Context(), owner, "retained-executor", nil); err != nil {
					t.Fatal(err)
				}
				startTurnForStore(t, store, session, owner, "turn")
				sampling, _, err := store.Begin(t.Context(), owner, sessionstore.IntentPayload{Kind: sessionstore.PendingIntentSampling}, nil, storetest.AttemptPolicy())
				if err != nil {
					t.Fatal(err)
				}
				var records []json.RawMessage
				if api == protocol.APIStyleResponses {
					call := responses.Item{Type: responses.ItemCustomToolCall, CallID: "call-1", Name: "exec", Input: "text(1)", ID: "item-1"}
					records = testsupport.NativeResponsesRecords(t, call)
				} else {
					records = []json.RawMessage{json.RawMessage(`{"id":"msg-1","type":"message","role":"assistant","content":[{"type":"tool_use","id":"call-1","name":"exec","input":{"code":"text(1)"}}],"stop_reason":"tool_use","usage":{"input_tokens":1,"output_tokens":1}}`)}
				}
				if err := store.Finish(t.Context(), owner, sampling, testsupport.ResponsesResult(), records, nil); err != nil {
					t.Fatal(err)
				}
				noticeText := "retained exec-server session was definitively lost"
				if incarnationChange {
					noticeText = "The execution Environment changed incarnation from original to replacement while retaining Environment UID environment-uid"
					err = store.RebindExecutorIncarnation(t.Context(), owner, "environment-uid", "original", "replacement", "")
				} else {
					err = store.RetireLostExecutorSession(t.Context(), owner, "retained-executor", "")
				}
				if err != nil {
					t.Fatal(err)
				}
				if count := queuedNotifications(t, store, session.ConversationID); count != 1 {
					t.Fatalf("loss notice queued=%d, want 1", count)
				}
				conversation, err := store.Read(t.Context(), owner)
				if err != nil {
					t.Fatal(err)
				}
				if pending, err := conversation.Transcript.PendingCalls(); err != nil || len(pending) != 1 || pending[0].CallID != "call-1" {
					t.Fatalf("retiring executor changed pending model call: calls=%+v err=%v", pending, err)
				}
				beforeResult, err := conversation.Transcript.Records()
				if err != nil || len(beforeResult) == 0 {
					t.Fatalf("notice was appended before pending tool result: records=%d err=%v", len(beforeResult), err)
				}
				call, err := conversation.Transcript.FindCall("call-1")
				if err != nil {
					t.Fatal(err)
				}
				cell, _, err := store.Begin(t.Context(), owner, sessionstore.IntentPayload{Kind: sessionstore.PendingIntentCell, Call: &call}, nil, nil)
				if err != nil {
					t.Fatal(err)
				}
				toolResult := sessionstore.ToolResult{Output: []protocol.ContentPart{{Type: "input_text", Text: "session was lost; operation not dispatched"}}}
				if err := store.FinishTool(t.Context(), owner, cell, call, toolResult); err != nil {
					t.Fatal(err)
				}
				if drained, err := store.DrainNotifications(t.Context(), owner); err != nil || !drained {
					t.Fatalf("loss notice drained=%v err=%v", drained, err)
				}
				conversation, err = store.Read(t.Context(), owner)
				if err != nil {
					t.Fatal(err)
				}
				if err := conversation.Transcript.CheckSettled(); err != nil {
					t.Fatalf("loss notice broke provider tool-result ordering: %v", err)
				}
				if api == protocol.APIStyleResponses {
					items := testsupport.ResponsesItems(t, conversation.Transcript)
					callIndex := -1
					for i, item := range items {
						if item.CallID == "call-1" && item.Type == responses.ItemCustomToolCall {
							callIndex = i
							break
						}
					}
					if callIndex < 0 || len(items) < callIndex+3 || !items[callIndex+1].IsToolOutput() || items[callIndex+1].Output[0].Text != "session was lost; operation not dispatched" ||
						!items[callIndex+2].IsToolOutput() || !strings.Contains(items[callIndex+2].Output[0].Text, noticeText) {
						t.Fatalf("Responses notice ordering is invalid: %+v", items)
					}
				} else {
					context := conversation.Transcript.(*anthropic.Context)
					wireMessages, err := context.WireMessages()
					if err != nil {
						t.Fatalf("Anthropic transcript is not valid provider input: %v", err)
					}
					var result, notice struct {
						Role    string `json:"role"`
						Content []struct {
							Type      string `json:"type"`
							ToolUseID string `json:"tool_use_id"`
							Text      string `json:"text"`
						} `json:"content"`
					}
					transcriptRecords, err := conversation.Transcript.Records()
					if err != nil || len(transcriptRecords) < 2 || len(wireMessages) != len(transcriptRecords) {
						t.Fatalf("Anthropic records=%d wire messages=%d err=%v", len(transcriptRecords), len(wireMessages), err)
					}
					if err := json.Unmarshal(transcriptRecords[len(transcriptRecords)-2], &result); err != nil {
						t.Fatal(err)
					}
					if err := json.Unmarshal(transcriptRecords[len(transcriptRecords)-1], &notice); err != nil {
						t.Fatal(err)
					}
					if result.Role != "user" || len(result.Content) != 1 || result.Content[0].Type != "tool_result" || result.Content[0].ToolUseID != "call-1" ||
						notice.Role != "user" || len(notice.Content) != 1 || notice.Content[0].Type != "text" || !strings.Contains(notice.Content[0].Text, noticeText) {
						t.Fatalf("Anthropic tool-result/notice ordering is invalid: result=%+v notice=%+v", result, notice)
					}
				}
			})
		}
	}
}

func TestNotificationIsDiscardedWhenTurnDoesNotComplete(t *testing.T) {
	for _, ending := range []string{"interrupted", "effects_unknown", "failed"} {
		t.Run(ending, func(t *testing.T) {
			store, session, owner := storetest.ClaimedSession(t, integrationDatabase)
			startTurnForStore(t, store, session, owner, "turn")
			if err := store.QueueNotification(t.Context(), owner, "exec-call", "cell", "discarded"); err != nil {
				t.Fatal(err)
			}
			var err error
			if ending == "failed" {
				commandID := "turn"
				err = store.FailExecution(t.Context(), owner, session.ID, &commandID, &protocol.KnownFailureError{Message: "fixture failure", Evidence: &intentrecord.Failure{Reason: "fixture failure"}})
			} else {
				err = store.FinishCommand(t.Context(), owner, session.ID, "turn", sessionstore.TurnResult(ending))
			}
			if err != nil {
				t.Fatal(err)
			}
			if ending == "effects_unknown" {
				owner, err = store.Claim(t.Context(), session.ConversationID, time.Minute)
				if err != nil {
					t.Fatal(err)
				}
			}
			conversation, err := store.Read(t.Context(), owner)
			if err != nil {
				t.Fatal(err)
			}
			if texts := outputTexts(testsupport.ResponsesItems(t, conversation.Transcript)); len(texts) != 0 {
				t.Fatalf("aborted turn recorded notify outputs %q", texts)
			}
			if count := queuedNotifications(t, store, session.ConversationID); count != 0 {
				t.Fatalf("aborted turn left %d notifications queued", count)
			}
		})
	}
}

func TestCodeModeAcknowledgesNotificationOnlyAfterDurableQueue(t *testing.T) {
	store, session, owner := storetest.ClaimedSession(t, integrationDatabase)
	manager, peers := newFakeCodeModeManager(t)
	manager.store = store
	code, err := manager.OpenSession(t.Context(), session.ConversationID, owner, &executor.Executor{})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		_ = code.Detach(ctx)
	})
	peer := peers()[0]

	if err := peer.SendNotification(1, code.ID(), "cell-1", "between turns"); err != nil {
		t.Fatal(err)
	}
	runtimetesting.ReceiveDelegateResponse(t, peer, 1, "error")
	if count := queuedNotifications(t, store, session.ConversationID); count != 0 {
		t.Fatalf("rejected notification was queued: %d", count)
	}

	startTurnForStore(t, store, session, owner, "turn")
	if err := peer.SendNotification(2, code.ID(), "cell-1", "progress"); err != nil {
		t.Fatal(err)
	}
	runtimetesting.ReceiveDelegateResponse(t, peer, 2, "ok")
	if count := queuedNotifications(t, store, session.ConversationID); count != 1 {
		t.Fatalf("acknowledged notification is not durably queued: count=%d", count)
	}
	if code.Err() != nil {
		t.Fatalf("notification failed the binding: %v", code.Err())
	}
}

func TestAdvanceDrainsInputArrivingAfterQueueSnapshotOnce(t *testing.T) {
	for _, tt := range []struct {
		name         string
		atCompletion bool
		notify       bool
		first        sessionstore.TurnResult
	}{
		{"after_tool", false, true, sessionstore.TurnSample},
		{"before_turn_end", true, true, sessionstore.TurnNotification},
		{"steering_only_before_turn_end", true, false, sessionstore.TurnSteer},
	} {
		t.Run(tt.name, func(t *testing.T) {
			ctx := t.Context()
			store, session, owner := storetest.ClaimedSession(t, integrationDatabase)
			admitProviderCommand(t, store, owner, session.ID, "turn", false)
			call := protocol.ToolInvocation{Encoding: protocol.ExecEncodingFreeform, Name: "exec", CallID: "exec-call", Input: "text(1)"}
			storetest.AppendModelToolCall(t, store, owner, call)
			cell, _, err := store.Begin(ctx, owner, sessionstore.IntentPayload{Kind: sessionstore.PendingIntentCell, Call: &call}, nil, nil)
			if err != nil {
				t.Fatal(err)
			}
			// A Dispatcher notice is ordinary input, separate from Code Mode notify().
			// Admit it while the tool intent is still pending.
			const notice = `Agentplane inbox notice: {"inbox_id":"11111111-1111-4111-8111-111111111111","acknowledged_at_preparation":6,"through_at_preparation":9}`
			checkHost := func(pending uint32) {
				t.Helper()
				rows, err := store.HostSessionsByID(ctx, session.OwnerKey, []string{session.ID})
				if err != nil || len(rows) != 1 || rows[0].GetActiveTurnId() != "turn" || rows[0].GetPendingCommands() != pending {
					t.Fatalf("expected active turn with %d pending: rows=%v err=%v", pending, rows, err)
				}
			}
			checkHost(0)
			storetest.AdmitInput(t, store, session.ID, "notice", notice)
			checkHost(1)
			if err := store.FinishTool(ctx, owner, cell, call, sessionstore.ToolResult{Output: []protocol.ContentPart{{Type: "input_text", Text: "tool-finished"}}}); err != nil {
				t.Fatal(err)
			}

			var requests atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				n := requests.Add(1)
				body, err := io.ReadAll(r.Body)
				if err != nil {
					t.Error(err)
					return
				}
				if n == 1 {
					for _, marker := range []string{"tool-finished", "11111111-1111-4111-8111-111111111111"} {
						if got := strings.Count(string(body), marker); got != 1 {
							t.Errorf("first post-tool request has %d copies of %s, want 1", got, marker)
						}
					}
				}
				for marker, queued := range map[string]bool{"late-notify": tt.notify, "late-steering": true} {
					want := 0
					if n == 2 && queued {
						want = 1
					}
					if got := strings.Count(string(body), marker); got != want {
						t.Errorf("request %d has %d copies of %s, want %d", n, got, marker, want)
					}
				}
				w.Header().Set("Content-Type", "text/event-stream")
				item := fmt.Sprintf(`{"type":"message","id":"msg_%d","status":"completed","role":"assistant","content":[{"type":"output_text","text":"done"}]}`, n)
				_, _ = io.WriteString(w, wiretest.SSEEventStream(
					fmt.Sprintf(`{"type":"response.output_item.done","output_index":0,"item":%s}`, item),
					fmt.Sprintf(`{"type":"response.completed","response":{"id":"resp_%d","status":"completed","output":[%s]}}`, n, item),
				))
			}))
			defer server.Close()
			settings := fixtureSettings()
			settings.Models[session.Model] = settings.Models["test-model"]
			settings.Connections["provider"].BaseUrl = proto.String(server.URL)
			runtime := &Driver{store: store, settings: settings, providerClients: samplersettings.NewProviderClients(settings.Connections), slot: testSlot{}}
			advance := func(want sessionstore.TurnResult) {
				t.Helper()
				if got, err := advanceFixture(t, runtime, owner, nil, session); err != nil || got != want {
					t.Fatalf("advance=%q err=%v, want %q", got, err, want)
				}
			}
			advance(sessionstore.TurnSteer)
			checkHost(0)
			if got := requests.Load(); got != 0 {
				t.Fatalf("steering sent %d provider requests before sampling", got)
			}
			if tt.atCompletion {
				advance(sessionstore.TurnSample)
			}
			// Split the driver's read and advance to admit input at a deterministic boundary.
			step, err := store.ReadAdvance(ctx, owner, session.ID, false)
			if err != nil {
				t.Fatal(err)
			}
			storetest.AdmitInput(t, store, session.ID, "steer", "late-steering")
			if tt.notify {
				if err := store.QueueNotification(ctx, owner, call.CallID, "cell", "late-notify"); err != nil {
					t.Fatal(err)
				}
			}
			if got, err := runtime.advance(ctx, owner, nil, session, step); err != nil || got != tt.first {
				t.Fatalf("snapshot advance=%q err=%v, want %q", got, err, tt.first)
			}
			if tt.first == sessionstore.TurnSample {
				advance(sessionstore.TurnNotification)
			}
			if tt.first != sessionstore.TurnSteer {
				advance(sessionstore.TurnSteer)
			}
			advance(sessionstore.TurnSample)
			advance(sessionstore.TurnDone)
			if got := requests.Load(); got != 2 {
				t.Fatalf("provider received %d requests, want 2", got)
			}
		})
	}
}
