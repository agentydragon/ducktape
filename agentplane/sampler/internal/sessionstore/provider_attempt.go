package sessionstore

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"time"

	eventpb "github.com/agentydragon/ducktape/agentplane/proto/event"
	samplerpb "github.com/agentydragon/ducktape/agentplane/sampler/api/samplerpb"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/content"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/jsonwire"
	"github.com/agentydragon/ducktape/agentplane/sampler/protocol"
	"github.com/google/uuid"
)

func (policy ProviderAttemptPolicy) validate() error {
	if policy.Budget <= 0 || policy.Budget > math.MaxInt16 || policy.Lease <= 0 {
		return protocol.ErrInvalid
	}
	return nil
}

// providerRetryPolicy is the transient provider retry policy. Transient retries continue until
// window has elapsed since the step's first transient failure; zero disables them.
type providerRetryPolicy struct {
	initialBackoff, maxBackoff, window time.Duration
}

// delay doubles the initial backoff for each failed attempt, honoring the provider's hint, up to
// the cap.
func (p providerRetryPolicy) delay(attempt int, hint time.Duration) time.Duration {
	delay := p.initialBackoff
	for i := 1; i < attempt && delay < p.maxBackoff; i++ {
		delay += min(delay, p.maxBackoff-delay)
	}
	return min(max(delay, hint), p.maxBackoff)
}

// providerRetryDue holds when a transient attempt's successor may start now. Callers that act on
// it re-evaluate it under the intent's row lock.
const providerRetryDue = `COALESCE(a.failure_class,'')='transient' AND a.retry_not_before<=clock_timestamp()
	AND a.attempt_no<step.budget`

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

func insertProviderAttempt(ctx context.Context, tx *sql.Tx, id string, owner Owner, kind PendingIntentKind, requestWire string, request *ProviderRequest, session *Session,
	policy ProviderAttemptPolicy, previous *ProviderAttempt,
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
	// Take the shared cutover lock before PostgreSQL resolves the admission
	// function. A writer waiting for 0063 must use the new definition.
	if _, err := tx.ExecContext(ctx, `SELECT pg_advisory_xact_lock_shared(7241822)`); err != nil {
		return err
	}
	var contextID, profileID, sourceContextID, projectionKey any
	var prefixIDs, suffixIDs []content.ContentID
	if request != nil {
		contextID, profileID = nullableContextID(request.ContextID), request.ProfileID
		sourceContextID, projectionKey = nullableContextID(request.SourceContextID), request.ProjectionKey
		prefixIDs, suffixIDs = request.PrefixIDs, request.SuffixIDs
	}
	_, err := tx.ExecContext(ctx, `SELECT sampler_begin_provider_attempt(
		$1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,$12,$13,$14,$15,$16,$17)`,
		id, owner.ConversationID, owner.Generation, kind, requestWire, stepID, number, policy.Budget, policy.Lease.Seconds(),
		nullableString(previousID), nullableString(session.ActiveCommand), contextID, profileID, sourceContextID,
		projectionKey, contentIDArray(prefixIDs), contentIDArray(suffixIDs))
	return err
}

func requireLiveProviderAttempt(ctx context.Context, tx *sql.Tx, intentID string) error {
	var leaseUntil time.Time
	err := tx.QueryRowContext(ctx, `SELECT a.lease_until FROM sampler_provider_attempt a
		JOIN sampler_intent i ON i.id=a.intent_id
		WHERE i.id=$1 AND i.result_json IS NULL FOR UPDATE OF i`, intentID).Scan(&leaseUntil)
	if errors.Is(err, sql.ErrNoRows) {
		return protocol.ErrPrecondition
	}
	if err != nil {
		return err
	}
	var live bool
	if err := tx.QueryRowContext(ctx, `SELECT $1::timestamptz > clock_timestamp()`, leaseUntil).Scan(&live); err != nil {
		return err
	}
	if !live {
		return protocol.ErrPrecondition
	}
	return nil
}

func settleIntentResult(ctx context.Context, tx *sql.Tx, intentID string, resultWire string) error {
	return writeProviderIntentResult(ctx, tx, intentID, resultWire, false)
}

func writeProviderIntentResult(ctx context.Context, tx *sql.Tx, intentID string, resultWire string, overwrite bool) error {
	control, err := providerResultControl(resultWire)
	if err != nil {
		return err
	}
	// These statements share the owner transaction. In 0062 the view writes the
	// same underlying intent, so a single data-modifying CTE cannot update both.
	var settled string
	err = tx.QueryRowContext(ctx, `UPDATE sampler_intent SET result_json=$2::json
		WHERE id=$1 AND ($3::boolean OR result_json IS NULL) RETURNING id`, intentID, resultWire, overwrite).Scan(&settled)
	if errors.Is(err, sql.ErrNoRows) {
		return protocol.ErrPrecondition
	}
	if err != nil {
		return err
	}
	tag, err := tx.ExecContext(ctx, `UPDATE sampler_attempt_writer
		SET result_status=$2,has_result_status=$3,failure_class=$4,
			retry_suppression=$5,has_retry_suppression=$6,capacity_retry_until=$7
		WHERE intent_id=$1`, settled,
		control.status, control.hasStatus, control.failureClass, control.retrySuppression,
		control.retrySuppression != nil, control.capacityRetryUntil)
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

type providerResultFields struct {
	status             *string
	hasStatus          bool
	failureClass       *ProviderAttemptFailureClass
	retrySuppression   *ProviderRetrySuppression
	capacityRetryUntil *time.Time
}

// providerResultControl extracts the fields that affect retries and readback.
// Presence of a top-level status matters even if its value isn't a known status.
func providerResultControl(wire string) (providerResultFields, error) {
	var value any
	decoder := json.NewDecoder(bytes.NewBufferString(wire))
	decoder.UseNumber()
	var control providerResultFields
	if err := decoder.Decode(&value); err != nil {
		return control, err
	}
	switch document := value.(type) {
	case map[string]any:
		status, exists := document["status"]
		control.hasStatus = exists
		if text, ok := status.(string); ok {
			switch text {
			case "abandoned", "interrupted", "rejected":
				control.status = &text
			}
		}
		if text, ok := document["failure_class"].(string); ok {
			switch class := ProviderAttemptFailureClass(text); class {
			case ProviderAttemptTransient, ProviderAttemptPermanent, ProviderAttemptInterrupted, ProviderAttemptDraining:
				control.failureClass = &class
			}
		}
		if text, ok := document["provider_retry_suppressed"].(string); ok {
			switch suppression := ProviderRetrySuppression(text); suppression {
			case ProviderRetrySuppressionHostLoss, ProviderRetrySuppressionInterrupted:
				control.retrySuppression = &suppression
			}
		}
		if text, ok := document["capacity_retry_until"].(string); ok {
			if deadline, err := time.Parse(time.RFC3339Nano, text); err == nil {
				control.capacityRetryUntil = &deadline
			}
		}
	case []any:
		for _, item := range document {
			if item == "status" {
				control.hasStatus = true
				break
			}
		}
	}
	return control, nil
}

const providerAttemptRows = `sampler_provider_attempt a
	JOIN sampler_intent i ON i.id=a.intent_id
	JOIN sampler_model_step step ON step.step_id=a.step_id
	LEFT JOIN sampler_request_recipe r ON (r.step_id,r.recipe_id)=(a.step_id,a.recipe_id)`

const providerAttemptColumns = `a.intent_id::text,a.step_id::text,COALESCE(a.predecessor_id::text,''),
	COALESCE(step.command_id,''),step.kind,a.attempt_no,step.budget,i.generation,
	a.lease_until<=clock_timestamp(),COALESCE(a.failure_class,''),COALESCE(a.retry_suppression,''),
	(COALESCE(a.failure_class,'')='transient' AND a.retry_not_before IS NOT NULL AND a.attempt_no<step.budget),
	COALESCE(` + providerRetryDue + `,FALSE),
	GREATEST(COALESCE(EXTRACT(EPOCH FROM (a.retry_not_before-clock_timestamp())),0),0),
	` + intentInput + `,i.result_json`

func scanProviderAttempt(row rowScanner) (*ProviderAttempt, IntentPayload, error) {
	var attempt ProviderAttempt
	var kind, failureClass, retrySuppressed string
	var retryInSeconds float64
	var requestWire, resultWire []byte
	if err := row.Scan(&attempt.IntentID, &attempt.StepID, &attempt.PreviousID, &attempt.CommandID, &kind, &attempt.Number, &attempt.Budget,
		&attempt.Generation, &attempt.Expired, &failureClass, &retrySuppressed,
		&attempt.Retryable, &attempt.Ready, &retryInSeconds, &requestWire, &resultWire); err != nil {
		return nil, IntentPayload{}, err
	}
	attempt.Kind, attempt.FailureClass = PendingIntentKind(kind), ProviderAttemptFailureClass(failureClass)
	attempt.RetrySuppressed = ProviderRetrySuppression(retrySuppressed)
	attempt.RetryIn = time.Duration(retryInSeconds * float64(time.Second))
	var request IntentPayload
	if err := json.Unmarshal(requestWire, &request); err != nil {
		return nil, IntentPayload{}, err
	}
	if len(resultWire) != 0 && (attempt.FailureClass != "" || attempt.RetrySuppressed != "") {
		var result struct {
			FailureReason string `json:"failure_reason"`
		}
		if err := json.Unmarshal(resultWire, &result); err != nil {
			return nil, IntentPayload{}, err
		}
		attempt.FailureReason = result.FailureReason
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
	var (
		conversationID            string
		activeCommand, activeTurn sql.NullString
		sessionBlocked            bool
	)
	err := tx.QueryRowContext(ctx, `SELECT conversation_id::text,active_command,active_turn,blocked
			FROM sampler_session WHERE id=$1 FOR UPDATE`, sessionID).Scan(
		&conversationID, &activeCommand, &activeTurn, &sessionBlocked,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return &ProviderAdvanceReadError{Cause: protocol.ErrMissing}
	}
	if err != nil {
		return &ProviderAdvanceReadError{Cause: err}
	}
	if conversationID != owner.ConversationID {
		return protocol.ErrPrecondition
	}
	return state.readLocked(ctx, tx, owner, sessionID, conversation, activeCommand, activeTurn, sessionBlocked)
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
	return tx.QueryRowContext(ctx, `SELECT EXISTS(
			SELECT 1 FROM sampler_cell WHERE conversation_id=$1 AND status='live'), EXISTS(
			SELECT 1 FROM sampler_cell WHERE conversation_id=$1 AND status='live' AND generation<>$2), EXISTS(
			SELECT 1 FROM sampler_notification WHERE conversation_id=$1), EXISTS(
			SELECT 1 FROM sampler_command WHERE session_id=$3 AND id IS DISTINCT FROM $4 AND outcome=$5)`,
		owner.ConversationID, owner.Generation, sessionID, activeCommand, int32(samplerpb.CommandOutcome_COMMAND_OUTCOME_ACCEPTED)).
		Scan(&state.LiveCellsPresent, &state.LiveCellGenerationMismatch, &state.NotificationsQueued, &state.CommandsQueued)
}

func scanCurrentProviderAttempt(ctx context.Context, tx *sql.Tx, owner Owner, pending *PendingIntent) (*ProviderAttempt, error) {
	attempt, _, err := scanProviderAttempt(tx.QueryRowContext(ctx, `SELECT `+providerAttemptColumns+`
		FROM `+providerAttemptRows+` WHERE i.id=$1 AND step.conversation_id=$2 AND i.result_json IS NULL AND step.kind=$3`,
		pending.ID, owner.ConversationID, string(pending.Kind)))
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
	attempt, _, err := scanProviderAttempt(tx.QueryRowContext(ctx, `SELECT `+providerAttemptColumns+`
		FROM `+providerAttemptRows+` WHERE step.conversation_id=$1 AND step.command_id=$2
			AND a.result_status='abandoned'
			AND (a.failure_class IS NOT NULL OR a.retry_suppression='host_loss')
			AND NOT EXISTS(SELECT 1 FROM sampler_provider_attempt n WHERE n.predecessor_id=a.intent_id)
			AND NOT EXISTS(SELECT 1 FROM sampler_interrupt WHERE conversation_id=$1 AND generation=$3 AND result_json IS NULL)
			AND EXISTS(SELECT 1 FROM sampler_command WHERE session_id=$4 AND id=$2 AND outcome=$5)
		ORDER BY i.id LIMIT 1`, owner.ConversationID, activeCommand.String, owner.Generation, sessionID, samplerpb.CommandOutcome_COMMAND_OUTCOME_ACCEPTED))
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
		return tx.QueryRowContext(ctx, `SELECT step_id::text,attempt_no FROM sampler_provider_attempt WHERE intent_id=$1`, intentID).Scan(&stepID, &attemptNo)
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
		var attemptNo, budget int
		var stepID string
		var commandID sql.NullString
		var requestWire []byte
		if err := tx.QueryRowContext(ctx, `SELECT a.step_id,a.attempt_no,step.budget,step.command_id,`+intentInput+`
			FROM `+providerAttemptRows+` WHERE i.id=$1 AND i.result_json IS NULL FOR UPDATE OF i`, intentID).Scan(&stepID, &attemptNo, &budget, &commandID, &requestWire); err != nil {
			if errors.Is(err, sql.ErrNoRows) {
				return protocol.ErrPrecondition
			}
			return err
		}
		var request IntentPayload
		if err := json.Unmarshal(requestWire, &request); err != nil {
			return err
		}
		frozenRequest := request.ProviderRequest != nil && request.SourceNativeContextID != "" && len(request.SourceControl) != 0
		abandoned := map[string]any{
			"status": IntentResultAbandoned, "provider_completion_unknown": true,
			"output_committed": false, "automatic_replay": false,
			"failure_class": failure.Class, "failure_reason": failure.Reason,
		}
		// Pin one deadline for all transient failures across replica changes. Grant only
		// the next attempt, so expiry stops retries even when the old attempt budget was larger.
		window := s.providerRetry.window
		if failure.Class == ProviderAttemptTransient && window == 0 {
			budget = attemptNo
		}
		if failure.Class == ProviderAttemptTransient && window > 0 && frozenRequest {
			var deadline, now time.Time
			err := tx.QueryRowContext(ctx, `SELECT COALESCE(
                (SELECT capacity_retry_until FROM sampler_provider_attempt
                    WHERE step_id=$1 AND capacity_retry_until IS NOT NULL
                    ORDER BY attempt_no LIMIT 1),
                statement_timestamp()+make_interval(secs=>$2)), statement_timestamp()`,
				stepID, window.Seconds()).Scan(&deadline, &now)
			if err != nil {
				return err
			}
			abandoned["capacity_retry_until"] = deadline.UTC()
			if now.Before(deadline) && attemptNo < math.MaxInt16 {
				budget = max(budget, attemptNo+1)
			} else {
				budget = attemptNo
			}
		}
		wire, err := marshal(abandoned)
		if err != nil {
			return err
		}
		if err := settleIntentResult(ctx, tx, intentID, wire); err != nil {
			return err
		}
		if failure.Class == ProviderAttemptTransient {
			if _, err := tx.ExecContext(ctx, `UPDATE sampler_budget_writer SET budget=$2 WHERE step_id=$1`, stepID, budget); err != nil {
				return err
			}
		}
		if failure.Class == ProviderAttemptTransient && attemptNo < budget && frozenRequest && commandID.Valid && session.ActiveCommand != nil && commandID.String == *session.ActiveCommand {
			delay := s.providerRetry.delay(attemptNo, failure.RetryHint)
			_, err = tx.ExecContext(ctx, `UPDATE sampler_attempt_writer SET retry_not_before=clock_timestamp()+make_interval(secs=>$2)
				WHERE intent_id=$1`, intentID, delay.Seconds())
			if err != nil {
				return err
			}
			slog.InfoContext(ctx, "transient provider failure", "session_id", session.ID, "attempt", attemptNo,
				"retry_delay", delay, "retry_window", window)
		}
		// The sampler's own drain says nothing about the provider: grant the drained attempt's
		// replacement so a rollout cannot spend the step's budget.
		if failure.Class == ProviderAttemptDraining && attemptNo < math.MaxInt16 && budget <= attemptNo {
			if _, err := tx.ExecContext(ctx, `UPDATE sampler_budget_writer SET budget=$2 WHERE step_id=$1`, stepID, attemptNo+1); err != nil {
				return err
			}
		}
		abandonedSources, err := s.recordEvidenceWithSources(ctx, tx, conversation, session, intentID, intent.Kind.progressKind(), eventpb.ExecutionProgress_PHASE_ABANDONED, abandoned)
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
		predecessor, request, err = scanProviderAttempt(tx.QueryRowContext(ctx, `SELECT `+providerAttemptColumns+`
			FROM `+providerAttemptRows+` WHERE i.id=$1 AND step.conversation_id=$2 AND a.result_status='abandoned'
				AND `+providerRetryDue+`
				AND step.command_id=$3
				AND NOT EXISTS(SELECT 1 FROM sampler_provider_attempt n WHERE n.predecessor_id=a.intent_id)
			FOR UPDATE OF i`, previousIntentID, owner.ConversationID, *session.ActiveCommand))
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
		currentControl, err := conversation.contextControl(conversation.Context())
		if err != nil {
			return err
		}
		if request.SourceNativeContextID == "" || len(request.SourceControl) == 0 ||
			!sameJSONValue(request.SourceControl, currentControl) {
			return fmt.Errorf("provider retry source context changed: %w", protocol.ErrPrecondition)
		}
		if current := conversation.nativeContextID(); request.SourceNativeContextID != current {
			if kind != PendingIntentSampling {
				return fmt.Errorf("compaction retry source context changed: %w", protocol.ErrPrecondition)
			}
			same, err := sameNativeContextRefs(newContentDB(ctx, tx), request.SourceNativeContextID, current)
			if err != nil {
				return err
			}
			if !same {
				return fmt.Errorf("sampling retry native context changed: %w", protocol.ErrPrecondition)
			}
		}
		retryRequestWire, err := marshal(request)
		if err != nil {
			return err
		}
		if err := insertProviderAttempt(ctx, tx, id, owner, kind, retryRequestWire, request.ProviderRequest, session, policy, predecessor); err != nil {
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
