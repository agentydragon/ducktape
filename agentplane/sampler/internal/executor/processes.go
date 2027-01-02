package executor

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math/rand/v2"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/agentydragon/ducktape/agentplane/env/api/executorpb"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/executionstate"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/executor/transport"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/executorintent"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/intentrecord"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/outputbuffer"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/sessionstore"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/toolcontract"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/tooloutput"
	"github.com/agentydragon/ducktape/agentplane/sampler/protocol"
	"github.com/google/uuid"
)

func processReadOutput(result *executorpb.ReadProcessResponse) []byte {
	var output []byte
	for _, chunk := range result.Chunks {
		output = append(output, chunk.Data...)
	}
	return output
}

func processExitCode(result *executorpb.ReadProcessResponse) *int {
	if result.ExitCode == nil {
		return nil
	}
	return new(int(*result.ExitCode))
}

func processReadUncertain(result *executorpb.ReadProcessResponse) bool {
	return result.Failure != nil || result.Closed && !result.Exited
}

func processReadDrained(result *executorpb.ReadProcessResponse) bool {
	return result.Exited && result.Closed && len(result.Chunks) == 0
}

func observedSequence(result *executorpb.ReadProcessResponse, previous *uint64) *uint64 {
	if result.NextSeq == 0 {
		return previous
	}
	sequence := result.NextSeq - 1
	return &sequence
}

func (e *Executor) uncertainProcessRead(ctx context.Context, processID string, result *executorpb.ReadProcessResponse, after *uint64, output *outputbuffer.Buffer) *transport.Failure {
	reason := "output stream closed before an exit was observed"
	if result.Failure != nil {
		reason = *result.Failure
	}
	return &transport.Failure{
		Kind: transport.FailureTransport, Method: transport.MethodProcessRead, Phase: "observation", ProcessID: processID,
		ExecutionSessionID: e.retainedExecutorSession(ctx), AfterSequence: after, Output: output,
		RemoteOutcome: executorintent.Outcome_OUTCOME_UNKNOWN,
		Cause:         errors.New("process observation ended without a confirmed outcome: " + reason),
	}
}

// startProcess registers a model-visible process under a fresh unified exec session number and
// launches it. The returned unlock releases the process lock held from registration on.
// Codex rust-v0.162.1 core/src/unified_exec/process_manager.rs allocate_process_id: random in
// [1000, 100000), unused by unreleased processes; the exec-server process ID embeds it.
func (e *Executor) startProcess(ctx context.Context, argv []string, cwd string, environment map[string]string, tty bool) (string, int, func(), error) {
	e.dispatchMu.Lock()
	defer e.dispatchMu.Unlock()
	if e.stopping {
		return "", 0, nil, errors.New("process dispatch stopped by interrupt")
	}
	var processID string
	var sessionID int
	var lock *sync.Mutex
	for {
		sessionID = 1_000 + rand.IntN(99_000)
		processID = fmt.Sprintf("%d-%s", sessionID, uuid.NewString())
		lock = e.processLock(processID)
		lock.Lock()
		err := e.store.RegisterModelProcess(ctx, e.owner, processID, sessionID, tty)
		if err == nil {
			break
		}
		lock.Unlock()
		if !errors.Is(err, sessionstore.ErrConflict) {
			return "", 0, nil, err
		}
	}
	_, err := operationValue(e.transport.Start(ctx, &executorpb.StartProcessRequest{
		ProcessId: processID, Argv: argv, Cwd: fileURI(cwd), EnvironmentPolicy: e.envPolicy(), Environment: environment, Tty: tty,
	}))
	if err != nil {
		failure := transport.FindFailure(err, transport.FailureRejected, transport.FailureIncarnationFence)
		if failure != nil && failure.Method == transport.MethodProcessStart &&
			(failure.Kind == transport.FailureRejected || failure.RemoteOutcome == executorintent.Outcome_OUTCOME_NOT_DISPATCHED) {
			// No process exists; release its session number.
			if settleErr := e.store.ProcessResult(ctx, e.owner, processID, nil, executionstate.ProcessExited, nil, true); settleErr != nil {
				lock.Unlock()
				return "", 0, nil, fmt.Errorf("record rejected process start %s: %w", processID, settleErr)
			}
		}
		lock.Unlock()
		e.signalProcessChange()
		return "", 0, nil, err
	}
	if err := e.store.ProcessResult(ctx, e.owner, processID, nil, executionstate.ProcessRunning, nil, false); err != nil {
		lock.Unlock()
		e.signalProcessChange()
		return "", 0, nil, err
	}
	return processID, sessionID, func() {
		lock.Unlock()
		e.signalProcessChange()
	}, nil
}

// The deployment selects inheritance; the Sampler adds this Session's variables.
func (e *Executor) envPolicy() *executorpb.ExecutionEnvironmentPolicy {
	return &executorpb.ExecutionEnvironmentPolicy{Inherit: e.inherit, IgnoreDefaultExcludes: true, Set: e.environment}
}

// newChunkID is six random hex digits.
// Codex rust-v0.162.1 core/src/unified_exec/mod.rs generate_chunk_id.
func newChunkID() string {
	return fmt.Sprintf("%06x", rand.IntN(1<<24))
}

func (e *Executor) Setup(ctx context.Context, script string, output func(string, []byte) error) (int, error) {
	if err := e.prepareWorkspaceUsing(ctx, e.ensureSetupSession); err != nil {
		return 0, err
	}
	processID := uuid.NewString()
	if err := e.store.RegisterProcess(ctx, e.owner, processID, false); err != nil {
		return 0, err
	}
	if _, err := operationValue(e.transport.Start(ctx, &executorpb.StartProcessRequest{
		ProcessId: processID, Argv: []string{"/bin/sh", "-eu", "-c", script}, Cwd: fileURI(e.cwd), EnvironmentPolicy: e.envPolicy(), Environment: e.environment,
	})); err != nil {
		return 0, e.outcomeToolError(ctx, err)
	}
	if err := e.store.ProcessResult(ctx, e.owner, processID, nil, executionstate.ProcessRunning, nil, false); err != nil {
		return 0, err
	}
	var after *uint64
	observed := outputbuffer.New(outputbuffer.MaxBytes)
	for {
		changed := e.ProcessChanges()
		pageCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
		result, err := operationValue(e.transport.Read(pageCtx, &executorpb.ReadProcessRequest{ProcessId: processID, AfterSeq: after, MaxBytes: 65536, WaitMs: 1000},
			transport.ReadOptions{ObservedOutput: observed}))
		cancel()
		if err != nil {
			return 0, e.outcomeToolError(ctx, err)
		}
		chunks := result.Chunks
		for _, chunk := range chunks {
			observed.Append(chunk.Data)
			if err := output(chunk.Stream, chunk.Data); err != nil {
				return 0, err
			}
		}
		after = observedSequence(result, after)
		if processReadUncertain(result) {
			_ = e.store.ProcessResult(ctx, e.owner, processID, after, executionstate.ProcessUnknown, nil, false)
			return 0, fmt.Errorf("setup process outcome unknown: %v", result.Failure)
		}
		if processReadDrained(result) {
			exitCode := processExitCode(result)
			if exitCode == nil {
				return 0, errors.New("setup process exited without an exit code")
			}
			if err := e.store.ProcessResult(ctx, e.owner, processID, after, executionstate.ProcessExited, exitCode, false); err != nil {
				return 0, err
			}
			return *exitCode, nil
		}
		if len(chunks) == 0 {
			select {
			case <-ctx.Done():
				return 0, ctx.Err()
			case <-changed:
			}
		}
	}
}

// Retry only a recorded refusal before setup dispatch. An untyped RPC failure does not establish
// whether OpenSession reached the Executor, and no script or workspace operation is replayed.
func (e *Executor) ensureSetupSession(ctx context.Context) error {
	for attempt := 0; ; attempt++ {
		if err := ctx.Err(); err != nil {
			return err
		}
		err := e.ensureSession(ctx)
		failure := transport.FindFailure(err, transport.FailureEnvironment)
		if failure == nil || failure.Method != transport.MethodInitialize ||
			failure.RemoteOutcome != executorintent.Outcome_OUTCOME_NOT_DISPATCHED {
			return err
		}
		switch failure.EnvironmentState {
		case executorpb.ExecutionEnvironmentFailure_STATE_STARTING,
			executorpb.ExecutionEnvironmentFailure_STATE_NOT_READY,
			executorpb.ExecutionEnvironmentFailure_STATE_CONTROL_ROUTE_UNAVAILABLE:
		default:
			return err
		}
		delay, retry := e.setupExecutorRetry.Attempt(attempt)
		if !retry {
			return err
		}
		timer := time.NewTimer(delay)
		select {
		case <-ctx.Done():
			timer.Stop()
			return ctx.Err()
		case <-timer.C:
		}
	}
}

// Codex rust-v0.162.1 core/src/tools/handlers/unified_exec/write_stdin.rs handle_call and
// core/src/unified_exec/process_manager.rs write_stdin_inner.
func (e *Executor) writeStdin(ctx context.Context, arguments json.RawMessage) (*unifiedExecResult, error) {
	plan, err := planWriteStdin(arguments, e.budgets)
	if err != nil {
		return nil, err
	}
	process, err := e.store.ProcessByModelSession(ctx, e.owner, plan.sessionID)
	if errors.Is(err, protocol.ErrMissing) {
		return nil, &toolcontract.Rejection{Message: fmt.Sprintf("write_stdin failed: Unknown process id %d", plan.sessionID)}
	}
	if err != nil {
		return nil, err
	}
	lock := e.processLock(process.ID)
	lock.Lock()
	defer func() {
		lock.Unlock()
		e.signalProcessChange()
	}()
	// Revalidate under the lock: the number may have been released and reused meanwhile.
	process, err = e.store.ProcessByModelSession(ctx, e.owner, plan.sessionID)
	if errors.Is(err, protocol.ErrMissing) {
		return nil, &toolcontract.Rejection{Message: fmt.Sprintf("write_stdin failed: Unknown process id %d", plan.sessionID)}
	}
	if err != nil {
		return nil, err
	}
	if process.Status != executionstate.ProcessRunning && process.Status != executionstate.ProcessExitedUnread {
		if process.Status == executionstate.ProcessAbandoned {
			return nil, &toolcontract.Rejection{Message: fmt.Sprintf("write_stdin failed: process %d has an unknown remote outcome and its handle is abandoned; no input was sent", plan.sessionID)}
		}
		return nil, &toolcontract.Rejection{Message: fmt.Sprintf("session %d is %s; its remote outcome is unknown", plan.sessionID, process.Status)}
	}
	if plan.chars != "" {
		if !process.TTY {
			if plan.chars != interruptInput {
				return nil, &toolcontract.Rejection{Message: "write_stdin failed: " + stdinClosedMessage}
			}
			if process.Status == executionstate.ProcessRunning && process.ExitCode == nil {
				if err := e.dispatchInput(func() error {
					_, err := operationValue(e.transport.Signal(ctx, &executorpb.SignalProcessRequest{ProcessId: process.ID, Signal: "interrupt"}))
					return err
				}); err != nil {
					return nil, err
				}
			}
		} else if process.Status == executionstate.ProcessRunning && process.ExitCode == nil {
			// A write to an exited terminal is moot; the poll below reports the exit.
			if err := e.dispatchInput(func() error {
				result, err := operationValue(e.transport.Write(ctx, &executorpb.WriteProcessRequest{ProcessId: process.ID, Data: []byte(plan.chars), WriteId: uuid.NewString()}))
				if err != nil {
					return err
				}
				if result.WriteStatus != "accepted" {
					return &toolcontract.Rejection{Message: "write_stdin failed: " + writeToStdinFailedMessage}
				}
				return nil
			}); err != nil {
				return nil, err
			}
			// Give the process a brief window to react, as upstream does, before polling.
			select {
			case <-time.After(100 * time.Millisecond):
			case <-ctx.Done():
				return nil, ctx.Err()
			}
		}
	}
	observation, err := e.readProcess(ctx, process.ID, plan.yieldMS)
	if err != nil {
		return nil, err
	}
	return observation.unifiedExecResult(process.ModelSessionID, plan.maxOutputTokens, newChunkID()), nil
}

func (e *Executor) dispatchInput(send func() error) error {
	e.dispatchMu.Lock()
	defer e.dispatchMu.Unlock()
	if e.stopping {
		return errors.New("stdin dispatch stopped by interrupt")
	}
	return send()
}

// readProcess collects output until the process exits or the yield deadline passes. The caller
// holds the process lock.
func (e *Executor) readProcess(ctx context.Context, processID string, yieldMS int) (*processObservation, error) {
	process, err := e.store.Process(ctx, e.owner, processID)
	if err != nil {
		return nil, err
	}
	output, err := outputbuffer.Restore(outputbuffer.MaxBytes, process.BufferedOutput, process.OmittedBytes)
	if err != nil {
		return nil, err
	}
	after := process.AfterSequence
	exitCode := process.ExitCode
	if process.Status == executionstate.ProcessExitedUnread {
		if err := e.store.ProcessResult(ctx, e.owner, processID, after, executionstate.ProcessExited, process.ExitCode, true); err != nil {
			return nil, err
		}
		return &processObservation{output: output, exitCode: process.ExitCode, exited: true}, nil
	}
	start := time.Now()
	deadline := start.Add(time.Duration(yieldMS) * time.Millisecond)
	yield := func() (*processObservation, error) {
		if err := e.store.ProcessResult(ctx, e.owner, processID, after, executionstate.ProcessRunning, exitCode, true); err != nil {
			return nil, err
		}
		return &processObservation{output: output, exitCode: exitCode, wallTime: time.Since(start).Seconds()}, nil
	}
	for {
		changed := e.ProcessChanges()
		waitMS := min(max(int(time.Until(deadline)/time.Millisecond), 0), 1000)
		attemptTimeout := time.Duration(waitMS+eRPCSlackMS) * time.Millisecond
		pageCtx, cancel := context.WithTimeout(ctx, e.transport.ReadBudget(attemptTimeout))
		result, rpcErr := operationValue(e.transport.Read(pageCtx,
			&executorpb.ReadProcessRequest{ProcessId: processID, AfterSeq: after, MaxBytes: 65536, WaitMs: uint32(waitMS)},
			transport.ReadOptions{AttemptTimeout: attemptTimeout, ObservedOutput: output}))
		cancel()
		if rpcErr != nil {
			if failure := transport.FindFailure(rpcErr, transport.FailureNotDispatched); failure != nil {
				failure.AfterSequence, failure.Output = after, output
			}
			if failure := transport.FindFailure(rpcErr, transport.FailureTransport); failure != nil {
				failure.AfterSequence, failure.Output = after, output
			}
			if failure := transport.FindFailure(rpcErr, transport.FailureRejected); failure != nil && failure.Method == transport.MethodProcessRead {
				failure.AfterSequence, failure.Output = after, output
			}
			if failure := transport.FindFailure(rpcErr, transport.FailureEnvironment); failure != nil && failure.Method == transport.MethodProcessRead {
				failure.AfterSequence, failure.Output = after, output
			}
			if failure := transport.FindFailure(rpcErr, transport.FailureIncarnationFence); failure != nil && failure.Method == transport.MethodProcessRead {
				failure.AfterSequence, failure.Output = after, output
			}
			return nil, rpcErr
		}
		for _, chunk := range result.Chunks {
			output.Append(chunk.Data)
		}
		after = observedSequence(result, after)
		if result.Exited && result.ExitCode != nil {
			exitCode = processExitCode(result)
		}
		if processReadUncertain(result) {
			return nil, e.uncertainProcessRead(ctx, processID, result, after, output)
		}
		if processReadDrained(result) {
			if err := e.store.ProcessResult(ctx, e.owner, processID, after, executionstate.ProcessExited, exitCode, true); err != nil {
				return nil, err
			}
			return &processObservation{output: output, exitCode: exitCode, exited: true, wallTime: time.Since(start).Seconds()}, nil
		}
		if !time.Now().Before(deadline) {
			return yield()
		}
		if len(result.Chunks) == 0 {
			timer := time.NewTimer(time.Until(deadline))
			select {
			case <-ctx.Done():
				timer.Stop()
				return nil, ctx.Err()
			case <-changed:
				timer.Stop()
			case <-timer.C:
				return yield()
			}
		}
	}
}

const eRPCSlackMS = 5000

func (e *Executor) ReconcileProcesses(ctx context.Context, timeout time.Duration) (bool, error) {
	state, err := e.store.ExecutionState(ctx, e.owner)
	if err != nil {
		return false, err
	}
	progressed := false
	for _, process := range state.Processes {
		if process.Status == executionstate.ProcessExited || process.Status == executionstate.ProcessExitedUnread {
			continue
		}
		target, err := e.processTarget(ctx, process.EnvironmentUID)
		if err != nil {
			return progressed, err
		}
		result, err := target.reconcileProcess(ctx, process.ID, timeout)
		if err != nil {
			return progressed, err
		}
		switch result {
		case processUpdated:
			progressed = true
		case processScanStopped:
			if process.EnvironmentUID == nil {
				return true, nil
			}
			progressed = true
		}
	}
	return progressed, nil
}

type processReconciliation int

const (
	processUnchanged processReconciliation = iota
	processUpdated
	processScanStopped // Recorded a failure that ends this scan.
)

func (e *Executor) reconcileProcess(ctx context.Context, processID string, timeout time.Duration) (processReconciliation, error) {
	lock := e.processLock(processID)
	if !lock.TryLock() {
		return processUnchanged, nil
	}
	defer lock.Unlock()
	row, err := e.store.Process(ctx, e.owner, processID)
	if err != nil {
		return processUnchanged, err
	}
	if row.Status == executionstate.ProcessAbandoned || row.Status == executionstate.ProcessExited || row.Status == executionstate.ProcessExitedUnread {
		return processUnchanged, nil
	}
	if row.Status != executionstate.ProcessRunning {
		return processUnchanged, fmt.Errorf("cannot reconcile remote process in state %s", row.Status)
	}
	readOutput, err := outputbuffer.Restore(outputbuffer.MaxBytes, row.BufferedOutput, row.OmittedBytes)
	if err != nil {
		return processUnchanged, err
	}
	pageCtx, cancel := context.WithTimeout(ctx, e.transport.ReadBudget(timeout))
	result, rpcErr := operationValue(e.transport.Read(pageCtx,
		&executorpb.ReadProcessRequest{ProcessId: row.ID, AfterSeq: row.AfterSequence, MaxBytes: 65536},
		transport.ReadOptions{AttemptTimeout: timeout, ObservedOutput: readOutput}))
	cancel()
	if rpcErr != nil {
		fence := transport.FindFailure(rpcErr, transport.FailureIncarnationFence)
		rejected := transport.FindFailure(rpcErr, transport.FailureRejected)
		if (fence != nil && fence.Method == transport.MethodProcessRead) ||
			(rejected != nil && rejected.Method == transport.MethodProcessRead) {
			handled := e.outcomeToolError(ctx, rpcErr)
			var toolFailure *toolcontract.Rejection
			if !errors.As(handled, &toolFailure) {
				return processUnchanged, handled
			}
			return processUpdated, nil
		}
		transportFailure := transport.FindFailure(rpcErr, transport.FailureTransport)
		if transportFailure != nil {
			transportFailure.AfterSequence = row.AfterSequence
		}
		if transportFailure != nil || fence != nil || transport.FindFailure(rpcErr, transport.FailureNotDispatched, transport.FailureEnvironment) != nil {
			handled := e.outcomeToolError(ctx, rpcErr)
			var toolOutcome *ToolOutcomeError
			if !errors.As(handled, &toolOutcome) {
				return processUnchanged, handled
			}
			return processScanStopped, nil
		}
		return processUnchanged, rpcErr
	}
	if processReadUncertain(result) {
		for _, chunk := range result.Chunks {
			readOutput.Append(chunk.Data)
		}
		after := observedSequence(result, row.AfterSequence)
		failure := e.uncertainProcessRead(ctx, row.ID, result, after, readOutput)
		handled := e.outcomeToolError(ctx, failure)
		if !errors.As(handled, new(*ToolOutcomeError)) {
			return processUnchanged, handled
		}
		return processScanStopped, nil
	}
	drained := processReadDrained(result)
	exitCode := processExitCode(result)
	newExit := result.Exited && exitCode != nil && (row.ExitCode == nil || *row.ExitCode != *exitCode)
	if len(result.Chunks) > 0 || drained || newExit {
		var seq uint64
		if after := observedSequence(result, nil); after != nil {
			seq = *after
		}
		if err := e.store.RetainProcessOutput(ctx, e.owner, row.ID, seq, processReadOutput(result), drained, exitCode); err != nil {
			return processUnchanged, err
		}
		return processUpdated, nil
	}
	return processUnchanged, nil
}

// StopDispatch prevents new process mutations from being dispatched.
func (e *Executor) StopDispatch() {
	if e.targets != nil {
		e.targets.mu.Lock()
		e.targets.stopped = true
		for _, target := range e.targets.byUID {
			target.StopDispatch()
		}
		e.targets.mu.Unlock()
	}
	e.dispatchMu.Lock()
	e.stopping = true
	e.dispatchMu.Unlock()
}

// ResumeDispatch reopens the owner's binding after the interrupted work is settled.
func (e *Executor) ResumeDispatch() {
	if e.targets != nil {
		e.targets.mu.Lock()
		e.targets.stopped = false
		for _, target := range e.targets.byUID {
			target.ResumeDispatch()
		}
		e.targets.mu.Unlock()
	}
	e.dispatchMu.Lock()
	e.stopping = false
	e.dispatchMu.Unlock()
}

// InterruptAll terminates every running process and reports each by process ID.
func (e *Executor) InterruptAll(ctx context.Context, timeout time.Duration) (map[string]*intentrecord.ProcessStop, error) {
	e.StopDispatch()
	state, err := e.store.ExecutionState(ctx, e.owner)
	if err != nil {
		return nil, err
	}
	outcomes := map[string]*intentrecord.ProcessStop{}
	for _, process := range state.Processes {
		if process.Status == executionstate.ProcessExitedUnread || process.Status == executionstate.ProcessExited {
			continue
		}
		target, err := e.processTarget(ctx, process.EnvironmentUID)
		if err != nil {
			return outcomes, err
		}
		intent, err := e.store.RecordProcessInterruptIntent(ctx, target.owner, &intentrecord.ProcessInterruptRequest{ProcessId: process.ID})
		if err != nil {
			return outcomes, err
		}
		requestCtx, cancel := context.WithTimeout(ctx, timeout)
		_, terminateErr := operationValue(target.transport.Terminate(requestCtx, &executorpb.TerminateProcessRequest{ProcessId: process.ID}))
		cancel()
		if terminateErr == nil {
			lock := target.processLock(process.ID)
			lock.Lock()
			result, readErr := target.readProcess(ctx, process.ID, 3000)
			lock.Unlock()
			if readErr == nil && result.exited {
				exited := &intentrecord.ExitedProcess{Output: tooloutput.LossyUTF8(result.output.WithOmissionMarker())}
				if result.exitCode != nil {
					exited.ExitCode = new(int32(*result.exitCode))
				}
				outcomes[process.ID] = &intentrecord.ProcessStop{Outcome: &intentrecord.ProcessStop_Exited{Exited: exited}}
				if err := e.store.FinishProcessInterruptIntent(ctx, target.owner, intent, &intentrecord.ProcessInterruptResult{
					Outcome: &intentrecord.ProcessInterruptResult_Exited{Exited: exited},
				}); err != nil {
					return outcomes, err
				}
				continue
			}
			terminateErr = readErr
		}
		outcomes[process.ID] = &intentrecord.ProcessStop{Outcome: &intentrecord.ProcessStop_Error{Error: fmt.Sprint(terminateErr)}}
	}
	return outcomes, nil
}

func (e *Executor) processLock(id string) *sync.Mutex {
	e.processMu.Lock()
	defer e.processMu.Unlock()
	if e.processLocks[id] == nil {
		e.processLocks[id] = &sync.Mutex{}
	}
	return e.processLocks[id]
}

func shellQuote(value string) string {
	return "'" + strings.ReplaceAll(value, "'", "'\\''") + "'"
}

func fileURI(path string) string {
	return (&url.URL{Scheme: "file", Path: path}).String()
}
