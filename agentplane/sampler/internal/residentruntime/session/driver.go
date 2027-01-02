package session

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"time"

	commandpb "github.com/agentydragon/ducktape/agentplane/proto/command"
	samplerpb "github.com/agentydragon/ducktape/agentplane/sampler/api/samplerpb"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/codemode"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/continuation"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/executionstate"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/executor"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/executor/transport"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/samplermetrics"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/sessionstore"
	samplersettings "github.com/agentydragon/ducktape/agentplane/sampler/internal/settings"
	"github.com/agentydragon/ducktape/agentplane/sampler/protocol"
	"github.com/agentydragon/ducktape/agentplane/sampler/providers/responses"
	"google.golang.org/protobuf/proto"
)

type Driver struct {
	store           *sessionstore.Store
	settings        samplersettings.Settings
	providerClients *samplersettings.ProviderClients
	cutOnInput      func(context.Context, string) bool
	claimLease      func(context.Context, string, time.Duration) (sessionstore.Owner, error)
	releaseLease    func(context.Context, sessionstore.Owner) error
	newExecutor     func(context.Context, *sessionstore.Store, sessionstore.Owner, *sessionstore.Session, samplersettings.Settings) (*executor.Executor, func() error, error)
	openCodeSession func(context.Context, string, sessionstore.Owner, *executor.Executor) (*CodeMode, error)

	codeHost *CodeModeHost
	poolRead *CodeModePoolReader
	pool     *ownerPool // present only while this driver owns and serves the Session
	slot     Slot

	// continuation is the Session's last completed response that a later request may continue. Only one provider
	// call runs at a time per Driver.
	continuation *continuation.Response
	// socket is the Session's Responses WebSocket on a WEBSOCKET continuation route, opened with the handshake that
	// socketKey names. A continuation on such a route is one of this socket's responses.
	socket    *responses.Socket
	socketKey string
}

type Dependencies struct {
	Store              *sessionstore.Store
	Settings           samplersettings.Settings
	ProviderClients    *samplersettings.ProviderClients
	CutOnInput         func(context.Context, string) bool
	ClaimLease         func(context.Context, string, time.Duration) (sessionstore.Owner, error)
	ReleaseLease       func(context.Context, sessionstore.Owner) error
	NewExecutor        func(context.Context, *sessionstore.Store, sessionstore.Owner, *sessionstore.Session, samplersettings.Settings) (*executor.Executor, func() error, error)
	OpenCodeSession    func(context.Context, string, sessionstore.Owner, *executor.Executor) (*CodeMode, error)
	CodeHost           *CodeModeHost
	CodeModePoolReader *CodeModePoolReader
}

func New(deps Dependencies, slot Slot) *Driver {
	return &Driver{
		store: deps.Store, settings: deps.Settings, providerClients: deps.ProviderClients, cutOnInput: deps.CutOnInput,
		claimLease: deps.ClaimLease, releaseLease: deps.ReleaseLease,
		newExecutor: deps.NewExecutor, openCodeSession: deps.OpenCodeSession,
		codeHost: deps.CodeHost, poolRead: deps.CodeModePoolReader, slot: slot,
	}
}

func warnExpiryDecline(sessionID, commandID, reason string, fields ...any) {
	args := []any{"session_id", sessionID, "command_id", commandID, "reason", reason}
	slog.Warn("resident runtime declined expired-command settlement", append(args, fields...)...)
}

// A Slot coordinates one driver's residency with replica scheduling.
// Leases and their fencing remain the driver's responsibility.
type Slot interface {
	SubscribeTurn(conversationID string) (<-chan struct{}, func(), error)
	Wake() <-chan struct{}
	Drain() <-chan struct{}
	IsStopping() bool
	ShutdownDeadline() time.Time
	SetOwner(sessionstore.Owner)
	SetWaitingProvider(bool)
	AcquireExecution(context.Context) bool
	ReleaseExecution()
}

// A deferred step leaves its durable state for a successor owner. It must not pass through
// generic effect-failure settlement, which would block the Session or forgive unrelated work.
type deferredError struct{ cause error }

func (e *deferredError) Error() string { return e.cause.Error() }
func (e *deferredError) Unwrap() error { return e.cause }

func (r *Driver) Drive(runtimeCtx context.Context, sessionID string) {
	loadCtx, cancelLoad := context.WithTimeout(context.Background(), r.settings.RPCTimeout())
	session, err := r.store.GetSession(loadCtx, sessionID, "")
	cancelLoad()
	if err != nil {
		if !errors.Is(err, protocol.ErrMissing) {
			slog.Error("central sampler could not load Session", "session_id", sessionID, "error", err)
		}
		return
	}
	if r.slot.IsStopping() {
		return
	}
	claimCtx, claimCancel := context.WithTimeout(context.Background(), r.settings.RPCTimeout())
	owner, err := r.claimLease(claimCtx, session.ConversationID, r.settings.Lease())
	claimCancel()
	if err != nil {
		var lost *sessionstore.LostOwnershipError
		if !errors.As(err, &lost) && !errors.Is(err, context.Canceled) && !errors.Is(err, context.DeadlineExceeded) {
			slog.Error("central sampler lease claim failed", "session_id", sessionID, "error", err)
		}
		return
	}
	slog.Info("central sampler lease claimed", "session_id", sessionID, "conversation_id", owner.ConversationID,
		"generation", owner.Generation, "owner_token", owner.Token, "pod_name", os.Getenv("HOSTNAME"))
	if runtimeCtx.Err() != nil || r.slot.IsStopping() {
		r.release(owner, sessionID, releaseStopping)
		return
	}
	r.slot.SetOwner(owner)
	executionCtx, cancelExecution := context.WithCancel(runtimeCtx)
	heartbeatDone := make(chan error, 1)
	go func() {
		err := r.heartbeat(executionCtx, owner)
		if err != nil {
			cancelExecution()
		}
		heartbeatDone <- err
	}()
	activeCommand, executionErr := r.execute(executionCtx, sessionID, owner)
	r.closeSocket()
	cancelExecution()
	heartbeatErr := <-heartbeatDone
	reason := releaseSettled
	switch {
	case heartbeatErr != nil:
		reason = releaseOwnershipLost
	case runtimeCtx.Err() != nil:
		reason = releaseShutdownDeadline
	case r.isDraining() && errors.Is(executionErr, codemode.ErrHostStopping):
		// The host refused the new binding before any cell could be dispatched. Leave
		// the active command for the successor to reconcile under its lease.
		reason = releaseDrain
	case errors.As(executionErr, new(*deferredError)):
		reason = releaseFailed
		slog.Warn("central sampler left execution state for a successor", "session_id", sessionID, "error", executionErr)
	case executionErr != nil:
		var known *protocol.KnownFailureError
		if errors.As(executionErr, &known) {
			reason = releaseRejected
			slog.Warn("central sampler rejected execution", "session_id", sessionID, "reason", known.Error())
		} else {
			reason = releaseFailed
			slog.Error("central sampler execution stopped", "session_id", sessionID, "error", executionErr)
		}
		failCtx, cancel := context.WithTimeout(context.Background(), r.settings.RPCTimeout())
		if err := r.store.FailExecution(failCtx, owner, sessionID, activeCommand, executionErr); err != nil && !errors.Is(err, context.Canceled) {
			slog.Error("central sampler could not record execution failure", "session_id", sessionID, "error", err)
		}
		cancel()
	case r.isDraining():
		reason = releaseDrain
	}
	if r.isDraining() {
		r.logDrainExit(sessionID, owner, activeCommand)
	}
	r.release(owner, sessionID, reason)
}

// logDrainExit records the Session state a driver leaves behind during shutdown drain, so a
// successor that blocks on a lost host can be traced to the owner that released it.
func (r *Driver) logDrainExit(sessionID string, owner sessionstore.Owner, activeCommand *string) {
	timeout := r.cleanupTimeout()
	if timeout <= 0 {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	command := ""
	if activeCommand != nil {
		command = *activeCommand
	}
	work, err := r.store.LiveWork(ctx, owner)
	if err != nil {
		slog.Error("central sampler could not read live work at drain exit", "session_id", sessionID, "conversation_id", owner.ConversationID,
			"generation", owner.Generation, "active_command", command, "error", err)
		return
	}
	slog.Info("central sampler drain releasing Session", "session_id", sessionID, "conversation_id", owner.ConversationID,
		"generation", owner.Generation, "active_command", command, "live_cells", work.LiveCells, "live_processes", work.LiveProcesses,
		"unresolved_intents", work.UnresolvedIntents, "pending", work.Pending, "pod_name", os.Getenv("HOSTNAME"))
}

func (r *Driver) heartbeat(ctx context.Context, owner sessionstore.Owner) error {
	period := r.settings.Lease() / 3
	ticker := time.NewTicker(period)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-ticker.C:
			renewCtx, cancel := context.WithTimeout(context.Background(), r.settings.RPCTimeout())
			err := r.store.Renew(renewCtx, owner, r.settings.Lease())
			cancel()
			if err != nil {
				if ctx.Err() == nil {
					slog.Error("central sampler lease renewal failed", "conversation_id", owner.ConversationID, "error", err)
					return err
				}
				return nil
			}
		}
	}
}

// releaseReason names why a driver gave up its Session lease.
type releaseReason string

const (
	// releaseStopping: the claim committed after shutdown began; the driver never served.
	releaseStopping releaseReason = "stopping"
	// releaseDrain: shutdown drain released an idle Session or one whose live work settled.
	releaseDrain releaseReason = "drain"
	// releaseShutdownDeadline: the drain deadline cancelled active work; unresolved intents remain.
	releaseShutdownDeadline releaseReason = "shutdown_deadline"
	releaseOwnershipLost    releaseReason = "ownership_lost"
	releaseRejected         releaseReason = "rejected"
	releaseFailed           releaseReason = "failed"
	// releaseSettled: the driver stopped outside drain without an error (unserviceable Session,
	// failed setup, or interrupt with unknown effects).
	releaseSettled releaseReason = "settled"
)

// cleanupTimeout bounds a store call made while the driver winds down. Zero or less means the
// shutdown budget is already spent.
func (r *Driver) cleanupTimeout() time.Duration {
	timeout := r.settings.RPCTimeout()
	shutdownDeadline := r.slot.ShutdownDeadline()
	if !shutdownDeadline.IsZero() {
		timeout = min(timeout, r.settings.ExecutorCleanupTimeout(), time.Until(shutdownDeadline))
	}
	return timeout
}

func (r *Driver) release(owner sessionstore.Owner, sessionID string, reason releaseReason) {
	timeout := r.cleanupTimeout()
	if timeout <= 0 {
		slog.Warn("central sampler cleanup budget expired before lease release", "session_id", sessionID, "conversation_id", owner.ConversationID,
			"generation", owner.Generation, "reason", string(reason))
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	if err := r.releaseLease(ctx, owner); err != nil {
		var lost *sessionstore.LostOwnershipError
		if !errors.As(err, &lost) {
			slog.Error("central sampler lease release failed", "session_id", sessionID, "conversation_id", owner.ConversationID,
				"generation", owner.Generation, "reason", string(reason), "error", err)
		}
		return
	}
	slog.Info("central sampler lease released", "session_id", sessionID, "conversation_id", owner.ConversationID,
		"generation", owner.Generation, "reason", string(reason), "pod_name", os.Getenv("HOSTNAME"))
}

func (r *Driver) isDraining() bool {
	select {
	case <-r.slot.Drain():
		return true
	default:
		return false
	}
}

// drainReleases reports whether a draining driver releases its Session now. An effect in flight
// (unresolved intent, pending provider step) always keeps the owner: detaching the host would
// cancel it mid-way. A live cell or process handle keeps the owner only while a command is active,
// because only the turn in progress can settle it (the model's `wait`); an idle Session with a
// background cell releases immediately, as the successor sees the same live handle either way.
// Serving continues until that work settles or the drain deadline cancels it. The continuation
// is logged once per driver.
func (r *Driver) drainReleases(ctx context.Context, sessionID string, owner sessionstore.Owner, activeCommand *string, continued *bool) (bool, error) {
	if !r.isDraining() {
		return false, nil
	}
	work, err := r.store.LiveWork(ctx, owner)
	if err != nil {
		return false, err
	}
	if !work.KeepsOwner(activeCommand != nil) {
		return true, nil
	}
	if !*continued {
		*continued = true
		slog.Info("central sampler drain keeps serving Session with live work", "session_id", sessionID, "conversation_id", owner.ConversationID,
			"generation", owner.Generation, "live_cells", work.LiveCells, "live_processes", work.LiveProcesses,
			"unresolved_intents", work.UnresolvedIntents, "pending", work.Pending, "pod_name", os.Getenv("HOSTNAME"))
	}
	return false, nil
}

func (r *Driver) execute(ctx context.Context, sessionID string, owner sessionstore.Owner) (_ *string, executionErr error) {
	if !r.slot.AcquireExecution(ctx) {
		return nil, nil
	}
	held := true
	defer func() {
		if held {
			r.slot.ReleaseExecution()
		}
	}()
	if r.isDraining() {
		return nil, nil
	}
	setupOK, err := r.setup(ctx, sessionID, owner)
	if err != nil || !setupOK {
		return nil, err
	}
	sessionForHost, err := r.store.GetSession(ctx, sessionID, "")
	if err != nil {
		return nil, err
	}
	encoding := samplersettings.ExecEncoding(r.settings.GetModels()[sessionForHost.Model])
	if r.isDraining() {
		return nil, nil
	}
	if r.poolRead != nil && r.settings.GetCodeModeCellLimits() != nil {
		poolCtx, stopPool, err := r.startOwnerPool(ctx, owner, sessionForHost)
		if err != nil {
			return nil, &deferredError{cause: err}
		}
		ctx = poolCtx
		defer func() {
			if err := stopPool(); err != nil {
				slog.Error("central sampler pool executor close failed", "session_id", sessionID, "error", err)
			}
			if cause, ok := context.Cause(poolCtx).(*deferredError); ok {
				executionErr = cause
			}
		}()
	}
	var live *liveHost
	defer func() {
		if live != nil {
			closeCtx, cancel := context.WithTimeout(context.Background(), r.settings.ExecutorCleanupTimeout())
			if err := live.Close(closeCtx); err != nil {
				slog.Error("central sampler host close failed", "session_id", sessionID, "error", err)
			}
			cancel()
		}
	}()
	var activeCommand *string
	var timedCommand string
	var turnDeadline time.Time
	var reconciled <-chan struct{}
	drainContinued := false
	for {
		if ctx.Err() != nil {
			return activeCommand, ctx.Err()
		}
		if !held {
			if !r.slot.AcquireExecution(ctx) {
				return activeCommand, ctx.Err()
			}
			held = true
		}
		if live != nil && live.code.Err() != nil {
			closeCtx, closeCancel := context.WithTimeout(context.Background(), r.settings.ExecutorCleanupTimeout())
			_ = live.Close(closeCtx)
			closeCancel()
			live = nil
			reconciled = nil
		}
		changed, err := r.reconcileCodeHostLoss(ctx, owner, encoding)
		if err != nil {
			return activeCommand, err
		}
		if changed {
			continue
		}
		if release, err := r.drainReleases(ctx, sessionID, owner, activeCommand, &drainContinued); err != nil || release {
			return activeCommand, err
		}
		// A new input commits the first checkpoint. Keep it for host setup and
		// the first advance, but start the turn deadline only after pickup.
		commandCtx := sessionstore.WithTurnCheckpoint(ctx, owner)
		command, err := r.store.NextCommand(commandCtx, owner, sessionID)
		if errors.Is(err, protocol.ErrPrecondition) {
			return nil, nil
		}
		if err != nil {
			return activeCommand, err
		}
		if command == nil {
			state, err := r.store.ExecutionState(ctx, owner)
			if err != nil {
				return activeCommand, err
			}
			if !r.settings.PoolOnly() {
				if err := r.store.CheckLiveCells(ctx, owner, live != nil); err != nil {
					return activeCommand, err
				}
			}
			runningProcess := false
			for _, process := range state.Processes {
				if process.Status != executionstate.ProcessExitedUnread && process.Status != executionstate.ProcessExited {
					runningProcess = true
					break
				}
			}
			poolWork := false
			if r.poolRead != nil && r.settings.GetCodeModeCellLimits() != nil {
				poolWork, err = r.store.HasCodeModeWork(ctx, owner)
				if err != nil {
					return activeCommand, err
				}
			}
			if len(state.Cells) == 0 && !runningProcess && !poolWork {
				if live != nil {
					closeCtx, cancel := context.WithTimeout(context.Background(), r.settings.ExecutorCleanupTimeout())
					closeErr := live.Close(closeCtx)
					cancel()
					live = nil
					reconciled = nil
					if closeErr != nil {
						return nil, closeErr
					}
				}
				r.slot.ReleaseExecution()
				held = false
				select {
				case <-ctx.Done():
					return nil, ctx.Err()
				case <-r.slot.Drain():
					return nil, nil
				case <-r.slot.Wake():
				}
				if !r.slot.AcquireExecution(ctx) {
					return nil, nil
				}
				held = true
				continue
			}
			if !r.settings.PoolOnly() && live == nil && (len(state.Cells) != 0 || runningProcess && r.pool == nil) {
				live, err = r.connectHost(ctx, sessionID, owner)
				if errors.Is(err, codemode.ErrHostInstanceChanged) {
					continue
				}
				if err != nil {
					return activeCommand, err
				}
			}
			exec := r.sessionExecutor(live)
			var changes <-chan struct{}
			if exec != nil {
				changes = exec.ProcessChanges()
			}
			if changes != nil && changes != reconciled {
				reconcileCtx := ctx
				if !drainContinued {
					// Resuming the executor session has no tool effect. The drain stops its retries so
					// drainReleases can hand the Session to a successor, which resumes it.
					reconcileCtx = transport.WithResumeStop(ctx, r.slot.Drain())
				}
				progressed, err := exec.ReconcileProcesses(reconcileCtx, r.settings.RPCTimeout())
				if errors.Is(err, transport.ErrResumeStopped) {
					continue
				}
				if err != nil {
					return activeCommand, err
				}
				if progressed {
					continue
				}
				reconciled = changes
			}
			// Live cells still require the host's existing periodic check. Process
			// reads are driven by executor notifications, not this timer or work scans.
			var timer *time.Timer
			var tick <-chan time.Time
			if len(state.Cells) != 0 || poolWork {
				timer = time.NewTimer(250 * time.Millisecond)
				tick = timer.C
			}
			// The drain wakes this wait once, so drainReleases can release a Session whose only
			// work is background handles. Once it has kept the owner for work in flight, that
			// work's own signals end the wait.
			var drain <-chan struct{}
			if !drainContinued {
				drain = r.slot.Drain()
			}
			select {
			case <-ctx.Done():
				if timer != nil {
					timer.Stop()
				}
				return activeCommand, ctx.Err()
			case <-drain:
				if timer != nil {
					timer.Stop()
				}
			case <-liveDone(live):
				if timer != nil {
					timer.Stop()
				}
				if r.pool != nil {
					closeCtx, cancel := context.WithTimeout(context.Background(), r.settings.ExecutorCleanupTimeout())
					_ = live.Close(closeCtx)
					cancel()
					live, reconciled = nil, nil
					continue
				}
				if err := live.code.Err(); err != nil {
					return activeCommand, err
				}
				return activeCommand, errors.New("code-mode session detached while remote effects were live")
			case <-r.slot.Wake():
				if timer != nil {
					timer.Stop()
				}
			case <-reconciled:
				if timer != nil {
					timer.Stop()
				}
			case <-tick:
			}
			continue
		}
		if command.Outcome != samplerpb.CommandOutcome_COMMAND_OUTCOME_ACCEPTED {
			continue
		}
		currentCommand := command.ID
		activeCommand = &currentCommand
		if err := r.store.CheckRecovery(ctx, owner); err != nil {
			return activeCommand, err
		}
		session, err := r.store.GetSession(ctx, sessionID, "")
		if err != nil {
			return activeCommand, err
		}
		payload := &commandpb.Command{}
		if err := proto.Unmarshal(command.Payload, payload); err != nil {
			return activeCommand, err
		}
		if release, err := r.drainReleases(ctx, sessionID, owner, activeCommand, &drainContinued); err != nil || release {
			return activeCommand, err
		}
		var turnCtx context.Context
		var cancel context.CancelFunc
		if timeout, ok := r.settings.TurnTimeout(); ok {
			if timedCommand != command.ID {
				timedCommand = command.ID
				turnDeadline = time.Now().Add(timeout)
			}
			turnCtx, cancel = context.WithDeadline(commandCtx, turnDeadline)
		} else {
			turnCtx, cancel = context.WithCancel(commandCtx)
		}
		turnCtx = samplermetrics.WithTurn(turnCtx)
		var result sessionstore.TurnResult
		if payload.GetCompact() != nil {
			conversation, readErr := r.store.Read(turnCtx, owner)
			if readErr != nil {
				err = readErr
			} else if conversation.Stopped && conversation.Pending == nil {
				result = sessionstore.TurnInterrupted
			} else {
				err = r.compact(turnCtx, owner, live, session.Model)
				result = sessionstore.TurnCompact
			}
		} else {
			for {
				if live != nil && live.code.Err() != nil {
					closeCtx, closeCancel := context.WithTimeout(context.Background(), r.settings.ExecutorCleanupTimeout())
					_ = live.Close(closeCtx)
					closeCancel()
					live = nil
				}
				changed, reconcileErr := r.reconcileCodeHostLoss(turnCtx, owner, encoding)
				if reconcileErr != nil {
					err = reconcileErr
					break
				}
				if changed {
					continue
				}
				if release, releaseErr := r.drainReleases(turnCtx, sessionID, owner, activeCommand, &drainContinued); releaseErr != nil || release {
					samplermetrics.EndTurn(turnCtx, true)
					cancel()
					return activeCommand, releaseErr
				}
				// advance reads the conversation after checking interrupts. Only a
				// disconnected executor needs an earlier read to decide whether to connect.
				if !r.settings.PoolOnly() && live == nil {
					conversation, readErr := r.store.Read(turnCtx, owner)
					if readErr != nil {
						err = readErr
						break
					}
					if conversation.Pending == nil {
						state, stateErr := r.store.ExecutionState(turnCtx, owner)
						if stateErr != nil {
							err = stateErr
							break
						}
						calls, callErr := conversation.Transcript.PendingCalls()
						if callErr != nil {
							err = callErr
							break
						}
						needsHost := len(state.Cells) > 0
						if len(calls) > 0 && calls[0].IsModelTool(samplersettings.ExecEncoding(r.settings.GetModels()[session.Model])) {
							usesPool, routeErr := r.modelCallUsesPool(turnCtx, owner, calls[0])
							if routeErr != nil {
								err = routeErr
								break
							}
							needsHost = needsHost || !usesPool
						}
						if needsHost {
							interrupts, interruptErr := r.store.PendingInterrupts(turnCtx, owner)
							if interruptErr != nil {
								err = interruptErr
								break
							}
							if len(interrupts) == 0 || len(state.Cells) > 0 {
								live, err = r.connectHost(ctx, sessionID, owner)
								if errors.Is(err, codemode.ErrHostInstanceChanged) {
									continue
								}
								if err != nil {
									break
								}
							}
						}
					}
				}
				result, err = r.controlledAdvance(turnCtx, sessionID, owner, live, session)
				if errors.Is(err, errLegacyHostDetached) && ctx.Err() == nil && turnCtx.Err() == nil {
					closeCtx, closeCancel := context.WithTimeout(context.Background(), r.settings.ExecutorCleanupTimeout())
					_ = live.Close(closeCtx)
					closeCancel()
					live, reconciled = nil, nil
					continue
				}
				if err != nil || result.EndsTurn() {
					break
				}
				if result == sessionstore.TurnSteer {
					// Steering can change the model; the turn's next step samples the replacement.
					if session, err = r.store.GetSession(turnCtx, sessionID, ""); err != nil {
						break
					}
				}
			}
		}
		samplermetrics.EndTurn(turnCtx, result == sessionstore.TurnInterrupted)
		if errors.Is(err, errProviderCommandFailed) {
			cancel()
			activeCommand = nil
			continue
		}
		if errors.Is(err, errProviderRecovery) {
			r.slot.SetWaitingProvider(true)
			r.slot.ReleaseExecution()
			held = false
			err = r.waitProviderRecovery(turnCtx, owner, sessionID, live)
			r.slot.SetWaitingProvider(false)
			if err == nil {
				cancel()
				continue
			}
		}
		turnContextErr, executionContextErr := turnCtx.Err(), ctx.Err()
		expired := errors.Is(turnContextErr, context.DeadlineExceeded) && executionContextErr == nil
		cancel()
		if expired && err != nil {
			settled, settleErr := r.settleExpiredProviderCommand(ctx, owner, sessionID, command.ID)
			if settleErr != nil {
				return activeCommand, &deferredError{cause: settleErr}
			}
			if settled {
				activeCommand = nil
				continue
			}
			return activeCommand, context.DeadlineExceeded
		}
		if turnContextErr != nil && !expired {
			reason := "turn_context_ended_without_deadline"
			if executionContextErr != nil {
				reason = "execution_context_ended_before_turn_expiry"
			}
			slog.Warn("resident runtime skipped turn-expiry settlement",
				"session_id", sessionID,
				"command_id", command.ID,
				"reason", reason,
				"turn_context_error", turnContextErr,
				"execution_context_error", executionContextErr,
				"expired", expired)
		}
		if err != nil {
			return activeCommand, err
		}
		if result == "" {
			result = sessionstore.TurnDone
		}
		if err := r.store.FinishCommand(ctx, owner, sessionID, command.ID, result); err != nil {
			return activeCommand, err
		}
		activeCommand = nil
		if result == sessionstore.TurnEffectsUnknown {
			return nil, nil
		}
		if result == sessionstore.TurnInterrupted && live != nil {
			closeCtx, closeCancel := context.WithTimeout(context.Background(), r.settings.ExecutorCleanupTimeout())
			_ = live.Close(closeCtx)
			closeCancel()
			live = nil
		}
	}
}

// reconcileCodeHostLoss settles lost host and owner work before a model step. When the Store's
// own deadline expires first, as behind a table lock, the work stays durable for the next claim:
// failing the execution instead would block a Session whose only open work is a provider request.
func (r *Driver) reconcileCodeHostLoss(ctx context.Context, owner sessionstore.Owner, encoding protocol.ExecEncoding) (bool, error) {
	if r.poolRead != nil {
		// The pending pool exec is recoverable under this owner regardless
		// of what happened to the legacy host or the configured default.
		handle, err := r.store.PendingCodeModeCell(ctx, owner)
		if err != nil || handle != "" {
			return false, err
		}
	}
	var changed bool
	var err error
	if r.settings.PoolOnly() {
		changed, err = r.store.ReconcileRetiredCodeHost(ctx, owner, encoding)
	} else {
		changed, err = r.store.ReconcileCodeHostLoss(ctx, owner, r.codeHost.InstanceID(), encoding)
	}
	if errors.Is(err, context.DeadlineExceeded) && ctx.Err() == nil {
		return false, &deferredError{cause: err}
	}
	return changed, err
}

// A configured turn limit stops provider work after the call has joined. A response whose
// persistence won the cancellation race can already prove the turn complete. Otherwise settle
// provider-only failure; native work still follows FailExecution's uncertainty checks.
func (r *Driver) settleExpiredProviderCommand(ctx context.Context, owner sessionstore.Owner, sessionID, commandID string) (bool, error) {
	ctx, cancel := context.WithTimeout(ctx, r.settings.RPCTimeout())
	defer cancel()
	attempt, err := r.store.CurrentProviderAttempt(ctx, owner, sessionID)
	if err != nil {
		return false, err
	}
	reason := "turn time limit reached"
	if timeout, ok := r.settings.TurnTimeout(); ok {
		reason = fmt.Sprintf("turn time limit reached (maximum: %s)", timeout)
	}
	if attempt != nil {
		if attempt.CommandID != commandID {
			warnExpiryDecline(sessionID, commandID, "current_provider_attempt_belongs_to_another_command",
				"current_attempt_command_id", attempt.CommandID)
			return false, protocol.ErrPrecondition
		}
		if err := r.store.AbandonProviderAttempt(ctx, owner, attempt.IntentID, sessionstore.ProviderAttemptFailure{
			Class: sessionstore.ProviderAttemptPermanent, Reason: reason,
		}); err != nil {
			return false, err
		}
	} else {
		attempt, err = r.store.ProviderRecoveryFrontier(ctx, owner, sessionID)
		if err != nil {
			return false, err
		}
		if attempt == nil {
			return r.finishCompletedInputTurn(ctx, owner, sessionID, commandID)
		}
		if attempt.CommandID != commandID {
			warnExpiryDecline(sessionID, commandID, "provider_recovery_frontier_belongs_to_another_command",
				"recovery_frontier_command_id", attempt.CommandID)
			return false, protocol.ErrPrecondition
		}
	}
	return true, r.store.FailProviderCommand(ctx, owner, sessionID, commandID, attempt.IntentID, reason)
}

// This only records an already-completed input turn; it cannot dispatch another provider or
// native step. Read and FinishCommand both retain the original lease generation fence.
func (r *Driver) finishCompletedInputTurn(ctx context.Context, owner sessionstore.Owner, sessionID, commandID string) (bool, error) {
	conversation, err := r.store.Read(ctx, owner)
	if err != nil {
		return false, err
	}
	if conversation.Pending != nil {
		warnExpiryDecline(sessionID, commandID, "conversation_has_pending_intent", "conversation_pending", true)
		return false, nil
	}
	if conversation.Stopped {
		warnExpiryDecline(sessionID, commandID, "conversation_stopped", "conversation_stopped", true)
		return false, nil
	}
	if !conversation.TurnComplete() {
		warnExpiryDecline(sessionID, commandID, "transcript_not_turn_complete", "transcript_turn_complete", false)
		return false, nil
	}
	if settledErr := conversation.Transcript.CheckSettled(); settledErr != nil {
		warnExpiryDecline(sessionID, commandID, "transcript_not_settled", "transcript_check_error", settledErr.Error())
		return false, nil
	}
	session, err := r.store.GetSession(ctx, sessionID, "")
	if err != nil {
		return false, err
	}
	if session.ConversationID != owner.ConversationID {
		warnExpiryDecline(sessionID, commandID, "session_conversation_mismatch",
			"session_conversation_id", session.ConversationID, "owner_conversation_id", owner.ConversationID)
		return false, nil
	}
	if session.Blocked {
		warnExpiryDecline(sessionID, commandID, "session_blocked", "session_blocked", true)
		return false, nil
	}
	if session.ActiveCommand == nil || *session.ActiveCommand != commandID {
		warnExpiryDecline(sessionID, commandID, "session_active_command_mismatch",
			"session_active_command", stringPointerValue(session.ActiveCommand))
		return false, nil
	}
	if session.ActiveTurn == nil || *session.ActiveTurn != commandID {
		warnExpiryDecline(sessionID, commandID, "session_active_turn_mismatch",
			"session_active_turn", stringPointerValue(session.ActiveTurn))
		return false, nil
	}
	return true, r.store.FinishCommand(ctx, owner, sessionID, commandID, sessionstore.TurnDone)
}

func stringPointerValue(value *string) string {
	if value == nil {
		return ""
	}
	return *value
}
