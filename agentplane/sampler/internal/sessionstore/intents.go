package sessionstore

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"maps"

	commandpb "github.com/agentydragon/ducktape/agentplane/proto/command"
	eventpb "github.com/agentydragon/ducktape/agentplane/proto/event"
	samplerpb "github.com/agentydragon/ducktape/agentplane/sampler/api/samplerpb"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/providerrequest"
	"github.com/agentydragon/ducktape/agentplane/sampler/protocol"
	"github.com/google/uuid"
	"google.golang.org/protobuf/proto"
)

func (s *Store) Begin(ctx context.Context, owner Owner, request IntentPayload, preparation *providerrequest.Preparation, policy *ProviderAttemptPolicy) (string, []byte, error) {
	kind := request.Kind
	if !kind.valid() || kind == PendingIntentCompaction {
		return "", nil, protocol.ErrInvalid
	}
	if request.ProviderRequest != nil && kind != PendingIntentSampling {
		return "", nil, protocol.ErrInvalid
	}
	if kind == PendingIntentSampling {
		if policy == nil || policy.validate() != nil {
			return "", nil, protocol.ErrInvalid
		}
	} else if policy != nil {
		return "", nil, protocol.ErrInvalid
	}
	id := uuid.NewString()
	var prepared *ProviderRequest
	err := s.transaction(ctx, "sampler.begin", func(ctx context.Context, tx *sql.Tx) error {
		lock := lockOwnerHeader
		if request.ProviderRequest != nil || request.Kind == PendingIntentCell {
			lock = lockOwnerWithContextRefs
		}
		conversation, err := lock(ctx, tx, owner)
		if err != nil {
			return err
		}
		if err := checkIntentStart(ctx, tx, owner, conversation); err != nil {
			return err
		}
		if request.ProviderRequest != nil {
			if err := loadConversationItems(ctx, tx, conversation); err != nil {
				return err
			}
		}
		session, err := sessionForConversation(ctx, tx, conversation.ID)
		if err != nil {
			return err
		}
		prepared, err = s.beginIntent(ctx, tx, owner, conversation, session, id, request, preparation, policy)
		return err
	})
	if err != nil {
		return "", nil, err
	}
	return s.renderStartedProviderRequest(ctx, owner, id, prepared)
}

func checkIntentStart(ctx context.Context, tx *sql.Tx, owner Owner, conversation *Conversation) error {
	if err := checkInterrupt(ctx, tx, owner); err != nil {
		return err
	}
	if conversation.Pending != nil {
		return &protocol.UnknownEffectError{Reason: fmt.Sprintf("unresolved %s intent %s; automatic replay is unsafe", conversation.Pending.Kind, conversation.Pending.ID)}
	}
	return nil
}

// Fresh attempts pin their source after preparation. Ordinary retries instead
// reuse the frozen request from the predecessor, including its original source.
func (request *IntentPayload) prepareForInsert(ctx context.Context, tx *sql.Tx, conversation *Conversation,
	preparation *providerrequest.Preparation, policy *ProviderAttemptPolicy,
) (string, error) {
	if request.ProviderRequest != nil {
		if preparation == nil || request.API != conversation.API {
			return "", protocol.ErrInvalid
		}
		prepared, err := prepareProviderRequest(ctx, tx, conversation, *request.ProviderRequest, *preparation)
		if err != nil {
			return "", err
		}
		if policy != nil {
			prepared.SourceNativeContextID = conversation.nativeContextID()
			prepared.SourceControl, err = conversation.contextControl(conversation.Context())
			if err != nil {
				return "", err
			}
		}
		request.ProviderRequest = &prepared
	}
	return marshal(*request)
}

func (s *Store) beginIntent(ctx context.Context, tx *sql.Tx, owner Owner, conversation *Conversation, session *Session,
	id string, request IntentPayload, preparation *providerrequest.Preparation, policy *ProviderAttemptPolicy,
) (*ProviderRequest, error) {
	requestWire, err := request.prepareForInsert(ctx, tx, conversation, preparation, policy)
	if err != nil {
		return nil, err
	}
	if policy != nil {
		if err := insertProviderAttempt(ctx, tx, id, owner, request.Kind, requestWire, request.ProviderRequest, session, *policy, nil); err != nil {
			return nil, err
		}
	} else if _, err := tx.ExecContext(ctx, `INSERT INTO sampler_intent(id,conversation_id,generation,effect_kind,request_json) VALUES($1,$2,$3,$5,$4::json)`,
		id, owner.ConversationID, owner.Generation, requestWire, request.Kind); err != nil {
		return nil, err
	}
	if request.Kind == PendingIntentCell && request.Call != nil {
		if err := persistCallForExecution(ctx, tx, conversation, *request.Call); err != nil {
			return nil, err
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO sampler_tool_dispatch(conversation_id,call_id,intent_id,generation)
			VALUES($1,$2,$3,$4)`, owner.ConversationID, []byte(request.Call.CallID), id, owner.Generation); err != nil {
			return nil, err
		}
	}
	return request.ProviderRequest, s.publishIntent(ctx, tx, conversation, session, id, request)
}

// publishIntent follows the caller's admission checks and intent insertion in the same transaction.
func (s *Store) publishIntent(ctx context.Context, tx *sql.Tx, conversation *Conversation, session *Session,
	id string, request IntentPayload,
) error {
	conversation.Pending = &PendingIntent{ID: id, Kind: request.Kind}
	if err := s.persistConversationAfterStatusChange(ctx, tx, conversation); err != nil {
		return err
	}
	sources, err := s.recordEvidenceWithSources(ctx, tx, conversation, session, id, IntentKind(request.Kind).progressKind(), eventpb.ExecutionProgress_PHASE_DISPATCH, request.dispatchEvidence(id))
	if err != nil {
		return err
	}
	if request.Kind == PendingIntentSampling {
		return persistSamplingDispatch(ctx, tx, id, session.ActiveTurn, sources)
	}
	return nil
}

func (s *Store) Finish(ctx context.Context, owner Owner, intentID string, result any, records []json.RawMessage, contextTokens *int) error {
	return s.finish(ctx, owner, intentID, result, contextTokens, nil, nil, func(c *Conversation) error {
		return c.appendProviderRecords(records, intentID)
	})
}

// ToolResult retains the cell boundary's optional flags. An absent success
// means success, while dispatched is only recorded when the caller knows it.
type ToolResult struct {
	CodeModeHostResponse map[string]any         `json:"code_mode_host_response,omitempty"`
	Dispatched           *bool                  `json:"dispatched,omitempty"`
	Output               []protocol.ContentPart `json:"output"`
	Success              *bool                  `json:"success,omitempty"`
}

type cellResult struct {
	CallID string `json:"call_id"`
	ToolResult
}

func (s *Store) FinishTool(ctx context.Context, owner Owner, intentID string, call protocol.ToolInvocation, result ToolResult) error {
	return s.finishTool(ctx, owner, intentID, call, result, nil)
}

func (s *Store) finishTool(ctx context.Context, owner Owner, intentID string, call protocol.ToolInvocation, result ToolResult, tool *toolSettlement) error {
	evidence := cellResult{CallID: call.CallID, ToolResult: result}
	return s.finish(ctx, owner, intentID, evidence, nil, nil, tool, func(c *Conversation) error {
		return c.appendToolResult(call, result.Output, protocol.RecordOrigin{Kind: protocol.RecordOriginToolResult, SourceID: intentID})
	})
}

func (s *Store) finish(ctx context.Context, owner Owner, intentID string, result any, contextTokens *int, sampling *samplingSettlement, tool *toolSettlement, appendResult func(*Conversation) error) error {
	resultWire, err := marshal(result)
	if err != nil {
		return err
	}
	var settled *Conversation
	err = s.transaction(ctx, "sampler.finish", func(ctx context.Context, tx *sql.Tx) error {
		conversation, err := lockOwnerWithContextRefs(ctx, tx, owner)
		if err != nil {
			return err
		}
		var kind PendingIntentKind
		if sampling != nil {
			kind = PendingIntentSampling
		} else if tool != nil {
			kind = PendingIntentCell
		}
		if !pendingMatches(conversation.Pending, intentID, kind) {
			return protocol.ErrPrecondition
		}
		intent, err := intentFor(ctx, tx, intentID)
		if err != nil {
			return err
		}
		if intent.ConversationID != owner.ConversationID || intent.Generation != owner.Generation {
			return &LostOwnershipError{Reason: "intent belongs to another owner generation"}
		}
		if sampling != nil && intent.Kind != IntentSampling || tool != nil && intent.Kind != IntentCell {
			return protocol.ErrPrecondition
		}
		if intent.Kind == IntentSampling || intent.Kind == IntentCompaction {
			if err := checkInterrupt(ctx, tx, owner); err != nil {
				return err
			}
			if err := requireLiveProviderAttempt(ctx, tx, intentID); err != nil {
				return err
			}
		}
		if sampling == nil || !conversation.reuseNativeContexts(sampling.conversation) {
			if err := loadConversationItems(ctx, tx, conversation); err != nil {
				return err
			}
		}
		if err := settleEffectResult(ctx, tx, intentID, intent.Kind, resultWire); err != nil {
			return err
		}
		session, err := sessionForConversation(ctx, tx, conversation.ID)
		if err != nil {
			return err
		}
		if err := s.recordEvidence(ctx, tx, conversation, session, intentID, intent.Kind.progressKind(), eventpb.ExecutionProgress_PHASE_RESULT, result); err != nil {
			return err
		}
		firstNew := conversation.boundary.Count + conversation.Transcript.RecordCount()
		if err := appendResult(conversation); err != nil {
			return err
		}
		if intent.Kind == IntentSampling {
			if err := checkArchivedCalls(ctx, tx, conversation.ID, conversation.Transcript.CallsAfter(firstNew)); err != nil {
				if sampling != nil && errors.As(err, new(*protocol.UnknownEffectError)) {
					return &InvalidSamplingContinuationError{Cause: err}
				}
				return err
			}
			conversation.ContextTokens = contextTokens
		}
		conversation.Pending = nil
		if tool != nil {
			err = s.publishToolSettlement(ctx, tx, owner, conversation, session, tool)
		} else {
			err = s.publishSettlement(ctx, tx, owner, conversation, session, sampling)
		}
		if err != nil {
			return err
		}
		settled = conversation
		if intent.Kind == IntentSampling {
			return deleteSamplingRecoveryProjection(ctx, tx, intentID)
		}
		return nil
	})
	if err == nil {
		s.publishTurnCheckpoint(ctx, settled, "settlement")
	}
	return err
}

func (s *Store) Reject(ctx context.Context, owner Owner, intentID string, failure *protocol.KnownFailureError) error {
	if failure == nil {
		return protocol.ErrInvalid
	}
	return s.transaction(ctx, "sampler.reject", func(ctx context.Context, tx *sql.Tx) error {
		conversation, err := lockOwnerWithContextRefs(ctx, tx, owner)
		if err != nil {
			return err
		}
		if !pendingMatches(conversation.Pending, intentID, PendingIntentKind("")) {
			return protocol.ErrPrecondition
		}
		intent, err := intentFor(ctx, tx, intentID)
		if err != nil {
			return err
		}
		if intent.Kind == IntentSampling || intent.Kind == IntentCompaction {
			if err := requireLiveProviderAttempt(ctx, tx, intentID); err != nil {
				return err
			}
		}
		unresolved, err := hasUnresolvedIntent(ctx, tx, conversation.ID, intentID)
		if err != nil {
			return err
		}
		liveCell, err := hasLiveCell(ctx, tx, conversation.ID)
		if err != nil {
			return err
		}
		liveProcess, err := hasLiveProcess(ctx, tx, conversation.ID)
		if err != nil {
			return err
		}
		// Keep the pending intent for recovery while other effects may still be live.
		outputs := []map[string]any{}
		if !unresolved && !liveCell && !liveProcess {
			if err := loadConversationItems(ctx, tx, conversation); err != nil {
				return err
			}
			outputs, err = settlePendingCalls(conversation, func(call protocol.ToolInvocation) string { return "Not dispatched because the turn failed." })
			if err != nil {
				return err
			}
			conversation.Pending = nil
		}
		result := map[string]any{"status": IntentResultRejected, "not_dispatched": outputs}
		maps.Copy(result, failure.Evidence)
		wire, err := marshal(result)
		if err != nil {
			return err
		}
		if err := settleEffectResult(ctx, tx, intentID, intent.Kind, wire); err != nil {
			return err
		}

		conversation.Stopped = true
		if err := s.persistConversationAfterStatusChange(ctx, tx, conversation); err != nil {
			return err
		}
		session, err := sessionForConversation(ctx, tx, conversation.ID)
		if err != nil {
			return err
		}
		if err := s.recordEvidence(ctx, tx, conversation, session, intentID, intent.Kind.progressKind(), eventpb.ExecutionProgress_PHASE_REJECTED, result); err != nil {
			return err
		}
		if err := s.settleFailure(ctx, tx, conversation, session, session.ActiveCommand, failure); err != nil {
			return err
		}
		if intent.Kind == IntentSampling && (conversation.Pending == nil || conversation.Pending.ID != intentID) {
			return deleteSamplingRecoveryProjection(ctx, tx, intentID)
		}
		return nil
	})
}

func (s *Store) BeginCompaction(ctx context.Context, owner Owner, request IntentPayload, original protocol.Context, preparation *providerrequest.Preparation, policy ProviderAttemptPolicy) (string, []byte, error) {
	if request.Kind != PendingIntentCompaction || policy.validate() != nil {
		return "", nil, protocol.ErrInvalid
	}
	id := uuid.NewString()
	err := s.transaction(ctx, "sampler.begin_compaction", func(ctx context.Context, tx *sql.Tx) error {
		conversation, err := lockOwner(ctx, tx, owner)
		if err != nil {
			return err
		}
		if conversation.Pending != nil {
			return &protocol.UnknownEffectError{Reason: "unresolved intent; cannot compact"}
		}
		if err := checkInterrupt(ctx, tx, owner); err != nil {
			return err
		}
		if !sameCompactionSource(conversation.Context(), original) {
			return protocol.ErrPrecondition
		}
		if err := conversation.Transcript.CheckSettled(); err != nil {
			return err
		}
		if err := conversation.Context().CheckSettled(); err != nil {
			return err
		}
		blocking, err := hasCompactionBlockingWork(ctx, tx, owner)
		if err != nil {
			return err
		}
		if blocking {
			return &protocol.UnknownEffectError{Reason: "unresolved execution work blocks compaction"}
		}
		requestWire, err := request.prepareForInsert(ctx, tx, conversation, preparation, &policy)
		if err != nil {
			return err
		}
		session, err := sessionForConversation(ctx, tx, conversation.ID)
		if err != nil {
			return err
		}
		if err := insertProviderAttempt(ctx, tx, id, owner, request.Kind, requestWire, request.ProviderRequest, session, policy, nil); err != nil {
			return err
		}
		return s.publishIntent(ctx, tx, conversation, session, id, request)
	})
	if err != nil {
		return "", nil, err
	}
	return s.renderStartedProviderRequest(ctx, owner, id, request.ProviderRequest)
}

func (s *Store) FinishCompaction(ctx context.Context, owner Owner, intentID string, audit any, original, replacement protocol.Context, validateReplacement func(protocol.Context) error) error {
	resultWire, err := marshal(audit)
	if err != nil {
		return err
	}
	return s.transaction(ctx, "sampler.finish_compaction", func(ctx context.Context, tx *sql.Tx) error {
		conversation, err := lockOwner(ctx, tx, owner)
		if err != nil {
			return err
		}
		if !pendingMatches(conversation.Pending, intentID, PendingIntentCompaction) {
			return protocol.ErrPrecondition
		}
		if !sameCompactionSource(conversation.Context(), original) {
			return protocol.ErrPrecondition
		}
		intent, err := intentFor(ctx, tx, intentID)
		if err != nil {
			return err
		}
		if intent.ConversationID != owner.ConversationID || intent.Generation != owner.Generation {
			return &LostOwnershipError{Reason: "intent belongs to another owner generation"}
		}
		if err := checkInterrupt(ctx, tx, owner); err != nil {
			return err
		}
		if err := requireLiveProviderAttempt(ctx, tx, intentID); err != nil {
			return err
		}
		if err := settleIntentResult(ctx, tx, intentID, resultWire); err != nil {
			return err
		}
		session, err := sessionForConversation(ctx, tx, conversation.ID)
		if err != nil {
			return err
		}
		sources, err := s.recordEvidenceWithSources(ctx, tx, conversation, session, intentID, intent.Kind.progressKind(), eventpb.ExecutionProgress_PHASE_RESULT, audit)
		if err != nil {
			return err
		}
		if replacement.API() != conversation.API {
			return protocol.ErrInvalid
		}
		if err := replacement.CheckSettled(); err != nil {
			return err
		}
		// Persistence can retry the same validated replacement after an ambiguous
		// commit. Keep any appended notifications private to this transaction.
		sourceHead := conversation.nativeContextID()
		conversation.ActiveContext = replacement.Clone()
		conversation.activeContextID = ""

		conversation.ContextTokens = nil
		conversation.Pending = nil
		objects := newContentDB(ctx, tx)
		if err := s.recordEnvironmentContext(objects, conversation, session, true); err != nil {
			return err
		}
		if err := objects.Save(); err != nil {
			return err
		}
		if validateReplacement != nil {
			if err := validateReplacement(conversation.ActiveContext); err != nil {
				return err
			}
		}
		if _, err := s.settleNotifications(ctx, tx, conversation, session, true); err != nil {
			return err
		}
		// Compaction can discard the outputs that introduced live handles. Capture
		// their current state under the same owner fence as the replacement.
		state, err := readExecutionState(ctx, tx, conversation.ID)
		if err != nil {
			return err
		}
		snapshotObjects := newContentDB(ctx, tx)
		if err := s.appendExecutionSnapshot(snapshotObjects, conversation, conversation.ActiveContext, state); err != nil {
			return err
		}
		if err := snapshotObjects.Save(); err != nil {
			return err
		}
		if err := s.checkpointConversationContexts(ctx, tx, conversation); err != nil {
			return err
		}
		if err := conversation.sealTranscript(ctx, tx); err != nil {
			return err
		}
		if err := persistConversationWithContextRefs(ctx, tx, conversation); err != nil {
			return err
		}
		// Only this owner-fenced success path knows the producing attempt.
		// The replacement and boundary include notices drained during adoption.
		if _, err := tx.ExecContext(ctx, `WITH adopted AS (
			INSERT INTO sampler_compaction_adoption(conversation_id,intent_id,source_context_id,replacement_context_id,
				transcript_sequence,transcript_context_id,turn_complete)
			VALUES ($1,$2,$3,$4,$5,$6,$7) RETURNING conversation_id,intent_id
		) UPDATE sampler_conversation c SET current_adoption_id=a.intent_id FROM adopted a WHERE c.id=a.conversation_id`,
			conversation.ID, intentID, nullableContextID(sourceHead), conversation.activeContextID,
			conversation.boundary.Count+conversation.Transcript.RecordCount(), nullableContextID(conversation.transcriptContextID),
			conversation.TurnComplete()); err != nil {
			return err
		}
		return s.completeCompactionCommand(ctx, tx, session, sources)
	})
}

func (s *Store) completeCompactionCommand(ctx context.Context, tx *sql.Tx, session *Session, sources []uint64) error {
	if session.ActiveCommand == nil {
		return nil
	}
	command, err := commandFor(ctx, tx, session.ID, *session.ActiveCommand)
	if errors.Is(err, protocol.ErrMissing) {
		return nil
	}
	if err != nil {
		return err
	}
	if command.Outcome != samplerpb.CommandOutcome_COMMAND_OUTCOME_ACCEPTED {
		return nil
	}
	payload := &commandpb.Command{}
	if err := proto.Unmarshal(command.Payload, payload); err != nil {
		return err
	}
	if payload.GetCompact() == nil {
		return nil
	}
	if err := setCommandOutcome(ctx, tx, session.ID, command.ID, samplerpb.CommandOutcome_COMMAND_OUTCOME_APPLIED, nil); err != nil {
		return err
	}
	session.ActiveCommand = nil
	if _, err := s.appendEvent(ctx, tx, session, &eventpb.Event{
		SourceSequences: sources,
		Observation: &eventpb.Event_ExecutionProgress{ExecutionProgress: &eventpb.ExecutionProgress{
			OperationId: command.ID, Kind: eventpb.ExecutionProgress_KIND_COMMAND, Phase: eventpb.ExecutionProgress_PHASE_COMPLETED,
		}},
	}); err != nil {
		return err
	}
	return persistSession(ctx, tx, session)
}

// RecordNested records a nested effect's opaque protocol request under its kind.
func (s *Store) RecordNested(ctx context.Context, owner Owner, kind IntentKind, request map[string]any) (string, error) {
	id := uuid.NewString()
	if kind != IntentTool && kind != IntentExecutor && kind != IntentInterruptProcess {
		return "", protocol.ErrInvalid
	}
	request["kind"] = kind
	requestWire, err := marshal(request)
	if err != nil {
		return "", err
	}
	err = s.transaction(ctx, "sampler.record_nested", func(ctx context.Context, tx *sql.Tx) error {
		conversation, err := lockOwnerHeader(ctx, tx, owner)
		if err != nil {
			return err
		}
		if kind == IntentTool {
			if err := checkInterrupt(ctx, tx, owner); err != nil {
				return err
			}
		}
		if pendingMatches(conversation.Pending, "", PendingIntentCompaction) {
			live, err := hasLiveCell(ctx, tx, owner.ConversationID)
			if err != nil {
				return err
			}
			if kind == IntentInterruptProcess || !live {
				return &protocol.UnknownEffectError{Reason: "cannot start this nested effect during compaction"}
			}
		}
		if _, err := tx.ExecContext(ctx, `INSERT INTO sampler_intent(id,conversation_id,generation,effect_kind,request_json)
            VALUES($1,$2,$3,$5,$4::json)`, id, owner.ConversationID, owner.Generation, requestWire, kind); err != nil {
			return err
		}
		if cellID, ok := ctx.Value(nestedCellKey{}).(string); ok {
			if _, err := tx.ExecContext(ctx, `INSERT INTO sampler_nested_execution(intent_id,conversation_id,generation,cell_id)
				VALUES($1,$2,$3,$4)`, id, owner.ConversationID, owner.Generation, cellID); err != nil {
				return err
			}
		}
		session, err := sessionForConversation(ctx, tx, conversation.ID)
		if err != nil {
			return err
		}
		return s.recordEvidence(ctx, tx, conversation, session, id, kind.progressKind(), eventpb.ExecutionProgress_PHASE_DISPATCH, request)
	})
	return id, err
}

func (s *Store) FinishNested(ctx context.Context, owner Owner, intentID string, result any) error {
	wire, err := marshal(result)
	if err != nil {
		return err
	}
	return s.transaction(ctx, "sampler.finish_nested", func(ctx context.Context, tx *sql.Tx) error {
		conversation, err := lockOwnerHeader(ctx, tx, owner)
		if err != nil {
			return err
		}
		intent, err := intentFor(ctx, tx, intentID)
		if err != nil {
			return err
		}
		if intent.Generation != owner.Generation || intent.ConversationID != owner.ConversationID {
			return &LostOwnershipError{Reason: "nested intent belongs to another owner generation"}
		}
		switch intent.Kind {
		case IntentTool, IntentExecutor, IntentInterruptProcess:
		default:
			return protocol.ErrInvalid
		}
		if err := settleOpaqueIntentResult(ctx, tx, intentID, wire); err != nil {
			return err
		}
		session, err := sessionForConversation(ctx, tx, conversation.ID)
		if err != nil {
			return err
		}
		return s.recordEvidence(ctx, tx, conversation, session, intentID, intent.Kind.progressKind(), eventpb.ExecutionProgress_PHASE_RESULT, result)
	})
}

func settleEffectResult(ctx context.Context, tx *sql.Tx, id string, kind IntentKind, result string) error {
	if kind == IntentSampling || kind == IntentCompaction {
		return settleIntentResult(ctx, tx, id, result)
	}
	return settleOpaqueIntentResult(ctx, tx, id, result)
}

// A raw SQL NULL is the only unresolved state; a JSON null settles the effect.
func settleOpaqueIntentResult(ctx context.Context, tx *sql.Tx, intentID, wire string) error {
	tag, err := tx.ExecContext(ctx, `UPDATE sampler_intent
        SET result_json=$2::json WHERE id=$1 AND result_json IS NULL`, intentID, wire)
	if err != nil {
		return err
	}
	count, err := tag.RowsAffected()
	if err != nil {
		return err
	}
	if count != 1 {
		return protocol.ErrPrecondition
	}
	return nil
}

func pendingMatches(pending *PendingIntent, id string, kind PendingIntentKind) bool {
	if pending == nil {
		return false
	}
	if id != "" && pending.ID != id {
		return false
	}
	return kind == "" || pending.Kind == kind
}

func sameCompactionSource(left, right protocol.Context) bool {
	if left.RecordCount() != right.RecordCount() {
		return false
	}
	for i := range left.RecordCount() {
		if left.OriginAt(i) != right.OriginAt(i) {
			return false
		}
	}
	return sameNativeContext(left, right)
}

func sameNativeContext(left, right protocol.Context) bool {
	if left.API() != right.API() {
		return false
	}
	l, err := json.Marshal(left)
	if err != nil {
		return false
	}
	r, err := json.Marshal(right)
	if err != nil {
		return false
	}
	return sameJSONValue(l, r)
}

const intentInputRows = `sampler_intent i
	LEFT JOIN sampler_provider_attempt a ON a.intent_id=i.id
	LEFT JOIN sampler_request_recipe r ON (r.step_id,r.recipe_id)=(a.step_id,a.recipe_id)`

// Keep any retained input from an older attempt that differs from its recipe.
const intentInput = `COALESCE(i.request_json,r.request_json)`

func intentFor(ctx context.Context, tx *sql.Tx, id string) (*Intent, error) {
	var intent Intent
	var request []byte
	err := tx.QueryRowContext(ctx, `SELECT i.id::text,i.conversation_id::text,i.generation,`+intentInput+`,i.result_json FROM `+intentInputRows+` WHERE i.id=$1`, id).Scan(
		&intent.ID, &intent.ConversationID, &intent.Generation, &request, &intent.ResultWire,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, protocol.ErrMissing
	}
	if err != nil {
		return nil, err
	}
	decoded, err := decodeIntentPayload(request)
	if err != nil {
		return nil, err
	}
	intent.Kind, intent.CallID = decoded.Kind, decoded.callID()
	return &intent, nil
}

// storedIntentPayload is the subset of an intent's stored input the store reads, whatever its kind.
type storedIntentPayload struct {
	Kind     IntentKind      `json:"kind"`
	Method   json.RawMessage `json:"method"`
	ToolName json.RawMessage `json:"tool_name"`
	Call     *struct {
		CallID string `json:"call_id"`
	} `json:"call"`
}

// operation is descriptive only. Unrecognized diagnostic fields in an opaque
// request cannot prevent abandoning a lost effect.
func (request storedIntentPayload) operation() string {
	var tool struct {
		Name *string `json:"name"`
	}
	if json.Unmarshal(request.ToolName, &tool) == nil && tool.Name != nil {
		return *tool.Name
	}
	var method *string
	if json.Unmarshal(request.Method, &method) == nil && method != nil {
		return *method
	}
	return request.callID()
}

func (request storedIntentPayload) callID() string {
	if request.Call == nil {
		return ""
	}
	return request.Call.CallID
}

func decodeIntentPayload(raw []byte) (storedIntentPayload, error) {
	var request storedIntentPayload
	if err := json.Unmarshal(raw, &request); err != nil {
		return request, fmt.Errorf("decode stored intent payload: %w", err)
	}
	return request, nil
}

func hasUnresolvedIntent(ctx context.Context, tx *sql.Tx, conversationID, exceptID string) (bool, error) {
	var found bool
	err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM sampler_intent WHERE conversation_id=$1 AND result_json IS NULL AND ($2='' OR id<>$2::uuid))`, conversationID, exceptID).Scan(&found)
	return found, err
}

func hasCompactionBlockingWork(ctx context.Context, tx *sql.Tx, owner Owner) (bool, error) {
	// A live cell under this owner can finish its tool and executor intents
	// independently of the provider request. Older work may have lost its host.
	var blocking bool
	err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM sampler_cell
		WHERE conversation_id=$1 AND generation<>$2 AND status='live')
		OR EXISTS(SELECT 1 FROM sampler_intent WHERE conversation_id=$1 AND result_json IS NULL
			AND (generation<>$2 OR effect_kind NOT IN ('tool','executor')
				OR NOT EXISTS (SELECT 1 FROM sampler_cell WHERE conversation_id=$1 AND generation=$2 AND status='live')))`,
		owner.ConversationID, owner.Generation).Scan(&blocking)
	return blocking, err
}

func settlePendingCalls(conversation *Conversation, message func(protocol.ToolInvocation) string) ([]map[string]any, error) {
	calls, err := conversation.Transcript.PendingCalls()
	if err != nil {
		return nil, err
	}
	outputs := make([]map[string]any, 0, len(calls))
	for _, call := range calls {
		content := []protocol.ContentPart{{Type: "input_text", Text: message(call)}}
		if err := conversation.appendToolResult(call, content, protocol.RecordOrigin{}); err != nil {
			return nil, err
		}
		outputs = append(outputs, map[string]any{"call_id": call.CallID, "output": content})
	}
	return outputs, nil
}
