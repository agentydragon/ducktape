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
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/executorintent"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/intentrecord"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/providerrequest"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/sqlcdb"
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
			prepared.SourceControl, err = sourceControlPin(conversation.contextControl(conversation.Context()))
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
	} else if err := sqlcdb.New(tx).InsertIntent(ctx, sqlcdb.InsertIntentParams{
		IntentID: id, ConversationID: owner.ConversationID, Generation: int32(owner.Generation), Kind: string(request.Kind), Request: requestWire,
	}); err != nil {
		return nil, err
	}
	if request.Kind == PendingIntentCell && request.Call != nil {
		if err := persistCallForExecution(ctx, tx, conversation, *request.Call); err != nil {
			return nil, err
		}
		if err := sqlcdb.New(tx).InsertToolDispatch(ctx, sqlcdb.InsertToolDispatchParams{
			ConversationID: owner.ConversationID, CallID: []byte(request.Call.CallID), IntentID: id, Generation: int32(owner.Generation),
		}); err != nil {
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
		publishTurnCheckpoint(ctx, settled, "settlement")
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
		if err := appendExecutionSnapshot(snapshotObjects, conversation, conversation.ActiveContext, state); err != nil {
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
		if err := sqlcdb.New(tx).AdoptCompaction(ctx, sqlcdb.AdoptCompactionParams{
			ConversationID: conversation.ID, IntentID: intentID, SourceContextID: optionalID(sourceHead),
			ReplacementContextID: conversation.activeContextID,
			TranscriptSequence:   int64(conversation.boundary.Count + conversation.Transcript.RecordCount()),
			TranscriptContextID:  optionalID(conversation.transcriptContextID), TurnComplete: conversation.TurnComplete(),
		}); err != nil {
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

// RecordToolIntent records a tool a cell invokes before dispatch and returns the intent ID.
func (s *Store) RecordToolIntent(ctx context.Context, owner Owner, request *intentrecord.ToolRequest) (string, error) {
	return s.recordNested(ctx, owner, IntentTool, request)
}

// RecordProcessInterruptIntent records a turn interrupt's stop of a process before dispatch and returns the intent ID.
func (s *Store) RecordProcessInterruptIntent(ctx context.Context, owner Owner, request *intentrecord.ProcessInterruptRequest) (string, error) {
	return s.recordNested(ctx, owner, IntentInterruptProcess, request)
}

// RecordExecutorIntent records an executor request before dispatch and returns the intent ID, which is its request ID.
func (s *Store) RecordExecutorIntent(ctx context.Context, owner Owner, request *executorintent.Request) (string, error) {
	return s.recordNested(ctx, owner, IntentExecutor, request)
}

func (s *Store) recordNested(ctx context.Context, owner Owner, kind IntentKind, request proto.Message) (string, error) {
	requestWire, err := proto.Marshal(request)
	if err != nil {
		return "", err
	}
	id := uuid.NewString()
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
		q := sqlcdb.New(tx)
		if err := q.InsertProtoIntent(ctx, sqlcdb.InsertProtoIntentParams{
			IntentID: id, ConversationID: owner.ConversationID, Generation: int32(owner.Generation), Kind: string(kind), Request: requestWire,
		}); err != nil {
			return err
		}
		if cellID, ok := ctx.Value(nestedCellKey{}).(string); ok {
			if err := q.InsertNestedExecution(ctx, sqlcdb.InsertNestedExecutionParams{
				IntentID: id, ConversationID: owner.ConversationID, Generation: int32(owner.Generation), CellID: cellID,
			}); err != nil {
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

// FinishToolIntent settles a tool intent.
func (s *Store) FinishToolIntent(ctx context.Context, owner Owner, intentID string, result *intentrecord.ToolResult) error {
	return s.finishNested(ctx, owner, intentID, IntentTool, result)
}

// FinishProcessInterruptIntent settles a process-interrupt intent.
func (s *Store) FinishProcessInterruptIntent(ctx context.Context, owner Owner, intentID string, result *intentrecord.ProcessInterruptResult) error {
	return s.finishNested(ctx, owner, intentID, IntentInterruptProcess, result)
}

// FinishExecutorIntent settles an executor intent.
func (s *Store) FinishExecutorIntent(ctx context.Context, owner Owner, intentID string, result *executorintent.Result) error {
	return s.finishNested(ctx, owner, intentID, IntentExecutor, result)
}

func (s *Store) finishNested(ctx context.Context, owner Owner, intentID string, kind IntentKind, result proto.Message) error {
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
		if intent.Kind != kind {
			return protocol.ErrInvalid
		}
		if err := settleProtoIntent(ctx, tx, intentID, kind, result); err != nil {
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
	count, err := sqlcdb.New(tx).SettleOpaqueIntent(ctx, wire, intentID)
	if err != nil {
		return err
	}
	if count != 1 {
		return protocol.ErrPrecondition
	}
	return nil
}

// settleProtoIntent settles an unresolved intent of kind, whatever form its request has.
func settleProtoIntent(ctx context.Context, tx *sql.Tx, intentID string, kind IntentKind, result proto.Message) error {
	wire, err := proto.Marshal(result)
	if err != nil {
		return err
	}
	count, err := sqlcdb.New(tx).SettleProtoIntent(ctx, wire, intentID, string(kind))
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

func intentFor(ctx context.Context, tx *sql.Tx, id string) (*Intent, error) {
	row, err := sqlcdb.New(tx).GetIntent(ctx, id)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, protocol.ErrMissing
	}
	if err != nil {
		return nil, err
	}
	decoded, err := decodeIntentPayload(row.EffectKind, row.Request, row.RequestProto)
	if err != nil {
		return nil, err
	}
	return &Intent{
		ID: row.ID, ConversationID: row.ConversationID, Generation: int(row.Generation), Kind: decoded.Kind, CallID: decoded.CallID,
		ResultWire: row.ResultJson,
	}, nil
}

// storedIntentPayload is what the store reads from an intent's stored input, whatever its kind.
type storedIntentPayload struct {
	Kind IntentKind
	// Operation is descriptive only: what the intent dispatched.
	Operation string
	// CallID is the model call a cell intent serves; empty for other intents.
	CallID string
}

// decodeIntentPayload reads an intent's binary request or, for one written before its kind stored protos, its JSON
// request. Unrecognized diagnostic fields in an opaque JSON request cannot prevent abandoning a lost effect.
func decodeIntentPayload(effectKind *string, requestJSON, requestProto []byte) (storedIntentPayload, error) {
	if effectKind == nil || !IntentKind(*effectKind).valid() {
		return storedIntentPayload{}, fmt.Errorf("stored intent has unknown kind %v", effectKind)
	}
	decoded := storedIntentPayload{Kind: IntentKind(*effectKind)}
	if requestProto != nil {
		switch decoded.Kind {
		case IntentExecutor:
			request := &executorintent.Request{}
			if err := proto.Unmarshal(requestProto, request); err != nil {
				return decoded, fmt.Errorf("decode stored executor request: %w", err)
			}
			decoded.Operation = executorMethod(request)
		case IntentTool:
			request := &intentrecord.ToolRequest{}
			if err := proto.Unmarshal(requestProto, request); err != nil {
				return decoded, fmt.Errorf("decode stored tool request: %w", err)
			}
			decoded.Operation = request.ToolName
		case IntentInterruptProcess:
			// A process interrupt names no operation.
		default:
			return decoded, fmt.Errorf("stored %s intent has a binary request", decoded.Kind)
		}
		return decoded, nil
	}
	var request struct {
		Method   json.RawMessage `json:"method"`
		ToolName json.RawMessage `json:"tool_name"`
		Call     *struct {
			CallID string `json:"call_id"`
		} `json:"call"`
	}
	if err := json.Unmarshal(requestJSON, &request); err != nil {
		return decoded, fmt.Errorf("decode stored intent payload: %w", err)
	}
	if request.Call != nil {
		decoded.CallID = request.Call.CallID
	}
	var tool struct {
		Name *string `json:"name"`
	}
	var method *string
	switch {
	case json.Unmarshal(request.ToolName, &tool) == nil && tool.Name != nil:
		decoded.Operation = *tool.Name
	case json.Unmarshal(request.Method, &method) == nil && method != nil:
		decoded.Operation = *method
	default:
		decoded.Operation = decoded.CallID
	}
	return decoded, nil
}

// executorMethod is the executor wire method of request's operation, as transport.Method names it; empty for an
// operation this release does not know.
func executorMethod(request *executorintent.Request) string {
	switch request.Operation.(type) {
	case *executorintent.Request_OpenSession:
		return "initialize"
	case *executorintent.Request_StartProcess:
		return "process/start"
	case *executorintent.Request_ReadProcess:
		return "process/read"
	case *executorintent.Request_WriteProcess:
		return "process/write"
	case *executorintent.Request_SignalProcess:
		return "process/signal"
	case *executorintent.Request_TerminateProcess:
		return "process/terminate"
	case *executorintent.Request_GetFileMetadata:
		return "fs/getMetadata"
	case *executorintent.Request_OpenFile:
		return "fs/open"
	case *executorintent.Request_ReadFile:
		return "fs/readBlock"
	case *executorintent.Request_CloseFile:
		return "fs/close"
	default:
		return ""
	}
}

func hasUnresolvedIntent(ctx context.Context, tx *sql.Tx, conversationID, exceptID string) (bool, error) {
	return sqlcdb.New(tx).HasUnresolvedIntent(ctx, conversationID, exceptID)
}

func hasCompactionBlockingWork(ctx context.Context, tx *sql.Tx, owner Owner) (bool, error) {
	return sqlcdb.New(tx).HasCompactionBlockingWork(ctx, owner.ConversationID, int32(owner.Generation))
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
