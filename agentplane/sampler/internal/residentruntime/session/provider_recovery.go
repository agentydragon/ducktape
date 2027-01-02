package session

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"strings"
	"time"

	"github.com/agentydragon/ducktape/agentplane/sampler/internal/continuation"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/providerio"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/samplermetrics"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/sessionstore"
	samplersettings "github.com/agentydragon/ducktape/agentplane/sampler/internal/settings"
	"github.com/agentydragon/ducktape/agentplane/sampler/protocol"
	"github.com/agentydragon/ducktape/agentplane/sampler/providers/anthropic"
	"github.com/agentydragon/ducktape/agentplane/sampler/providers/responses"
	"github.com/agentydragon/ducktape/agentplane/sampler/samplerconfig"
	"google.golang.org/protobuf/proto"
)

var (
	errProviderRecovery      = errors.New("provider recovery frontier changed")
	errProviderCommandFailed = errors.New("provider command failed")
)

// Carries the attempt's option into failure settlement, which switches the
// in-flight request to a durable retry wait.
type cutProviderInputKey struct{}

func runtimeProviderAttemptPolicy(settings samplersettings.Settings, model *samplerconfig.Model, frontier *sessionstore.ProviderAttempt) sessionstore.ProviderAttemptPolicy {
	budget := settings.ProviderAttemptLimit()
	if frontier != nil {
		budget = frontier.Budget
	}
	return sessionstore.ProviderAttemptPolicy{Budget: budget, Lease: settings.ProviderAttemptLease(model)}
}

func providerFailureReason(reason string) string {
	reason = strings.ToValidUTF8(reason[:min(len(reason), 4096)], "")
	if strings.TrimSpace(reason) == "" {
		return "provider request failed"
	}
	return reason
}

func budgetExhaustedReason(frontier *sessionstore.ProviderAttempt) string {
	reason := fmt.Sprintf("provider attempt limit reached after %d attempts (maximum: %d)", frontier.Number, frontier.Budget)
	if frontier.FailureClass == sessionstore.ProviderAttemptTransient && frontier.RetrySuppressed != sessionstore.ProviderRetrySuppressionHostLoss {
		reason = fmt.Sprintf("provider retry window expired after %d attempts", frontier.Number)
	}
	if frontier.FailureReason == "" {
		return reason
	}
	return reason + "; last attempt: " + frontier.FailureReason
}

func (r *Driver) providerFailure(ctx context.Context, owner sessionstore.Owner, session *sessionstore.Session, intentID string, cause error) error {
	var persistence *protocol.ProviderEvidencePersistenceError
	var lost *sessionstore.LostOwnershipError
	if ctx.Err() != nil && r.isDraining() {
		r.abandonDrainedProviderAttempt(owner, session, intentID)
		return &deferredError{cause: cause}
	}
	if ctx.Err() != nil || errors.As(cause, &persistence) || errors.As(cause, &lost) || r.isDraining() {
		return &deferredError{cause: cause}
	}
	attempt, err := r.store.CurrentProviderAttempt(ctx, owner, session.ID)
	if err != nil {
		return &deferredError{cause: err}
	}
	if attempt == nil || attempt.IntentID != intentID {
		return &deferredError{cause: cause}
	}
	failure := sessionstore.ProviderAttemptFailure{Class: sessionstore.ProviderAttemptPermanent, Reason: providerFailureReason(cause.Error())}
	if retry, hint := providerFailureRetry(cause); retry {
		failure.Class, failure.RetryHint = sessionstore.ProviderAttemptTransient, hint
		failure.CutOnInput, _ = ctx.Value(cutProviderInputKey{}).(bool)
	}
	if err := r.store.AbandonProviderAttempt(ctx, owner, intentID, failure); err != nil {
		return &deferredError{cause: err}
	}
	return errProviderRecovery
}

// providerFailureRetry is the only place that decides whether a failed provider call is retried,
// and returns the provider's retry hint. Anything it does not recognize is permanent.
func providerFailureRetry(cause error) (bool, time.Duration) {
	var failure *protocol.ProviderFailure
	var phase *protocol.ProviderPhaseTimeoutError
	switch {
	case errors.As(cause, &failure):
		switch failure.Kind {
		case protocol.ProviderFailureTransport, protocol.ProviderFailureTruncated, protocol.ProviderFailureRequestTimeout,
			protocol.ProviderFailureRateLimited, protocol.ProviderFailureOverloaded, protocol.ProviderFailureServerError,
			// Retried for now, like the other HTTP 429 responses it arrives as.
			protocol.ProviderFailureQuotaExhausted,
			// Not tied to request content: on 2026-12-16 the same blocked request completed 3 of 3
			// times when resent (see requestBlocked in providers/responses).
			protocol.ProviderFailureBlocked:
			return true, failure.RetryAfter
		// The frozen request is resent unchanged, so these would fail the same way again.
		// TODO: Output limit stays permanent for now. Reconsider recovering instead, e.g. by
		//   resending without retained reasoning or with trimmed messages.
		// TODO: Recover from context overflow rather than failing the turn, e.g. by some
		//   combination of trimming old messages and compacting, then resampling.
		case protocol.ProviderFailureOutputLimit, protocol.ProviderFailureContentFilter, protocol.ProviderFailureRefusal,
			protocol.ProviderFailureContextOverflow, protocol.ProviderFailureMalformedOutput, protocol.ProviderFailureRejected:
			return false, 0
		}
		slog.Error("unclassified provider failure kind; treating as permanent", "kind", failure.Kind)
		return false, 0
	case errors.As(cause, &phase):
		return true, 0
	}
	return false, 0
}

// abandonDrainedProviderAttempt records a provider attempt that the drain deadline cut off, so
// the successor resumes it without spending the step's budget. If the write fails, the successor
// settles the attempt as ordinary host loss, which does spend budget.
func (r *Driver) abandonDrainedProviderAttempt(owner sessionstore.Owner, session *sessionstore.Session, intentID string) {
	timeout := r.cleanupTimeout()
	if timeout <= 0 {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	if err := r.store.AbandonProviderAttempt(ctx, owner, intentID, sessionstore.ProviderAttemptFailure{
		Class: sessionstore.ProviderAttemptDraining, Reason: "the sampler drain deadline expired during this provider attempt",
	}); err != nil {
		slog.Warn("central sampler could not record drained provider attempt", "session_id", session.ID, "intent_id", intentID, "error", err)
	}
}

func (r *Driver) failProviderFrontier(ctx context.Context, owner sessionstore.Owner, session *sessionstore.Session, frontier *sessionstore.ProviderAttempt, reason string) error {
	reason = providerFailureReason(reason)
	if err := r.store.FailProviderCommand(ctx, owner, session.ID, frontier.CommandID, frontier.IntentID, reason); err != nil {
		return &deferredError{cause: err}
	}
	return errProviderCommandFailed
}

// This runs only between joined provider calls, never alongside an upstream request.
func (r *Driver) providerFrontier(ctx context.Context, owner sessionstore.Owner, session *sessionstore.Session,
	state *sessionstore.ProviderAdvanceState,
) (*sessionstore.ProviderAttempt, error) {
	if state.Current != nil {
		if err := r.store.AbandonProviderAttempt(ctx, owner, state.Current.IntentID, sessionstore.ProviderAttemptFailure{
			Class: sessionstore.ProviderAttemptTransient, Reason: "provider attempt ended without a committed result",
		}); err != nil {
			return nil, &deferredError{cause: err}
		}
		refreshed, err := r.store.ProviderAdvanceState(ctx, owner, session.ID)
		if err != nil {
			return nil, &deferredError{cause: err}
		}
		state.Current = refreshed.Current
		state.Frontier = refreshed.Frontier
		state.LiveCellsPresent = refreshed.LiveCellsPresent
		state.LiveCellGenerationMismatch = refreshed.LiveCellGenerationMismatch
	}
	frontier := state.Frontier
	if frontier == nil {
		return nil, nil
	}
	if frontier.FailureClass == sessionstore.ProviderAttemptInterrupted || frontier.RetrySuppressed == sessionstore.ProviderRetrySuppressionInterrupted {
		return nil, &deferredError{cause: errors.New("interrupted provider command awaits interrupt settlement")}
	}
	if frontier.FailureClass == sessionstore.ProviderAttemptDraining && frontier.RetrySuppressed != sessionstore.ProviderRetrySuppressionHostLoss {
		return nil, &deferredError{cause: errors.New("draining provider command awaits a successor")}
	}
	if frontier.FailureClass == sessionstore.ProviderAttemptPermanent {
		return nil, r.failProviderFrontier(ctx, owner, session, frontier, frontier.FailureReason)
	}
	if frontier.Number >= frontier.Budget {
		return nil, r.failProviderFrontier(ctx, owner, session, frontier, budgetExhaustedReason(frontier))
	}
	if frontier.RetrySuppressed != sessionstore.ProviderRetrySuppressionHostLoss && !frontier.Retryable {
		return nil, r.failProviderFrontier(ctx, owner, session, frontier, frontier.FailureReason)
	}
	if frontier.Retryable && !frontier.Ready {
		return nil, errProviderRecovery
	}
	config, ok := r.settings.GetModels()[session.Model]
	connection, err := r.settings.Connection(session.Model)
	if !ok || err != nil || frontier.ProviderRequest == nil {
		return nil, r.failProviderFrontier(ctx, owner, session, frontier, "provider route is no longer configured")
	}
	expected := sessionstore.ProviderRequestIntent(frontier.Kind, connection, config).ProviderRequest
	stored := frontier.ProviderRequest
	if expected.API != stored.API || expected.Connection != stored.Connection || expected.ProviderModel != stored.ProviderModel ||
		expected.URL != stored.URL || !maps.Equal(expected.ProtocolHeaders, stored.ProtocolHeaders) ||
		samplersettings.ValidateExtraHeaders(stored.RouteHeaders) != nil {
		return nil, r.failProviderFrontier(ctx, owner, session, frontier, "provider route changed during recovery")
	}
	if !sessionstore.ProviderRequestProjectionMatches(config, stored) {
		return nil, r.failProviderFrontier(ctx, owner, session, frontier, "provider parser profile changed during recovery")
	}
	if frontier.Kind == sessionstore.PendingIntentCompaction && !proto.Equal(expected.CompactionSettings, stored.CompactionSettings) {
		return nil, r.failProviderFrontier(ctx, owner, session, frontier, "compaction policy changed during recovery")
	}
	return frontier, nil
}

func (r *Driver) finishProvider(ctx context.Context, owner sessionstore.Owner, intentID string, persist func(context.Context) error) error {
	err := persist(ctx)
	if err == nil || errors.As(err, new(*sessionstore.InvalidSamplingContinuationError)) || errors.As(err, new(*protocol.KnownFailureError)) {
		return err
	}
	// Re-read the exact intent even if the caller's context expired while COMMIT was in flight.
	readCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), r.settings.RPCTimeout())
	defer cancel()
	state, readErr := r.store.ReadProviderFinish(readCtx, owner, intentID)
	if readErr != nil {
		return &deferredError{cause: errors.Join(err, readErr)}
	}
	if state.Completed {
		return nil
	}
	if !state.Open {
		return &deferredError{cause: err}
	}
	// The complete response is still in memory. Retry persistence, never the provider request.
	if retryErr := persist(readCtx); retryErr == nil || errors.As(retryErr, new(*sessionstore.InvalidSamplingContinuationError)) || errors.As(retryErr, new(*protocol.KnownFailureError)) {
		return retryErr
	} else {
		err = errors.Join(err, retryErr)
	}
	state, readErr = r.store.ReadProviderFinish(readCtx, owner, intentID)
	if readErr == nil && state.Completed {
		return nil
	}
	return &deferredError{cause: errors.Join(err, readErr)}
}

// The execution permit is released by the caller; ownership and the live host remain resident.
func (r *Driver) waitProviderRecovery(ctx context.Context, owner sessionstore.Owner, sessionID string, live *liveHost) error {
	changed, unsubscribe, err := r.slot.SubscribeTurn(owner.ConversationID)
	if err != nil {
		return &deferredError{cause: err}
	}
	defer unsubscribe()
	for {
		if r.isDraining() {
			return &deferredError{cause: errors.New("provider recovery paused for drain")}
		}
		interrupts, err := r.store.PendingInterrupts(ctx, owner)
		if err != nil {
			return &deferredError{cause: err}
		}
		if len(interrupts) > 0 {
			return nil
		}
		frontier, err := r.store.ProviderRecoveryFrontier(ctx, owner, sessionID)
		if err != nil {
			return &deferredError{cause: err}
		}
		if frontier == nil || !frontier.Retryable || frontier.Ready {
			return nil
		}
		if frontier.Kind == sessionstore.PendingIntentSampling && frontier.CutOnInput {
			if cut, err := r.steerProviderBackoff(ctx, owner, sessionID, frontier); err != nil || cut {
				return err
			}
		}
		timer := time.NewTimer(frontier.RetryIn)
		select {
		case <-ctx.Done():
			timer.Stop()
			return &deferredError{cause: ctx.Err()}
		case <-r.slot.Drain():
			timer.Stop()
			return &deferredError{cause: errors.New("provider recovery paused for drain")}
		case <-liveDone(live):
			timer.Stop()
			return nil
		case <-r.slot.Wake():
			timer.Stop()
		case <-changed:
			timer.Stop()
		case <-timer.C:
		}
	}
}

func (r *Driver) steerProviderBackoff(ctx context.Context, owner sessionstore.Owner, sessionID string, frontier *sessionstore.ProviderAttempt) (bool, error) {
	input, err := r.store.HasSteeringInput(ctx, owner, sessionID)
	if err != nil {
		return false, &deferredError{cause: err}
	}
	if !input {
		return false, nil
	}
	replacement, err := r.store.ProviderSteeringReplacement(ctx, frontier.IntentID)
	if err != nil {
		return false, &deferredError{cause: err}
	}
	if replacement {
		return false, nil
	}
	if err := r.store.SteerProviderAttempt(ctx, owner, frontier.IntentID, true, nil); err != nil {
		return false, &deferredError{cause: err}
	}
	samplermetrics.ProviderSteeringCut(ctx, string(frontier.ProviderRequest.API))
	return true, nil
}

func (r *Driver) sampleProvider(ctx context.Context, owner sessionstore.Owner, session *sessionstore.Session, intentID string, sampler providerSampler,
	wire []byte, extraHeaders map[string]string, compact bool,
) (*sampleResult, error) {
	connection, err := r.settings.Connection(session.Model)
	if err != nil {
		return nil, r.providerFailure(ctx, owner, session, intentID, err)
	}
	identity, err := session.ExecutionIdentity()
	if err != nil {
		return nil, r.providerFailure(ctx, owner, session, intentID, err)
	}
	model := r.settings.GetModels()[session.Model]
	client, err := r.providerClients.Client(model.GetConnection())
	if err != nil {
		return nil, r.providerFailure(ctx, owner, session, intentID, err)
	}
	client = providerio.WithProviderResponseHeaderTimeout(client, r.settings.ProviderResponseHeaderTimeout(model))
	stepID, attemptNo, err := r.store.ProviderCall(ctx, intentID)
	if err != nil {
		return nil, r.providerFailure(ctx, owner, session, intentID, err)
	}
	evidence := &sessionstore.ResponseEvidence{Store: r.store, Owner: owner, IntentID: intentID, ProgressLease: r.settings.ProviderProgressLease()}
	attribution := providerAttribution{SessionID: session.ID, Identity: identity, StepID: stepID, AttemptID: intentID, AttemptNo: attemptNo}
	transportCtx := ctx
	var steering *steeringAttempt
	var drainedUsage [][]byte
	if watch, ok := ctx.Value(steeringKey{}).(*steeringWatch); ok && !compact && r.cutOnInput != nil && r.cutOnInput(ctx, session.ID) {
		replacement, err := r.store.ProviderSteeringReplacement(ctx, intentID)
		if err != nil {
			return nil, &deferredError{cause: err}
		}
		if !replacement {
			ctx = context.WithValue(ctx, cutProviderInputKey{}, true)
			var cancel context.CancelCauseFunc
			transportCtx, cancel = context.WithCancelCause(ctx)
			defer cancel(nil)
			steering = watch.arm(cancel)
			defer steering.complete()
			evidence.HoldOutput = ctx
		}
	}

	shape := continuationShape(model)
	if compact {
		shape = nil
	}
	batchEvents := int(r.settings.GetProviderBatchEvents())
	// On a WebSocket route the call goes on the Session's socket, which holds the continuation.
	var openSocket func() (*responses.Socket, bool)
	if !compact && model.GetResponses().GetTransport() == samplerconfig.ResponsesTransport_RESPONSES_TRANSPORT_WEBSOCKET {
		handshake, err := newSocketHandshake(model, connection, attribution, extraHeaders)
		if err != nil {
			return nil, r.providerFailure(ctx, owner, session, intentID, err)
		}
		socketClient, err := r.providerClients.SocketClient(model.GetConnection())
		if err != nil {
			return nil, r.providerFailure(ctx, owner, session, intentID, err)
		}
		// A socket buffers what one evidence batch takes.
		messageBuffer, _ := protocol.ProviderHooks{BatchEvents: batchEvents}.BatchLimits()
		openSocket = func() (*responses.Socket, bool) {
			dialCtx, cancel := context.WithTimeout(transportCtx, r.settings.ProviderResponseHeaderTimeout(model))
			defer cancel()
			return r.providerSocket(dialCtx, session.ID, socketClient, handshake, messageBuffer)
		}
	}
	var socket *responses.Socket
	socketOpened := false
	if openSocket != nil {
		if socket, socketOpened = openSocket(); socket == nil && shape != nil {
			samplermetrics.ProviderContinuation(ctx, session.Model, samplermetrics.ContinuationNoSocket)
			shape = nil
		}
	}
	sample := func(body []byte) (*sampleResult, error) {
		providerCtx, hooks, stop := providerio.WithProviderIdleTimeout(transportCtx, r.settings.ProviderIdleTimeout())
		defer stop()
		if steering != nil {
			hooks.ResponseComplete = steering.complete
			hooks.InterruptedUsage = func(usage []byte) { drainedUsage = append(drainedUsage, usage) }
			progress := hooks.Progress
			hooks.Progress = func() error {
				if errors.Is(context.Cause(transportCtx), errProviderSteered) {
					// Finish parsing frames buffered by the transport before the cut.
					return nil
				}
				return progress()
			}
		}
		hooks.ExtraHeaders = extraHeaders
		hooks.BatchEvents = batchEvents
		if n := r.settings.ProviderReadBufferBytes; n != nil {
			hooks.ReadBufferBytes = int(*n)
		}
		sink := providerio.IdleClockPausedSink(evidence, hooks)
		if socket != nil {
			return responsesAdapter{model}.sampleSocket(providerCtx, socket, body, sink, hooks)
		}
		return sampler.Sample(providerCtx, client, connection, body, sink, attribution, compact, hooks)
	}

	full, stored := wire, false
	var continued *continuation.Request
	if shape != nil {
		if full, stored, err = shape.Open(wire); err != nil {
			return nil, r.providerFailure(ctx, owner, session, intentID, err)
		}
		if stored {
			if continued, err = r.continuation.Continue(session.Model, wire); err != nil {
				return nil, r.providerFailure(ctx, owner, session, intentID, err)
			}
		}
	}
	var result *sampleResult
	outcome := samplermetrics.ContinuationUnstored
	if stored {
		outcome = samplermetrics.ContinuationFull
	}
	if continued == nil {
		result, err = sample(full)
	} else {
		if err := protocol.RecordProviderEvidence(ctx, evidence, continued.Record, false); err != nil {
			return nil, r.providerFailure(ctx, owner, session, intentID, err)
		}
		outcome = samplermetrics.ContinuationSent
		result, err = sample(continued.Body)
		if transportCtx.Err() == nil && refusedBeforeStream(err) {
			// The provider may no longer hold the previous response. LiteLLM reports the HTTP status as the error
			// code, so any refusal gets one full resend.
			r.continuation = nil
			outcome = samplermetrics.ContinuationRefused
			result, err = sample(full)
		}
	}
	if transportCtx.Err() == nil && socket != nil && !socketOpened && errors.Is(err, responses.ErrSocketLost) {
		// The provider closed the socket while it sat idle between calls. A new socket holds no response, so the
		// request goes in full, over HTTP when the new handshake fails.
		outcome = samplermetrics.ContinuationLost
		socket, _ = openSocket()
		result, err = sample(full)
	}
	if shape != nil {
		samplermetrics.ProviderContinuation(ctx, session.Model, outcome)
	}
	if steering != nil {
		steering.complete()
		if err != nil && errors.Is(context.Cause(transportCtx), errProviderSteered) && ctx.Err() == nil &&
			!errors.As(err, new(*protocol.ProviderEvidencePersistenceError)) {
			r.continuation = nil
			if err := r.store.SteerProviderAttempt(ctx, owner, intentID, false, append(evidence.HeldUsage(), drainedUsage...)); err != nil {
				return nil, &deferredError{cause: err}
			}
			samplermetrics.ProviderSteeringCut(ctx, string(samplersettings.API(model)))
			return nil, errProviderSteered
		}
		if ctx.Err() == nil {
			maxEvents, _ := (protocol.ProviderHooks{BatchEvents: batchEvents}).BatchLimits()
			if err := evidence.PublishOutput(ctx, maxEvents); err != nil {
				return nil, &deferredError{cause: err}
			}
		}
	}
	if err != nil {
		if socket != nil {
			// The socket's latest response may be one this call interrupted.
			r.continuation = nil
		}
		return nil, r.providerFailure(ctx, owner, session, intentID, err)
	}
	// A response over HTTP on a WebSocket route cannot be continued.
	if shape != nil && (openSocket == nil || socket != nil) {
		r.continuation = nil
		if stored {
			if r.continuation, err = continuation.New(shape, session.Model, wire, result.Records, result.ResponseID); err != nil {
				slog.Warn("central sampler cannot continue this response; the next request is sent in full", "session_id", session.ID, "error", err)
			}
		}
	}
	return result, nil
}

// continuationShape is how the route continues its previous response, or nil when every request carries the full
// context.
func continuationShape(model *samplerconfig.Model) *continuation.Shape {
	switch {
	case model.GetResponses().GetContinuation() == samplerconfig.ResponsesContinuation_RESPONSES_CONTINUATION_PREVIOUS_RESPONSE:
		return &responses.ContinuationShape
	case model.GetAnthropicMessages().GetMessageThreads():
		return &anthropic.ThreadShape
	}
	return nil
}

// refusedBeforeStream reports a provider response that rejected the request before any stream.
func refusedBeforeStream(err error) bool {
	var failure *protocol.ProviderFailure
	return errors.As(err, &failure) && failure.Kind == protocol.ProviderFailureRejected && failure.HTTPStatus != 0
}
