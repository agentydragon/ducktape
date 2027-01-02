package executor

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"sync"
	"sync/atomic"
	"time"

	"github.com/agentydragon/ducktape/agentplane/env/api/executorpb"
	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	"github.com/agentydragon/ducktape/agentplane/observability/grpctracing"
	"github.com/agentydragon/ducktape/agentplane/protosettings/backoff"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/executionstate"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/executor/transport"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/executorintent"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/sessionconfig"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/sessionstore"
	samplersettings "github.com/agentydragon/ducktape/agentplane/sampler/internal/settings"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/toolcontract"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/tooloutput"
	"google.golang.org/grpc"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/protobuf/proto"
)

type Executor struct {
	setupExecutorRetry backoff.Backoff
	targets            *targets
	targeted           bool

	perCommandEnvironment bool
	budgets               samplersettings.ToolBudgets
	store                 *sessionstore.Store
	owner                 sessionstore.Owner
	transport             *transport.Transport
	cwd                   string
	codexPath             string
	inherit               string
	environment           map[string]string
	prepareMu             sync.Mutex
	workspacePrepared     atomic.Bool
	dispatchMu            sync.Mutex
	stopping              bool
	processMu             sync.Mutex
	processLocks          map[string]*sync.Mutex
	processChanges        *processChangeBroadcaster
}

// PerCommandEnvironment selects the same nested command tools the provider sees.
func (e *Executor) PerCommandEnvironment() bool { return e.perCommandEnvironment }

// New restores local executor state without contacting the execution environment.
func New(ctx context.Context, store *sessionstore.Store, owner sessionstore.Owner, session *sessionstore.Session, settings samplersettings.Settings) (*Executor, func() error, error) {
	request := &sessionconfig.Configuration{}
	if err := proto.Unmarshal(session.Configuration, request); err != nil {
		return nil, nil, fmt.Errorf("decode stored sampler Session: %w", err)
	}
	var (
		connection *grpc.ClientConn
		err        error
	)
	if route := settings.GetIdentityExecutor(); route != nil {
		connection, err = dialIdentityExecutor(route.GetTarget(), settings.RPCTimeout(), peertls.ClientTLSFromConfig(route.GetTls()), request.GetExecutionIdentity().GetUid(), session.ID)
	} else {
		connection, err = grpc.NewClient(settings.GetInsecureLocaltestDirectExecutor().GetTarget(), grpctracing.ClientOptions(insecure.NewCredentials(),
			grpc.WithDisableRetry(),
		)...)
	}
	if err != nil {
		return nil, nil, err
	}
	client := executorpb.NewExecutorClient(connection)
	scope := &executorpb.ExecutionScope{ExpectedIncarnationUid: request.GetExpectedIncarnationUid()}
	if settings.GetInsecureLocaltestDirectExecutor() != nil {
		// Only the direct test backend bypasses Environments admission.
		scope.IdentityUid = new(request.GetExecutionIdentity().GetUid())
	}
	processChanges := &processChangeBroadcaster{}
	executor := &Executor{
		setupExecutorRetry:    settings.SetupExecutorRetry(),
		perCommandEnvironment: request.GetPerCommandEnvironment(),
		budgets:               settings.Tools(),
		store:                 store, owner: owner, cwd: request.GetSpec().GetCwd(), codexPath: settings.GetExecutorCodex(),
		inherit:     settings.GetExecutorInherit(),
		environment: map[string]string{"AGENTPLANE_SESSION_ID": session.ID}, processLocks: map[string]*sync.Mutex{}, processChanges: processChanges,
	}
	executor.workspacePrepared.Store(session.WorkspacePrepared)
	initialSessionID, err := store.ExecutorSessionToResume(ctx, owner)
	if err != nil {
		_ = connection.Close()
		return nil, nil, err
	}
	bindings := &storeBindings{store: store, owner: owner, workspacePrepared: &executor.workspacePrepared}
	config := transport.Config{
		Client: client, Connection: connection, Journal: bindings, Bindings: bindings, ProcessChanges: processChanges,
		SamplerSessionID: session.ID, EnvironmentUID: request.GetExecutor().GetTarget().GetUid(), Scope: scope, Lifetime: ctx, InitialSessionID: initialSessionID,
		RPCTimeout:           settings.RPCTimeout(),
		EffectJournalTimeout: settings.EffectJournalTimeout(),
		CleanupTimeout:       settings.ExecutorCleanupTimeout(),
		InitializeTimeout:    settings.ExecutorInitializeTimeout(), ReconnectTimeout: settings.ExecutorReconnectTimeout(),
	}
	executor.transport = transport.New(config)
	if executor.perCommandEnvironment {
		// The fixed transport owns the shared connection and is used only for setup.
		config.Connection = nil
		executor.targets = &targets{config: config, byUID: make(map[string]*Executor)}
	}
	return executor, executor.close, nil
}

// prepareWorkspace acquires execution only for an operation that needs it. The JavaScript host
// and model continuation do not depend on the executor being reachable.
func (e *Executor) prepareWorkspace(ctx context.Context) error {
	return e.prepareWorkspaceUsing(ctx, e.ensureSession)
}

func (e *Executor) ensureSession(ctx context.Context) error {
	_, err := operationValue(e.transport.EnsureSession(ctx))
	return err
}

func (e *Executor) prepareWorkspaceUsing(ctx context.Context, ensureSession func(context.Context) error) error {
	e.prepareMu.Lock()
	defer e.prepareMu.Unlock()
	if err := ensureSession(ctx); err != nil {
		return err
	}
	if e.targeted || e.workspacePrepared.Load() {
		return nil
	}
	processID, sessionID, unlock, err := e.startProcess(ctx, []string{"/bin/sh", "-c", "mkdir -p -- " + shellQuote(e.cwd)}, "/", e.environment, false)
	if err != nil {
		return err
	}
	observation, err := e.readProcess(ctx, processID, 30000)
	unlock()
	if err != nil {
		return err
	}
	if observation.exitCode == nil || *observation.exitCode != 0 {
		return &toolcontract.Rejection{Message: fmt.Sprintf("workspace preparation did not complete successfully (process session_id %d): %s; the requested operation was not dispatched", sessionID, tooloutput.LossyUTF8(observation.output.WithOmissionMarker()))}
	}
	if err := e.store.PreparedWorkspace(ctx, e.owner, e.transport.SamplerSessionID()); err != nil {
		return err
	}
	e.workspacePrepared.Store(true)
	return nil
}

func (e *Executor) Invoke(ctx context.Context, name string, arguments json.RawMessage) (any, error) {
	target, args, err := e.commandTarget(ctx, name, arguments)
	if err != nil {
		return nil, err
	}
	return target.invoke(ctx, name, args)
}

func (e *Executor) invoke(ctx context.Context, name string, arguments json.RawMessage) (any, error) {
	var result any
	var err error
	switch name {
	case "exec_command":
		result, err = e.execCommand(ctx, arguments)
	case "write_stdin":
		result, err = e.writeStdin(ctx, arguments)
	case "apply_patch":
		result, err = e.applyPatch(ctx, arguments)
	case "view_image":
		result, err = e.viewImage(ctx, arguments)
	default:
		return nil, &toolcontract.Rejection{Message: fmt.Sprintf("unsupported nested tool %q", name)}
	}
	if err != nil {
		return nil, e.outcomeToolError(ctx, err)
	}
	return result, nil
}

func (e *Executor) outcomeToolError(ctx context.Context, err error) error {
	if ctx.Err() != nil {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
	}
	// Resume failure wraps a transport error, but settlement belongs to this operation and its process.
	if notDispatched := transport.FindFailure(err, transport.FailureNotDispatched); notDispatched != nil {
		// ensureSessionLocked rejected this operation before recording or sending its
		// request. Without an associated process there is no prior process effect to
		// reconcile; an existing process keeps its prior unknown/running status.
		outcome := executorintent.Outcome_OUTCOME_NOT_DISPATCHED
		var afterSequence *uint64
		if notDispatched.ProcessID != "" {
			process, processErr := e.store.Process(ctx, e.owner, notDispatched.ProcessID)
			if processErr != nil {
				return fmt.Errorf("inspect process %s after failed executor reconnect: %w", notDispatched.ProcessID, processErr)
			}
			outcome = executorintent.Outcome_OUTCOME_UNKNOWN
			if process.Status == executionstate.ProcessStarting {
				outcome = executorintent.Outcome_OUTCOME_NOT_DISPATCHED
			}
			afterSequence = notDispatched.AfterSequence
			if afterSequence == nil {
				afterSequence = process.AfterSequence
			}
			if outcome == executorintent.Outcome_OUTCOME_NOT_DISPATCHED {
				if settleErr := e.store.ProcessResult(ctx, e.owner, notDispatched.ProcessID, afterSequence, executionstate.ProcessExited, nil, true); settleErr != nil {
					return fmt.Errorf("settle not-dispatched process %s after failed executor reconnect: %w", notDispatched.ProcessID, settleErr)
				}
			} else if abandonErr := e.store.AbandonProcess(ctx, e.owner, notDispatched.ProcessID, afterSequence, notDispatched.Output, outcome, notDispatched.ExecutionSessionID); abandonErr != nil {
				return fmt.Errorf("record process %s after failed executor reconnect: %w", notDispatched.ProcessID, abandonErr)
			}
		}
		failure := executionFailureProjection(notDispatched)
		failure.remoteOutcome = outcome
		failure.environmentState = executionEnvironmentStateFromError(notDispatched.Cause)
		if notDispatched.ProcessID != "" {
			failure.afterSequence = afterSequence
		}
		message, encodeErr := executionFailureMessage(failure)
		if encodeErr != nil {
			return fmt.Errorf("encode observed process connection failure: %w", encodeErr)
		}
		evidence := failure
		evidence.phase = ""
		return &ToolOutcomeError{rejection: &toolcontract.Rejection{Message: message}, evidence: evidence.intentEvidence()}
	}
	if source := transport.FindFailure(err, transport.FailureEnvironment, transport.FailureIncarnationFence); source != nil {
		failure := executionFailureProjection(source)
		if settleErr := e.settleExecutionFailure(ctx, failure); settleErr != nil {
			return settleErr
		}
		message, encodeErr := executionFailureMessage(failure)
		if encodeErr != nil {
			return fmt.Errorf("encode structured execution failure: %w", encodeErr)
		}
		return &ToolOutcomeError{rejection: &toolcontract.Rejection{Message: message}, evidence: failure.toolEvidence()}
	}
	if transportFailure := transport.FindFailure(err, transport.FailureTransport); transportFailure != nil {
		if transportFailure.ProcessID != "" {
			if abandonErr := e.store.AbandonProcess(ctx, e.owner, transportFailure.ProcessID, transportFailure.AfterSequence, transportFailure.Output, executorintent.Outcome_OUTCOME_UNKNOWN, transportFailure.ExecutionSessionID); abandonErr != nil {
				return fmt.Errorf("record unknown process %s outcome after %s transport failure: %w", transportFailure.ProcessID, transportFailure.Method, abandonErr)
			}
		}
		failure := executionFailureProjection(transportFailure)
		message, encodeErr := executionFailureMessage(failure)
		if encodeErr != nil {
			return fmt.Errorf("encode observed process failure: %w", encodeErr)
		}
		return &ToolOutcomeError{rejection: &toolcontract.Rejection{Message: message}, evidence: failure.intentEvidence()}
	}
	if rejected := transport.FindFailure(err, transport.FailureRejected); rejected != nil {
		if rejected.Method == transport.MethodProcessRead {
			if rejected.ProcessID == "" {
				return errors.New("settle rejected process/read without a process ID")
			}
			process, processErr := e.store.Process(ctx, e.owner, rejected.ProcessID)
			if processErr != nil {
				return fmt.Errorf("inspect process %s after rejected process/read: %w", rejected.ProcessID, processErr)
			}
			if process.Status == executionstate.ProcessExited || process.Status == executionstate.ProcessExitedUnread {
				return &toolcontract.Rejection{Message: rejected.Error()}
			}
			if process.Status != executionstate.ProcessAbandoned {
				afterSequence := rejected.AfterSequence
				if afterSequence == nil {
					afterSequence = process.AfterSequence
				}
				if abandonErr := e.store.AbandonProcess(ctx, e.owner, rejected.ProcessID, afterSequence, rejected.Output, executorintent.Outcome_OUTCOME_UNKNOWN, rejected.ExecutionSessionID); abandonErr != nil {
					return fmt.Errorf("record unknown process %s outcome after rejected process/read: %w", rejected.ProcessID, abandonErr)
				}
			}
			message := rejected.Error() + "; the process handle was abandoned with unknown outcome and was not replayed"
			return &ToolOutcomeError{
				rejection: &toolcontract.Rejection{Message: message},
				evidence: &executorintent.ExecutionFailure{
					Message: message, Method: string(transport.MethodProcessRead), IntentId: rejected.IntentID,
					ProcessId: rejected.ProcessID, ExecutionSessionId: rejected.ExecutionSessionID,
					RemoteOutcome: executorintent.Outcome_OUTCOME_UNKNOWN, AutomaticReplay: new(false),
				},
			}
		}
		return &toolcontract.Rejection{Message: rejected.Error()}
	}
	if unavailable := transport.FindFailure(err, transport.FailureScopeUnavailable); unavailable != nil {
		return &toolcontract.Rejection{Message: unavailable.Error()}
	}
	return err
}

func (e *Executor) settleExecutionFailure(ctx context.Context, failure executionFailureRecord) error {
	if failure.processID == "" {
		return nil
	}
	process, err := e.store.Process(ctx, e.owner, failure.processID)
	if err != nil {
		return fmt.Errorf("inspect process %s after structured execution failure: %w", failure.processID, err)
	}
	if failure.method == transport.MethodProcessStart && failure.remoteOutcome == executorintent.Outcome_OUTCOME_NOT_DISPATCHED && process.Status == executionstate.ProcessStarting {
		if err := e.store.ProcessResult(ctx, e.owner, failure.processID, failure.afterSequence, executionstate.ProcessExited, nil, true); err != nil {
			return fmt.Errorf("settle process %s after known not-dispatched start: %w", failure.processID, err)
		}
		return nil
	}
	if failure.remoteOutcome != executorintent.Outcome_OUTCOME_UNKNOWN || process.Status == executionstate.ProcessAbandoned || process.Status == executionstate.ProcessExited || process.Status == executionstate.ProcessExitedUnread {
		return nil
	}
	if err := e.store.AbandonProcess(ctx, e.owner, failure.processID, failure.afterSequence, failure.output, executorintent.Outcome_OUTCOME_UNKNOWN, failure.executionSessionID); err != nil {
		return fmt.Errorf("record unknown process %s outcome after structured execution failure: %w", failure.processID, err)
	}
	return nil
}

func executionEnvironmentStateFromError(err error) executorpb.ExecutionEnvironmentFailure_State {
	if environment := transport.FindFailure(err, transport.FailureEnvironment); environment != nil {
		return environment.EnvironmentState
	}
	return executorpb.ExecutionEnvironmentFailure_STATE_UNSPECIFIED
}

// Codex rust-v0.162.1 core/src/tools/handlers/unified_exec/exec_command.rs handle_call and
// core/src/unified_exec/process_manager.rs exec_command_inner.
func (e *Executor) execCommand(ctx context.Context, arguments json.RawMessage) (*unifiedExecResult, error) {
	args, err := parseExecCommand(arguments)
	if err != nil {
		return nil, err
	}
	ctx = transport.WithExpectedIncarnationUID(ctx, args.ExpectedIncarnationUID)
	shell := e.transport.ShellSnapshot()
	if shell != nil && !e.targeted {
		if _, err := args.plan(e.cwd, shell, e.budgets); err != nil {
			return nil, err
		}
	}
	if err := e.prepareWorkspace(ctx); err != nil {
		return nil, err
	}
	cwd, err := e.commandDirectory(ctx)
	if err != nil {
		return nil, err
	}
	plan, err := planExecCommand(arguments, cwd, e.transport.ShellSnapshot(), e.budgets)
	if err != nil {
		return nil, err
	}
	environment := maps.Clone(e.environment)
	maps.Copy(environment, unifiedExecEnvironment)
	processID, sessionID, unlock, err := e.startProcess(ctx, plan.argv, plan.cwd, environment, plan.tty)
	if err != nil {
		return nil, err
	}
	defer unlock()
	observation, err := e.readProcess(ctx, processID, plan.yieldMS)
	if err != nil {
		return nil, err
	}
	return observation.unifiedExecResult(&sessionID, plan.maxOutputTokens, newChunkID()), nil
}

// applyPatchResult is what a nested apply_patch call resolves to in JavaScript.
type applyPatchResult struct {
	Output    string `json:"output"`
	ExitCode  *int   `json:"exit_code"`
	SessionID *int   `json:"session_id,omitempty"`
}

func (e *Executor) applyPatch(ctx context.Context, arguments json.RawMessage) (*applyPatchResult, error) {
	var patch string
	if err := json.Unmarshal(arguments, &patch); err != nil || bytes.Equal(bytes.TrimSpace(arguments), []byte("null")) {
		return nil, &toolcontract.Rejection{Message: "apply_patch takes a patch string"}
	}
	if err := e.prepareWorkspace(ctx); err != nil {
		return nil, err
	}
	cwd, err := e.commandDirectory(ctx)
	if err != nil {
		return nil, err
	}
	processID, sessionID, unlock, err := e.startProcess(ctx, []string{e.codexPath, "--codex-run-as-apply-patch", patch}, cwd, e.environment, false)
	if err != nil {
		return nil, err
	}
	defer unlock()
	observation, err := e.readProcess(ctx, processID, 60000)
	if err != nil {
		return nil, err
	}
	result := &applyPatchResult{Output: tooloutput.LossyUTF8(observation.output.WithOmissionMarker()), ExitCode: observation.exitCode}
	if !observation.exited {
		result.SessionID = &sessionID
	}
	return result, nil
}
