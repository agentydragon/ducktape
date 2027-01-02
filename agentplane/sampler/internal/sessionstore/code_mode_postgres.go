package sessionstore

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"time"

	"github.com/agentydragon/ducktape/agentplane/sampler/internal/codemetrics"

	"buf.build/go/protovalidate"
	"github.com/agentydragon/ducktape/agentplane/code_mode/codemodepb"
	eventpb "github.com/agentydragon/ducktape/agentplane/proto/event"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/intentrecord"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/sqlcdb"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/toolcontract"
	"github.com/agentydragon/ducktape/agentplane/sampler/protocol"
	"github.com/google/uuid"
	"google.golang.org/protobuf/proto"
)

var (
	errCodeModeCellConflict   = errors.New("Code Mode cell handle is already in use")
	errCodeModeAnswerConflict = errors.New("Code Mode call is missing or already has a different result")
)

// withCodeModeSession checks the current owner, and derives the Session from
// that lease rather than accepting a Session ID alongside a cell handle.
func (s *Store) withCodeModeSession(ctx context.Context, op string, owner Owner, f func(context.Context, *sqlcdb.Queries, string) error) error {
	return s.transaction(ctx, op, func(ctx context.Context, tx *sql.Tx) error {
		if err := fenceOwner(ctx, tx, owner); err != nil {
			return err
		}
		session, err := sessionForConversation(ctx, tx, owner.ConversationID)
		if err != nil {
			return err
		}
		return f(ctx, sqlcdb.New(tx), session.ID)
	})
}

// ScheduleCodeModeCell persists the inputs under a caller-supplied handle.
// Retry the same start if the commit outcome is unknown. A different start
// cannot replace a previously created cell.
func (s *Store) ScheduleCodeModeCell(ctx context.Context, owner Owner, id, originIntentID string, start *codemodepb.CellStart, catalog json.RawMessage) error {
	if id == "" || originIntentID == "" || start == nil || !json.Valid(catalog) {
		return protocol.ErrInvalid
	}
	copy := proto.CloneOf(start)
	sum := sha256.Sum256(catalog)
	copy.CatalogDigest = hex.EncodeToString(sum[:])
	if err := protovalidate.Validate(copy); err != nil {
		return err
	}
	payload, err := proto.Marshal(copy)
	if err != nil {
		return err
	}
	return s.transaction(ctx, "sampler.code_mode_start", func(ctx context.Context, tx *sql.Tx) error {
		if err := fenceOwner(ctx, tx, owner); err != nil {
			return err
		}
		session, err := sessionForConversation(ctx, tx, owner.ConversationID)
		if err != nil {
			return err
		}
		q := sqlcdb.New(tx)
		row, err := q.ReadCodeModeCellStart(ctx, session.ID, id)
		if err == nil {
			if row.Collected || row.Expired || row.OriginIntentID != originIntentID {
				return errCodeModeCellConflict
			}
			var existing codemodepb.CellStart
			if err := proto.Unmarshal(row.StartProto, &existing); err != nil {
				return err
			}
			if !proto.Equal(copy, &existing) {
				return errCodeModeCellConflict
			}
			return nil
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		origin, err := intentFor(ctx, tx, originIntentID)
		if err != nil {
			return err
		}
		if origin.Kind != IntentCell || origin.ConversationID != owner.ConversationID {
			return protocol.ErrPrecondition
		}
		// If a concurrent collector removed the catalog after the insert
		// observed a duplicate, insert it again before referencing it.
		for {
			if err := q.InsertCodeModeCatalog(ctx, copy.CatalogDigest, catalog); err != nil {
				return err
			}
			if _, err := q.LockCodeModeCatalog(ctx, copy.CatalogDigest); errors.Is(err, sql.ErrNoRows) {
				continue
			} else if err != nil {
				return err
			}
			break
		}
		rows, err := q.InsertCodeModeStart(ctx, sqlcdb.InsertCodeModeStartParams{
			SessionID: session.ID, CellID: id, OriginIntentID: originIntentID, CatalogDigest: copy.CatalogDigest, StartProto: payload,
		})
		if err != nil {
			return err
		}
		if rows != 1 {
			return errCodeModeCellConflict
		}
		return nil
	})
}

func (s *Store) CancelCodeModeCell(ctx context.Context, owner Owner, id string) error {
	if id == "" {
		return protocol.ErrInvalid
	}
	return s.withCodeModeSession(ctx, "sampler.code_mode_cancel", owner, func(ctx context.Context, q *sqlcdb.Queries, session string) error {
		return q.RequestCodeModeCellCancellation(ctx, session, id)
	})
}

type CodeModeEvent struct {
	Seq   int64
	Event *codemodepb.CellEvent
}

type CodeModeObservation struct {
	ReadSeq   int64
	Finished  bool
	Collected bool
	Expired   bool
	Events    []CodeModeEvent
}

// CodeModeCursor names the part of an observation sent to the model. The
// cursor moves only when the matching tool output commits to the conversation.
type CodeModeCursor struct {
	CellID     string
	AfterSeq   int64
	ThroughSeq int64
	MaxEvents  int32
}

func commitCodeModeCursor(ctx context.Context, tx *sql.Tx, session string, cursor CodeModeCursor) error {
	if cursor.CellID == "" || cursor.AfterSeq < 0 || cursor.ThroughSeq <= cursor.AfterSeq ||
		cursor.ThroughSeq-cursor.AfterSeq > int64(cursor.MaxEvents) {
		return protocol.ErrInvalid
	}
	q := sqlcdb.New(tx)
	cell, err := q.LockCodeModeCursor(ctx, session, cursor.CellID)
	if errors.Is(err, sql.ErrNoRows) {
		return protocol.ErrMissing
	}
	if err != nil {
		return err
	}
	if cell.Retired || cell.ReadEventSeq != cursor.AfterSeq || cell.LastEventSeq < cursor.ThroughSeq {
		return protocol.ErrPrecondition
	}
	rows, err := q.ReadCodeModeObservedEvents(ctx, sqlcdb.ReadCodeModeObservedEventsParams{
		SessionID: session, CellID: cursor.CellID, AfterSeq: cursor.AfterSeq, ThroughSeq: cursor.ThroughSeq,
	})
	if err != nil {
		return err
	}
	if int64(len(rows)) != cursor.ThroughSeq-cursor.AfterSeq {
		return protocol.ErrPrecondition
	}
	unread := cell.UnreadOutputBytes
	for _, row := range rows {
		var event codemodepb.CellEvent
		if err := proto.Unmarshal(row.EventProto, &event); err != nil {
			return fmt.Errorf("decode observed Code Mode event: %w", err)
		}
		// Match Code Store's charge: raw text or the serialized media message.
		output := event.GetOutput()
		unread -= int64(len(output.GetText()) + proto.Size(output.GetImage()) + proto.Size(output.GetAudio()) + proto.Size(output.GetGeneratedImage()))
	}
	if unread < 0 {
		return protocol.ErrPrecondition
	}
	return q.AdvanceCodeModeCursor(ctx, sqlcdb.AdvanceCodeModeCursorParams{
		SessionID: session, CellID: cursor.CellID, ReadEventSeq: cursor.ThroughSeq, UnreadOutputBytes: unread,
	})
}

// CodeModeCellExists checks the current Session for the durable handle,
// including collected and expired handles.
func (s *Store) CodeModeCellExists(ctx context.Context, owner Owner, id string) (bool, error) {
	if id == "" {
		return false, protocol.ErrInvalid
	}
	var exists bool
	err := s.withCodeModeSession(ctx, "sampler.code_mode_cell_exists", owner, func(ctx context.Context, q *sqlcdb.Queries, session string) error {
		var err error
		exists, err = q.CodeModeCellExists(ctx, session, id)
		return err
	})
	return exists, err
}

// ReadCodeModeCell reads the committed cursor and subsequent events. Reading
// does not move the cursor: only committing the observation to History does.
func (s *Store) ReadCodeModeCell(ctx context.Context, owner Owner, id string, maxEvents int32) (CodeModeObservation, error) {
	var observation CodeModeObservation
	if id == "" || maxEvents <= 0 {
		return observation, protocol.ErrInvalid
	}
	err := s.withCodeModeSession(ctx, "sampler.code_mode_observe", owner, func(ctx context.Context, q *sqlcdb.Queries, session string) error {
		row, err := q.ReadCodeModeCellObservation(ctx, session, id)
		if errors.Is(err, sql.ErrNoRows) {
			return protocol.ErrMissing
		}
		if err != nil {
			return err
		}
		observation = CodeModeObservation{
			ReadSeq: row.ReadEventSeq, Finished: row.Finished, Collected: row.Collected, Expired: row.Expired,
		}
		if row.Collected || row.Expired {
			return nil
		}
		rows, err := q.ReadCodeModeCellEvents(ctx, sqlcdb.ReadCodeModeCellEventsParams{
			SessionID: session, CellID: id, AfterSeq: row.ReadEventSeq, ThroughSeq: row.LastEventSeq, MaxEvents: maxEvents,
		})
		if err != nil {
			return err
		}
		for _, event := range rows {
			decoded := new(codemodepb.CellEvent)
			if err := proto.Unmarshal(event.EventProto, decoded); err != nil {
				return &CodeModeEventDecodeError{Cause: err}
			}
			observation.Events = append(observation.Events, CodeModeEvent{Seq: event.Seq, Event: decoded})
		}
		return nil
	})
	return observation, err
}

// CodeModeEventDecodeError means stored worker evidence could not be decoded.
type CodeModeEventDecodeError struct{ Cause error }

func (e *CodeModeEventDecodeError) Error() string {
	return "decode Code Mode event: " + e.Cause.Error()
}
func (e *CodeModeEventDecodeError) Unwrap() error { return e.Cause }

type PendingCodeModeCall struct {
	CellID string
	Seq    int64
	Call   *codemodepb.Call
}

// UnansweredCodeModeCalls also returns calls from interrupted cells until the
// Session owner settles them as known or uncertain before final collection.
func (s *Store) UnansweredCodeModeCalls(ctx context.Context, owner Owner, limit int32) ([]PendingCodeModeCall, error) {
	if limit <= 0 {
		return nil, protocol.ErrInvalid
	}
	var pending []PendingCodeModeCall
	err := s.withCodeModeSession(ctx, "sampler.code_mode_pending_calls", owner, func(ctx context.Context, q *sqlcdb.Queries, session string) error {
		rows, err := q.ListUnansweredCodeModeCalls(ctx, session, limit)
		if err != nil {
			return err
		}
		for _, row := range rows {
			var event codemodepb.CellEvent
			if err := proto.Unmarshal(row.EventProto, &event); err != nil {
				return fmt.Errorf("decode Code Mode call: %w", err)
			}
			if event.GetCall().GetRequest() == nil {
				return errors.New("stored Code Mode call has no request")
			}
			pending = append(pending, PendingCodeModeCall{CellID: row.CellID, Seq: row.Seq, Call: event.GetCall()})
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return pending, nil
}

// CodeModeToolDispatch binds a durable tool intent to one worker call. Dispatch
// is true only for the caller that committed the intent; all later callers
// must reconcile by IntentID and must not dispatch the tool again.
type CodeModeToolDispatch struct {
	IntentID string
	Request  *intentrecord.ToolRequest
	Dispatch bool
}

// PrepareCodeModeToolCall records the intent and dispatch evidence in the same
// transaction. The call and its arguments come from the stored worker event.
func (s *Store) PrepareCodeModeToolCall(ctx context.Context, owner Owner, cellID string, seq int64) (CodeModeToolDispatch, error) {
	if cellID == "" || seq <= 0 {
		return CodeModeToolDispatch{}, protocol.ErrInvalid
	}
	var prepared CodeModeToolDispatch
	err := s.transaction(ctx, "sampler.code_mode_tool_intent", func(ctx context.Context, tx *sql.Tx) error {
		conversation, err := lockOwnerHeader(ctx, tx, owner)
		if err != nil {
			return err
		}
		session, err := sessionForConversation(ctx, tx, conversation.ID)
		if err != nil {
			return err
		}
		q := sqlcdb.New(tx)
		row, err := q.LockCodeModeToolCall(ctx, session.ID, cellID, seq)
		if errors.Is(err, sql.ErrNoRows) {
			return protocol.ErrMissing
		}
		if err != nil {
			return err
		}
		var event codemodepb.CellEvent
		if err := proto.Unmarshal(row.EventProto, &event); err != nil {
			return fmt.Errorf("decode Code Mode tool call: %w", err)
		}
		call := event.GetCall().GetInvokeTool()
		if call == nil || call.GetName() == "" || !json.Valid(call.GetArgumentsJson()) {
			return protocol.ErrInvalid
		}
		request := &intentrecord.ToolRequest{
			CellId: cellID, RuntimeToolCallId: fmt.Sprint(seq), ToolName: call.GetName(),
			ToolNamespace: call.Namespace, ToolKind: "function", Input: call.GetArgumentsJson(),
		}
		if row.IntentID != "" {
			prepared = CodeModeToolDispatch{IntentID: row.IntentID, Request: request}
			return nil
		}
		if !row.DispatchAllowed {
			return protocol.ErrPrecondition
		}
		if err := checkInterrupt(ctx, tx, owner); err != nil {
			return err
		}
		wire, err := proto.Marshal(request)
		if err != nil {
			return err
		}
		intentID := uuid.NewString()
		if err := q.InsertProtoIntent(ctx, sqlcdb.InsertProtoIntentParams{
			IntentID: intentID, ConversationID: conversation.ID, Generation: int32(owner.Generation),
			Kind: string(IntentTool), Request: wire,
		}); err != nil {
			return err
		}
		if err := q.LinkCodeModeToolIntent(ctx, sqlcdb.LinkCodeModeToolIntentParams{
			SessionID: session.ID, CellID: cellID, Seq: seq, IntentID: intentID,
		}); err != nil {
			return err
		}
		if err := s.recordEvidence(ctx, tx, conversation, session, intentID, IntentTool.progressKind(),
			eventpb.ExecutionProgress_PHASE_DISPATCH, request); err != nil {
			return err
		}
		prepared = CodeModeToolDispatch{IntentID: intentID, Request: request, Dispatch: true}
		return nil
	})
	if err != nil {
		return CodeModeToolDispatch{}, err
	}
	return prepared, nil
}

// CodeModeToolSettlement holds the tool intent's evidence and the answer
// sent to the worker. The two may differ, for example for image results.
type CodeModeToolSettlement struct {
	CellID   string
	Seq      int64
	IntentID string
	Evidence *intentrecord.ToolResult
	Reply    *codemodepb.CallResult
}

// FinishCodeModeToolCall settles a linked intent and closes the worker inbox
// entry in one transaction. A finished cell records the evidence without
// requiring a worker reply. A successor can settle a prior owner's intent
// after reconciling it; the prior owner cannot write after losing its lease.
func (s *Store) FinishCodeModeToolCall(ctx context.Context, owner Owner, settled CodeModeToolSettlement, maxResultBytes uint64) error {
	if settled.CellID == "" || settled.Seq <= 0 || settled.IntentID == "" || settled.Evidence.GetOutcome() == nil {
		return protocol.ErrInvalid
	}
	return s.transaction(ctx, "sampler.code_mode_finish_tool_call", func(ctx context.Context, tx *sql.Tx) error {
		conversation, err := lockOwnerHeader(ctx, tx, owner)
		if err != nil {
			return err
		}
		session, err := sessionForConversation(ctx, tx, conversation.ID)
		if err != nil {
			return err
		}
		q := sqlcdb.New(tx)
		call, err := q.LockCodeModeToolSettlement(ctx, sqlcdb.LockCodeModeToolSettlementParams{
			SessionID: session.ID, CellID: settled.CellID, Seq: settled.Seq, ConversationID: conversation.ID,
		})
		if errors.Is(err, sql.ErrNoRows) {
			return protocol.ErrMissing
		}
		if err != nil {
			return err
		}
		if call.LinkedIntentID != settled.IntentID || !call.ValidIntent {
			return protocol.ErrPrecondition
		}
		if call.PreviousEvidence != nil {
			var previous intentrecord.ToolResult
			if err := proto.Unmarshal(call.PreviousEvidence, &previous); err != nil {
				return fmt.Errorf("decode Code Mode tool evidence: %w", err)
			}
			if !proto.Equal(settled.Evidence, &previous) {
				return protocol.ErrPrecondition
			}
		}
		if call.Finished {
			// Close the unanswered inbox entry with a small marker the worker
			// will never read. Keep any reply committed before the cell ended.
			marker, err := proto.Marshal(&codemodepb.CallResult{
				Result: &codemodepb.CallResult_Committed{Committed: &codemodepb.Committed{}},
			})
			if err != nil {
				return err
			}
			if _, err := q.InsertCodeModeCallAnswer(ctx, sqlcdb.InsertCodeModeCallAnswerParams{
				SessionID: session.ID, CellID: settled.CellID, Seq: settled.Seq, ResultProto: marker,
			}); err != nil {
				return err
			}
		} else {
			switch settled.Reply.GetResult().(type) {
			case *codemodepb.CallResult_ToolResultJson, *codemodepb.CallResult_Error, *codemodepb.CallResult_OutcomeUnknown:
			default:
				return protocol.ErrInvalid
			}
			wire, err := codeModeAnswerWire(settled.CellID, settled.Seq, settled.Reply, maxResultBytes)
			if err != nil {
				return err
			}
			if err := putCodeModeCallAnswer(ctx, q, session.ID, settled.CellID, settled.Seq, settled.Reply, wire); err != nil {
				return err
			}
		}
		if call.PreviousEvidence != nil {
			return nil
		}
		if err := settleProtoIntent(ctx, tx, settled.IntentID, IntentTool, settled.Evidence); err != nil {
			return err
		}
		return s.recordEvidence(ctx, tx, conversation, session, settled.IntentID, IntentTool.progressKind(),
			eventpb.ExecutionProgress_PHASE_RESULT, settled.Evidence)
	})
}

// CommitCodeModeNotification queues the stored notify() text and acknowledges
// the worker in one owner-fenced transaction. Retrying the same event cannot
// enqueue it twice, including after a Session owner changes.
func (s *Store) CommitCodeModeNotification(ctx context.Context, owner Owner, cellID string, seq int64, maxResultBytes uint64) error {
	if cellID == "" || seq <= 0 || maxResultBytes == 0 {
		return protocol.ErrInvalid
	}
	started := time.Now()
	bytes := 0
	disposition := codemetrics.CallbackOK
	err := s.transaction(ctx, "sampler.code_mode_notify", func(ctx context.Context, tx *sql.Tx) error {
		conversation, err := lockOwnerHeader(ctx, tx, owner)
		if err != nil {
			return err
		}
		session, err := sessionForConversation(ctx, tx, conversation.ID)
		if err != nil {
			return err
		}
		q := sqlcdb.New(tx)
		call, err := q.LockCodeModeToolCall(ctx, session.ID, cellID, seq)
		if errors.Is(err, sql.ErrNoRows) {
			return protocol.ErrMissing
		}
		if err != nil {
			return err
		}
		var event codemodepb.CellEvent
		if err := proto.Unmarshal(call.EventProto, &event); err != nil {
			return fmt.Errorf("decode Code Mode notification: %w", err)
		}
		notify := event.GetCall().GetNotify()
		if notify == nil || call.IntentID != "" {
			return protocol.ErrPrecondition
		}
		if _, err := q.ReadCodeModeCallResult(ctx, session.ID, cellID, seq); !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		reply := &codemodepb.CallResult{Result: &codemodepb.CallResult_Committed{Committed: &codemodepb.Committed{}}}
		text := notify.GetText()
		switch {
		case !call.DispatchAllowed:
			disposition = codemetrics.CallbackNotLive
			reply.Result = &codemodepb.CallResult_Error{Error: "The Code Mode cell is no longer live."}
		case strings.TrimSpace(text) == "":
			// Empty notifications are acknowledged without adding context.
		case session.ActiveTurn == nil:
			disposition = codemetrics.CallbackNoTurn
			reply.Result = &codemodepb.CallResult_Error{Error: "Cannot notify without an active turn."}
		default:
			if err := checkInterrupt(ctx, tx, owner); err != nil {
				return err
			}
			origin, err := intentFor(ctx, tx, call.OriginIntentID)
			if err != nil {
				return err
			}
			if origin.ConversationID != conversation.ID || origin.Kind != IntentCell || origin.CallID == "" {
				return protocol.ErrPrecondition
			}
			if err := queueNotification(ctx, tx, conversation.ID, origin.CallID, cellID, text); err != nil {
				return err
			}
			bytes = len(text)
		}
		wire, err := codeModeAnswerWire(cellID, seq, reply, maxResultBytes)
		if err != nil {
			return err
		}
		return putCodeModeCallAnswer(ctx, q, session.ID, cellID, seq, reply, wire)
	})
	if errors.Is(err, errCodeModeCallResultLimit) {
		codemetrics.ObserveCallbackLimit(ctx, codemetrics.Notify, codemodepb.LimitReason_LIMIT_REASON_CALL_RESULT_BYTES, started)
		return err
	}
	if err != nil {
		disposition, bytes = codemetrics.CallbackFailed, 0
	}
	codemetrics.ObserveCallback(ctx, codemetrics.Notify, disposition, started, bytes)
	return err
}

// AnswerCodeModeCall replies to a call that has no dispatch intent. Linked
// tool calls must commit the reply together with their intent evidence.
func (s *Store) AnswerCodeModeCall(ctx context.Context, owner Owner, id string, seq int64, result *codemodepb.CallResult, maxResultBytes uint64) error {
	wire, err := codeModeAnswerWire(id, seq, result, maxResultBytes)
	if err != nil {
		return err
	}
	return s.withCodeModeSession(ctx, "sampler.code_mode_answer", owner, func(ctx context.Context, q *sqlcdb.Queries, session string) error {
		call, err := q.LockCodeModeToolCall(ctx, session, id, seq)
		if errors.Is(err, sql.ErrNoRows) {
			return errCodeModeAnswerConflict
		}
		if err != nil {
			return err
		}
		if call.IntentID != "" {
			return protocol.ErrPrecondition
		}
		return putCodeModeCallAnswer(ctx, q, session, id, seq, result, wire)
	})
}

var errCodeModeCallResultLimit = errors.New("Code Mode call result exceeds configured byte limit")

func codeModeAnswerWire(id string, seq int64, result *codemodepb.CallResult, maxResultBytes uint64) ([]byte, error) {
	if id == "" || seq <= 0 || result.GetResult() == nil || maxResultBytes == 0 {
		return nil, protocol.ErrInvalid
	}
	wire, err := proto.Marshal(result)
	if err != nil {
		return nil, err
	}
	if uint64(len(wire)) > maxResultBytes {
		return nil, errCodeModeCallResultLimit
	}
	return wire, nil
}

func putCodeModeCallAnswer(ctx context.Context, q *sqlcdb.Queries, session, id string, seq int64, result *codemodepb.CallResult, wire []byte) error {
	n, err := q.InsertCodeModeCallAnswer(ctx, sqlcdb.InsertCodeModeCallAnswerParams{
		SessionID: session, CellID: id, Seq: seq, ResultProto: wire,
	})
	if err != nil || n == 1 {
		return err
	}
	old, err := q.ReadCodeModeCallResult(ctx, session, id, seq)
	if errors.Is(err, sql.ErrNoRows) {
		return errCodeModeAnswerConflict
	}
	if err != nil {
		return err
	}
	var decoded codemodepb.CallResult
	if err := proto.Unmarshal(old, &decoded); err != nil {
		return err
	}
	if !proto.Equal(result, &decoded) {
		return errCodeModeAnswerConflict
	}
	return nil
}

// RecoverLostCodeModeCells marks expired claims interrupted. The row lock
// and final event prevent any later worker write or second execution. It also
// abandons up to limit unsettled tool calls in finished cells, once their
// dispatching owner is fenced. A call still running under this owner can
// record its real outcome after the cell ends.
func (s *Store) RecoverLostCodeModeCells(ctx context.Context, owner Owner, limit int32) (int, error) {
	if limit <= 0 {
		return 0, protocol.ErrInvalid
	}
	finished := &codemodepb.CellEvent{Payload: &codemodepb.CellEvent_Finished{Finished: &codemodepb.Finished{
		Status: codemodepb.Finished_STATUS_INTERRUPTED, InterruptionReason: codemodepb.Finished_INTERRUPTION_REASON_WORKER_LOST,
	}}}
	data, err := proto.Marshal(finished)
	if err != nil {
		return 0, err
	}
	var recovered, abandoned int
	err = s.transaction(ctx, "sampler.code_mode_recover", func(ctx context.Context, tx *sql.Tx) error {
		conversation, err := lockOwnerHeader(ctx, tx, owner)
		if err != nil {
			return err
		}
		session, err := sessionForConversation(ctx, tx, conversation.ID)
		if err != nil {
			return err
		}
		q := sqlcdb.New(tx)
		rows, err := q.LockLostCodeModeCells(ctx, session.ID, limit)
		if err != nil {
			return err
		}
		for _, cell := range rows {
			seq := cell.LastEventSeq + 1
			if err := q.AppendLostCodeModeCellEvent(ctx, sqlcdb.AppendLostCodeModeCellEventParams{
				SessionID: session.ID, CellID: cell.CellID, Seq: seq, EventProto: data,
			}); err != nil {
				return err
			}
			if err := q.FinishLostCodeModeCell(ctx, session.ID, cell.CellID, seq); err != nil {
				return err
			}
		}
		recovered = len(rows)
		abandoned, err = s.abandonFinishedCodeModeCalls(ctx, tx, conversation, session, owner.Generation, limit)
		return err
	})
	if err != nil {
		return 0, err
	}
	codemetrics.Recovered(ctx, recovered, abandoned)
	return recovered, nil
}

// The owner lock serializes this with normal settlement. Only a prior owner's
// call in a finished cell qualifies for abandonment.
func (s *Store) abandonFinishedCodeModeCalls(ctx context.Context, tx *sql.Tx, conversation *Conversation, session *Session, ownerGeneration int, limit int32) (int, error) {
	q := sqlcdb.New(tx)
	rows, err := q.ListFencedCodeModeCallsInFinishedCells(ctx, sqlcdb.ListFencedCodeModeCallsInFinishedCellsParams{
		SessionID: session.ID, ConversationID: conversation.ID, OwnerGeneration: int32(ownerGeneration), BatchLimit: limit,
	})
	if err != nil || len(rows) == 0 {
		return 0, err
	}
	// This fixed marker closes the durable inbox entry. A finished worker will
	// not read it, so its reply quota does not prevent this cleanup.
	reply, err := proto.Marshal(&codemodepb.CallResult{Result: &codemodepb.CallResult_OutcomeUnknown{
		OutcomeUnknown: "The cell stopped before its tool outcome was confirmed. The call was not replayed.",
	}})
	if err != nil {
		return 0, err
	}
	for _, row := range rows {
		if _, err := q.InsertCodeModeCallAnswer(ctx, sqlcdb.InsertCodeModeCallAnswerParams{
			SessionID: session.ID, CellID: row.CellID, Seq: row.Seq, ResultProto: reply,
		}); err != nil {
			return 0, err
		}
		if err := s.abandonIntent(ctx, tx, conversation, session, row.IntentID, IntentTool, nil, ""); err != nil {
			return 0, err
		}
	}
	return len(rows), nil
}

// HasCodeModeWork reports whether the Session owner can still settle pool work.
func (s *Store) HasCodeModeWork(ctx context.Context, owner Owner) (bool, error) {
	var has bool
	err := s.withCodeModeSession(ctx, "sampler.code_mode_has_work", owner, func(ctx context.Context, q *sqlcdb.Queries, session string) error {
		var err error
		has, err = q.HasCodeModeWork(ctx, session)
		return err
	})
	return has, err
}

// PendingPoolObservation is the original model call and observation arguments
// for an interrupted exec or wait on a durable cell.
type PendingPoolObservation struct {
	IntentID  string
	CallID    string
	Arguments toolcontract.WaitArguments
}

func (s *Store) PendingPoolObservation(ctx context.Context, owner Owner) (*PendingPoolObservation, error) {
	var pending *PendingPoolObservation
	err := s.transaction(ctx, "sampler.code_mode_pending_exec", func(ctx context.Context, tx *sql.Tx) error {
		header, err := lockOwnerHeader(ctx, tx, owner)
		if err != nil {
			return err
		}
		pending, err = pendingPoolObservation(ctx, tx, header)
		return err
	})
	return pending, err
}

func pendingPoolObservation(ctx context.Context, tx *sql.Tx, header *Conversation) (*PendingPoolObservation, error) {
	if header.Pending == nil || header.Pending.Kind != PendingIntentCell {
		return nil, nil
	}
	intent, err := intentFor(ctx, tx, header.Pending.ID)
	if err != nil {
		return nil, err
	}
	if intent.Kind != IntentCell || intent.ConversationID != header.ID {
		return nil, protocol.ErrPrecondition
	}
	args, err := poolObservationForIntent(ctx, tx, intent)
	if err != nil || args == nil {
		return nil, err
	}
	return &PendingPoolObservation{IntentID: intent.ID, CallID: intent.CallID, Arguments: *args}, nil
}

// poolObservationForIntent resolves only a cell whose pool origin is already
// committed, or a wait whose stored handle belongs to the same Session.
func poolObservationForIntent(ctx context.Context, tx *sql.Tx, intent *Intent) (*toolcontract.WaitArguments, error) {
	if intent.cellCall == nil {
		return nil, nil
	}
	parsed, err := toolcontract.ParseModelCodeModeCall(*intent.cellCall)
	if err != nil {
		slog.WarnContext(ctx, "cannot recover malformed Code Mode observation", "intent_id", intent.ID, "error", err)
		return nil, nil // No valid pool operation was dispatched.
	}
	q := sqlcdb.New(tx)
	if parsed.Wait != nil {
		session, err := sessionForConversation(ctx, tx, intent.ConversationID)
		if err != nil {
			return nil, err
		}
		exists, err := q.CodeModeCellExists(ctx, session.ID, parsed.Wait.CellID)
		if err != nil || !exists {
			return nil, err
		}
		return parsed.Wait, nil
	}
	cell, err := q.PendingCodeModeCell(ctx, intent.ConversationID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &toolcontract.WaitArguments{
		CellID: cell, YieldTimeMS: parsed.Source.YieldTimeMS, MaxTokens: parsed.Source.MaxOutputTokens,
	}, nil
}

// CancelSessionCodeModeCells requests cancellation of the Session's pool cells.
func (s *Store) CancelSessionCodeModeCells(ctx context.Context, owner Owner) error {
	return s.withCodeModeSession(ctx, "sampler.code_mode_cancel_session", owner, func(ctx context.Context, q *sqlcdb.Queries, session string) error {
		return q.RequestSessionCodeModeCancellation(ctx, session)
	})
}
