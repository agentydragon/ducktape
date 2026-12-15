package session

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/agentydragon/ducktape/agentplane/env/runtime/internal/lifecycle"

	"github.com/agentydragon/ducktape/agentplane/env/runtime/codexappserver"
	"github.com/agentydragon/ducktape/agentplane/env/runtime/harness"
	"github.com/agentydragon/ducktape/agentplane/env/runtime/internal/oneoff"
	"github.com/agentydragon/ducktape/agentplane/env/runtime/internal/retained"
	"github.com/agentydragon/ducktape/agentplane/env/runtime/internal/scripts"
	"github.com/agentydragon/ducktape/agentplane/env/runtime/journal"
	"github.com/agentydragon/ducktape/agentplane/env/runtime/supervision"
	eventpb "github.com/agentydragon/ducktape/agentplane/proto/event"
	sessionpb "github.com/agentydragon/ducktape/agentplane/proto/session"
	"github.com/cosi-project/runtime/pkg/state"
	"go.uber.org/zap"
)

const (
	autosuspendActiveTurn     = "ActiveTurn"
	autosuspendPendingCommand = "PendingCommand"
	autosuspendActivation     = "Activation"
)

type Session struct {
	deps                                                   sessionDependencies
	id                                                     string
	record                                                 *retained.Record
	journal                                                *journal.Journal
	mu                                                     sync.Mutex
	recordMu                                               sync.Mutex
	loading                                                bool
	notifiedBlockers                                       blockerNotification
	admitMu                                                sync.Mutex
	writeMu                                                sync.Mutex
	process                                                *supervision.ManagedProcess
	adapter                                                harness.Adapter
	processID                                              string
	processState                                           sessionpb.ProcessState
	nativeStop                                             stopReason
	preparation, dispatching, inspection, halting, sealing *oneoff.Operation
	controlDispatches                                      map[string]chan struct{}
	reconciliations                                        []*pendingReconciliation
	activeTurn                                             string
	setup                                                  sessionpb.SetupState
	launch                                                 sessionpb.LaunchOutcome
	harnessFailure                                         *uint64
	setupJob, stopping                                     *oneoff.Operation
	connection                                             *nativeConnection
	work                                                   sync.WaitGroup
	operationStartFailed                                   bool
	pending                                                map[string]bool
	dispatched                                             map[string]bool
	interrupts                                             map[string]string

	// cutoff is guarded by admitMu. A non-nil cutoff forbids new command IDs;
	// only a completed successor reopen clears it.
	cutoff *admissionCutoff

	// codexAppServer is the shared app-server incarnation hosting this Codex Session's thread.
	codexAppServer  *codexappserver.Process
	codexAttachment *codexappserver.Attachment
	codexExitEpoch  uint64
}

// Session dependencies name only the capabilities that one session needs. The Environment Runtime
// admission barrier and registry are deliberately absent.
type sessionDependencies struct {
	admission          lifecycle.EnvironmentAdmissionGuard
	ctx                context.Context
	state              state.State
	store              *retained.Store
	claude             *harness.LaunchConfig
	harnessEnvironment map[string]string
	debugCheckpoint    *DebugCheckpointConfig
	scripts            *scripts.Runner
	codexAppServer     *codexappserver.Host
	waitBootstrap      func(context.Context) error
	environmentState   func() Environment
	ensureWorkspace    func(context.Context, string) (string, error)
	launchProcess      func(context.Context, string, supervision.ProcessConfig) (*supervision.ManagedProcess, error)
	resolveModelConfig func(context.Context, sessionpb.Harness, string) (*int, error)
	publish            func(*Session, bool)
	signalOperation    func(string) error
	changed            func()
	summaryChanged     func()
	fail               func(error)
}

func newSession(deps sessionDependencies, id string, record *retained.Record, journal *journal.Journal) *Session {
	s := &Session{deps: deps, id: id, record: record, journal: journal, pending: map[string]bool{}, dispatched: map[string]bool{}, controlDispatches: map[string]chan struct{}{}, interrupts: map[string]string{}, launch: sessionpb.LaunchOutcome_LAUNCH_OUTCOME_PENDING, setup: sessionpb.SetupState_SETUP_STATE_NOT_REQUIRED}
	if len(record.SetupScript) != 0 {
		s.setup = sessionpb.SetupState_SETUP_STATE_RUNNING
	}
	s.connection = &nativeConnection{deps: nativeConnectionDependencies{
		ctx: deps.ctx, journal: journal,
		send:       func(ctx context.Context, frame json.RawMessage) error { return s.sendNative(ctx, deps.ctx, frame) },
		afterBatch: s.wake,
		stderr: func(ctx context.Context, data []byte) error {
			return s.Emit(ctx, harness.Observation(&eventpb.HarnessStderr{Data: data}), nil)
		},
		ended: s.harnessEnded, fail: deps.fail,
	}}
	s.activeTurn = journal.RecoveryState().ActiveTurnID
	return s
}

func (s *Session) Session() harness.SessionSnapshot {
	s.mu.Lock()
	native := ""
	if s.record.NativeSessionId != nil {
		native = *s.record.NativeSessionId
	}
	var budget *int
	if s.record.TotalContextBudgetTokens != nil {
		value := int(*s.record.TotalContextBudgetTokens)
		budget = &value
	}
	spec := s.sessionSpec(s.journal.RecoveryState())
	snapshot := harness.SessionSnapshot{Directory: s.directory(), Cwd: s.record.Cwd, Model: spec.Model, ReasoningEffort: spec.ReasoningEffort, Instructions: s.record.Instructions, NativeSessionID: native, TotalContextBudgetTokens: budget, ActiveTurnID: s.activeTurn, Environment: s.environment()}
	s.mu.Unlock()
	snapshot.Resuming = s.lifecycleStatus().Resuming
	return snapshot
}

// environment keeps Session identity scoped to this Session's own harness process.
func (s *Session) environment() map[string]string {
	return map[string]string{"AGENTPLANE_SESSION_ID": s.ID()}
}

// nativeTurnID includes events already applied inside an uncommitted native
// batch. Readers that need a matching cursor use journal.RecoveryState.
func (s *Session) nativeTurnID() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.activeTurn
}

func (s *Session) hostedAdapter() harness.Adapter {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.adapter
}
func (s *Session) Journal() harness.AdapterJournal { return s.journal }
func (s *Session) ensureReady(ctx context.Context) error {
	if err := s.waitSetup(ctx); err != nil {
		return err
	}
	s.mu.Lock()
	setup := s.setup
	s.mu.Unlock()
	if s.executionClosed() {
		return errors.New("the session is sealed")
	}
	if setup == sessionpb.SetupState_SETUP_STATE_FAILED || setup == sessionpb.SetupState_SETUP_STATE_INTERRUPTED || setup == sessionpb.SetupState_SETUP_STATE_RUNNING {
		return errors.New("session setup failed or was interrupted; create a new session")
	}
	if err := s.deps.waitBootstrap(ctx); err != nil {
		return err
	}
	s.mu.Lock()
	previous, shared := s.process, s.codexAppServer != nil
	s.mu.Unlock()
	if previous != nil && !shared && !previous.Running() {
		if _, err := previous.Wait(ctx); err != nil {
			return fmt.Errorf("previous harness cleanup failed: %w", err)
		}
		// The exited process may still be recording frames and clearing its
		// attachment. Join those callbacks before installing a successor.
		s.connection.join()
	}
	return s.startHarness(ctx)
}

func (s *Session) load(ctx context.Context) error {
	for cursor := uint64(0); ; {
		s.mu.Lock()
		needsPrefix := s.setup == sessionpb.SetupState_SETUP_STATE_RUNNING || s.launch == sessionpb.LaunchOutcome_LAUNCH_OUTCOME_PENDING
		s.mu.Unlock()
		if !needsPrefix {
			break
		}
		entries, err := s.journal.Since(ctx, cursor, 128)
		if err != nil {
			return err
		}
		if len(entries) == 0 {
			break
		}
		for _, entry := range entries {
			s.apply(entry, nil)
			cursor = entry.Cursor
			s.mu.Lock()
			resolved := s.setup != sessionpb.SetupState_SETUP_STATE_RUNNING && s.launch != sessionpb.LaunchOutcome_LAUNCH_OUTCOME_PENDING
			s.mu.Unlock()
			if resolved {
				break
			}
		}
	}
	// Prefix scanning recovers one-shot launch/setup outcomes only. Current turn state comes
	// from the durable checkpoint and must not be replaced by an early historical prefix.
	s.mu.Lock()
	s.activeTurn = s.journal.RecoveryState().ActiveTurnID
	s.mu.Unlock()
	commands, err := s.journal.PendingCommands(ctx)
	if err != nil {
		return err
	}
	for _, c := range commands {
		s.pending[c.CommandId] = true
	}
	s.harnessFailure, err = s.journal.LatestHarnessFailureCursor(ctx)
	if err != nil {
		return err
	}
	return nil
}

func (s *Session) recover(ctx context.Context) error {
	if s.journal.SealState() != nil {
		return nil
	}
	s.mu.Lock()
	setup := s.setup
	s.mu.Unlock()
	if setup == sessionpb.SetupState_SETUP_STATE_RUNNING {
		if err := s.Emit(ctx, harness.Observation(&eventpb.SetupInterrupted{}), nil); err != nil {
			return err
		}
	}
	if s.journal.RecoveryState().HarnessRunning {
		if err := s.Emit(ctx, harness.Observation(&eventpb.HarnessLost{}), nil); err != nil {
			return err
		}
	}
	if err := s.loseActiveTurn(ctx, "the Environment Runtime restarted while the turn was active"); err != nil {
		return err
	}
	commands, err := s.journal.PendingCommandRecords(ctx)
	if err != nil {
		return err
	}
	for _, record := range commands {
		if record.Command.GetInterruptTurn() != nil && !record.DispatchPlanned {
			if err := s.NoopCommand(ctx, record.Command.CommandId, "the target turn is no longer active after the Environment Runtime restarted", nil); err != nil {
				return err
			}
		}
	}
	return nil
}

func (s *Session) settleUndispatched(ctx context.Context, reason string) error {
	commands, err := s.journal.PendingCommandRecords(ctx)
	if err != nil {
		return err
	}
	for _, record := range commands {
		if !record.DispatchPlanned {
			if err := s.FailCommand(ctx, record.Command.CommandId, reason, nil); err != nil {
				return err
			}
		}
	}
	return nil
}

// halt ends this Session's work on its harness: it cancels preparation, waits for setup and dispatch,
// then interrupts the active turn and waits for it to end. The harness stops afterwards, in
// stopProcess or with the shared Codex app-server.
func (s *Session) halt(ctx context.Context, reason stopReason) {
	s.admitMu.Lock()
	s.mu.Lock()
	preparation := s.preparation
	dispatching := s.dispatching
	setupJob := s.setupJob
	s.mu.Unlock()
	s.admitMu.Unlock()
	if preparation != nil {
		preparation.Cancel()
		<-preparation.Done()
	}
	if dispatching != nil {
		<-dispatching.Done()
	}
	if setupJob != nil {
		<-setupJob.Done()
	}
	s.mu.Lock()
	controls := make([]chan struct{}, 0, len(s.controlDispatches))
	for _, control := range s.controlDispatches {
		controls = append(controls, control)
	}
	s.mu.Unlock()
	for _, control := range controls {
		<-control
	}
	s.admitMu.Lock()
	s.mu.Lock()
	s.nativeStop = reason
	s.processState = sessionpb.ProcessState_PROCESS_STATE_STOPPING
	process := s.process
	adapter := s.adapter
	turn := s.activeTurn
	s.mu.Unlock()
	s.admitMu.Unlock()
	if process != nil && process.Running() && adapter != nil && turn != "" {
		interruptCtx := context.WithValue(ctx, interruptTargetKey{}, turn)
		if err := adapter.Interrupt(interruptCtx, turn); err != nil && !errors.Is(err, errStaleInterrupt) {
			zap.L().Warn("teardown interrupt failed", zap.String("session", s.id), zap.Error(err))
		}
		waitCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
		for waitCtx.Err() == nil && process.Running() {
			// Read the turn and cursor from one committed checkpoint. A
			// completion can be durable before apply clears s.activeTurn.
			checkpoint := s.journal.RecoveryState()
			if checkpoint.ActiveTurnID != turn || s.journal.SealState() != nil {
				break
			}
			if err := s.journal.WaitBeyond(waitCtx, checkpoint.ThroughCursor); err != nil {
				break
			}
		}
		cancel()
	}
}

// stopProcess stops the harness process this Session owns, if any, and waits for its exit to be recorded.
func (s *Session) stopProcess(ctx context.Context) error {
	s.mu.Lock()
	process := s.process
	shared := s.codexAppServer != nil
	s.mu.Unlock()
	if !shared && process != nil {
		if err := process.Stop(ctx); err != nil {
			return err
		}
	}
	s.connection.join()
	return nil
}

// sealJournal fails the commands never dispatched and seals the journal, once the harness has stopped.
func (s *Session) sealJournal(ctx context.Context, expected lifecycle.EnvironmentDesired) error {
	// Serialize sealing with command admission. An interrupt admitted while a
	// lameduck halt is in progress must either be dispatched before halt completes
	// or be durably settled before the journal is sealed.
	s.admitMu.Lock()
	defer s.admitMu.Unlock()
	if expected.Mode == lifecycle.Running || expected.SealUID == "" {
		return errors.New("journal sealing requires a shutdown revision and seal UID")
	}
	// A reconcile can retain an old revision across successor adoption. Reopen
	// holds admitMu too, so obsolete work cannot close or reseal its successor.
	current, found, err := lifecycle.ReadEnvironmentDesired(ctx, s.deps.state)
	if err != nil {
		return err
	}
	if !found || current != expected {
		return nil
	}
	s.closeAdmissionLocked(expected.Generation)
	if err := s.settleUndispatched(ctx, "the Sandbox was quiesced before this command was dispatched"); err != nil {
		return err
	}
	s.cutoff.settled = true
	_, err = s.journal.Seal(ctx, expected.SealUID)
	return err
}

func (s *Session) directory() string {
	directory, err := s.deps.store.Directory(s.id)
	if err != nil {
		panic(err)
	}
	return directory
}

func (s *Session) ID() string                     { return s.id }
func (s *Session) EventJournal() *journal.Journal { return s.journal }
