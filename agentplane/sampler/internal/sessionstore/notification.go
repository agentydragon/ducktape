package sessionstore

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"slices"

	eventpb "github.com/agentydragon/ducktape/agentplane/proto/event"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/tooloutput"
	"github.com/agentydragon/ducktape/agentplane/sampler/protocol"
)

// Codex rust-v0.162.1 core/src/tools/code_mode/delegate.rs (CoreTurnHost::notify) injects a
// notify() call as pending input on the active turn: a custom_tool_call_output for the exec call.
// core/src/session/turn.rs drains pending input before each sampling step, after the previous
// step's tool outputs; core/src/tasks/mod.rs records what remains when the turn finishes and
// clears it when the turn aborts. The tables below follow those points.

// notificationTokenLimit is the history budget upstream attaches to a notify() output: the model's
// truncation policy (Tokens(10000) for every model in models-manager/models.json) with
// utils/output-truncation's 20% serialization allowance.
const notificationTokenLimit = 12000

// QueueNotification durably queues a non-empty notify() text for the active turn. It returns
// protocol.ErrPrecondition when no turn is active; upstream then reports "no active turn" to the host.
func (s *Store) QueueNotification(ctx context.Context, owner Owner, callID, cellID, text string) error {
	if callID == "" {
		return protocol.ErrInvalid
	}
	return s.transaction(ctx, "sampler.queue_notification", func(ctx context.Context, tx *sql.Tx) error {
		conversation, err := lockOwnerHeader(ctx, tx, owner)
		if err != nil {
			return err
		}
		session, err := sessionForConversation(ctx, tx, conversation.ID)
		if err != nil {
			return err
		}
		if session.ActiveTurn == nil {
			return protocol.ErrPrecondition
		}
		return queueNotification(ctx, tx, conversation.ID, callID, cellID, text)
	})
}

func queueNotification(ctx context.Context, tx *sql.Tx, conversationID, callID, cellID, text string) error {
	_, err := tx.ExecContext(ctx, `INSERT INTO sampler_notification(conversation_id,call_id,cell_id,text) VALUES($1,$2,$3,$4)`,
		conversationID, callID, cellID, text)
	return err
}

// DrainNotifications appends queued notify() outputs to the transcript. The caller must have
// recorded every output of the current step first.
func (s *Store) DrainNotifications(ctx context.Context, owner Owner) (bool, error) {
	ctx, cancel := context.WithTimeout(ctx, s.operationTimeout)
	defer cancel()
	// Skip decoding the transcript on the common path; a later insert waits for the next drain point.
	var queued bool
	if err := s.db.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM sampler_notification WHERE conversation_id=$1)`,
		owner.ConversationID).Scan(&queued); err != nil || !queued {
		return false, err
	}
	var updated *Conversation
	err := s.transaction(ctx, "sampler.drain_notifications", func(ctx context.Context, tx *sql.Tx) error {
		conversation, err := lockOwnerWithContextRefs(ctx, tx, owner)
		if err != nil {
			return err
		}
		if conversation.Pending != nil {
			return protocol.ErrPrecondition
		}
		session, err := sessionForConversation(ctx, tx, conversation.ID)
		if err != nil {
			return err
		}
		drained, err := s.settleNotifications(ctx, tx, conversation, session, true)
		if err != nil || !drained {
			return err
		}
		updated = conversation
		return s.updateConversation(ctx, tx, conversation)
	})
	if err == nil && updated != nil {
		s.publishTurnCheckpoint(ctx, updated, "notification")
	}
	return updated != nil, err
}

// settleNotifications appends queued outputs to conversation (record) or discards them. Either way
// it leaves evidence per notification; the caller persists conversation.
func (s *Store) settleNotifications(ctx context.Context, tx *sql.Tx, conversation *Conversation, session *Session, record bool) (bool, error) {
	rows, err := tx.QueryContext(ctx, `WITH drained AS (DELETE FROM sampler_notification WHERE conversation_id=$1
		RETURNING sequence,call_id,cell_id,text) SELECT sequence,call_id,cell_id,text FROM drained ORDER BY sequence`, conversation.ID)
	if err != nil {
		return false, err
	}
	type queued struct {
		sequence             int64
		callID, cellID, text string
	}
	var notifications []queued
	for rows.Next() {
		var notification queued
		if err := rows.Scan(&notification.sequence, &notification.callID, &notification.cellID, &notification.text); err != nil {
			rows.Close()
			return false, err
		}
		notifications = append(notifications, notification)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return false, err
	}
	if err := rows.Close(); err != nil {
		return false, err
	}
	var archived map[string]protocol.ToolInvocation
	if record && len(notifications) > 0 {
		// FinishCommand holds the context references. Other callers may already
		// have uncommitted changes in the loaded transcript.
		if conversation.Transcript == nil {
			if err := loadConversationItems(ctx, tx, conversation); err != nil {
				return false, err
			}
		}
		if err := conversation.Transcript.CheckSettled(); err != nil {
			return false, err
		}
		if conversation.ActiveContext != nil {
			if err := conversation.ActiveContext.CheckSettled(); err != nil {
				return false, err
			}
		}
		if conversation.boundary.Head != "" {
			var ids []string
			for _, n := range notifications {
				if n.callID != "" {
					if _, err := conversation.Transcript.FindCall(n.callID); errors.Is(err, protocol.ErrMissing) {
						ids = append(ids, n.callID)
					}
				}
			}
			archived, err = archivedCalls(ctx, tx, conversation.ID, ids)
			if err != nil {
				return false, err
			}
		}
	}
	for _, notification := range notifications {
		operationID := fmt.Sprintf("%s:notification:%d", conversation.ID, notification.sequence)
		if !record {
			if err := s.recordEvidence(ctx, tx, conversation, session, operationID, eventpb.ExecutionProgress_KIND_NOTIFICATION, eventpb.ExecutionProgress_PHASE_DISCARDED,
				map[string]any{"call_id": notification.callID, "cell_id": notification.cellID}); err != nil {
				return false, err
			}
			continue
		}
		text := tooloutput.TruncateTextWithTokenBudget(notification.text, notificationTokenLimit)
		output := []protocol.ContentPart{{Type: "input_text", Text: text}}
		if err := s.recordEvidence(ctx, tx, conversation, session, operationID, eventpb.ExecutionProgress_KIND_NOTIFICATION, eventpb.ExecutionProgress_PHASE_RECORDED,
			map[string]any{"cell_id": notification.cellID, "call_id": notification.callID, "output": output}); err != nil {
			return false, err
		}
		if err := appendNotification(conversation, archived, notification.callID, notification.cellID, text); err != nil {
			return false, err
		}
	}
	return record && len(notifications) > 0, nil
}

// appendNotification handles asynchronous output after all model calls are settled.
func appendNotification(conversation *Conversation, archived map[string]protocol.ToolInvocation, callID, cellID, text string) error {
	output := []protocol.ContentPart{{Type: "input_text", Text: text}}
	if callID == "" {
		// A sampler-generated executor notice can arrive while a provider request owns
		// the context. It shares the durable queue but has no originating model call.
		return conversation.apply(func(state protocol.Context) error { return state.AppendNotice(output, protocol.RecordOrigin{}) })
	}
	call, err := conversation.Transcript.FindCall(callID)
	if errors.Is(err, protocol.ErrMissing) && conversation.boundary.Head != "" {
		// The model call yielded before compaction. It is already answered.
		// A late notification cannot resurrect it as a pending tool call.
		var ok bool
		call, ok = archived[callID]
		if !ok {
			return protocol.ErrMissing
		}
		if call.SourceRecord > conversation.boundary.Count || conversation.ActiveContext == nil {
			return protocol.ErrInvalid
		}
		if err := conversation.Transcript.AppendArchivedOutput(call, output); err != nil {
			return err
		}
		if conversation.API == protocol.APIStyleResponses && !slices.Contains(conversation.boundary.LateCalls, callID) {
			conversation.boundary.LateCalls = append(slices.Clip(conversation.boundary.LateCalls), callID)
		}
		local, err := conversation.ActiveContext.FindCall(callID)
		if errors.Is(err, protocol.ErrMissing) {
			return appendCompactedNotice(conversation.ActiveContext, callID, cellID, text)
		}
		if err != nil {
			return err
		}
		if local.Encoding != call.Encoding {
			return protocol.ErrInvalid
		}
		return conversation.ActiveContext.AppendToolResult(local, output, protocol.RecordOrigin{})
	}
	if err != nil {
		return err
	}
	if active := conversation.ActiveContext; active != nil {
		if _, err := active.FindCall(callID); errors.Is(err, protocol.ErrMissing) {
			// The transcript still has the answered origin. The replacement has no
			// call to pair with, so give it the output as ordinary context.
			if err := conversation.Transcript.AppendToolResult(call, output, protocol.RecordOrigin{}); err != nil {
				return err
			}
			return appendCompactedNotice(active, callID, cellID, text)
		} else if err != nil {
			return err
		}
	}
	return conversation.appendToolResult(call, output, protocol.RecordOrigin{})
}

func appendCompactedNotice(active protocol.Context, callID, cellID, text string) error {
	return active.AppendNotice([]protocol.ContentPart{{Type: "input_text", Text: fmt.Sprintf(
		"Asynchronous output from exec call %s (cell %s):\n%s", callID, cellID, text,
	)}}, protocol.RecordOrigin{})
}
