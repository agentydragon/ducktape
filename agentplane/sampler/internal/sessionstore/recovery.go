package sessionstore

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"strings"

	eventpb "github.com/agentydragon/ducktape/agentplane/proto/event"
	sessionpb "github.com/agentydragon/ducktape/agentplane/proto/session"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/executionstate"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/samplermetrics"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/sessionconfig"
	"github.com/agentydragon/ducktape/agentplane/sampler/protocol"
	"github.com/google/uuid"
	"google.golang.org/protobuf/proto"
)

func (s *Store) RecoveryStats(ctx context.Context) (samplermetrics.RecoveryStats, error) {
	ctx, cancel := context.WithTimeout(ctx, s.operationTimeout)
	defer cancel()
	var stats samplermetrics.RecoveryStats
	var oldestAge sql.NullFloat64
	err := s.db.QueryRowContext(ctx, `SELECT recoveries, abandoned_intents, abandoned_cells, abandoned_processes,
		successful_turns, repeated_recoveries, (SELECT count(*) FROM sampler_session WHERE blocked),
		waiting.sessions, waiting.unknown_age, waiting.oldest_age
		FROM sampler_native_recovery_totals
		CROSS JOIN (
			SELECT count(*) AS sessions, count(*) FILTER (WHERE native_recovery_waiting_since IS NULL) AS unknown_age,
				EXTRACT(EPOCH FROM statement_timestamp() - min(native_recovery_waiting_since))::double precision AS oldest_age
			FROM sampler_session WHERE awaiting_native_recovery_turn
		) waiting`).Scan(&stats.Recoveries, &stats.AbandonedIntents, &stats.AbandonedCells,
		&stats.AbandonedProcesses, &stats.SuccessfulTurns, &stats.RepeatedRecoveries, &stats.BlockedSessions,
		&stats.WaitingSessions, &stats.WaitingUnknownAgeSessions, &oldestAge)
	if oldestAge.Valid {
		age := max(oldestAge.Float64, 0)
		stats.OldestWaitingAgeSeconds = &age
	}
	return stats, err
}

func recordRecoveryOperationFailure(ctx context.Context, operation samplermetrics.RecoveryOperation, err error) {
	var reason samplermetrics.RecoveryFailureReason
	switch {
	case err == nil:
		return
	case errors.Is(err, context.DeadlineExceeded):
		reason = samplermetrics.RecoveryDeadlineExceeded
	case errors.Is(err, context.Canceled):
		reason = samplermetrics.RecoveryCanceled
	case errors.As(err, new(*LostOwnershipError)):
		reason = samplermetrics.RecoveryLostOwnership
	default:
		reason = samplermetrics.RecoveryOtherFailure
	}
	samplermetrics.RecordRecoveryOperationFailure(ctx, operation, reason)
}

const (
	codeHostLossNotice       = "The JavaScript host that held this Session's store()/load() values has been lost. Prior values and live-cell handles are unavailable. No missing operation was replayed. Check files and external jobs before repeating work. Rebuild JavaScript state in a new exec cell."
	codeHostUndispatchedCall = "The JavaScript host was lost before this call was dispatched. No JavaScript cell or executor operation was started for this call. Prior store()/load() values are unavailable; recreate required state in a new exec cell."
)

// lostIntent is an unresolved intent that no owner can finish any more.
type lostIntent struct {
	ID         string
	Generation int
	Kind       IntentKind
	// Operation names what was dispatched: the nested tool name, the executor method, or the
	// model call ID of a cell.
	Operation string
}

func (intent lostIntent) describe() string {
	if intent.Operation == "" {
		return fmt.Sprintf("%s intent %s", intent.Kind, intent.ID)
	}
	return fmt.Sprintf("%s %s (intent %s)", intent.Kind, intent.Operation, intent.ID)
}

// lostIntents lists the unresolved intents, oldest first, with what each dispatched.
func lostIntents(ctx context.Context, tx *sql.Tx, conversationID string) ([]lostIntent, error) {
	rows, err := tx.QueryContext(ctx, `SELECT i.id::text,i.generation,`+intentInput+` FROM `+intentInputRows+`
		WHERE i.conversation_id=$1 AND i.result_json IS NULL ORDER BY i.id FOR UPDATE OF i`, conversationID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var intents []lostIntent
	for rows.Next() {
		var intent lostIntent
		var requestWire []byte
		if err := rows.Scan(&intent.ID, &intent.Generation, &requestWire); err != nil {
			return nil, err
		}
		request, err := decodeIntentPayload(requestWire)
		if err != nil {
			return nil, err
		}
		intent.Kind, intent.Operation = request.Kind, request.operation()
		intents = append(intents, intent)
	}
	return intents, rows.Err()
}

func lostCellCallMessage(nested []lostIntent) string {
	message := "The JavaScript host was lost while this cell was running. The cell did not finish and its handle is gone."
	if len(nested) > 0 {
		names := make([]string, 0, len(nested))
		for _, intent := range nested {
			names = append(names, intent.describe())
		}
		message += " Calls it dispatched whose outcome is unknown: " + strings.Join(names, ", ") + "."
	}
	return message + " Nothing was replayed; remote effects may have occurred. Prior store()/load() values and live-cell handles are unavailable; check effects before retrying and rebuild JavaScript state in a new exec cell."
}

// Recovery has no completed cell boundary to cite. Pair the same failure with
// the call in model context and in the Session journal, in the recovery transaction.
func (s *Store) failRecoveredCall(ctx context.Context, tx *sql.Tx, conversation *Conversation, session *Session, call protocol.ToolInvocation, message string) error {
	output := []protocol.ContentPart{{Type: "input_text", Text: message}}
	if err := conversation.appendToolResult(call, output, protocol.RecordOrigin{}); err != nil {
		return err
	}
	return s.appendToolCompletion(ctx, tx, session, call.CallID, output, false, nil)
}

func recoveryPendingCalls(ctx context.Context, tx *sql.Tx, conversation *Conversation) ([]protocol.ToolInvocation, error) {
	if conversation.Transcript == nil && conversation.recoveryContextsSettled() {
		return nil, nil
	}
	if err := loadConversationContexts(ctx, tx, conversation, false); err != nil {
		return nil, err
	}
	return conversation.Transcript.PendingCalls()
}

func appendRecoveryNotice(ctx context.Context, tx *sql.Tx, conversation *Conversation, text string) error {
	parts := []protocol.ContentPart{{Type: "input_text", Text: text}}
	if conversation.Transcript == nil && conversation.recoveryContextsSettled() {
		return conversation.appendSettledRecoveryNotice(newContentDB(ctx, tx), parts)
	}
	if err := loadConversationItems(ctx, tx, conversation); err != nil {
		return err
	}
	return conversation.apply(func(state protocol.Context) error {
		return state.AppendNotice(parts, protocol.RecordOrigin{})
	})
}

// persistRecoveryConversation commits a notice appended directly to the stored
// heads, or the complete native contexts loaded for tool settlement or a notice.
func (s *Store) persistRecoveryConversation(ctx context.Context, tx *sql.Tx, conversation *Conversation) error {
	if conversation.Transcript == nil {
		return persistConversationWithContextRefs(ctx, tx, conversation)
	}
	return s.updateConversation(ctx, tx, conversation)
}

// codeHostState holds recovery prerequisites read with the conversation locked.
type codeHostState struct {
	previous  sql.NullString
	staleWork bool
	// settleableBlock reports a block that no outside effect keeps; see settleableBlock.
	settleableBlock bool
}

func readCodeHostState(ctx context.Context, tx *sql.Tx, owner Owner) (codeHostState, error) {
	// An older generation is fenced out, so its unresolved intents and live cells can never
	// settle on their own; a same-generation host failure likewise orphans them. A provider
	// attempt an older generation abandoned at its drain deadline waits for this takeover.
	var state codeHostState
	err := tx.QueryRowContext(ctx, `SELECT c.code_host_instance::text,
			EXISTS(SELECT 1 FROM sampler_intent WHERE conversation_id=$1 AND result_json IS NULL AND generation<$2)
			OR EXISTS(SELECT 1 FROM sampler_cell WHERE conversation_id=$1 AND status='live' AND generation<$2)
			OR EXISTS(SELECT 1 FROM sampler_session s
				JOIN sampler_model_step step ON step.conversation_id=s.conversation_id AND step.command_id=s.active_command
				JOIN sampler_provider_attempt a ON a.step_id=step.step_id
				JOIN sampler_intent i ON i.id=a.intent_id
				WHERE s.conversation_id=$1 AND i.generation<$2
					AND a.failure_class='draining' AND NOT a.has_retry_suppression),
			`+settleableBlock+`
			FROM sampler_conversation c JOIN sampler_session ss ON ss.conversation_id=c.id WHERE c.id=$1`, owner.ConversationID, owner.Generation).
		Scan(&state.previous, &state.staleWork, &state.settleableBlock)
	return state, err
}

// ReconcileCodeHostLoss runs before any next model step. When the recorded JavaScript host is
// not this runtime's, or an older owner generation left an intent or cell unresolved, it settles
// that work under the current owner fence instead of blocking: every unresolved intent is
// abandoned as an unknown remote outcome, live cells and process handles are abandoned with their
// retained cursor and output, pending model tool calls get truthful outputs paired to their exact
// call IDs, the JavaScript epoch advances and a model-visible notice is appended. Nothing is
// replayed; the turn then continues so the model decides. A Session blocked on this state is
// unblocked in the same transaction, as is one on the current host whose block only a provider
// sampling request keeps (settleableBlock); one with nothing left unresolved is just unblocked.
// With nothing lost, the stale host marker is cleared with the notice as before; unrelated
// (non-model) tool calls stay with their ordinary dispatcher and the notice follows once they settle.
func (s *Store) ReconcileCodeHostLoss(ctx context.Context, owner Owner, instanceID string, encoding protocol.ExecEncoding) (bool, error) {
	if _, err := uuid.Parse(instanceID); err != nil {
		recordRecoveryOperationFailure(ctx, samplermetrics.ReconcileCodeHostLoss, protocol.ErrInvalid)
		return false, protocol.ErrInvalid
	}
	changed := false
	err := s.transaction(ctx, "sampler.reconcile_code_host_loss", func(ctx context.Context, tx *sql.Tx) error {
		conversation, err := lockOwnerWithContextRefs(ctx, tx, owner)
		if err != nil {
			return err
		}
		state, err := readCodeHostState(ctx, tx, owner)
		if err != nil {
			return err
		}
		previous, staleWork := state.previous, state.staleWork
		hostLost := previous.Valid && previous.String != instanceID
		if !hostLost && !staleWork && !state.settleableBlock {
			return nil
		}
		session, err := sessionForConversation(ctx, tx, conversation.ID)
		if err != nil {
			return err
		}
		// Provider failures recover through their durable attempts. If unconfirmed executor
		// cleanup blocked this Session while its original host is still alive, wait for
		// host replacement or explicit operator recovery.
		if !hostLost && session.Blocked && !state.settleableBlock {
			return nil
		}
		if !hostLost && !staleWork {
			// A claim fences every earlier intent into an older generation, so a settleable block
			// without stale work has none left: an earlier release blocked the Session without a
			// remaining cause. Undispatched calls stay with their ordinary dispatcher.
			if unresolved, err := hasUnresolvedIntent(ctx, tx, conversation.ID, ""); err != nil || unresolved {
				return err
			}
			if err := s.recordEvidence(ctx, tx, conversation, session, uuid.NewString(), eventpb.ExecutionProgress_KIND_RECOVERY, eventpb.ExecutionProgress_PHASE_COMMITTED, map[string]any{
				"status": "block_without_unresolved_work_cleared", "automatic_replay": false,
			}); err != nil {
				return err
			}
			session.Blocked, session.BlockedReason = false, nil
			if err := persistSession(ctx, tx, session); err != nil {
				return err
			}
			changed = true
			slog.Info("central sampler cleared a block without unresolved work", "session_id", session.ID,
				"conversation_id", conversation.ID, "generation", owner.Generation)
			return nil
		}
		// A real host reset changes the model-visible execution context. Preserve attempt
		// ancestry and failure evidence, but suppress a retry of its frozen request.
		if (hostLost || staleWork) && session.ActiveCommand != nil {
			if _, err := tx.ExecContext(ctx, `UPDATE sampler_provider_attempt a
				SET retry_not_before=NULL,retry_suppression='host_loss',has_retry_suppression=TRUE
				FROM sampler_model_step s WHERE a.step_id=s.step_id
					AND s.conversation_id=$1 AND s.command_id=$2
					AND (a.retry_not_before IS NOT NULL OR a.failure_class='draining')`, conversation.ID, *session.ActiveCommand); err != nil {
				return err
			}
		}
		intents, err := lostIntents(ctx, tx, conversation.ID)
		if err != nil {
			return err
		}
		var reconciliation *eventpb.Event
		if conversation.Pending != nil && conversation.Pending.Kind == PendingIntentSampling {
			reconciliation, err = samplingReconciliation(ctx, tx, session, conversation.Pending.ID)
			if err != nil {
				return err
			}
		}
		abandonedIntents := make([]map[string]any, 0, len(intents))
		var nested []lostIntent
		lostCellCalls := map[string]bool{}
		for _, intent := range intents {
			var linked *eventpb.Event
			if intent.Kind == IntentSampling && conversation.Pending != nil && intent.ID == conversation.Pending.ID {
				linked = reconciliation
			}
			if err := s.abandonIntent(ctx, tx, conversation, session, intent.ID, intent.Kind, linked, ProviderRetrySuppressionHostLoss); err != nil {
				return err
			}
			switch intent.Kind {
			case IntentTool, IntentExecutor:
				nested = append(nested, intent)
			case IntentCell:
				lostCellCalls[intent.Operation] = true
			}
			abandonedIntents = append(abandonedIntents, map[string]any{"id": intent.ID, "kind": intent.Kind, "operation": intent.Operation, "generation": intent.Generation})
		}
		abandonedCells, abandonedProcesses, err := s.abandonHandles(ctx, tx, conversation, session)
		if err != nil {
			return err
		}
		settled := len(intents) > 0 || len(abandonedCells) > 0 || len(abandonedProcesses) > 0
		conversation.Pending = nil

		calls, err := recoveryPendingCalls(ctx, tx, conversation)
		if err != nil {
			return err
		}
		if len(calls) > 0 && calls[0].IsModelTool(encoding) {
			if err := loadConversationItems(ctx, tx, conversation); err != nil {
				return err
			}
		}
		// Leave unrelated tool calls to their normal dispatcher. Failed volatile calls already
		// carry the loss message in their exact paired output.
		contextChanged := false
		for _, call := range calls {
			if !call.IsModelTool(encoding) {
				break
			}
			text := codeHostUndispatchedCall
			if lostCellCalls[call.CallID] {
				text = lostCellCallMessage(nested)
			}
			if err := s.failRecoveredCall(ctx, tx, conversation, session, call, text); err != nil {
				return err
			}
			changed, contextChanged = true, true
		}
		remaining := calls
		if changed {
			remaining, err = conversation.Transcript.PendingCalls()
			if err != nil {
				return err
			}
		}
		// With nothing settled, the notice waits for unrelated calls so it precedes the next
		// sample; settled work resets the JavaScript session now, so its notice cannot wait.
		if len(remaining) == 0 || settled {
			notice := codeHostLossNotice
			if len(nested) > 0 {
				names := make([]string, 0, len(nested))
				for _, intent := range nested {
					names = append(names, intent.describe())
				}
				notice += " Calls abandoned with unknown outcome: " + strings.Join(names, ", ") + "."
			}
			if err := appendRecoveryNotice(ctx, tx, conversation, notice); err != nil {
				return err
			}
			if _, err := tx.ExecContext(ctx, `UPDATE sampler_conversation SET code_session_epoch=code_session_epoch+1,code_host_instance=NULL WHERE id=$1`, conversation.ID); err != nil {
				return err
			}
			if err := s.recordEvidence(ctx, tx, conversation, session, uuid.NewString(), eventpb.ExecutionProgress_KIND_CODE_HOST_LOSS, eventpb.ExecutionProgress_PHASE_COMMITTED, map[string]any{
				"previous_instance": previous.String, "next_instance": instanceID, "host_lost": hostLost, "stale_generation_work": staleWork,
				"javascript_state_reset": true, "automatic_replay": false, "remote_outcome": NestedUnknown,
				"abandoned_intents": abandonedIntents, "abandoned_cells": abandonedCells, "abandoned_processes": abandonedProcesses,
				"unblocked": session.Blocked,
			}); err != nil {
				return err
			}
			changed, contextChanged = true, true
		}
		if session.Blocked {
			session.Blocked, session.BlockedReason = false, nil
			if err := persistSession(ctx, tx, session); err != nil {
				return err
			}
			changed = true
		}
		if settled {
			slog.Info("central sampler settled lost JavaScript host work", "session_id", session.ID, "conversation_id", conversation.ID,
				"generation", owner.Generation, "host_lost", hostLost, "stale_generation_work", staleWork, "abandoned_intents", len(intents),
				"abandoned_cells", len(abandonedCells), "abandoned_processes", len(abandonedProcesses), "previous_instance", previous.String, "instance", instanceID)
		}
		if contextChanged {
			return s.persistRecoveryConversation(ctx, tx, conversation)
		}
		if changed {
			return persistConversationStatus(ctx, tx, conversation)
		}
		return nil
	})
	recordRecoveryOperationFailure(ctx, samplermetrics.ReconcileCodeHostLoss, err)
	return changed, err
}

// abandonHandles retires local handles without claiming the underlying processes exited.
func (s *Store) abandonHandles(ctx context.Context, tx *sql.Tx, conversation *Conversation, session *Session) ([]string, []map[string]any, error) {
	cellRows, err := tx.QueryContext(ctx, `UPDATE sampler_cell SET status='abandoned' WHERE conversation_id=$1 AND status='live' RETURNING id`, conversation.ID)
	if err != nil {
		return nil, nil, err
	}
	var abandonedCells []string
	for cellRows.Next() {
		var id string
		if err := cellRows.Scan(&id); err != nil {
			cellRows.Close()
			return nil, nil, err
		}
		abandonedCells = append(abandonedCells, id)
	}
	if err := cellRows.Err(); err != nil {
		cellRows.Close()
		return nil, nil, err
	}
	cellRows.Close()
	for _, id := range abandonedCells {
		if err := s.recordEvidence(ctx, tx, conversation, session, id, eventpb.ExecutionProgress_KIND_CELL, eventpb.ExecutionProgress_PHASE_ABANDONED, map[string]any{}); err != nil {
			return nil, nil, err
		}
	}
	processRows, err := tx.QueryContext(ctx, `UPDATE sampler_process SET status='abandoned'
			WHERE conversation_id=$1 AND status NOT IN ('exited','exited_unread','abandoned') RETURNING `+processColumns, conversation.ID)
	if err != nil {
		return nil, nil, err
	}
	var abandonedProcesses []map[string]any
	for processRows.Next() {
		process, err := scanProcess(processRows)
		if err != nil {
			processRows.Close()
			return nil, nil, err
		}
		abandonedProcesses = append(abandonedProcesses, map[string]any{
			"process_id": process.ID, "after_seq": process.AfterSequence, "exit_code": process.ExitCode, "remote_outcome": NestedUnknown,
			"automatic_replay": false, "buffered_bytes": len(process.BufferedOutput), "omitted_bytes": process.OmittedBytes,
		})
	}
	if err := processRows.Err(); err != nil {
		processRows.Close()
		return nil, nil, err
	}
	processRows.Close()
	for _, evidence := range abandonedProcesses {
		if err := s.recordEvidence(ctx, tx, conversation, session, evidence["process_id"].(string), eventpb.ExecutionProgress_KIND_PROCESS, eventpb.ExecutionProgress_PHASE_ABANDONED, evidence); err != nil {
			return nil, nil, err
		}
	}
	return abandonedCells, abandonedProcesses, nil
}

// hostLossProviderFailureReason explains an attempt that ended with its sampler host rather than
// with a provider answer; a budget-exhaustion failure reports it as the last attempt's cause.
const hostLossProviderFailureReason = "the sampler host running this provider attempt was lost; the provider's completion is unknown"

// abandonIntent settles one unresolved intent as an unknown remote outcome that is never replayed
// and records the abandonment; a sampling reconciliation, when given, is appended linked to it.
func (s *Store) abandonIntent(ctx context.Context, tx *sql.Tx, conversation *Conversation, session *Session,
	intentID string, kind IntentKind, reconciliation *eventpb.Event, suppression ProviderRetrySuppression,
) error {
	abandoned := map[string]any{"status": IntentResultAbandoned, "remote_outcome": NestedUnknown, "automatic_replay": false}
	if kind == IntentSampling || kind == IntentCompaction {
		abandoned["provider_completion_unknown"] = true
		abandoned["output_committed"] = false
		if suppression != "" {
			abandoned["provider_retry_suppressed"] = string(suppression)
		}
		if suppression == ProviderRetrySuppressionHostLoss {
			abandoned["failure_reason"] = hostLossProviderFailureReason
		}
	}
	wire, err := marshal(abandoned)
	if err != nil {
		return err
	}
	if err := settleEffectResult(ctx, tx, intentID, kind, wire); err != nil {
		return err
	}
	sources, err := s.recordEvidenceWithSources(ctx, tx, conversation, session, intentID, kind.progressKind(), eventpb.ExecutionProgress_PHASE_ABANDONED, abandoned)
	if err != nil {
		return err
	}
	if reconciliation != nil {
		reconciliation.SourceSequences = append(reconciliation.SourceSequences, sources...)
		if _, err := s.appendEvent(ctx, tx, session, reconciliation); err != nil {
			return err
		}
	}
	if kind == IntentSampling {
		return deleteSamplingRecoveryProjection(ctx, tx, intentID)
	}
	return nil
}

// RecoverSession abandons one blocked runtime or sampling boundary after an operator has inspected
// the recorded evidence. It never retries the provider request or any executor operation.
func (s *Store) RecoverSession(ctx context.Context, id, ownerKey string, expectedCursor uint64, operatorNote, replacementIncarnationUID string) (*Session, error) {
	note := strings.TrimSpace(operatorNote)
	if id == "" || ownerKey == "" || note == "" || len(note) > 4096 || len(replacementIncarnationUID) > 128 || strings.TrimSpace(replacementIncarnationUID) != replacementIncarnationUID {
		return nil, protocol.ErrInvalid
	}
	var recovered *Session
	err := s.transaction(ctx, "sampler.recover_session", func(ctx context.Context, tx *sql.Tx) error {
		conversation, session, err := lockSessionHeader(ctx, tx, id)
		if err != nil {
			return err
		}
		if session.OwnerKey != ownerKey {
			return ErrForbidden
		}
		if session.Cursor != expectedCursor || !session.Blocked {
			return protocol.ErrPrecondition
		}
		var activeLease bool
		if err := tx.QueryRowContext(ctx, `SELECT owner IS NOT NULL AND lease_until IS NOT NULL AND lease_until>clock_timestamp()
			FROM sampler_conversation WHERE id=$1`, conversation.ID).Scan(&activeLease); err != nil {
			return err
		}
		if activeLease {
			return protocol.ErrPrecondition
		}
		if session.SetupState != sessionpb.SetupState_SETUP_STATE_NOT_REQUIRED && session.SetupState != sessionpb.SetupState_SETUP_STATE_SUCCEEDED {
			return protocol.ErrPrecondition
		}
		if session.ActiveCommand != nil || session.ActiveTurn != nil {
			return protocol.ErrPrecondition
		}
		if conversation.Pending != nil && conversation.Pending.Kind != PendingIntentCell && conversation.Pending.Kind != PendingIntentSampling {
			return protocol.ErrPrecondition
		}
		pendingSampling := conversation.Pending != nil && conversation.Pending.Kind == PendingIntentSampling

		type unresolvedIntent struct {
			id   string
			kind IntentKind
		}
		rows, err := tx.QueryContext(ctx, `SELECT i.id::text,`+intentInput+` FROM `+intentInputRows+`
			WHERE i.conversation_id=$1 AND i.result_json IS NULL ORDER BY i.id FOR UPDATE OF i`, conversation.ID)
		if err != nil {
			return err
		}
		var unresolved []unresolvedIntent
		pendingIntentFound := conversation.Pending == nil
		for rows.Next() {
			var intentID string
			var requestWire []byte
			if err := rows.Scan(&intentID, &requestWire); err != nil {
				rows.Close()
				return err
			}
			request, err := decodeIntentPayload(requestWire)
			if err != nil {
				rows.Close()
				return err
			}
			kind := request.Kind
			if kind != IntentCell && kind != IntentTool && kind != IntentExecutor && kind != IntentSampling {
				rows.Close()
				return protocol.ErrPrecondition
			}
			if kind == IntentCell || kind == IntentSampling {
				if conversation.Pending == nil || intentID != conversation.Pending.ID ||
					conversation.Pending.Kind != PendingIntentKind(kind) || pendingIntentFound {
					rows.Close()
					return protocol.ErrPrecondition
				}
				pendingIntentFound = true
			}
			unresolved = append(unresolved, unresolvedIntent{id: intentID, kind: kind})
		}
		if err := rows.Err(); err != nil {
			rows.Close()
			return err
		}
		if err := rows.Close(); err != nil {
			return err
		}
		rejectedCallID, rejectionReason := "", ""
		if !pendingIntentFound {
			// Older input validation recorded a known rejection but retained Pending
			// when other live work existed. Preserve that result during explicit recovery.
			intent, err := intentFor(ctx, tx, conversation.Pending.ID)
			if err != nil {
				return err
			}
			var rejection RejectedCellResult
			if len(intent.ResultWire) > 0 {
				if err := json.Unmarshal(intent.ResultWire, &rejection); err != nil {
					return err
				}
			}
			if intent.ConversationID != conversation.ID || intent.Kind != IntentCell ||
				rejection.Status != IntentResultRejected || rejection.Dispatched == nil || *rejection.Dispatched || intent.CallID == "" {
				return protocol.ErrPrecondition
			}
			rejectedCallID = intent.CallID
			rejectionReason = rejection.Reason
			if rejectedCallID == "" || rejectionReason == "" {
				return protocol.ErrPrecondition
			}
		}

		liveCell, err := hasLiveCell(ctx, tx, conversation.ID)
		if err != nil {
			return err
		}
		liveProcess, err := hasLiveProcess(ctx, tx, conversation.ID)
		if err != nil {
			return err
		}
		if pendingSampling && (len(unresolved) != 1 || unresolved[0].kind != IntentSampling || liveCell || liveProcess) {
			return protocol.ErrPrecondition
		}
		if err := loadConversationItems(ctx, tx, conversation); err != nil {
			return err
		}
		var reconciliation *eventpb.Event
		if pendingSampling {
			// Provider output enters model context atomically at Finish. Do not infer that
			// it completed, or that an unrelated live effect is safe.
			calls, err := conversation.Transcript.PendingCalls()
			if err != nil {
				return err
			}
			if len(calls) != 0 {
				return protocol.ErrPrecondition
			}
			reconciliation, err = samplingReconciliation(ctx, tx, session, conversation.Pending.ID)
			if err != nil {
				return err
			}
		}

		abandonedIntentIDs := make([]string, 0, len(unresolved))
		for _, intent := range unresolved {
			if err := s.abandonIntent(ctx, tx, conversation, session, intent.id, intent.kind, reconciliation, ""); err != nil {
				return err
			}
			abandonedIntentIDs = append(abandonedIntentIDs, intent.id)
		}

		calls, err := conversation.Transcript.PendingCalls()
		if err != nil {
			return err
		}
		for _, call := range calls {
			message := "Aborted by operator recovery; remote effects may have occurred and were not replayed. The continuation uses a new JavaScript session, so prior store() and load() values are unavailable."
			if call.CallID == rejectedCallID {
				message = "Tool call rejected before dispatch: " + rejectionReason + ". No runtime or executor operation was dispatched for this call."
			}
			if err := s.failRecoveredCall(ctx, tx, conversation, session, call, message); err != nil {
				return err
			}
		}
		notice := "An operator recovered this session after reviewing its boundary evidence. Unfinished JavaScript cells and executor operations were abandoned without replay; their remote outcome is unknown. The continuation uses a new JavaScript session, so prior store()/load() values and live-cell handles are unavailable. Recreate any required state in a new exec cell before continuing."
		if len(unresolved) == 0 && !liveCell && !liveProcess && rejectedCallID == "" && len(calls) == 0 {
			notice = "An operator recovered this session after reviewing its boundary evidence. No unresolved runtime handles or intents remained at recovery; earlier unknown outcomes are not confirmed and no operation was replayed. The continuation uses a new JavaScript session, so prior store()/load() values are unavailable."
		}
		if pendingSampling {
			notice = "An operator abandoned an interrupted provider response after reviewing its retained request and stream evidence. The provider may have completed or charged for the request; its completion and external effects are unknown. The observed stream prefix was not committed as model output, and no sampler tool call from this response was dispatched. The response will not be replayed. Continue from the last committed conversation after new user input. This recovery starts a fresh JavaScript session; prior store()/load() values are unavailable."
		}
		if err := conversation.apply(func(state protocol.Context) error {
			return state.AppendNotice([]protocol.ContentPart{{Type: "input_text", Text: notice}}, protocol.RecordOrigin{})
		}); err != nil {
			return err
		}

		if _, err := tx.ExecContext(ctx, `UPDATE sampler_cell SET status='abandoned' WHERE conversation_id=$1 AND status='live'`, conversation.ID); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE sampler_process SET status='abandoned'
			WHERE conversation_id=$1 AND status NOT IN ('exited','exited_unread','abandoned')`, conversation.ID); err != nil {
			return err
		}

		previousIncarnationUID := ""
		if replacementIncarnationUID != "" {
			configuration := new(sessionconfig.Configuration)
			if err := proto.Unmarshal(session.Configuration, configuration); err != nil {
				return err
			}
			previousIncarnationUID = configuration.GetExpectedIncarnationUid()
			configuration.ExpectedIncarnationUid = replacementIncarnationUID
			wire, err := proto.MarshalOptions{Deterministic: true}.Marshal(configuration)
			if err != nil {
				return err
			}
			if _, err := tx.ExecContext(ctx, `UPDATE sampler_session SET configuration=$2 WHERE id=$1`, session.ID, wire); err != nil {
				return err
			}
			session.Configuration = wire
			conversation.ExecutorSession = nil
			conversation.ExecutorShell = nil
		}
		conversation.Pending = nil
		conversation.Stopped = false
		if err := s.updateConversation(ctx, tx, conversation); err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE sampler_conversation SET generation=generation+1,code_session_epoch=code_session_epoch+1,
			owner=NULL,lease_until=NULL WHERE id=$1`, conversation.ID); err != nil {
			return err
		}
		recoveryEvidence := map[string]any{
			"status": "recovered", "operator_note": note, "javascript_state_reset": true,
			"remote_outcome": NestedUnknown, "automatic_replay": false,
			"abandoned_intent_ids": abandonedIntentIDs,
		}
		if pendingSampling {
			recoveryEvidence["provider_completion_unknown"] = true
			recoveryEvidence["output_committed"] = false
		}
		if replacementIncarnationUID != "" {
			recoveryEvidence["previous_incarnation_uid"] = previousIncarnationUID
			recoveryEvidence["replacement_incarnation_uid"] = replacementIncarnationUID
		}
		if err := s.recordEvidence(ctx, tx, conversation, session,
			uuid.NewString(), eventpb.ExecutionProgress_KIND_RECOVERY, eventpb.ExecutionProgress_PHASE_COMMITTED, recoveryEvidence); err != nil {
			return err
		}
		session.Blocked = false
		session.BlockedReason = nil
		if err := persistSession(ctx, tx, session); err != nil {
			return err
		}
		recovered = session
		return nil
	})
	return recovered, err
}

const lostExecutorSessionNotice = "The retained exec-server session was definitively lost. A fresh executor session is being opened; old process handles cannot be reused. Commands may still be running and no mutation was replayed. Check their effects before restarting them."

// RetireLostExecutorSession records that a retained exec-server session was definitively absent.
// It abandons process handles without claiming they exited, clears the stale binding, and adds a
// durable model-visible notice before any fresh executor session can be used.
func (s *Store) RetireLostExecutorSession(ctx context.Context, owner Owner, sessionID, notDispatchedProcessID string) error {
	if sessionID == "" {
		return protocol.ErrInvalid
	}
	return s.transaction(ctx, "sampler.retire_lost_executor_session", func(ctx context.Context, tx *sql.Tx) error {
		conversation, err := lockOwnerWithContextRefs(ctx, tx, owner)
		if err != nil {
			return err
		}
		if conversation.ExecutorSession == nil || *conversation.ExecutorSession != sessionID {
			return protocol.ErrPrecondition
		}
		session, err := sessionForConversation(ctx, tx, conversation.ID)
		if err != nil {
			return err
		}
		return s.retireExecutorSession(ctx, tx, conversation, session, notDispatchedProcessID, lostExecutorSessionNotice)
	})
}

// RebindExecutorIncarnation accepts an authenticated execution-owner observation for the same
// Sandbox UID. The new fence, handle retirement and model notice commit atomically before any
// command can use the replacement incarnation.
func (s *Store) RebindExecutorIncarnation(ctx context.Context, owner Owner, sandboxUID, previousUID, replacementUID, notDispatchedProcessID string) error {
	return s.rebindExecutorIncarnation(ctx, owner, sandboxUID, previousUID, replacementUID, notDispatchedProcessID, "", nil)
}

// RebindExecutorIncarnationWithSession atomically retires the old scope and binds an
// authenticated, newly opened empty execution session at the replacement incarnation.
func (s *Store) RebindExecutorIncarnationWithSession(ctx context.Context, owner Owner, sandboxUID, previousUID, replacementUID, sessionID string, shell *string) error {
	if sessionID == "" {
		return protocol.ErrInvalid
	}
	return s.rebindExecutorIncarnation(ctx, owner, sandboxUID, previousUID, replacementUID, "", sessionID, shell)
}

func (s *Store) rebindExecutorIncarnation(ctx context.Context, owner Owner, sandboxUID, previousUID, replacementUID, notDispatchedProcessID, replacementSessionID string, shell *string) error {
	if sandboxUID == "" || previousUID == "" || replacementUID == "" || previousUID == replacementUID {
		return protocol.ErrInvalid
	}
	return s.transaction(ctx, "sampler.rebind_executor_incarnation", func(ctx context.Context, tx *sql.Tx) error {
		conversation, err := lockOwnerWithContextRefs(ctx, tx, owner)
		if err != nil {
			return err
		}
		session, err := sessionForConversation(ctx, tx, conversation.ID)
		if err != nil {
			return err
		}
		request := &sessionconfig.Configuration{}
		if err := proto.Unmarshal(session.Configuration, request); err != nil {
			return err
		}
		if request.GetExecutor().GetTarget().GetUid() != sandboxUID || request.GetExpectedIncarnationUid() != previousUID {
			return protocol.ErrPrecondition
		}
		request.ExpectedIncarnationUid = replacementUID
		wire, err := proto.Marshal(request)
		if err != nil {
			return err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE sampler_session SET configuration=$2,workspace_prepared=false WHERE id=$1`, session.ID, wire); err != nil {
			return err
		}
		session.Configuration = wire
		if err := s.recordEvidence(ctx, tx, conversation, session, uuid.NewString(), eventpb.ExecutionProgress_KIND_EXECUTOR, eventpb.ExecutionProgress_PHASE_INCARNATION_CHANGED, map[string]any{
			"sandbox_uid": sandboxUID, "previous_incarnation_uid": previousUID, "replacement_incarnation_uid": replacementUID,
			"remote_outcome": NestedUnknown, "automatic_replay": false,
		}); err != nil {
			return err
		}
		notice := fmt.Sprintf("The execution Sandbox changed incarnation from %s to %s while retaining Sandbox UID %s (for example, after suspend and resume). A fresh execution session is being used. Old process and file handles cannot be reused; unfinished process outcomes remain unknown and no previous command was replayed. Check required workspace files and run git status in repositories. Recreate missing temporary files and processes as needed.", previousUID, replacementUID, sandboxUID)
		if err := s.retireExecutorSession(ctx, tx, conversation, session, notDispatchedProcessID, notice); err != nil {
			return err
		}
		if replacementSessionID != "" {
			return persistExecutorSession(ctx, tx, conversation.ID, &replacementSessionID, shell)
		}
		return nil
	})
}

func (s *Store) retireExecutorSession(ctx context.Context, tx *sql.Tx, conversation *Conversation, session *Session, notDispatchedProcessID, notice string) error {
	sessionID := ""
	if conversation.ExecutorSession != nil {
		sessionID = *conversation.ExecutorSession
	}
	rows, err := tx.QueryContext(ctx, `SELECT `+processColumns+` FROM sampler_process
		WHERE conversation_id=$1 AND status NOT IN ('exited','exited_unread','abandoned') FOR UPDATE`, conversation.ID)
	if err != nil {
		return err
	}
	var processes []*RemoteProcess
	for rows.Next() {
		process, err := scanProcess(rows)
		if err != nil {
			rows.Close()
			return err
		}
		processes = append(processes, process)
	}
	if err := rows.Err(); err != nil {
		rows.Close()
		return err
	}
	if err := rows.Close(); err != nil {
		return err
	}
	for _, process := range processes {
		outcome := NestedUnknown
		if process.ID == notDispatchedProcessID && process.Status == executionstate.ProcessStarting {
			outcome = NestedNotDispatched
		}
		if _, err := tx.ExecContext(ctx, `UPDATE sampler_process SET status='abandoned' WHERE id=$1 AND conversation_id=$2`, process.ID, conversation.ID); err != nil {
			return err
		}
		if err := s.recordEvidence(ctx, tx, conversation, session, process.ID, eventpb.ExecutionProgress_KIND_PROCESS, eventpb.ExecutionProgress_PHASE_ABANDONED, map[string]any{
			"remote_outcome": outcome, "automatic_replay": false, "executor_session_id": sessionID,
			"previous_status": process.Status, "after_seq": process.AfterSequence, "exit_code": process.ExitCode,
			"buffered_bytes": len(process.BufferedOutput), "omitted_bytes": process.OmittedBytes,
		}); err != nil {
			return err
		}
	}
	// The session can be retired while the model's outer exec call is still pending.
	// Queue the notice against that call so it follows the tool result.
	if err := loadConversationContexts(ctx, tx, conversation, false); err != nil {
		return err
	}
	pendingCalls, err := conversation.Transcript.PendingCalls()
	if err != nil {
		return err
	}
	if len(pendingCalls) > 0 {
		if err := queueNotification(ctx, tx, conversation.ID, pendingCalls[0].CallID, "", notice); err != nil {
			return err
		}
	} else {
		// A yielded cell can continue using the executor while the provider summarizes.
		// Leave the source context untouched during compaction and any frozen retry.
		frozen := pendingMatches(conversation.Pending, "", PendingIntentCompaction)
		if !frozen && session.ActiveCommand != nil {
			if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM sampler_model_step step
				JOIN sampler_provider_attempt a ON a.step_id=step.step_id
				WHERE step.conversation_id=$1 AND step.command_id=$2 AND a.retry_not_before IS NOT NULL
				AND step.kind='compaction'
				AND NOT EXISTS(SELECT 1 FROM sampler_provider_attempt n WHERE n.predecessor_id=a.intent_id))`,
				conversation.ID, *session.ActiveCommand).Scan(&frozen); err != nil {
				return err
			}
		}
		if frozen {
			if err := queueNotification(ctx, tx, conversation.ID, "", "", notice); err != nil {
				return err
			}
		} else {
			if err := loadConversationItems(ctx, tx, conversation); err != nil {
				return err
			}
			if err := conversation.apply(func(state protocol.Context) error {
				return state.AppendNotice([]protocol.ContentPart{{Type: "input_text", Text: notice}}, protocol.RecordOrigin{})
			}); err != nil {
				return err
			}
			conversation.ExecutorSession, conversation.ExecutorShell = nil, nil
			return s.updateConversation(ctx, tx, conversation)
		}
	}
	return persistExecutorSession(ctx, tx, conversation.ID, nil, nil)
}

func (s *Store) checkRecovery(ctx context.Context, tx *sql.Tx, owner Owner) error {
	var id string
	// Provider requests have no executor mutation to replay. The current owner separately
	// abandons their fenced intent before creating a budgeted successor; native effects
	// must still be reconciled before any command can continue.
	err := tx.QueryRowContext(ctx, `SELECT id::text FROM sampler_intent
		WHERE conversation_id=$1 AND generation<>$2 AND result_json IS NULL
		AND effect_kind NOT IN ('sampling','compaction') LIMIT 1`, owner.ConversationID, owner.Generation).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	return &protocol.UnknownEffectError{Reason: "earlier owner left an unresolved effect"}
}

func (s *Store) CheckRecovery(ctx context.Context, owner Owner) error {
	return s.transaction(ctx, "sampler.check_recovery", func(ctx context.Context, tx *sql.Tx) error {
		if _, err := lockOwnerHeader(ctx, tx, owner); err != nil {
			return err
		}
		return s.checkRecovery(ctx, tx, owner)
	})
}

type recoveryDecision struct {
	eligible        bool
	interrupted     bool
	rejectedCall    string
	rejectionReason string
}

// classifyPendingResult decides what the retained evidence lets recovery
// report. An unresolved intent can be abandoned as uncertain, never replayed.
// Only explicit negative dispatch evidence proves a cell had no effects.
func classifyPendingResult(intent *Intent) recoveryDecision {
	if len(intent.ResultWire) == 0 {
		return recoveryDecision{eligible: true}
	}
	var result struct {
		RejectedCellResult
		CleanupComplete *bool `json:"cleanup_complete"`
	}
	if err := json.Unmarshal(intent.ResultWire, &result); err != nil {
		return recoveryDecision{}
	}
	switch {
	case result.CleanupComplete != nil && !*result.CleanupComplete:
		// Interrupt acknowledgement can commit before FinishCommand.
		return recoveryDecision{eligible: true, interrupted: true}
	case result.Status != IntentResultRejected:
		return recoveryDecision{}
	case intent.Kind != IntentCell:
		// A known provider rejection can coexist with uncertain native work.
		return recoveryDecision{eligible: true}
	case result.Dispatched != nil && !*result.Dispatched:
		return recoveryDecision{eligible: true, rejectedCall: intent.CallID, rejectionReason: result.Reason}
	default:
		return recoveryDecision{}
	}
}

// recoverExecution runs under the failing owner's row lock. A false result leaves the
// caller to block the Session. Check eligibility before changing any evidence.
func (s *Store) recoverExecution(ctx context.Context, tx *sql.Tx, conversation *Conversation, session *Session, interrupted bool) (bool, error) {
	if session.SetupState != sessionpb.SetupState_SETUP_STATE_NOT_REQUIRED && session.SetupState != sessionpb.SetupState_SETUP_STATE_SUCCEEDED {
		return false, nil
	}
	intents, err := lostIntents(ctx, tx, conversation.ID)
	if err != nil {
		return false, err
	}
	for _, intent := range intents {
		switch intent.Kind {
		case IntentCell:
			if !pendingMatches(conversation.Pending, intent.ID, PendingIntentCell) {
				return false, nil
			}
		case IntentTool, IntentExecutor, IntentInterruptProcess:
		default:
			// An unfinished provider request needs its own stream reconciliation.
			return false, nil
		}
	}
	var decision recoveryDecision
	if pending := conversation.Pending; pending != nil {
		intent, err := intentFor(ctx, tx, pending.ID)
		if errors.Is(err, protocol.ErrMissing) {
			return false, nil
		}
		if err != nil {
			return false, err
		}
		if intent.ConversationID != conversation.ID || intent.Kind != IntentKind(pending.Kind) {
			return false, nil
		}
		decision = classifyPendingResult(intent)
		if !decision.eligible {
			return false, nil
		}
		interrupted = interrupted || decision.interrupted
	}
	calls, err := recoveryPendingCalls(ctx, tx, conversation)
	if err != nil {
		return false, err
	}
	if len(calls) > 0 {
		if err := loadConversationItems(ctx, tx, conversation); err != nil {
			return false, err
		}
	}
	var operations []string
	for _, intent := range intents {
		if err := s.abandonIntent(ctx, tx, conversation, session, intent.ID, intent.Kind, nil, ""); err != nil {
			return false, err
		}
		operations = append(operations, intent.describe())
	}
	cells, processes, err := s.abandonHandles(ctx, tx, conversation, session)
	if err != nil {
		return false, err
	}
	for _, call := range calls {
		message := "Execution stopped before a result was confirmed. Effects may have occurred. The call was not replayed."
		if call.CallID == decision.rejectedCall {
			message = "Tool call rejected before dispatch: " + decision.rejectionReason + ". No runtime or executor operation was dispatched for this call."
		}
		if err := s.failRecoveredCall(ctx, tx, conversation, session, call, message); err != nil {
			return false, err
		}
	}
	notice := "Automatic recovery after an execution failure."
	if interrupted {
		notice = "Automatic recovery after an interrupt. Cleanup could not be confirmed."
	}
	notice += " Operations were not replayed. External changes may have occurred. Prior JavaScript store()/load() values and live-cell handles are unavailable. Inspect the current state before retrying anything with side effects."
	if len(operations) > 0 {
		notice += " Unconfirmed operations: " + strings.Join(operations, ", ") + ". For Action submissions, look up the request using the tool intent ID as the idempotency key."
	}
	if len(cells) > 0 {
		notice += " Abandoned cells: " + strings.Join(cells, ", ") + "."
	}
	for _, process := range processes {
		notice += fmt.Sprintf(" Process %s may still be running. Its handle is no longer usable.", process["process_id"])
	}
	if err := appendRecoveryNotice(ctx, tx, conversation, notice); err != nil {
		return false, err
	}
	conversation.Pending = nil
	conversation.Stopped = false
	if err := s.recordEvidence(ctx, tx, conversation, session, uuid.NewString(), eventpb.ExecutionProgress_KIND_RECOVERY, eventpb.ExecutionProgress_PHASE_COMMITTED, map[string]any{
		"status": "automatic_recovery", "javascript_state_reset": true, "automatic_replay": false, "remote_outcome": NestedUnknown,
		"interrupted": interrupted, "abandoned_intents": operations, "abandoned_cells": cells, "abandoned_processes": processes,
	}); err != nil {
		return false, err
	}
	if _, err := tx.ExecContext(ctx, `UPDATE sampler_native_recovery_totals SET recoveries=recoveries+1,
		abandoned_intents=abandoned_intents+$1, abandoned_cells=abandoned_cells+$2, abandoned_processes=abandoned_processes+$3,
		repeated_recoveries=repeated_recoveries+$4::boolean::integer`,
		len(intents), len(cells), len(processes), session.awaitingNativeRecoveryTurn); err != nil {
		return false, err
	}
	session.awaitingNativeRecoveryTurn = true
	// Fence late completions before queued input can run on a fresh logical host.
	if _, err := tx.ExecContext(ctx, `UPDATE sampler_conversation SET generation=generation+1,code_session_epoch=code_session_epoch+1,
		code_host_instance=NULL,owner=NULL,lease_until=NULL WHERE id=$1`, conversation.ID); err != nil {
		return false, err
	}
	return true, notifyWork(ctx, tx)
}
