package sessionstore

import (
	"encoding/json"
	"errors"
	"fmt"
	"time"

	sessionpb "github.com/agentydragon/ducktape/agentplane/proto/session"
	samplerpb "github.com/agentydragon/ducktape/agentplane/sampler/api/samplerpb"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/content"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/conversationstate"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/executionstate"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/intentrecord"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/providerrequest"
	"github.com/agentydragon/ducktape/agentplane/sampler/protocol"
)

// Owner fences every runtime write to the lease generation that acquired it.
type Owner struct {
	ConversationID string
	Generation     int
	Token          string
}

// Conversation is the durable provider conversation and its current execution fence.
type Conversation struct {
	ID         string
	Generation int
	Owner      *string
	API        protocol.APIStyle
	// Transcript is the original (unprojected) tail after the last settled
	// boundary. Tool source positions remain absolute. Context returns the
	// model-visible replacement plus subsequent records.
	Transcript      protocol.Context
	Pending         *PendingIntent
	Stopped         bool
	ExecutorSession *string
	ActiveContext   protocol.Context
	Instructions    *string
	ContextTokens   *int
	// ExecutorShell is the shell name the bound exec-server last reported.
	ExecutorShell *string
	// EnvironmentContext is the last model-visible environment context.
	EnvironmentContext  *conversationstate.EnvironmentContext
	boundary            transcriptBoundary
	currentAdoptionID   string
	transcriptContextID string
	activeContextID     string
	// transcriptControl is set once read; activeControl is nil when there is no active context.
	transcriptControl  *conversationstate.ContextControl
	activeControl      *conversationstate.ContextControl
	storedContexts     map[protocol.Context]contextCheckpoint
	executionSnapshots map[protocol.Context]*conversationstate.ExecutionSnapshot
	pendingToolCalls   []protocol.ToolInvocation
	pendingToolOutputs []toolOutputLink
}

// TurnComplete preserves the last real turn's state across a replacement.
// Summary and inventory records in the active context do not end a turn.
func (c *Conversation) TurnComplete() bool {
	if c.Transcript.RecordCount() == 0 && c.boundary.Head != "" {
		return c.boundary.TurnComplete
	}
	return c.Transcript.TurnComplete()
}

// SettledForModelChange reports whether a model change can apply: no unresolved intent, and every tool
// call in the loaded transcript and model-visible context has its result.
func (c *Conversation) SettledForModelChange() bool {
	return c.Pending == nil && c.Transcript.CheckSettled() == nil && c.Context().CheckSettled() == nil
}

func (c *Conversation) Context() protocol.Context {
	if c.ActiveContext == nil {
		return c.Transcript
	}
	return c.ActiveContext
}

func (c *Conversation) nativeContextID() string {
	if c.ActiveContext == nil {
		return c.transcriptContextID
	}
	return c.activeContextID
}

func (c *Conversation) apply(change func(protocol.Context) error) error {
	if err := change(c.Transcript); err != nil {
		return err
	}
	if c.ActiveContext != nil {
		return change(c.ActiveContext)
	}
	return nil
}

func (c *Conversation) appendUserCommand(commandID, text string) error {
	origin := protocol.RecordOrigin{Kind: protocol.RecordOriginUserInput, SourceID: commandID}
	return c.apply(func(state protocol.Context) error {
		return state.AppendUser([]protocol.ContentPart{{Type: "input_text", Text: text}}, origin)
	})
}

func (c *Conversation) appendProviderRecords(records []json.RawMessage, intentID string) error {
	firstNew := c.boundary.Count + c.Transcript.RecordCount()
	sourced := protocol.ContextRecords(records, protocol.RecordOrigin{
		Kind: protocol.RecordOriginProviderResult, SourceID: intentID,
	})
	if err := c.apply(func(state protocol.Context) error { return state.AppendContextRecords(sourced) }); err != nil {
		return err
	}
	for call := range c.Transcript.CallsAfter(firstNew) {
		c.pendingToolCalls = append(c.pendingToolCalls, call)
	}
	return nil
}

func (c *Conversation) appendToolResult(call protocol.ToolInvocation, output []protocol.ContentPart, origin protocol.RecordOrigin) error {
	return c.appendToolOutput(call, output, origin, toolOutputResult)
}

func (c *Conversation) appendToolNotification(call protocol.ToolInvocation, output []protocol.ContentPart) error {
	return c.appendToolOutput(call, output, protocol.RecordOrigin{}, toolOutputNotification)
}

func (c *Conversation) appendToolOutput(call protocol.ToolInvocation, output []protocol.ContentPart, origin protocol.RecordOrigin, kind string) error {
	// The transcript ordinal is authoritative. Compacted active context has different local ordinals.
	original, err := c.Transcript.FindCall(call.CallID)
	if err != nil {
		return err
	}
	if !call.MatchesRecord(original) {
		return protocol.ErrInvalid
	}
	firstOutput := c.boundary.Count + c.Transcript.RecordCount()
	if err := c.Transcript.AppendToolResult(original, output, origin); err != nil {
		return err
	}
	if c.ActiveContext != nil {
		local, err := c.ActiveContext.FindCall(call.CallID)
		if err != nil {
			return err
		}
		localReference := original
		localReference.SourceRecord = 0
		if !localReference.MatchesRecord(local) {
			return protocol.ErrInvalid
		}
		if err := c.ActiveContext.AppendToolResult(local, output, origin); err != nil {
			return err
		}
	}
	return c.stageToolOutput(original, firstOutput, kind)
}

func (c *Conversation) appendTranscriptToolResult(call protocol.ToolInvocation, output []protocol.ContentPart, origin protocol.RecordOrigin, kind string) error {
	original, err := c.Transcript.FindCall(call.CallID)
	if err != nil {
		return err
	}
	if !call.MatchesRecord(original) {
		return protocol.ErrInvalid
	}
	firstOutput := c.boundary.Count + c.Transcript.RecordCount()
	if err := c.Transcript.AppendToolResult(original, output, origin); err != nil {
		return err
	}
	return c.stageToolOutput(original, firstOutput, kind)
}

func (c *Conversation) appendArchivedToolOutput(call protocol.ToolInvocation, output []protocol.ContentPart) error {
	firstOutput := c.boundary.Count + c.Transcript.RecordCount()
	if err := c.Transcript.AppendArchivedOutput(call, output); err != nil {
		return err
	}
	return c.stageToolOutput(call, firstOutput, toolOutputNotification)
}

func (c *Conversation) stageToolOutput(call protocol.ToolInvocation, firstOutput int, kind string) error {
	if !call.HasValidArchivedReference() || kind == "" {
		return protocol.ErrInvalid
	}
	sequence := c.boundary.Count + c.Transcript.RecordCount()
	if sequence != firstOutput+1 || sequence <= call.SourceRecord {
		return protocol.ErrInvalid
	}
	c.pendingToolCalls = append(c.pendingToolCalls, call)
	c.pendingToolOutputs = append(c.pendingToolOutputs, toolOutputLink{
		CallID: call.CallID, SourceRecord: sequence, Kind: kind,
	})
	return nil
}

// IntentKind is the kind of any recorded intent: a pending one or a nested effect inside it.
// sampler_intent_effect_kind_check lists these values; a new kind needs a migration first.
type IntentKind string

const (
	IntentCell             IntentKind = "cell"
	IntentSampling         IntentKind = "sampling"
	IntentCompaction       IntentKind = "compaction"
	IntentInterrupt        IntentKind = "interrupt"
	IntentTool             IntentKind = "tool"
	IntentExecutor         IntentKind = "executor"
	IntentInterruptProcess IntentKind = "interrupt_process"
)

func (kind IntentKind) valid() bool {
	switch kind {
	case IntentCell, IntentSampling, IntentCompaction, IntentInterrupt, IntentTool, IntentExecutor, IntentInterruptProcess:
		return true
	default:
		return false
	}
}

func (kind *IntentKind) UnmarshalJSON(data []byte) error {
	var value string
	if err := json.Unmarshal(data, &value); err != nil {
		return err
	}
	candidate := IntentKind(value)
	if !candidate.valid() {
		return fmt.Errorf("unknown intent kind %q", value)
	}
	*kind = candidate
	return nil
}

// PendingIntentKind is the subset of IntentKind that can be a conversation's pending intent.
type PendingIntentKind string

const (
	PendingIntentCell       = PendingIntentKind(IntentCell)
	PendingIntentSampling   = PendingIntentKind(IntentSampling)
	PendingIntentCompaction = PendingIntentKind(IntentCompaction)
	PendingIntentInterrupt  = PendingIntentKind(IntentInterrupt)
)

func (kind PendingIntentKind) valid() bool {
	switch kind {
	case PendingIntentCell, PendingIntentSampling, PendingIntentCompaction, PendingIntentInterrupt:
		return true
	default:
		return false
	}
}

func (kind *PendingIntentKind) UnmarshalJSON(data []byte) error {
	var value string
	if err := json.Unmarshal(data, &value); err != nil {
		return err
	}
	candidate := PendingIntentKind(value)
	if !candidate.valid() {
		return fmt.Errorf("unknown pending intent kind %q", value)
	}
	*kind = candidate
	return nil
}

type PendingIntent struct {
	ID   string
	Kind PendingIntentKind
}

func (pending PendingIntent) Validate() error {
	if pending.ID == "" || !pending.Kind.valid() {
		return errors.New("pending intent requires a known kind and ID")
	}
	return nil
}

// Session stores the immutable launch request plus the event and command cursors.
type Session struct {
	// Non-nil only on a transaction-local session during provider evidence writes.
	pendingJournal [][]byte

	// Coalesces recoveries until a normal turn completes, including across ownership changes.
	awaitingNativeRecoveryTurn bool

	ID                string
	ConversationID    string
	OwnerKey          string
	Configuration     []byte
	Model             string
	Effort            string
	SourceID          string
	Cursor            uint64
	ActiveTurn        *string
	ActiveCommand     *string
	WorkspacePrepared bool
	SetupState        sessionpb.SetupState
	SetupStarted      bool
	Blocked           bool
	BlockedReason     *string
}

// IntentPayload is the input of a pending intent: a cell's call, stored as a CellRequest, or a sampling or
// compaction request, whose recipe stores its ProviderRequest. Nested effects store their own request protos. The
// JSON tags read requests written before requests were protos.
type IntentPayload struct {
	Kind PendingIntentKind `json:"kind"`
	// Call is set for cell intents.
	Call *protocol.ToolInvocation `json:"-"`
	// Dispatched is false for a cell intent recorded only to answer its call without running it.
	Dispatched *bool `json:"-"`
	// ProviderRequest is set for sampling and compaction intents that make a provider call; its JSON fields are
	// inlined.
	*ProviderRequest
}

// ProviderRequest records a provider call before dispatch, as intentrecord.ProviderRequest describes. It is
// committed in the same transaction as the pending intent, before any upstream request.
type ProviderRequest struct {
	API             protocol.APIStyle `json:"api"`
	Connection      string            `json:"connection"`
	ProviderModel   string            `json:"provider_model"`
	URL             string            `json:"url"`
	ProtocolHeaders map[string]string `json:"headers"`
	RouteHeaders    map[string]string `json:"extra_headers,omitempty"`
	ContextID       string            `json:"context_id,omitempty"`
	ProfileID       content.ContentID `json:"profile_id"`
	SourceContextID string            `json:"source_context_id,omitempty"`
	// RetryCondition is nil for a request that is never retried. It is read from a JSON request's
	// source_native_context_id and source_control.
	RetryCondition *RetryCondition               `json:"-"`
	ProjectionKey  providerrequest.ProjectionKey `json:"projection_key,omitempty"`
	PrefixIDs      []content.ContentID           `json:"prefix_ids,omitempty"`
	SuffixIDs      []content.ContentID           `json:"suffix_ids,omitempty"`
	// CompactionSettings is read from a JSON request's compaction_control.
	CompactionSettings *intentrecord.CompactionSettings `json:"-"`
}

// RetryCondition is the conversation state that a provider request was rendered from, which a retry requires; see
// intentrecord.ProviderRequest.
type RetryCondition struct {
	// ContextID is the conversation's native context.
	ContextID string
	// PendingEffort is the Anthropic effort change waiting for the conversation's next user message, if any.
	PendingEffort *string
	// ExecutionSnapshot is the live cells and processes that the context's compaction summary may mention.
	ExecutionSnapshot *conversationstate.ExecutionSnapshot
}

// IntentResultStatus is a provider attempt's result_status: how the Sampler itself settled it. It is also the
// "status" of a JSON intent result written before intents stored protos.
type IntentResultStatus string

const (
	IntentResultRejected    IntentResultStatus = "rejected"
	IntentResultAbandoned   IntentResultStatus = "abandoned"
	IntentResultInterrupted IntentResultStatus = "interrupted"
)

// Intent is a committed remote-effect request and its acknowledged result, if known.
type Intent struct {
	ID             string
	ConversationID string
	Generation     int
	Kind           IntentKind
	// CallID is the model call a cell intent serves; empty for other intents.
	CallID string
	// resultJSON and resultProto are the stored result, at most one of them; both nil while unresolved.
	resultJSON, resultProto []byte
}

// ProviderAttemptPolicy bounds one logical sampling or compaction step. Budget is the total
// number of provider requests in the step; Lease is measured from PostgreSQL's clock.
type ProviderAttemptPolicy struct {
	Budget int
	Lease  time.Duration
}

// ProviderAttemptFailureClass separates retryable provider failures from explicit cancellation
// and lifecycle boundaries, which must not create automatic retry work.
type ProviderAttemptFailureClass string

const (
	ProviderAttemptTransient   ProviderAttemptFailureClass = "transient"
	ProviderAttemptPermanent   ProviderAttemptFailureClass = "permanent"
	ProviderAttemptInterrupted ProviderAttemptFailureClass = "interrupted"
	ProviderAttemptDraining    ProviderAttemptFailureClass = "draining"
)

// ProviderAttemptFailure reports why a provider attempt ended. The Store alone applies the retry
// policy: backoff, the provider's hint, its cap, and the retry window.
type ProviderAttemptFailure struct {
	Class  ProviderAttemptFailureClass
	Reason string
	// RetryHint is the provider's Retry-After for a transient failure; zero means none.
	RetryHint time.Duration
}

// ProviderRetrySuppression explains why a terminal provider attempt cannot use its frozen
// request as a transient retry. A host loss may use a new context after the model-visible reset
// notice; interruption is terminal for the accepted command.
type ProviderRetrySuppression string

const (
	ProviderRetrySuppressionHostLoss    ProviderRetrySuppression = "host_loss"
	ProviderRetrySuppressionInterrupted ProviderRetrySuppression = "interrupted"
)

// ProviderAttempt is the durable provider recovery frontier exposed to the runtime. Expired,
// Retryable, and Ready are evaluated by PostgreSQL when read; callers still need a fenced
// transaction before changing the attempt.
type ProviderAttempt struct {
	IntentID        string
	StepID          string
	PreviousID      string
	CommandID       string
	Kind            PendingIntentKind
	FailureClass    ProviderAttemptFailureClass
	Number          int
	Budget          int
	Generation      int
	Expired         bool
	RetryIn         time.Duration
	Retryable       bool
	Ready           bool
	FailureReason   string
	RetrySuppressed ProviderRetrySuppression
	ProviderRequest *ProviderRequest
}

// TurnResult is how a turn step or a whole command ended.
type TurnResult string

const (
	// Terminal results end a command.
	TurnDone           TurnResult = "done"
	TurnInterrupted    TurnResult = "interrupted"
	TurnEffectsUnknown TurnResult = "effects_unknown"
	TurnCompact        TurnResult = "compact"
	// TurnFailed only labels the turn result of interrupts settled by a failed execution.
	TurnFailed TurnResult = "failed"
	// Continuing results make the turn loop advance again.
	TurnCell         TurnResult = "cell"
	TurnSample       TurnResult = "sample"
	TurnNotification TurnResult = "notification"
	TurnSteer        TurnResult = "steer"
)

// Outcome is the command outcome a finished command records.
func (result TurnResult) Outcome() samplerpb.CommandOutcome {
	if result == TurnEffectsUnknown {
		return samplerpb.CommandOutcome_COMMAND_OUTCOME_UNKNOWN
	}
	return samplerpb.CommandOutcome_COMMAND_OUTCOME_APPLIED
}

// EndsTurn reports whether the turn loop stops advancing.
func (result TurnResult) EndsTurn() bool {
	return result == TurnDone || result == TurnInterrupted || result == TurnEffectsUnknown
}

// finishesCommand reports whether a command may be finished with this result; a compact command
// finishes with TurnCompact.
func (result TurnResult) finishesCommand() bool {
	return result.EndsTurn() || result == TurnCompact
}

// Command is an admitted session command and its durable execution status.
type Command struct {
	ID      string
	Payload []byte
	Outcome samplerpb.CommandOutcome
}

// RemoteProcess retains unread output until the model consumes it.
type RemoteProcess struct {
	ID             string
	ConversationID string
	Generation     int
	AfterSequence  *uint64
	Status         executionstate.ProcessStatus
	TTY            bool
	ExitCode       *int
	// BufferedOutput is the retained head and tail of unread output; OmittedBytes were dropped
	// between them.
	BufferedOutput []byte
	OmittedBytes   int
	// ModelSessionID is the unified exec session number the model uses; absent for setup.
	ModelSessionID *int
}

// LiveCell is a JavaScript cell whose result has not yet been durably recorded.
type LiveCell struct {
	ID             string
	ConversationID string
	Generation     int
	Status         executionstate.CellStatus
}

// ExecutionState is the set of remote handles whose effects may still be live.
type ExecutionState struct {
	Cells     []LiveCell
	Processes []ExecutionProcess
}

// ExecutionProcess is the handle metadata needed to schedule or snapshot a live process. Call
// Process when unread output, sequence state or ownership metadata is needed.
type ExecutionProcess struct {
	ID             string
	Status         executionstate.ProcessStatus
	TTY            bool
	ExitCode       *int
	ModelSessionID *int
}

type LostOwnershipError struct{ Reason string }

func (e *LostOwnershipError) Error() string {
	if e.Reason == "" {
		return "sampler generation is stale or expired"
	}
	return e.Reason
}

type InterruptPendingError struct{}

func (InterruptPendingError) Error() string {
	return "an interrupt is pending; the next dispatch is blocked"
}

var (
	ErrConflict  = errors.New("resource conflicts with an existing request")
	ErrForbidden = errors.New("resource belongs to another account")
)

// Dispatch evidence exposes the authorized execution handle, not private content IDs.
func (request IntentPayload) cellRequest() *intentrecord.CellRequest {
	return &intentrecord.CellRequest{Call: request.Call.Proto(), Dispatched: request.Dispatched}
}

func (request IntentPayload) dispatchEvidence(id string) any {
	if request.Kind == PendingIntentCell {
		return request.cellRequest()
	}
	if request.ProviderRequest == nil {
		return request
	}
	body := request.ProviderRequest
	return map[string]any{"kind": request.Kind, "request_id": id, "api": body.API, "connection": body.Connection, "provider_model": body.ProviderModel, "url": body.URL, "headers": providerRequestHeadersWithoutAuthentication(body.allHeaders())}
}
