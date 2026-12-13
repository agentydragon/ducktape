package sessionstore

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"sync/atomic"

	"github.com/agentydragon/ducktape/agentplane/sampler/internal/providerrequest"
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

// WithTurnCheckpoint retains only the last committed result or input for this turn.
// The interrupt watcher can read concurrently with the turn worker. Published
// conversations are private to the store and readers clone their native contexts.
func WithTurnCheckpoint(ctx context.Context) context.Context {
	return context.WithValue(ctx, turnCheckpointKey{}, new(atomic.Pointer[turnSnapshot]))
}

func turnCheckpoint(ctx context.Context) *atomic.Pointer[turnSnapshot] {
	checkpoint, _ := ctx.Value(turnCheckpointKey{}).(*atomic.Pointer[turnSnapshot])
	return checkpoint
}

// Publish only after commit. Without source writes a reload drops record
// origins, so retain that behavior during a rollback of the record format.
func (s *Store) publishTurnCheckpoint(ctx context.Context, conversation *Conversation, source string) {
	if checkpoint := turnCheckpoint(ctx); checkpoint != nil && s.contextSourceWrites {
		checkpoint.Store(&turnSnapshot{conversation: conversation, source: source})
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
		if err := s.applySamplingContext(ctx, tx, conversation, session); err != nil {
			return err
		}
		// Request projection needs durable context references for the just-appended records.
		if err := s.checkpointConversationContexts(ctx, tx, conversation); err != nil {
			return err
		}
		prepared, err = s.beginIntent(ctx, tx, owner, conversation, session, id, request, preparation, &policy)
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
	err := s.finish(ctx, owner, intentID, result, contextTokens, settlement, func(conversation *Conversation) error {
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
	host, stale, err := codeHostState(ctx, tx, owner)
	if err != nil {
		return err
	}
	if stale || !host.Valid || host.String != sampling.next.HostInstance {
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
		!sameContextControl(conversation.transcriptControl, source.transcriptControl) ||
		!sameContextControl(conversation.activeControl, source.activeControl) ||
		source.Transcript == nil || !source.hasContextCheckpoint(source.Transcript, source.transcriptContextID, source.transcriptControl) ||
		!source.hasContextCheckpoint(source.ActiveContext, source.activeContextID, source.activeControl) {
		return false
	}

	// Each transaction owns its working copies so rollback leaves the cached contexts reusable.
	conversation.storedContexts = make(map[protocol.Context]contextCheckpoint, len(source.storedContexts))
	conversation.executionSnapshots = make(map[protocol.Context]*modelExecutionSnapshot, len(source.executionSnapshots))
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
	currentControl, err := conversation.contextControl(native)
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
