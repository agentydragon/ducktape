package dispatcher

import (
	"context"
	"errors"
	"time"

	"github.com/agentydragon/ducktape/agentplane/controlplane/session_dispatcher/internal/store"
	environmentpb "github.com/agentydragon/ducktape/agentplane/proto/environmentlifecyclepb"
	statuspb "google.golang.org/genproto/googleapis/rpc/status"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"
)

type queuedWork struct {
	id, key         string
	session         bool
	attribution     store.Attribution
	wakeFrom        *string
	wakeRequestedAt *time.Time
	wakeAssessment  *environmentpb.WakeAssessment
	otherWake       *environmentpb.WakeAssessment
}

type wakeBarrier struct {
	id         string
	session    bool
	assessment *environmentpb.WakeAssessment
}

func pendingWake(session *store.Session, commands []*store.Dispatch, generation int64) *wakeBarrier {
	if session != nil && session.State == store.SessionWaitingState && wakeBlocksOther(session.WakeAssessment, generation) {
		return &wakeBarrier{id: session.SessionID, session: true, assessment: session.WakeAssessment}
	}
	for _, command := range commands {
		if wakeBlocksOther(command.WakeAssessment, generation) {
			return &wakeBarrier{id: command.CommandID, assessment: command.WakeAssessment}
		}
	}
	return nil
}

func (barrier *wakeBarrier) other(id string, session bool) *environmentpb.WakeAssessment {
	if barrier == nil || (barrier.id == id && barrier.session == session) {
		return nil
	}
	return barrier.assessment
}

func (w *DeliveryWorker) prepareDispatch(ctx context.Context, row *store.Dispatch, environment EnvironmentSnapshot, owner store.SessionOwner) (bool, error) {
	session, err := w.Store.GetSession(ctx, row.SessionID)
	if err != nil && !errors.Is(err, store.ErrNotFound) {
		return false, err
	}
	var commands []*store.Dispatch
	if session != nil && session.State == store.SessionWaitingState && session.Placement.RequiresReadyExecutor() &&
		environment.Blocker == "environment_suspended" && environment.WakeOnSend && !environment.ManualStop {
		commands, err = w.Store.WakeCommands(ctx, row.SessionID, environment.Name, environment.UID)
		if err != nil {
			return false, err
		}
	}
	return w.prepareCommand(ctx, row, session, environment, owner, pendingWake(session, commands, environment.WakeGeneration))
}

func (w *DeliveryWorker) prepareCommand(ctx context.Context, row *store.Dispatch, session *store.Session, environment EnvironmentSnapshot, owner store.SessionOwner, barrier *wakeBarrier) (bool, error) {
	work := queuedWork{
		id: row.CommandID, key: row.SessionID, attribution: row.Attribution,
		wakeFrom: row.WakeFromIncarnation, wakeRequestedAt: row.WakeRequestedAt, wakeAssessment: row.WakeAssessment,
		otherWake: barrier.other(row.CommandID, false),
	}
	if session != nil && !session.Placement.RequiresReadyExecutor() {
		return w.prepareCentral(ctx, work, environment, owner)
	}
	return w.prepare(ctx, work, environment, owner)
}

func (w *DeliveryWorker) prepareSession(ctx context.Context, row *store.Session, environment EnvironmentSnapshot, owner store.SessionOwner) (bool, error) {
	work := queuedWork{
		id: row.SessionID, key: row.SessionID, session: true,
		attribution: row.Attribution,
		wakeFrom:    row.WakeFromIncarnation, wakeRequestedAt: row.WakeRequestedAt, wakeAssessment: row.WakeAssessment,
	}
	if !row.Placement.RequiresReadyExecutor() {
		return w.prepareCentral(ctx, work, environment, owner)
	}
	assessDownstream := environment.Blocker == "environment_suspended" && environment.WakeOnSend && !environment.ManualStop
	var commands []*store.Dispatch
	if assessDownstream {
		var err error
		commands, err = w.Store.WakeCommands(ctx, row.SessionID, environment.Name, environment.UID)
		if err != nil {
			return false, err
		}
	}
	barrier := pendingWake(row, commands, environment.WakeGeneration)
	work.otherWake = barrier.other(row.SessionID, true)
	ready, err := w.prepare(ctx, work, environment, owner)
	if err != nil || ready || !assessDownstream {
		return ready, err
	}
	current, err := w.Store.GetSession(ctx, row.SessionID)
	if err != nil || current.State != store.SessionWaitingState || !callerWakeDenied(current.WakeAssessment) {
		return false, err
	}
	if barrier != nil {
		// Cancellation does not relinquish a possibly in-flight wake.
		for _, command := range commands {
			if !barrier.session && command.CommandID == barrier.id && command.State == store.QueueState {
				_, err := w.prepareCommand(ctx, command, current, environment, owner, barrier)
				return false, err
			}
		}
		w.scheduleWakeRetry(row.SessionID, barrier.assessment)
		return false, nil
	}
	for _, command := range commands {
		if command.State != store.QueueState {
			continue
		}
		if _, err := w.prepareCommand(ctx, command, current, environment, owner, nil); err != nil {
			return false, err
		}
		result, err := w.Store.GetDispatch(ctx, command.CommandID)
		if err != nil || !callerWakeDenied(result.WakeAssessment) {
			return false, err
		}
	}
	return false, nil
}

func callerWakeDenied(assessment *environmentpb.WakeAssessment) bool {
	return assessment.GetState() == environmentpb.WakeState_WAKE_STATE_DENIED &&
		assessment.GetReason() == environmentpb.WakeReason_WAKE_REASON_CALLER_NOT_AUTHORIZED
}

// A replica's Environment inventory can lag the assessment already in PostgreSQL.
// Only a newer generation permits retrying the wake or trying another caller.
func uncertainWakePending(assessment *environmentpb.WakeAssessment, generation int64) bool {
	return assessment.GetState() == environmentpb.WakeState_WAKE_STATE_OUTCOME_UNKNOWN &&
		(assessment.TargetGeneration == nil || generation <= assessment.GetTargetGeneration())
}

func wakeBlocksOther(assessment *environmentpb.WakeAssessment, generation int64) bool {
	switch assessment.GetState() {
	case environmentpb.WakeState_WAKE_STATE_REQUESTED:
		return true
	case environmentpb.WakeState_WAKE_STATE_RATE_LIMITED:
		return assessment.GetRetryAt() == nil || time.Now().Before(assessment.GetRetryAt().AsTime())
	}
	return uncertainWakePending(assessment, generation)
}

func (w *DeliveryWorker) scheduleWakeRetry(key string, assessment *environmentpb.WakeAssessment) {
	if assessment.GetState() == environmentpb.WakeState_WAKE_STATE_RATE_LIMITED && assessment.GetRetryAt() != nil {
		if delay := time.Until(assessment.GetRetryAt().AsTime()); delay > 0 {
			w.queue.AddAfter(key, delay)
		}
	}
}

func (w *DeliveryWorker) prepareCentral(ctx context.Context, work queuedWork, environment EnvironmentSnapshot, owner store.SessionOwner) (bool, error) {
	assessment := assessmentFor(environment, work.wakeAssessment, environmentpb.WakeState_WAKE_STATE_NOT_NEEDED, 0, nil)
	if err := w.recordAssessment(ctx, work, owner, nil, assessment); err != nil {
		return false, err
	}
	if err := w.Store.ClearWakeState(ctx, work.id, owner, work.session); err != nil {
		return false, err
	}
	retry := w.retryFor(work.key)
	if delay := time.Until(retry.until); delay > 0 {
		w.queue.AddAfter(work.key, delay)
		return false, nil
	}
	return true, nil
}

func (work queuedWork) workID() string {
	if work.session {
		return "session:" + work.id
	}
	return work.id
}

func (w *DeliveryWorker) noteWaiting(ctx context.Context, work queuedWork, owner store.SessionOwner, reason string) error {
	if work.session {
		return w.Store.NoteSessionWaiting(ctx, work.id, owner, reason)
	}
	return w.Store.NoteWaiting(ctx, work.id, owner, reason)
}

func (w *DeliveryWorker) prepare(ctx context.Context, work queuedWork, environment EnvironmentSnapshot, owner store.SessionOwner) (bool, error) {
	if environment.Deleting {
		return false, w.noteWaiting(ctx, work, owner, "environment_deleted")
	}
	if environment.ManualStop && environment.Blocker == "environment_suspended" {
		assessment := assessmentFor(environment, work.wakeAssessment,
			environmentpb.WakeState_WAKE_STATE_DENIED,
			environmentpb.WakeReason_WAKE_REASON_OPERATOR_REQUESTED_STOP, nil)
		blocker := &environmentpb.DeliveryBlocker{Kind: environmentpb.DeliveryBlockerKind_DELIVERY_BLOCKER_KIND_OPERATOR_REQUESTED_STOP}
		if err := w.recordAssessment(ctx, work, owner, blocker, assessment); err != nil {
			return false, err
		}
		if err := w.Store.ClearWakeState(ctx, work.id, owner, work.session); err != nil {
			return false, err
		}
		return false, w.noteWaiting(ctx, work, owner, "environment_operator_requested_stop")
	}
	if environment.Blocker == "" {
		assessment := assessmentFor(environment, work.wakeAssessment, environmentpb.WakeState_WAKE_STATE_NOT_NEEDED, 0, nil)
		if err := w.recordAssessment(ctx, work, owner, nil, assessment); err != nil {
			return false, err
		}
		if err := w.Store.ClearWakeState(ctx, work.id, owner, work.session); err != nil {
			return false, err
		}
		if w.refusedHere(environment.UID, environment.Incarnation) {
			return false, w.noteWaiting(ctx, work, owner, "runner_refused_work")
		}
		if delay := time.Until(w.retryFor(work.key).until); delay > 0 {
			w.queue.AddAfter(work.key, delay)
			return false, nil
		}
		return true, nil
	}
	if work.wakeRequestedAt != nil || work.wakeAssessment.GetState() == environmentpb.WakeState_WAKE_STATE_REQUESTED {
		return w.waitForRequestedWake(ctx, work, owner, environment)
	}
	if environment.Blocker != "environment_suspended" {
		if err := w.recordAssessment(ctx, work, owner, nil, work.wakeAssessment); err != nil {
			return false, err
		}
		return false, w.noteWaiting(ctx, work, owner, environment.Blocker)
	}

	blocker := &environmentpb.DeliveryBlocker{Kind: environmentpb.DeliveryBlockerKind_DELIVERY_BLOCKER_KIND_ENVIRONMENT_SUSPENDED}
	if !environment.WakeOnSend {
		assessment := assessmentFor(environment, work.wakeAssessment,
			environmentpb.WakeState_WAKE_STATE_AUTOMATIC_WAKE_DISABLED, 0, nil)
		if err := w.recordAssessment(ctx, work, owner, blocker, assessment); err != nil {
			return false, err
		}
		return false, w.noteWaiting(ctx, work, owner, "automatic_wake_disabled")
	}

	if uncertainWakePending(work.wakeAssessment, environment.WakeGeneration) {
		if err := w.recordAssessment(ctx, work, owner, blocker, work.wakeAssessment); err != nil {
			return false, err
		}
		return false, w.noteWaiting(ctx, work, owner, "environment_wake_outcome_unknown")
	}

	if work.wakeAssessment.GetState() == environmentpb.WakeState_WAKE_STATE_RATE_LIMITED &&
		work.wakeAssessment.GetRetryAt() != nil {
		if delay := time.Until(work.wakeAssessment.GetRetryAt().AsTime()); delay > 0 {
			w.queue.AddAfter(work.key, delay)
			if err := w.recordAssessment(ctx, work, owner, blocker, work.wakeAssessment); err != nil {
				return false, err
			}
			return false, w.noteWaiting(ctx, work, owner, "wake_rate_limited")
		}
	}

	// Environments authorizes the wake for the row's retained effective caller: the Identity it
	// acted as, or the service actor. Rows without one cannot wake.
	request, budgetName := store.WakeRequest(work.attribution)
	if request == nil {
		assessment := assessmentFor(environment, work.wakeAssessment,
			environmentpb.WakeState_WAKE_STATE_DENIED,
			environmentpb.WakeReason_WAKE_REASON_CALLER_NOT_AUTHORIZED, nil)
		if err := w.recordAssessment(ctx, work, owner, blocker, assessment); err != nil {
			return false, err
		}
		return false, w.noteWaiting(ctx, work, owner, "environment_suspended")
	}
	if work.otherWake != nil {
		w.scheduleWakeRetry(work.key, work.otherWake)
		return false, w.noteWaiting(ctx, work, owner, "session_wake_pending")
	}
	if w.Wake == nil {
		return false, errors.New("Environment wake service is unavailable")
	}
	if stillOwns, err := w.Store.StillOwns(ctx, owner); err != nil || !stillOwns {
		return false, err
	}
	uncertain := assessmentFor(environment, nil, environmentpb.WakeState_WAKE_STATE_OUTCOME_UNKNOWN,
		environmentpb.WakeReason_WAKE_REASON_OUTCOME_UNKNOWN, nil)
	stillQueued, err := w.Store.NoteWaking(ctx, work.id, owner, optionalIncarnation(environment.Incarnation), work.session, uncertain)
	if err != nil || !stillQueued {
		return false, err
	}
	stillOwns, err := w.Store.StillOwns(ctx, owner)
	if err != nil || !stillOwns {
		return false, err
	}
	request.EnvironmentUid = environment.UID
	request.ExpectedWakeGeneration = environment.WakeGeneration
	assessment, err := w.Wake.RequestWake(ctx, request, budgetName)
	if err != nil {
		assessment = assessmentFor(environment, nil, environmentpb.WakeState_WAKE_STATE_OUTCOME_UNKNOWN,
			environmentpb.WakeReason_WAKE_REASON_OUTCOME_UNKNOWN, status.Convert(err).Proto())
	}
	if assessment == nil {
		assessment = assessmentFor(environment, nil, environmentpb.WakeState_WAKE_STATE_FAILED,
			environmentpb.WakeReason_WAKE_REASON_BACKEND_STATE_UNAVAILABLE,
			status.New(codes.Unavailable, "Environments returned no wake assessment").Proto())
	}
	assessment = completeAssessmentObservation(environment, assessment)
	assessment = preserveObservationTime(work.wakeAssessment, assessment)

	if assessment.GetState() == environmentpb.WakeState_WAKE_STATE_REQUESTED {
		requestedAt := assessment.GetObservedAt().AsTime()
		storedAt, err := w.Store.NoteWakeRequestedAt(ctx, work.id, owner, work.session, requestedAt)
		if err != nil {
			return false, err
		}
		if storedAt == nil {
			return false, nil
		}
		work.wakeRequestedAt = storedAt
	}

	if err := w.recordAssessment(ctx, work, owner, blocker, assessment); err != nil {
		return false, err
	}
	reason := "environment_suspended"
	switch assessment.GetState() {
	case environmentpb.WakeState_WAKE_STATE_REQUESTED:
		w.scheduleWakeDeadline(work.key, *work.wakeRequestedAt)
		reason = "environment_resuming"
	case environmentpb.WakeState_WAKE_STATE_RATE_LIMITED:
		w.scheduleWakeRetry(work.key, assessment)
		reason = "wake_rate_limited"
	case environmentpb.WakeState_WAKE_STATE_FAILED:
		w.backoff(work.key, work.workID())
		reason = "environment_wake_failed"
	case environmentpb.WakeState_WAKE_STATE_NOT_NEEDED:
		reason = "environment_not_ready"
	case environmentpb.WakeState_WAKE_STATE_AUTOMATIC_WAKE_DISABLED:
		reason = "automatic_wake_disabled"
	case environmentpb.WakeState_WAKE_STATE_OUTCOME_UNKNOWN:
		reason = "environment_wake_outcome_unknown"
	}
	return false, w.noteWaiting(ctx, work, owner, reason)
}

func optionalIncarnation(incarnation string) *string {
	if incarnation == "" {
		return nil
	}
	return &incarnation
}

func (w *DeliveryWorker) waitForRequestedWake(
	ctx context.Context,
	work queuedWork,
	owner store.SessionOwner,
	environment EnvironmentSnapshot,
) (bool, error) {
	requestedAt := work.wakeRequestedAt
	if requestedAt == nil {
		observedAt := work.wakeAssessment.GetObservedAt()
		if observedAt == nil {
			return false, w.noteWaiting(ctx, work, owner, "environment_resuming")
		}
		storedAt, err := w.Store.NoteWakeRequestedAt(ctx, work.id, owner, work.session, observedAt.AsTime())
		if err != nil || storedAt == nil {
			return false, err
		}
		requestedAt = storedAt
	}
	failed := completeAssessmentObservation(environment, assessmentFor(environment, work.wakeAssessment,
		environmentpb.WakeState_WAKE_STATE_FAILED,
		environmentpb.WakeReason_WAKE_REASON_BACKEND_STATE_UNAVAILABLE,
		status.New(codes.DeadlineExceeded, "Environment did not become Ready before the wake deadline").Proto()))
	_, _, remaining, err := w.Store.FailExpiredWake(ctx, work.id, owner, work.session,
		"wake_deadline_expired: "+environment.ReadyDetail, nil, failed)
	if err != nil {
		return false, err
	}
	if remaining <= 0 {
		w.clearRetry(work.key)
		return false, nil
	}
	w.queue.AddAfter(work.key, remaining)
	return false, w.noteWaiting(ctx, work, owner, "environment_resuming")
}

func assessmentFor(
	environment EnvironmentSnapshot,
	previous *environmentpb.WakeAssessment,
	state environmentpb.WakeState,
	reason environmentpb.WakeReason,
	errStatus *statuspb.Status,
) *environmentpb.WakeAssessment {
	return preserveObservationTime(previous, &environmentpb.WakeAssessment{
		State: state, Reason: reason, ObservedAt: timestamppb.Now(),
		TargetGeneration: proto.Int64(environment.WakeGeneration), Error: errStatus,
	})
}

func completeAssessmentObservation(environment EnvironmentSnapshot, assessment *environmentpb.WakeAssessment) *environmentpb.WakeAssessment {
	if assessment == nil {
		return nil
	}
	if assessment.GetObservedAt() != nil && assessment.TargetGeneration != nil {
		return assessment
	}
	result := proto.CloneOf(assessment)
	if result.GetObservedAt() == nil {
		result.ObservedAt = timestamppb.Now()
	}
	if result.TargetGeneration == nil {
		result.TargetGeneration = proto.Int64(environment.WakeGeneration)
	}
	return result
}

// Reobserving the same decision must not publish a new receipt just because
// the worker checked again. Compare all fields except the observation time.
func preserveObservationTime(previous, current *environmentpb.WakeAssessment) *environmentpb.WakeAssessment {
	if previous == nil {
		return current
	}
	old := proto.CloneOf(previous)
	old.ObservedAt = current.ObservedAt
	if proto.Equal(old, current) {
		return previous
	}
	return current
}

func (w *DeliveryWorker) recordAssessment(
	ctx context.Context,
	work queuedWork,
	owner store.SessionOwner,
	blocker *environmentpb.DeliveryBlocker,
	assessment *environmentpb.WakeAssessment,
) error {
	if assessment == nil {
		assessment = &environmentpb.WakeAssessment{State: environmentpb.WakeState_WAKE_STATE_NOT_EVALUATED}
	}
	return w.Store.SetDeliveryAssessment(ctx, work.id, owner, work.session, blocker, assessment)
}

func (w *DeliveryWorker) scheduleWakeDeadline(key string, requestedAt time.Time) {
	remaining := time.Until(w.Store.WakeExpiresAt(requestedAt))
	if remaining < 0 {
		remaining = 0
	}
	w.queue.AddAfter(key, remaining)
}
