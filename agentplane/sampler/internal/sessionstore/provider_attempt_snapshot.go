package sessionstore

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"sync/atomic"

	"github.com/agentydragon/ducktape/agentplane/sampler/internal/providerrequest"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/sessionstore/internal/contentdb"
	"github.com/agentydragon/ducktape/agentplane/sampler/protocol"
	"github.com/google/uuid"
)

type turnCheckpointKey struct{}

// Publish the context and its source together so concurrent readers observe
// the source of the exact snapshot they validated.
type turnSnapshot struct {
	conversation *Conversation
	source       string
}

type turnCheckpointState struct {
	owner           Owner
	snapshot        atomic.Pointer[turnSnapshot]
	providerContent atomic.Pointer[contentdb.WorkingSet]
}

// WithTurnCheckpoint retains the latest committed native snapshot and verified
// provider content for one turn under this owner. The interrupt watcher can
// read concurrently with the turn worker.
func WithTurnCheckpoint(ctx context.Context, owner Owner) context.Context {
	return context.WithValue(ctx, turnCheckpointKey{}, &turnCheckpointState{owner: owner})
}

func turnCheckpoint(ctx context.Context) *turnCheckpointState {
	checkpoint, _ := ctx.Value(turnCheckpointKey{}).(*turnCheckpointState)
	return checkpoint
}

// Publish only after commit. Without source writes a reload drops record
// origins, so retain that behavior during a rollback of the record format.
func (s *Store) publishTurnCheckpoint(ctx context.Context, conversation *Conversation, source string) {
	if checkpoint := turnCheckpoint(ctx); checkpoint != nil && s.contextSourceWrites {
		checkpoint.snapshot.Store(&turnSnapshot{conversation: conversation, source: source})
	}
}

// ProviderAttemptSnapshot retains the committed native contexts for one fresh sampling attempt.
// It is only reusable with the matching owner, pending intent, native heads and native controls.
type ProviderAttemptSnapshot struct {
	owner        Owner
	intentID     string
	commandID    *string
	conversation *Conversation
}

// BeginPreparedSampling commits the sampling context and the provider intent together.
// source is the Conversation previously read by the caller and remains unchanged.
func (s *Store) BeginPreparedSampling(ctx context.Context, owner Owner, source *Conversation,
	request IntentPayload, preparation *providerrequest.Preparation, policy ProviderAttemptPolicy,
) (string, []byte, *ProviderAttemptSnapshot, error) {
	if source == nil || request.Kind != PendingIntentSampling || request.ProviderRequest == nil || preparation == nil || policy.validate() != nil {
		return "", nil, nil, protocol.ErrInvalid
	}
	id := uuid.NewString()
	var prepared *ProviderRequest
	var snapshot *ProviderAttemptSnapshot
	err := s.transaction(ctx, "sampler.begin_prepared_sampling", func(ctx context.Context, tx *sql.Tx) error {
		conversation, err := lockOwnerWithContextRefs(ctx, tx, owner)
		if err != nil {
			return err
		}
		if err := checkIntentStart(ctx, tx, owner, conversation); err != nil {
			return err
		}
		if !conversation.reuseNativeContexts(source) {
			if err := loadConversationItems(ctx, tx, conversation); err != nil {
				return err
			}
		}
		session, err := sessionForConversation(ctx, tx, conversation.ID)
		if err != nil {
			return err
		}
		prepared, err = s.beginPreparedSampling(ctx, tx, owner, conversation, session, id, request, preparation, policy)
		if err != nil {
			return err
		}
		snapshot = &ProviderAttemptSnapshot{owner: owner, intentID: id, commandID: session.ActiveCommand, conversation: conversation}
		return nil
	})
	if err != nil {
		return "", nil, nil, err
	}
	id, wire, err := s.renderStartedProviderRequest(ctx, owner, id, prepared)
	return id, wire, snapshot, err
}

func (s *Store) beginPreparedSampling(ctx context.Context, tx *sql.Tx, owner Owner, conversation *Conversation, session *Session, id string,
	request IntentPayload, preparation *providerrequest.Preparation, policy ProviderAttemptPolicy,
) (*ProviderRequest, error) {
	if err := s.applySamplingContext(ctx, tx, conversation, session); err != nil {
		return nil, err
	}
	// Request projection needs durable context references for the just-appended records.
	if err := s.checkpointConversationContexts(ctx, tx, conversation); err != nil {
		return nil, err
	}
	return s.beginIntent(ctx, tx, owner, conversation, session, id, request, preparation, &policy)
}

// SamplingHandoff describes a possible fresh request after the last tool result.
type SamplingHandoff struct {
	Drain        <-chan struct{}
	HostInstance string
	SessionID    string
	CommandID    string
	Request      IntentPayload
	Preparation  *providerrequest.Preparation
	Policy       ProviderAttemptPolicy
}

type toolSettlement struct {
	SamplingHandoff
	attempted bool
	prepared  *ProviderRequest
	snapshot  *ProviderAttemptSnapshot
}

// FinishToolAndBeginSampling returns a snapshot only for a committed handoff.
// A nil snapshot leaves the next decision to the ordinary advance loop. A
// rendering error after commit or an inconclusive commit readback leaves
// recovery to the driver without authorizing a provider request.
func (s *Store) FinishToolAndBeginSampling(ctx context.Context, owner Owner, intentID string, call protocol.ToolInvocation, result ToolResult, next SamplingHandoff) (string, []byte, *ProviderAttemptSnapshot, error) {
	if next.Request.Kind != PendingIntentSampling || next.Request.ProviderRequest == nil || next.Preparation == nil || next.Preparation.Compaction || next.Policy.validate() != nil {
		return "", nil, nil, s.FinishTool(ctx, owner, intentID, call, result)
	}
	tool := &toolSettlement{SamplingHandoff: next}
	err := s.finishTool(ctx, owner, intentID, call, result, tool)
	if err != nil && tool.snapshot != nil {
		// A lost COMMIT reply can hide a successful settlement. The exact
		// new intent is unique to this transaction. Verify it under the
		// owner fence before rendering the request for its first send.
		state, readErr := s.ReadProviderFinish(ctx, owner, tool.snapshot.intentID)
		switch {
		case readErr == nil && state.Open:
			s.publishTurnCheckpoint(ctx, tool.snapshot.conversation, "settlement")
			err = nil
		case errors.Is(readErr, protocol.ErrMissing):
			// The transaction rolled back. Save just the result below.
		default:
			if readErr == nil {
				readErr = protocol.ErrPrecondition
			}
			return "", nil, nil, &ProviderAdvanceReadError{Cause: errors.Join(err, readErr)}
		}
	}
	if err != nil {
		if !tool.attempted || ctx.Err() != nil {
			return "", nil, nil, err
		}
		// Never repeat the tool. A fresh transaction checks the exact pending
		// cell intent again before recording its result without a new dispatch.
		if retryErr := s.FinishTool(ctx, owner, intentID, call, result); retryErr != nil {
			return "", nil, nil, errors.Join(err, retryErr)
		}
		return "", nil, nil, nil
	}
	if tool.snapshot == nil {
		return "", nil, nil, nil
	}
	id, wire, err := s.renderStartedProviderRequest(ctx, owner, tool.snapshot.intentID, tool.prepared)
	return id, wire, tool.snapshot, err
}

func (s *Store) publishToolSettlement(ctx context.Context, tx *sql.Tx, owner Owner, conversation *Conversation, session *Session, tool *toolSettlement) error {
	eligible, err := tool.canBeginSampling(ctx, tx, owner, conversation, session)
	if err != nil {
		return err
	}
	if !eligible {
		return s.updateConversation(ctx, tx, conversation)
	}
	id := uuid.NewString()
	tool.prepared, err = s.beginPreparedSampling(ctx, tx, owner, conversation, session, id, tool.Request, tool.Preparation, tool.Policy)
	if err != nil {
		return err
	}
	tool.snapshot = &ProviderAttemptSnapshot{owner: owner, intentID: id, commandID: session.ActiveCommand, conversation: conversation}
	return nil
}

func (tool *toolSettlement) canBeginSampling(ctx context.Context, tx *sql.Tx, owner Owner, conversation *Conversation, session *Session) (bool, error) {
	if conversation.Stopped || session.Blocked || session.ID != tool.SessionID || session.ActiveCommand == nil || *session.ActiveCommand != tool.CommandID || session.ActiveTurn == nil ||
		conversation.API != tool.Request.API || conversation.TurnComplete() || conversation.Transcript.CheckSettled() != nil {
		return false, nil
	}
	// Let the normal path decide whether this adapter can compact.
	if threshold := tool.Preparation.Model.AutoCompactTokens; threshold != nil && conversation.ContextTokens != nil && *conversation.ContextTokens >= int(*threshold) {
		return false, nil
	}
	tool.attempted = true
	if err := checkInterrupt(ctx, tx, owner); err != nil {
		if errors.As(err, new(InterruptPendingError)) {
			return false, nil
		}
		return false, err
	}
	host, err := readCodeHostState(ctx, tx, owner)
	if err != nil || host.staleWork || !host.previous.Valid || host.previous.String != tool.HostInstance {
		return false, err
	}
	var state ProviderAdvanceState
	command := sql.NullString{String: *session.ActiveCommand, Valid: true}
	turn := sql.NullString{String: *session.ActiveTurn, Valid: true}
	if err := state.readLocked(ctx, tx, owner, session.ID, conversation, command, turn, session.Blocked); err != nil {
		return false, err
	}
	if state.Frontier != nil || state.CheckLiveCells(true) != nil || state.CommandsQueued || state.NotificationsQueued {
		return false, nil
	}
	// Drain may have started while settlement waited for the owner lock.
	// Leave the tool result committed on its own so the driver can check
	// whether live cells or processes still require this owner.
	select {
	case <-tool.Drain:
		return false, nil
	default:
	}
	preparation := *tool.Preparation
	preparation.Attribution = state.Attribution
	tool.Preparation = &preparation
	return true, nil
}

// InvalidSamplingContinuationError indicates that the returned records failed native append or validation.
type InvalidSamplingContinuationError struct{ Cause error }

func (e *InvalidSamplingContinuationError) Error() string { return e.Cause.Error() }
func (e *InvalidSamplingContinuationError) Unwrap() error { return e.Cause }

// CellHandoff is the first validated model call for an already connected host.
type CellHandoff struct {
	HostInstance string
	Call         protocol.ToolInvocation
}

// CellDispatch authorizes one execution only after its intent has committed.
type CellDispatch struct {
	IntentID string
	Call     protocol.ToolInvocation
}

type samplingSettlement struct {
	*ProviderAttemptSnapshot
	next     *CellHandoff
	dispatch *CellDispatch
}

// FinishPreparedSampling validates the new transcript under the owner lock. A ready
// host may take the first call directly, without a second transaction or a second
// scan of pending calls. An uncertain commit never grants permission to execute.
func (s *Store) FinishPreparedSampling(ctx context.Context, owner Owner, intentID string, snapshot *ProviderAttemptSnapshot,
	result any, records []json.RawMessage, contextTokens *int, validate func(protocol.Context) (*CellHandoff, error),
) (*CellDispatch, error) {
	if validate == nil || snapshot == nil || snapshot.conversation == nil || snapshot.owner != owner || snapshot.intentID != intentID {
		return nil, protocol.ErrPrecondition
	}
	settlement := &samplingSettlement{ProviderAttemptSnapshot: snapshot}
	err := s.finish(ctx, owner, intentID, result, contextTokens, settlement, nil, func(conversation *Conversation) error {
		if err := conversation.appendProviderRecords(records, intentID); err != nil {
			return &InvalidSamplingContinuationError{Cause: err}
		}
		next, err := validate(conversation.Transcript)
		if err != nil {
			return &InvalidSamplingContinuationError{Cause: err}
		}
		settlement.next = next
		return nil
	})
	if err != nil {
		return nil, err
	}
	return settlement.dispatch, nil
}

// publishSettlement writes the updated conversation once, either directly or via
// beginIntent. The sampling result has already passed the interrupt check under
// the same row lock that serializes RequestInterrupt.
func (s *Store) publishSettlement(ctx context.Context, tx *sql.Tx, owner Owner, conversation *Conversation, session *Session, sampling *samplingSettlement) error {
	if sampling == nil || sampling.next == nil || conversation.Stopped || session.Blocked ||
		session.ActiveCommand == nil || sampling.commandID == nil || *session.ActiveCommand != *sampling.commandID {
		return s.updateConversation(ctx, tx, conversation)
	}
	host, err := readCodeHostState(ctx, tx, owner)
	if err != nil {
		return err
	}
	if host.staleWork || !host.previous.Valid || host.previous.String != sampling.next.HostInstance {
		return s.updateConversation(ctx, tx, conversation)
	}
	dispatch := &CellDispatch{IntentID: uuid.NewString(), Call: sampling.next.Call}
	request := IntentPayload{Kind: PendingIntentCell, Call: &dispatch.Call}
	if _, err := s.beginIntent(ctx, tx, owner, conversation, session, dispatch.IntentID, request, nil, nil); err != nil {
		return err
	}
	sampling.dispatch = dispatch
	return nil
}

func (conversation *Conversation) reuseNativeContexts(source *Conversation) bool {
	if conversation.ID != source.ID || conversation.Generation != source.Generation || conversation.API != source.API ||
		conversation.Owner == nil || source.Owner == nil || *conversation.Owner != *source.Owner ||
		conversation.transcriptContextID != source.transcriptContextID || conversation.activeContextID != source.activeContextID ||
		conversation.currentAdoptionID != source.currentAdoptionID ||
		!sameContextControl(conversation.transcriptControl, source.transcriptControl) ||
		!sameContextControl(conversation.activeControl, source.activeControl) ||
		source.Transcript == nil || !source.hasContextCheckpoint(source.Transcript, source.transcriptContextID, source.transcriptControl) ||
		!source.hasContextCheckpoint(source.ActiveContext, source.activeContextID, source.activeControl) {
		return false
	}

	// Each transaction owns its working copies so rollback leaves the cached contexts reusable.
	conversation.storedContexts = make(map[protocol.Context]contextCheckpoint, len(source.storedContexts))
	conversation.executionSnapshots = make(map[protocol.Context]*modelExecutionSnapshot, len(source.executionSnapshots))
	conversation.boundary = source.boundary
	conversation.Transcript = conversation.cloneCheckpointedContext(source, source.Transcript)
	conversation.ActiveContext = conversation.cloneCheckpointedContext(source, source.ActiveContext)
	return true
}

func (conversation *Conversation) hasContextCheckpoint(native protocol.Context, head string, control json.RawMessage) bool {
	if native == nil {
		return head == "" && len(control) == 0
	}
	checkpoint, ok := conversation.storedContexts[native]
	if !ok || checkpoint.Head != head || checkpoint.Count != native.RecordCount() {
		return false
	}
	currentControl, err := conversation.checkpointControl(native, head)
	if err == nil && sameContextControl(currentControl, control) {
		return true
	}
	// A retained checkpoint may predate the settled-head proof.
	currentControl, err = conversation.contextControl(native)
	return err == nil && sameContextControl(currentControl, control)
}

func (conversation *Conversation) cloneCheckpointedContext(source *Conversation, native protocol.Context) protocol.Context {
	if native == nil {
		return nil
	}
	clone := native.Clone()
	conversation.storedContexts[clone] = source.storedContexts[native]
	conversation.executionSnapshots[clone] = source.executionSnapshots[native]
	return clone
}

func sameContextControl(left, right json.RawMessage) bool {
	return bytes.Equal(left, right) || sameJSONValue(left, right)
}
