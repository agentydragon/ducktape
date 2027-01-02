package session

import (
	"context"
	"errors"
	"sync"

	"github.com/agentydragon/ducktape/agentplane/sampler/internal/codemode"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/intentrecord"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/samplermetrics"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/sessionstore"
	samplersettings "github.com/agentydragon/ducktape/agentplane/sampler/internal/settings"
	"github.com/agentydragon/ducktape/agentplane/sampler/protocol"
)

type (
	poolYieldKey struct{}
	steeringKey  struct{}
)

var errProviderSteered = errors.New("provider request cut by steering input")

// Only the transport context is cancelled by steering. The turn context stays live
// to finish a buffered response or settle the cut and drain the input.
type steeringWatch struct {
	mu     sync.Mutex
	active *steeringAttempt
	armed  chan struct{}
}

type steeringAttempt struct {
	watch  *steeringWatch
	cancel context.CancelCauseFunc
}

func (w *steeringWatch) arm(cancel context.CancelCauseFunc) *steeringAttempt {
	a := &steeringAttempt{watch: w, cancel: cancel}
	w.mu.Lock()
	w.active = a
	w.mu.Unlock()
	select {
	case w.armed <- struct{}{}:
	default:
	}
	return a
}

func (w *steeringWatch) current() *steeringAttempt {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.active
}

func (a *steeringAttempt) complete() {
	a.watch.mu.Lock()
	defer a.watch.mu.Unlock()
	if a.watch.active == a {
		a.watch.active = nil
	}
}

func (a *steeringAttempt) cut() {
	a.watch.mu.Lock()
	defer a.watch.mu.Unlock()
	if a.watch.active == a {
		a.watch.active = nil
		a.cancel(errProviderSteered)
	}
}

func (r *Driver) controlledAdvance(ctx context.Context, sessionID string, owner sessionstore.Owner, live *liveHost, session *sessionstore.Session) (sessionstore.TurnResult, error) {
	// Subscribe before reading: a concurrent commit is in the snapshot or queues a wakeup.
	changed, unsubscribe, err := r.slot.SubscribeTurn(owner.ConversationID)
	if err != nil {
		return "", err
	}
	defer unsubscribe()
	state, err := r.store.ReadAdvance(ctx, owner, session.ID, live != nil)
	if err != nil {
		var providerRead *sessionstore.ProviderAdvanceReadError
		if errors.As(err, &providerRead) {
			return "", &deferredError{cause: providerRead.Cause}
		}
		return "", err
	}
	if len(state.Interrupts) > 0 {
		return r.applyInterrupt(owner, live, state.Interrupts, state.Pending)
	}
	advanceCtx, cancel := context.WithCancel(ctx)
	steering := &steeringWatch{armed: make(chan struct{}, 1)}
	advanceCtx = context.WithValue(advanceCtx, steeringKey{}, steering)
	var poolYield chan struct{}
	if r.pool != nil {
		poolYield = make(chan struct{})
		advanceCtx = context.WithValue(advanceCtx, poolYieldKey{}, (<-chan struct{})(poolYield))
	}
	observerCtx := samplermetrics.WithoutTurn(ctx)
	type advanceResult struct {
		result sessionstore.TurnResult
		err    error
	}
	completed := make(chan advanceResult, 1)
	go func() {
		result, err := r.advance(advanceCtx, owner, live, session, state)
		completed <- advanceResult{result: result, err: err}
	}()
	var foreground <-chan struct{}
	if live != nil && live.code != nil {
		foreground = live.code.ForegroundStarted()
	}
	joined := false
	defer func() {
		cancel()
		if !joined {
			<-completed
		}
	}()
	checkWake := true // Check for an input queued before the advance, even with no host foreground signal.
	for {
		if !checkWake {
			select {
			case result := <-completed:
				joined = true
				return result.result, result.err
			case <-ctx.Done():
				cancel()
				<-completed
				joined = true
				return "", ctx.Err()
			case <-liveDone(live):
				cancel()
				result := <-completed
				joined = true
				if r.pool != nil {
					if result.err == nil {
						return result.result, nil
					}
					return "", errLegacyHostDetached
				}
				if err := live.code.Err(); err != nil {
					return "", err
				}
				return "", errors.New("code-mode session detached during advance")
			case <-changed:
			case <-foreground:
			case <-steering.armed:
			}
		}
		checkWake = false
		interrupts, err := r.store.PendingInterrupts(observerCtx, owner)
		if err != nil {
			return "", err
		}
		legacyForeground := foreground != nil && live.code.HasForeground()
		attempt := steering.current()
		if len(interrupts) == 0 && (poolYield != nil || legacyForeground || attempt != nil) {
			hasInput, err := r.store.HasSteeringInput(observerCtx, owner, sessionID)
			if err != nil {
				return "", err
			}
			if hasInput && attempt != nil {
				attempt.cut()
			}
			if hasInput && poolYield != nil {
				close(poolYield)
				poolYield = nil
			}
			if hasInput && legacyForeground {
				if _, err := live.code.YieldForeground(ctx); err != nil {
					return "", err
				}
			}
		}
		if len(interrupts) > 0 {
			conversation, readErr := r.store.Read(observerCtx, owner)
			if readErr != nil {
				return "", readErr
			}
			cancel()
			<-completed
			joined = true
			return r.applyInterrupt(owner, live, interrupts, conversation.Pending)
		}
	}
}

func (r *Driver) advance(ctx context.Context, owner sessionstore.Owner, live *liveHost, session *sessionstore.Session, state *sessionstore.Advance) (sessionstore.TurnResult, error) {
	if state.Stopped && state.Pending == nil {
		return sessionstore.TurnInterrupted, nil
	}
	frontier, err := r.providerFrontier(ctx, owner, session, &state.ProviderAdvanceState)
	if err != nil {
		return "", err
	}
	if frontier != nil && frontier.Kind == sessionstore.PendingIntentCompaction {
		if err := r.compact(ctx, owner, live, session.Model); err != nil {
			return "", err
		}
		return sessionstore.TurnCompact, nil
	}
	config, configured := r.settings.GetModels()[session.Model]
	if !configured {
		return "", &protocol.KnownFailureError{Message: "The selected model route is no longer configured. Choose an available model to continue."}
	}
	if state.API != samplersettings.API(config) {
		return "", protocol.ErrPrecondition
	}

	if state.Pending != nil {
		if state.Pending.Kind == sessionstore.PendingIntentCell && r.poolRead != nil {
			resumed, err := r.resumePoolExec(ctx, owner, state.Pending.ID)
			if err != nil || resumed {
				return sessionstore.TurnCell, err
			}
		}
		return "", &protocol.UnknownEffectError{Reason: "unresolved provider or executor intent blocks continuation; automatic replay is unsafe"}
	}
	if state.Stopped {
		return sessionstore.TurnInterrupted, nil
	}
	if err := state.CheckLiveCells(live != nil); err != nil {
		return "", err
	}
	if live != nil {
		if err := live.code.Err(); err != nil {
			if r.pool != nil {
				return "", errLegacyHostDetached
			}
			return "", err
		}
	}
	conversation := state.Conversation
	if frontier != nil {
		conversation, err = r.store.Read(ctx, owner)
		if err != nil {
			return "", err
		}
		if conversation.API != samplersettings.API(config) {
			return "", protocol.ErrPrecondition
		}
		if conversation.Pending != nil {
			return "", &protocol.UnknownEffectError{Reason: "unresolved provider or executor intent blocks continuation; automatic replay is unsafe"}
		}
		if conversation.Stopped {
			return sessionstore.TurnInterrupted, nil
		}
	}
	adapter, err := adapterFor(config)
	if err != nil {
		return "", err
	}
	calls, err := conversation.Transcript.PendingCalls()
	if err != nil {
		return "", err
	}
	if len(calls) > 0 {
		call := &calls[0]
		if !call.IsModelTool(samplersettings.ExecEncoding(config)) {
			if !call.HasValidShape() {
				return "", &protocol.KnownFailureError{Message: "The pending model tool call has an invalid shape.", Evidence: &intentrecord.Failure{Reason: "invalid model tool call shape", Call: call.Proto()}}
			}
			if call.IsConfiguredToolName(samplersettings.ExecEncoding(config)) {
				return "", &protocol.KnownFailureError{Message: "The pending model tool call uses a tool encoding this route does not support.", Evidence: &intentrecord.Failure{Reason: "unsupported model tool encoding", Call: call.Proto()}}
			}
			content := []protocol.ContentPart{{Type: "input_text", Text: unsupportedToolCallMessage(*call)}}
			intentID, _, err := r.store.Begin(ctx, owner, sessionstore.IntentPayload{Kind: sessionstore.PendingIntentCell, Call: call, Dispatched: new(false)}, nil, nil)
			if err != nil {
				return "", err
			}
			result := sessionstore.ToolResult{Output: content, Success: new(false), Dispatched: new(false)}
			if err := r.store.FinishTool(ctx, owner, intentID, *call, result); err != nil {
				return "", err
			}
			return sessionstore.TurnCell, nil
		}
		if live == nil {
			usesPool, err := r.modelCallUsesPool(ctx, owner, *call)
			if err != nil {
				return "", err
			}
			if !usesPool {
				return "", &protocol.KnownFailureError{Message: "The pending code cell has no live host.", Evidence: &intentrecord.Failure{Reason: "pending code cell has no live host", Call: call.Proto()}}
			}
		}
		intentID, _, err := r.store.Begin(ctx, owner, sessionstore.IntentPayload{Kind: sessionstore.PendingIntentCell, Call: call}, nil, nil)
		if err != nil {
			return "", err
		}
		return r.runSteps(ctx, owner, live, session, adapter, &sessionstore.CellDispatch{IntentID: intentID, Call: *call}, samplingStep{})
	}
	if frontier == nil {
		// TODO: Codex rust-v0.162.1 keeps notify() outputs and user input in one arrival-ordered pending
		// queue; this records a step's notify() outputs before its steering input (SPEC.md deviation).
		// ReadAdvance checks both queues after locking the session. Later arrivals
		// join the next step. Keep the final drain before closing a completed turn.
		complete := conversation.TurnComplete()
		if state.NotificationsQueued || complete {
			drained, err := r.store.DrainNotifications(ctx, owner)
			if err != nil {
				return "", err
			}
			if drained {
				return sessionstore.TurnNotification, nil
			}
		}
		if state.CommandsQueued || complete {
			steered, err := r.store.DrainSteeringCommands(ctx, owner, session.ID)
			if err != nil {
				return "", err
			}
			if steered {
				return sessionstore.TurnSteer, nil
			}
		}
		if complete {
			return sessionstore.TurnDone, nil
		}
	}
	if frontier == nil && config.AutoCompactTokens != nil && conversation.ContextTokens != nil &&
		*conversation.ContextTokens >= int(config.GetAutoCompactTokens()) && adapter.CanAutoCompact(conversation.Context()) {
		if err := r.compact(ctx, owner, live, session.Model); err != nil {
			return "", err
		}
		return sessionstore.TurnCompact, nil
	}
	if frontier != nil && frontier.RetrySuppressed == sessionstore.ProviderRetrySuppressionHostLoss {
		conversation, err = r.store.PrepareSamplingContext(ctx, owner)
		if err != nil {
			return "", &deferredError{cause: err}
		}
	}

	metadata := state.Attribution
	if frontier != nil {
		// Recovery may have changed the session since ReadAdvance.
		metadata, err = r.store.ProviderMetadata(ctx, owner)
		if err != nil {
			return "", err
		}
	}
	connection, err := r.settings.Connection(session.Model)
	if err != nil {
		return "", err
	}
	preparation := requestPreparation(config, session, metadata, false, r.settings.Tools())
	request := sessionstore.ProviderRequestIntent(sessionstore.PendingIntentSampling, connection, config)
	policy := runtimeProviderAttemptPolicy(r.settings, config, frontier)
	step := samplingStep{extraHeaders: request.RouteHeaders}
	if frontier != nil {
		step.recovery = conversation.Transcript
	}
	if frontier == nil {
		step.id, step.wire, step.snapshot, err = r.store.BeginPreparedSampling(ctx, owner, conversation, request, preparation, policy)
	} else if frontier.RetrySuppressed == sessionstore.ProviderRetrySuppressionHostLoss {
		step.id, step.wire, err = r.store.BeginSamplingAfterHostLoss(ctx, owner, session.ID, frontier.IntentID, request, preparation, policy)
	} else {
		step.extraHeaders = frontier.ProviderRequest.RouteHeaders
		step.id, step.wire, err = r.store.BeginSamplingRetry(ctx, owner, frontier.IntentID, policy)
	}
	if err != nil {
		return "", &deferredError{cause: err}
	}
	return r.runSteps(ctx, owner, live, session, adapter, nil, step)
}

type samplingStep struct {
	extraHeaders map[string]string
	id           string
	wire         []byte
	snapshot     *sessionstore.ProviderAttemptSnapshot
	recovery     protocol.Context // Only retries without a prepared snapshot use the read transcript.
}

// Stay under controlledAdvance's interrupt subscription while successive
// transactions commit a next intent. A declined handoff returns to the full
// drain, host reconciliation and recovery checks before any further work.
func (r *Driver) runSteps(ctx context.Context, owner sessionstore.Owner, live *liveHost, session *sessionstore.Session,
	adapter protocolAdapter, cell *sessionstore.CellDispatch, step samplingStep,
) (sessionstore.TurnResult, error) {
	var err error
	for {
		if cell != nil {
			step, err = r.executeCell(ctx, owner, live, session, cell.IntentID, cell.Call)
			if err != nil {
				return "", err
			}
			if step.snapshot == nil {
				return sessionstore.TurnCell, nil
			}
		}
		cell, err = r.sampleStep(ctx, owner, live, session, adapter, step)
		if err != nil {
			return "", err
		}
		if cell == nil {
			return sessionstore.TurnSample, nil
		}
	}
}

func (r *Driver) sampleStep(ctx context.Context, owner sessionstore.Owner, live *liveHost, session *sessionstore.Session,
	adapter protocolAdapter, step samplingStep,
) (*sessionstore.CellDispatch, error) {
	config := r.settings.GetModels()[session.Model]
	intentID, wire, snapshot := step.id, step.wire, step.snapshot
	requestCtx := samplermetrics.WithRequest(ctx, intentID)
	response, err := r.sampleProvider(requestCtx, owner, session, intentID, adapter, wire, step.extraHeaders, false)
	if errors.Is(err, errProviderSteered) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	samplermetrics.ResultReady(requestCtx)
	// A persistence retry should still save the model reply if creating the
	// next intent failed. Leave dispatch to the regular advance path then.
	allowHandoff := snapshot != nil
	validate := func(transcript protocol.Context) (*sessionstore.CellHandoff, error) {
		pending, err := transcript.PendingCalls()
		if err != nil {
			return nil, err
		}
		for _, call := range pending {
			if !call.HasValidShape() || (call.IsConfiguredToolName(samplersettings.ExecEncoding(config)) && !call.IsModelTool(samplersettings.ExecEncoding(config))) {
				return nil, &protocol.KnownFailureError{Message: "A pending model tool call has an invalid tool encoding.", Evidence: &intentrecord.Failure{Reason: "invalid model tool encoding", Call: call.Proto()}}
			}
		}
		if allowHandoff && len(pending) > 0 && pending[0].IsModelTool(samplersettings.ExecEncoding(config)) &&
			live != nil && live.code.Err() == nil && ctx.Err() == nil && !r.isDraining() {
			return &sessionstore.CellHandoff{HostInstance: r.codeHost.InstanceID(), Call: pending[0]}, nil
		}
		return nil, nil
	}
	var dispatch *sessionstore.CellDispatch

	err = r.finishProvider(ctx, owner, intentID, func(writeCtx context.Context) error {
		if snapshot != nil {
			var finishErr error
			dispatch, finishErr = r.store.FinishPreparedSampling(writeCtx, owner, intentID, snapshot, response.Audit, response.Records, response.ContextTokens, validate)
			allowHandoff = false
			return finishErr
		}
		// Recovery replays the durable request and has no prepared snapshot.
		candidate := step.recovery.Clone()
		if err := candidate.AppendRecords(response.Records); err != nil {
			return &sessionstore.InvalidSamplingContinuationError{Cause: err}
		}
		if _, err := validate(candidate); err != nil {
			return &sessionstore.InvalidSamplingContinuationError{Cause: err}
		}
		return r.store.Finish(writeCtx, owner, intentID, response.Audit, response.Records, response.ContextTokens)
	})
	if errors.As(err, new(*sessionstore.InvalidSamplingContinuationError)) {
		failure := &protocol.KnownFailureError{Message: "The model response is not a valid continuation of the conversation.", Evidence: &intentrecord.Failure{Reason: "invalid native conversation continuation", Result: response.Audit, Error: err.Error()}}
		return nil, r.providerFailure(ctx, owner, session, intentID, failure)
	}
	if err != nil {
		return nil, err
	}
	return dispatch, nil
}

func (r *Driver) executeCell(ctx context.Context, owner sessionstore.Owner, live *liveHost, session *sessionstore.Session, intentID string, call protocol.ToolInvocation) (samplingStep, error) {
	var legacy *CodeMode
	if live != nil {
		legacy = live.code
	}
	result, err := r.invokeCodeMode(samplermetrics.WithRequest(ctx, intentID), owner, legacy, intentID, call)
	if err != nil {
		var preparation *execPreparationError
		var hostError *codemode.ResponseError
		switch {
		case errors.As(err, &preparation):
			result.Output = []protocol.ContentPart{{Type: "input_text", Text: preparation.Error()}}
		case errors.As(err, &hostError) && hostError.Phase == codemode.OperationResponsePhase:
			result.Output = []protocol.ContentPart{{Type: "input_text", Text: hostError.Message}}
			result.HostError = hostError.Evidence()
		default:
			var known *protocol.KnownFailureError
			if errors.As(err, &known) {
				if rejectErr := r.store.Reject(ctx, owner, intentID, known); rejectErr != nil {
					return samplingStep{}, rejectErr
				}
			}
			return samplingStep{}, err
		}
		result.Success = new(false)
	}
	connection, connErr := r.settings.Connection(session.Model)
	if connErr != nil || session.ActiveCommand == nil || legacy != nil && legacy.Err() != nil || ctx.Err() != nil || r.isDraining() {
		return samplingStep{}, r.store.FinishTool(ctx, owner, intentID, call, result)
	}
	config := r.settings.GetModels()[session.Model]
	next := sessionstore.SamplingHandoff{
		Drain:        r.slot.Drain(),
		HostInstance: r.codeHost.InstanceID(), SessionID: session.ID, CommandID: *session.ActiveCommand,
		Request:     sessionstore.ProviderRequestIntent(sessionstore.PendingIntentSampling, connection, config),
		Preparation: requestPreparation(config, session, protocol.SessionAttribution{}, false, r.settings.Tools()),
		Policy:      runtimeProviderAttemptPolicy(r.settings, config, nil),
	}
	step := samplingStep{extraHeaders: next.Request.RouteHeaders}
	step.id, step.wire, step.snapshot, err = r.store.FinishToolAndBeginSampling(ctx, owner, intentID, call, result, next)
	if err != nil && (step.snapshot != nil || errors.As(err, new(*sessionstore.ProviderAdvanceReadError))) {
		return samplingStep{}, &deferredError{cause: err}
	}
	return step, err
}
