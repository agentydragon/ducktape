package sessionstore

import (
	"bytes"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"time"

	eventpb "github.com/agentydragon/ducktape/agentplane/proto/event"
	"github.com/agentydragon/ducktape/agentplane/protosettings/backoff"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/intentrecord"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/jsonwire"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/sqlcdb"
	"github.com/agentydragon/ducktape/agentplane/sampler/protocol"
	"github.com/google/uuid"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"
)

func (policy ProviderAttemptPolicy) validate() error {
	if policy.Budget <= 0 || policy.Budget > math.MaxInt16 || policy.Lease <= 0 {
		return protocol.ErrInvalid
	}
	return nil
}

// providerRetryPolicy is the transient provider retry policy. Transient retries continue until
// window has elapsed since the step's first transient failure, and while backoff allows another
// attempt; a zero window disables them.
type providerRetryPolicy struct {
	backoff backoff.Backoff
	window  time.Duration
}

// delay is the backoff after the given failed attempt (counting from 1), raised to the provider's
// hint and capped at the backoff's maximum.
func (p providerRetryPolicy) delay(attempt int, hint time.Duration) time.Duration {
	delay, _ := p.backoff.Attempt(attempt - 1)
	return min(max(delay, hint), p.backoff.Max)
}

// allows reports whether a transient failure of the given attempt may be retried.
func (p providerRetryPolicy) allows(attempt int) bool {
	_, ok := p.backoff.Attempt(attempt - 1)
	return ok
}

func validateProviderFailure(failure ProviderAttemptFailure) error {
	if failure.Reason == "" || len(failure.Reason) > 4096 {
		return protocol.ErrInvalid
	}
	switch failure.Class {
	case ProviderAttemptTransient:
		if failure.RetryHint < 0 {
			return protocol.ErrInvalid
		}
	case ProviderAttemptPermanent, ProviderAttemptInterrupted, ProviderAttemptDraining:
		if failure.RetryHint != 0 {
			return protocol.ErrInvalid
		}
	default:
		return protocol.ErrInvalid
	}
	return nil
}

func (s *Store) ProviderSteeringReplacement(ctx context.Context, intentID string) (bool, error) {
	return sqlcdb.New(s.db).ProviderSteeringReplacement(ctx, intentID)
}

// SteerProviderAttempt settles a cut sampling request, or supersedes the exact
// transient predecessor while it is waiting to retry. Neither consumes a retry.
func (s *Store) SteerProviderAttempt(ctx context.Context, owner Owner, intentID string, duringRetryWait bool, usage [][]byte) error {
	return s.transaction(ctx, "sampler.steer_provider_attempt", func(ctx context.Context, tx *sql.Tx) error {
		conversation, err := lockOwnerHeader(ctx, tx, owner)
		if err != nil {
			return err
		}
		if err := checkInterrupt(ctx, tx, owner); err != nil {
			return err
		}
		session, err := sessionForConversation(ctx, tx, conversation.ID)
		if err != nil {
			return err
		}
		q := sqlcdb.New(tx)
		if duringRetryWait {
			if conversation.Pending != nil || session.ActiveTurn == nil || session.ActiveCommand == nil {
				return protocol.ErrPrecondition
			}
			frontier, err := q.LockAbandonedProviderFrontier(ctx, intentID, owner.ConversationID)
			if err != nil {
				return err
			}
			if PendingIntentKind(frontier.Kind) != PendingIntentSampling || frontier.FailureClass != string(ProviderAttemptTransient) ||
				!frontier.CommandID.Valid || frontier.CommandID.String != *session.ActiveCommand || frontier.AttemptNo >= frontier.Budget {
				return protocol.ErrPrecondition
			}
			if err := q.ClearProviderRetry(ctx, intentID); err != nil {
				return err
			}
		} else if !pendingMatches(conversation.Pending, intentID, PendingIntentSampling) {
			return protocol.ErrPrecondition
		}
		result := &intentrecord.ProviderResult{Outcome: &intentrecord.ProviderResult_Steered{Steered: &intentrecord.ProviderSteered{
			DuringRetryWait: duringRetryWait, Usage: usage,
		}}}
		if err := writeProviderIntentResult(ctx, tx, intentID, result, duringRetryWait); err != nil {
			return err
		}
		if _, err := s.recordEvidenceWithSources(ctx, tx, conversation, session, intentID, IntentSampling.progressKind(), eventpb.ExecutionProgress_PHASE_ABANDONED, result); err != nil {
			return err
		}
		if duringRetryWait {
			return nil
		}
		if err := deleteSamplingRecoveryProjection(ctx, tx, intentID); err != nil {
			return err
		}
		conversation.Pending = nil
		return persistConversationStatus(ctx, tx, conversation)
	})
}

// insertProviderAttempt begins an attempt. A retry passes reuseRecipe to share its predecessor's recipe, and no
// requestWire; every other attempt records request as a new recipe.
func insertProviderAttempt(ctx context.Context, tx *sql.Tx, id string, owner Owner, kind PendingIntentKind, requestWire []byte, request *ProviderRequest, session *Session,
	policy ProviderAttemptPolicy, previous *ProviderAttempt, reuseRecipe bool,
) error {
	stepID, number := id, 1
	var previousID *string
	if previous != nil {
		stepID, number = previous.StepID, previous.Number+1
		previousID = &previous.IntentID
	}
	if err := policy.validate(); err != nil || number <= 0 || number > policy.Budget {
		return protocol.ErrInvalid
	}
	params := sqlcdb.BeginProviderAttemptParams{
		IntentID: id, ConversationID: owner.ConversationID, Generation: int32(owner.Generation), Kind: string(kind), Input: requestWire,
		StepID: stepID, Attempt: int16(number), Budget: int16(policy.Budget), LeaseSeconds: policy.Lease.Seconds(),
		Predecessor: previousID, CommandID: session.ActiveCommand, PrefixIds: []string{}, SuffixIds: []string{}, ReuseRecipe: reuseRecipe,
	}
	if request != nil {
		api, profile, projection := string(request.API), string(request.ProfileID), string(request.ProjectionKey)
		params.ContextID, params.ProfileID = optionalID(request.ContextID), &profile
		params.SourceContextID, params.ProjectionKey = optionalID(request.SourceContextID), &projection
		params.PrefixIds, params.SuffixIds = contentIDArray(request.PrefixIDs), contentIDArray(request.SuffixIDs)
		params.RouteApi, params.RouteConnection, params.RouteModel, params.RouteURL = &api, &request.Connection, &request.ProviderModel, &request.URL
		if condition := request.RetryCondition; condition != nil {
			params.RetryContextID, params.RetryPendingEffort = &condition.ContextID, condition.PendingEffort
		}
	}
	return sqlcdb.New(tx).BeginProviderAttempt(ctx, params)
}

func requireLiveProviderAttempt(ctx context.Context, tx *sql.Tx, intentID string) error {
	q := sqlcdb.New(tx)
	leaseUntil, err := q.LockProviderAttemptLease(ctx, intentID)
	if errors.Is(err, sql.ErrNoRows) {
		return protocol.ErrPrecondition
	}
	if err != nil {
		return err
	}
	live, err := q.LeaseLive(ctx, leaseUntil)
	if err != nil {
		return err
	}
	if !live {
		return protocol.ErrPrecondition
	}
	return nil
}

// settleProviderIntent settles an unresolved sampling or compaction intent.
func settleProviderIntent(ctx context.Context, tx *sql.Tx, intentID string, result *intentrecord.ProviderResult) error {
	return writeProviderIntentResult(ctx, tx, intentID, result, false)
}

// writeProviderIntentResult stores result with the attempt columns that retries and readback read from it.
func writeProviderIntentResult(ctx context.Context, tx *sql.Tx, intentID string, result *intentrecord.ProviderResult, overwrite bool) error {
	wire, err := proto.MarshalOptions{Deterministic: true}.Marshal(result)
	if err != nil {
		return err
	}
	params := sqlcdb.SettleProviderIntentParams{Result: wire, IntentID: intentID, Overwrite: overwrite}
	var status IntentResultStatus
	switch outcome := result.GetOutcome().(type) {
	case *intentrecord.ProviderResult_Responses, *intentrecord.ProviderResult_Anthropic, *intentrecord.ProviderResult_ChatCompletions:
	case *intentrecord.ProviderResult_Rejected:
		status = IntentResultRejected
	case *intentrecord.ProviderResult_Interrupted:
		status = IntentResultInterrupted
	case *intentrecord.ProviderResult_Steered:
		status = IntentResultSteered
	case *intentrecord.ProviderResult_Abandoned:
		status = IntentResultAbandoned
		abandoned := outcome.Abandoned
		if abandoned.FailureClass != intentrecord.ProviderFailureClass_PROVIDER_FAILURE_CLASS_UNSPECIFIED {
			class, err := failureClassOf(abandoned.FailureClass)
			if err != nil {
				return err
			}
			params.FailureClass = new(string(class))
		}
		if abandoned.RetrySuppression != intentrecord.ProviderRetrySuppression_PROVIDER_RETRY_SUPPRESSION_UNSPECIFIED {
			suppression, err := retrySuppressionOf(abandoned.RetrySuppression)
			if err != nil {
				return err
			}
			params.RetrySuppression, params.HasRetrySuppression = new(string(suppression)), true
		}
		if abandoned.CapacityRetryUntil != nil {
			params.CapacityRetryUntil = new(abandoned.CapacityRetryUntil.AsTime())
		}
	default:
		return fmt.Errorf("provider result has no outcome %T", outcome)
	}
	if status != "" {
		params.ResultStatus, params.HasResultStatus = new(string(status)), true
	}
	count, err := sqlcdb.New(tx).SettleProviderIntent(ctx, params)
	if err != nil {
		return err
	}
	if count != 1 {
		return protocol.ErrPrecondition
	}
	return nil
}

var (
	failureClasses = map[ProviderAttemptFailureClass]intentrecord.ProviderFailureClass{
		ProviderAttemptTransient:   intentrecord.ProviderFailureClass_PROVIDER_FAILURE_CLASS_TRANSIENT,
		ProviderAttemptPermanent:   intentrecord.ProviderFailureClass_PROVIDER_FAILURE_CLASS_PERMANENT,
		ProviderAttemptInterrupted: intentrecord.ProviderFailureClass_PROVIDER_FAILURE_CLASS_INTERRUPTED,
		ProviderAttemptDraining:    intentrecord.ProviderFailureClass_PROVIDER_FAILURE_CLASS_DRAINING,
	}
	retrySuppressions = map[ProviderRetrySuppression]intentrecord.ProviderRetrySuppression{
		ProviderRetrySuppressionHostLoss:    intentrecord.ProviderRetrySuppression_PROVIDER_RETRY_SUPPRESSION_HOST_LOSS,
		ProviderRetrySuppressionInterrupted: intentrecord.ProviderRetrySuppression_PROVIDER_RETRY_SUPPRESSION_INTERRUPTED,
	}
)

func failureClassOf(class intentrecord.ProviderFailureClass) (ProviderAttemptFailureClass, error) {
	for name, value := range failureClasses {
		if value == class {
			return name, nil
		}
	}
	return "", fmt.Errorf("unknown provider failure class %v", class)
}

func retrySuppressionOf(suppression intentrecord.ProviderRetrySuppression) (ProviderRetrySuppression, error) {
	for name, value := range retrySuppressions {
		if value == suppression {
			return name, nil
		}
	}
	return "", fmt.Errorf("unknown provider retry suppression %v", suppression)
}

// providerAttemptResult decodes a provider attempt reader's row; every reader selects the columns of
// CurrentProviderAttempt in sqlcdb/provider.sql.
func providerAttemptResult(ctx context.Context, q *sqlcdb.Queries, row sqlcdb.CurrentProviderAttemptRow, err error) (*ProviderAttempt, IntentPayload, error) {
	if err != nil {
		return nil, IntentPayload{}, err
	}
	attempt := ProviderAttempt{
		IntentID: row.IntentID, StepID: row.StepID, PreviousID: row.PredecessorID, CommandID: row.CommandID,
		Kind: PendingIntentKind(row.Kind), FailureClass: ProviderAttemptFailureClass(row.FailureClass), Number: int(row.AttemptNo),
		Budget: int(row.Budget), Generation: int(row.Generation), Expired: row.Expired,
		RetryIn: time.Duration(row.RetryInSeconds * float64(time.Second)), Retryable: row.Retryable, Ready: row.Ready,
		RetrySuppressed: ProviderRetrySuppression(row.RetrySuppression),
	}
	request, err := loadProviderIntentRequest(ctx, q, attempt.Kind, row.StepID, optionalID(row.RecipeID))
	if err != nil {
		return nil, IntentPayload{}, err
	}
	if (attempt.FailureClass != "" || attempt.RetrySuppressed != "") && row.ResultProto != nil {
		result := &intentrecord.ProviderResult{}
		if err := proto.Unmarshal(row.ResultProto, result); err != nil {
			return nil, IntentPayload{}, fmt.Errorf("decode stored provider result: %w", err)
		}
		attempt.FailureReason = result.GetAbandoned().GetFailureReason()
		attempt.CutOnInput = result.GetAbandoned().GetCutOnInput()
	}
	attempt.ProviderRequest = request.ProviderRequest
	return &attempt, request, nil
}

func sameJSONValue(left, right []byte) bool {
	leftCanonical, err := jsonwire.Canonical(left)
	if err != nil {
		return false
	}
	rightCanonical, err := jsonwire.Canonical(right)
	return err == nil && bytes.Equal(leftCanonical, rightCanonical)
}

// ProviderAdvanceState is the lightweight, owner-fenced state needed before a normal
// Session advance can load its retained conversation. A live cell is unusable when
// the runtime is unavailable or the cell belongs to another owner generation.
type ProviderAdvanceState struct {
	API                        protocol.APIStyle
	Stopped                    bool
	Pending                    *PendingIntent
	Current                    *ProviderAttempt
	Frontier                   *ProviderAttempt
	LiveCellsPresent           bool
	LiveCellGenerationMismatch bool
	Attribution                protocol.SessionAttribution
	// Queue presence is advisory. Only the drain transactions may apply input.
	NotificationsQueued bool
	CommandsQueued      bool
}

// CheckLiveCells preserves the host-availability and generation checks used by CheckLiveCells
// without loading every execution handle into memory.
func (state *ProviderAdvanceState) CheckLiveCells(runtimeAvailable bool) error {
	if state.LiveCellsPresent && (!runtimeAvailable || state.LiveCellGenerationMismatch) {
		return &protocol.UnknownEffectError{Reason: "live JavaScript cell lost its host; automatic replay and V8 recovery are unsafe"}
	}
	return nil
}

// ProviderAdvanceReadError marks failures reading a pending provider attempt or recovery
// frontier. The runtime defers these failures so it does not settle unrelated work.
type ProviderAdvanceReadError struct{ Cause error }

func (e *ProviderAdvanceReadError) Error() string { return e.Cause.Error() }
func (e *ProviderAdvanceReadError) Unwrap() error { return e.Cause }

// ProviderAdvanceState reads the provider attempt, recovery frontier, and live-cell
// host check under one owner-fenced transaction. It reads only the conversation and
// Session headers; callers load the retained context only when they need to advance.
func (s *Store) ProviderAdvanceState(ctx context.Context, owner Owner, sessionID string) (*ProviderAdvanceState, error) {
	var state ProviderAdvanceState
	err := s.transaction(ctx, "sampler.provider_advance_state", func(ctx context.Context, tx *sql.Tx) error {
		conversation, err := lockOwnerHeader(ctx, tx, owner)
		if err != nil {
			return err
		}
		return state.read(ctx, tx, owner, sessionID, conversation)
	})
	return &state, err
}

// Advance contains the decision inputs for one subscribed turn step. Interrupts
// take priority over recovery. Only an ordinary step needs the retained contexts.
type Advance struct {
	ProviderAdvanceState
	Interrupts   []string
	Conversation *Conversation
}

// ReadAdvance holds the conversation fence across the interrupt probe, recovery
// checks and context read. Every eventual dispatch still checks interrupts and
// pending work again under its own fence.
func (s *Store) ReadAdvance(ctx context.Context, owner Owner, sessionID string, runtimeAvailable bool) (*Advance, error) {
	var step Advance
	err := s.transaction(ctx, "sampler.read_advance", func(ctx context.Context, tx *sql.Tx) error {
		conversation, err := lockOwnerWithContextRefs(ctx, tx, owner)
		if err != nil {
			return err
		}
		step.Interrupts, err = pendingInterrupts(ctx, tx, owner)
		if err != nil || len(step.Interrupts) != 0 {
			step.Pending = conversation.Pending
			return err
		}
		if err := step.read(ctx, tx, owner, sessionID, conversation); err != nil {
			return err
		}
		// A retry must first pass its own eligibility checks. Abandonment can
		// change the persisted state before recovery reads its context.
		if step.Pending != nil || step.Stopped || step.Frontier != nil || step.CheckLiveCells(runtimeAvailable) != nil {
			return nil
		}
		if err := loadConversationItems(ctx, tx, conversation); err != nil {
			return err
		}
		step.Conversation = conversation
		return nil
	})
	return &step, err
}

func (state *ProviderAdvanceState) read(ctx context.Context, tx *sql.Tx, owner Owner, sessionID string, conversation *Conversation) error {
	if err := flushPendingJournalBeforeSessionRead(ctx, tx, sessionID); err != nil {
		return &ProviderAdvanceReadError{Cause: err}
	}
	locked, err := sqlcdb.New(tx).LockProviderSessionState(ctx, sessionID)
	if errors.Is(err, sql.ErrNoRows) {
		return &ProviderAdvanceReadError{Cause: protocol.ErrMissing}
	}
	if err != nil {
		return &ProviderAdvanceReadError{Cause: err}
	}
	if locked.ConversationID != owner.ConversationID {
		return protocol.ErrPrecondition
	}
	return state.readLocked(ctx, tx, owner, sessionID, conversation, locked.ActiveCommand, locked.ActiveTurn, locked.Blocked)
}

// readLocked also serves tool settlement, which already holds both row locks
// and must keep its result and the new dispatch in one pending journal batch.
func (state *ProviderAdvanceState) readLocked(ctx context.Context, tx *sql.Tx, owner Owner, sessionID string, conversation *Conversation,
	activeCommand, activeTurn sql.NullString, sessionBlocked bool,
) error {
	var err error
	state.Attribution = providerAttribution(sessionID, activeTurn)
	state.API, state.Stopped = conversation.API, conversation.Stopped
	state.Pending = conversation.Pending

	if conversation.Pending != nil && (conversation.Pending.Kind == PendingIntentSampling || conversation.Pending.Kind == PendingIntentCompaction) {
		state.Current, err = scanCurrentProviderAttempt(ctx, tx, owner, conversation.Pending)
		if err != nil {
			return &ProviderAdvanceReadError{Cause: err}
		}
	}
	state.Frontier, err = scanProviderRecoveryFrontier(ctx, tx, owner, sessionID, activeCommand, sessionBlocked, conversation.Pending, state.Stopped)
	if err != nil {
		return &ProviderAdvanceReadError{Cause: err}
	}
	flags, err := sqlcdb.New(tx).ProviderAdvanceFlags(ctx, sqlcdb.ProviderAdvanceFlagsParams{
		ConversationID: owner.ConversationID, Generation: int32(owner.Generation), SessionID: sessionID,
		ActiveCommand: optionalString(activeCommand), AcceptedOutcome: acceptedOutcome,
	})
	state.LiveCellsPresent, state.LiveCellGenerationMismatch = flags.LiveCellsPresent, flags.LiveCellGenerationMismatch
	state.NotificationsQueued, state.CommandsQueued = flags.NotificationsQueued, flags.CommandsQueued
	return err
}

func scanCurrentProviderAttempt(ctx context.Context, tx *sql.Tx, owner Owner, pending *PendingIntent) (*ProviderAttempt, error) {
	q := sqlcdb.New(tx)
	row, err := q.CurrentProviderAttempt(ctx, pending.ID, owner.ConversationID, string(pending.Kind))
	attempt, _, err := providerAttemptResult(ctx, q, row, err)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, protocol.ErrPrecondition
	}
	return attempt, err
}

func scanProviderRecoveryFrontier(ctx context.Context, tx *sql.Tx, owner Owner, sessionID string, activeCommand sql.NullString,
	sessionBlocked bool, pending *PendingIntent, stopped bool,
) (*ProviderAttempt, error) {
	if pending != nil || stopped || sessionBlocked || !activeCommand.Valid {
		return nil, nil
	}
	q := sqlcdb.New(tx)
	row, err := q.ProviderRecoveryFrontier(ctx, sqlcdb.ProviderRecoveryFrontierParams{
		ConversationID: owner.ConversationID, CommandID: activeCommand.String, Generation: int32(owner.Generation), SessionID: sessionID,
		AcceptedOutcome: acceptedOutcome,
	})
	attempt, _, err := providerAttemptResult(ctx, q, sqlcdb.CurrentProviderAttemptRow(row), err)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	return attempt, err
}

// CurrentProviderAttempt exposes the exact pending sampling/compaction intent, including its
// originating generation and a PostgreSQL-clock expiry observation. A current Session owner may
// abandon an unresolved older-generation attempt, but only the original generation can renew or
// finish it.
func (s *Store) CurrentProviderAttempt(ctx context.Context, owner Owner, sessionID string) (*ProviderAttempt, error) {
	var attempt *ProviderAttempt
	err := s.transaction(ctx, "sampler.current_provider_attempt", func(ctx context.Context, tx *sql.Tx) error {
		conversation, err := lockOwnerHeader(ctx, tx, owner)
		if err != nil {
			return err
		}
		if conversation.Pending == nil || (conversation.Pending.Kind != PendingIntentSampling && conversation.Pending.Kind != PendingIntentCompaction) {
			return nil
		}
		session, err := lockProviderSession(ctx, tx, owner, sessionID)
		if err != nil {
			return err
		}
		if session == nil {
			return protocol.ErrPrecondition
		}
		attempt, err = scanCurrentProviderAttempt(ctx, tx, owner, conversation.Pending)
		return err
	})
	return attempt, err
}

// ProviderCall returns the logical step and the dispatch's attempt number within it.
// A host-loss successor can carry a new recipe under the same step.
func (s *Store) ProviderCall(ctx context.Context, intentID string) (stepID string, attemptNo int, err error) {
	err = s.transaction(ctx, "sampler.provider_call", func(ctx context.Context, tx *sql.Tx) error {
		call, err := sqlcdb.New(tx).ProviderCall(ctx, intentID)
		stepID, attemptNo = call.StepID, int(call.AttemptNo)
		return err
	})
	return stepID, attemptNo, err
}

// ProviderRecoveryFrontier returns the terminal explicit provider-abandon frontier belonging to
// the still-accepted original command, including whether another attempt is allowed and its
// DB-clock readiness. RetrySuppressed describes an interrupted or host-lost frontier; the latter
// requires a new model-visible context and cannot reuse its frozen request. An expired attempt
// never transfers Session ownership or makes a retry due.
func (s *Store) ProviderRecoveryFrontier(ctx context.Context, owner Owner, sessionID string) (*ProviderAttempt, error) {
	var attempt *ProviderAttempt
	err := s.transaction(ctx, "sampler.provider_recovery_frontier", func(ctx context.Context, tx *sql.Tx) error {
		conversation, err := lockOwnerHeader(ctx, tx, owner)
		if err != nil {
			return err
		}
		session, err := lockProviderSession(ctx, tx, owner, sessionID)
		if err != nil || session == nil {
			return err
		}
		var activeCommand sql.NullString
		if session.ActiveCommand != nil {
			activeCommand = sql.NullString{String: *session.ActiveCommand, Valid: true}
		}
		attempt, err = scanProviderRecoveryFrontier(ctx, tx, owner, session.ID, activeCommand, session.Blocked, conversation.Pending, conversation.Stopped)
		return err
	})
	return attempt, err
}

// AbandonProviderAttempt settles only the exact pending provider request. Its raw provider
// observations remain untouched; sampling partial items are reconciled as ABSENT. Retry time is
// written on this predecessor, so a crash before creating its successor loses no retry work.
func (s *Store) AbandonProviderAttempt(ctx context.Context, owner Owner, intentID string, failure ProviderAttemptFailure) error {
	if err := validateProviderFailure(failure); err != nil {
		return err
	}
	return s.transaction(ctx, "sampler.abandon_provider_attempt", func(ctx context.Context, tx *sql.Tx) error {
		conversation, err := lockOwnerHeader(ctx, tx, owner)
		if err != nil {
			return err
		}
		if conversation.Pending == nil || conversation.Pending.ID != intentID ||
			(conversation.Pending.Kind != PendingIntentSampling && conversation.Pending.Kind != PendingIntentCompaction) {
			return protocol.ErrPrecondition
		}
		intent, err := intentFor(ctx, tx, intentID)
		if err != nil {
			return err
		}
		if intent.ConversationID != owner.ConversationID || IntentKind(conversation.Pending.Kind) != intent.Kind {
			return protocol.ErrPrecondition
		}
		session, err := sessionForConversation(ctx, tx, conversation.ID)
		if err != nil {
			return err
		}
		q := sqlcdb.New(tx)
		locked, err := q.LockAbandonableProviderAttempt(ctx, intentID)
		if errors.Is(err, sql.ErrNoRows) {
			return protocol.ErrPrecondition
		}
		if err != nil {
			return err
		}
		stepID, attemptNo, budget, commandID := locked.StepID, int(locked.AttemptNo), int(locked.Budget), locked.CommandID
		request, err := loadProviderIntentRequest(ctx, q, PendingIntentKind(locked.Kind), stepID, optionalID(locked.RecipeID))
		if err != nil {
			return err
		}
		frozenRequest := request.ProviderRequest != nil && request.RetryCondition != nil
		abandoned := &intentrecord.ProviderAbandoned{
			FailureClass: failureClasses[failure.Class], FailureReason: failure.Reason, CutOnInput: failure.CutOnInput,
		}
		// Pin one deadline for all transient failures across replica changes. Grant only
		// the next attempt, so expiry stops retries even when the old attempt budget was larger.
		window := s.providerRetry.window
		if failure.Class == ProviderAttemptTransient && window == 0 {
			budget = attemptNo
		}
		if failure.Class == ProviderAttemptTransient && window > 0 && frozenRequest {
			pinned, err := q.CapacityRetryDeadline(ctx, stepID, window.Seconds())
			if err != nil {
				return err
			}
			deadline, now := pinned.Deadline, pinned.Now
			abandoned.CapacityRetryUntil = timestamppb.New(deadline)
			if now.Before(deadline) && attemptNo < math.MaxInt16 && s.providerRetry.allows(attemptNo) {
				budget = max(budget, attemptNo+1)
			} else {
				budget = attemptNo
			}
		}
		result := &intentrecord.ProviderResult{Outcome: &intentrecord.ProviderResult_Abandoned{Abandoned: abandoned}}
		if err := settleProviderIntent(ctx, tx, intentID, result); err != nil {
			return err
		}
		if failure.Class == ProviderAttemptTransient {
			if err := q.SetStepBudget(ctx, int16(budget), stepID); err != nil {
				return err
			}
		}
		if failure.Class == ProviderAttemptTransient && attemptNo < budget && frozenRequest && commandID.Valid && session.ActiveCommand != nil && commandID.String == *session.ActiveCommand {
			delay := s.providerRetry.delay(attemptNo, failure.RetryHint)
			if err := q.ScheduleProviderRetry(ctx, delay.Seconds(), intentID); err != nil {
				return err
			}
			slog.InfoContext(ctx, "transient provider failure", "session_id", session.ID, "attempt", attemptNo,
				"retry_delay", delay, "retry_window", window)
		}
		// The sampler's own drain says nothing about the provider: grant the drained attempt's
		// replacement so a rollout cannot spend the step's budget.
		if failure.Class == ProviderAttemptDraining && attemptNo < math.MaxInt16 && budget <= attemptNo {
			if err := q.SetStepBudget(ctx, int16(attemptNo+1), stepID); err != nil {
				return err
			}
		}
		abandonedSources, err := s.recordEvidenceWithSources(ctx, tx, conversation, session, intentID, intent.Kind.progressKind(), eventpb.ExecutionProgress_PHASE_ABANDONED, result)
		if err != nil {
			return err
		}
		if intent.Kind == IntentSampling {
			reconciliation, err := samplingReconciliation(ctx, tx, session, intentID)
			if err != nil {
				return err
			}
			reconciliation.SourceSequences = append(reconciliation.SourceSequences, abandonedSources...)
			if _, err := s.appendEvent(ctx, tx, session, reconciliation); err != nil {
				return err
			}
			if err := deleteSamplingRecoveryProjection(ctx, tx, intentID); err != nil {
				return err
			}
		}
		conversation.Pending = nil
		return persistConversationStatus(ctx, tx, conversation)
	})
}

func lockProviderResumption(ctx context.Context, tx *sql.Tx, owner Owner, kind PendingIntentKind, original protocol.Context) (*Conversation, error) {
	conversation, err := lockOwner(ctx, tx, owner)
	if err != nil {
		return nil, err
	}
	if conversation.Pending != nil || conversation.Stopped {
		return nil, protocol.ErrPrecondition
	}
	if err := checkInterrupt(ctx, tx, owner); err != nil {
		return nil, err
	}
	if kind == PendingIntentCompaction && !sameCompactionSource(conversation.Context(), original) {
		return nil, protocol.ErrPrecondition
	}
	return conversation, nil
}

func requireResumableProviderCommand(ctx context.Context, tx *sql.Tx, session *Session) error {
	if session.ActiveCommand == nil || session.Blocked {
		return protocol.ErrPrecondition
	}
	accepted, err := commandAccepted(ctx, tx, session.ID, *session.ActiveCommand)
	if err != nil {
		return err
	}
	if !accepted {
		return protocol.ErrPrecondition
	}
	return nil
}

func (s *Store) beginProviderRetry(ctx context.Context, owner Owner, previousIntentID string, original protocol.Context, kind PendingIntentKind,
	policy ProviderAttemptPolicy,
) (string, []byte, error) {
	if policy.validate() != nil || (kind != PendingIntentSampling && kind != PendingIntentCompaction) {
		return "", nil, protocol.ErrInvalid
	}
	id := uuid.NewString()
	var request IntentPayload
	err := s.transaction(ctx, "sampler.begin_provider_retry", func(ctx context.Context, tx *sql.Tx) error {
		conversation, err := lockProviderResumption(ctx, tx, owner, kind, original)
		if err != nil {
			return err
		}
		session, err := sessionForConversation(ctx, tx, owner.ConversationID)
		if err != nil {
			return err
		}
		if err := requireResumableProviderCommand(ctx, tx, session); err != nil {
			return err
		}
		var predecessor *ProviderAttempt
		q := sqlcdb.New(tx)
		row, err := q.LockDueProviderRetry(ctx, previousIntentID, owner.ConversationID, *session.ActiveCommand)
		predecessor, request, err = providerAttemptResult(ctx, q, sqlcdb.CurrentProviderAttemptRow(row), err)
		if errors.Is(err, sql.ErrNoRows) {
			return protocol.ErrPrecondition
		}
		if err != nil {
			return err
		}
		if predecessor.Kind != kind || predecessor.Budget != policy.Budget {
			return protocol.ErrPrecondition
		}
		if request.Kind != kind || request.ProviderRequest == nil || request.API != conversation.API {
			return protocol.ErrPrecondition
		}
		recorded, current := request.RetryCondition, conversation.retryCondition()
		if recorded == nil || !recorded.sameState(current) {
			return fmt.Errorf("provider retry source context changed: %w", protocol.ErrPrecondition)
		}
		if recorded.ContextID != current.ContextID {
			if kind != PendingIntentSampling {
				return fmt.Errorf("compaction retry source context changed: %w", protocol.ErrPrecondition)
			}
			same, err := sameNativeContextRefs(newContentDB(ctx, tx), recorded.ContextID, current.ContextID)
			if err != nil {
				return err
			}
			if !same {
				return fmt.Errorf("sampling retry native context changed: %w", protocol.ErrPrecondition)
			}
		}
		if err := insertProviderAttempt(ctx, tx, id, owner, kind, nil, request.ProviderRequest, session, policy, predecessor, true); err != nil {
			return err
		}
		return s.publishIntent(ctx, tx, conversation, session, id, request)
	})
	if err != nil {
		return "", nil, err
	}
	return s.renderStartedProviderRequest(ctx, owner, id, request.ProviderRequest)
}

// BeginSamplingRetry creates a fresh intent for a due sampling frontier and returns the exact
// provider body rendered from the original immutable request recipe.
func (s *Store) BeginSamplingRetry(ctx context.Context, owner Owner, previousIntentID string, policy ProviderAttemptPolicy) (string, []byte, error) {
	return s.beginProviderRetry(ctx, owner, previousIntentID, nil, PendingIntentSampling, policy)
}

// BeginCompactionRetry preserves the original compaction context and returns its exact frozen
// provider body. It refuses if either the caller's native context or the persisted source changed.
func (s *Store) BeginCompactionRetry(ctx context.Context, owner Owner, previousIntentID string, original protocol.Context, policy ProviderAttemptPolicy) (string, []byte, error) {
	if original == nil {
		return "", nil, protocol.ErrInvalid
	}
	return s.beginProviderRetry(ctx, owner, previousIntentID, original, PendingIntentCompaction, policy)
}
