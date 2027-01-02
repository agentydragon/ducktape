package residentruntime

import (
	"context"
	"errors"
	"log/slog"
	"os"
	"time"

	dispatcherpb "github.com/agentydragon/ducktape/agentplane/controlplane/session_dispatcher/api/session_dispatcherpb"
	"github.com/agentydragon/ducktape/agentplane/grpc/svidclient"
	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	"github.com/agentydragon/ducktape/agentplane/postgres/wakeups"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/codemodepool"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/residentruntime/session"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/sessionstore"
)

func (r *Runtime) Wake(sessionID string) {
	r.wake(sessionID)
	r.signal()
}

func (r *Runtime) wake(sessionID string) {
	r.mu.Lock()
	if r.runCtx != nil && !r.stopping {
		r.launchLocked(sessionID)
	}
	r.mu.Unlock()
}

func (r *Runtime) Run(ctx context.Context, hub *wakeups.Hub) error {
	work, unsubscribe, err := hub.Subscribe(sessionstore.WorkChannel)
	if err != nil {
		return err
	}
	defer unsubscribe()
	r.mu.Lock()
	if r.started {
		r.mu.Unlock()
		return errors.New("central sampler runtime already started")
	}
	if route := r.settings.GetIdentityExecutor(); route != nil && r.cutOnInput == nil {
		// Read options from the same Dispatcher listener used for Identity execution,
		// but with the Sampler's direct service identity and no delegated Identity.
		conn, err := svidclient.Dial(route.GetTarget(), r.settings.RPCTimeout(), peertls.ClientTLSFromConfig(route.GetTls()))
		if err != nil {
			r.mu.Unlock()
			return err
		}
		defer conn.Close()
		dispatcher := dispatcherpb.NewSessionDispatcherServiceClient(conn)
		r.cutOnInput = func(ctx context.Context, sessionID string) bool {
			response, err := dispatcher.ReadSessionOptions(ctx, &dispatcherpb.ReadSessionOptionsRequest{SessionId: sessionID})
			if err != nil {
				// Only an authoritative explicit CUT may interrupt a request.
				slog.WarnContext(ctx, "cannot read Session options; waiting for provider", "session_id", sessionID, "error", err)
				return false
			}
			return response.GetOptions().GetMidRequestInput() == dispatcherpb.SessionOptions_MID_REQUEST_INPUT_CUT
		}
	}
	r.started = true
	r.turnWakeups = hub
	if r.poolTools != nil {
		limits := r.settings.GetCodeModePoolReader()
		r.poolReader = &session.CodeModePoolReader{
			Observer:       codemodepool.NewObserver(r.store, hub, limits.GetRecoveryBatch()),
			MaxEventWindow: limits.GetMaxEventWindow(),
		}
	}
	// A service shutdown stops new work immediately, but an already dispatched effect must
	// retain its context long enough to reach a durable result or the drain deadline.
	r.runCtx, r.cancel = context.WithCancel(context.WithoutCancel(ctx))
	codeHost := r.codeHost
	r.mu.Unlock()

	recoveryDone := make(chan struct{})
	recoveryCtx, stopRecovery := context.WithCancel(r.runCtx)
	go func() {
		defer close(recoveryDone)
		r.recover(recoveryCtx, work)
	}()
	<-ctx.Done()
	shutdownAt := time.Now()
	// The chart grants 60 seconds and the default budget reserves five seconds
	// for the process to return after all drivers and the shared host stop.
	cleanupDeadline := shutdownAt.Add(r.settings.ShutdownBudgetTimeout())
	r.mu.Lock()
	r.stopping = true
	r.shutdownDeadline = cleanupDeadline
	close(r.draining)
	activeDrivers := len(r.tasks)
	r.mu.Unlock()
	if codeHost != nil {
		codeHost.StopAccepting()
	}
	slog.Info("central sampler drain started", "deadline", r.settings.ShutdownDrainTimeout(), "active_drivers", activeDrivers, "pod_name", os.Getenv("HOSTNAME"))
	stopRecovery()
	// A forced stop retains any unresolved intent and its raw evidence. Drivers join
	// before ownership is released, so a successor cannot race a live old writer.
	// The join also waits for recovery, whose store call may take long to cancel; the
	// deadline runs meanwhile.
	drained := make(chan struct{})
	go func() {
		<-recoveryDone
		r.drivers.Wait()
		close(drained)
	}()
	deadline := time.NewTimer(time.Until(shutdownAt.Add(r.settings.ShutdownDrainTimeout())))
	select {
	case <-drained:
		deadline.Stop()
	case <-deadline.C:
		slog.Warn("central sampler drain deadline expired; canceling active effects")
		r.cancel()
		<-drained
	}
	r.cancel()
	// Drivers deliberately use independent bounded contexts for Claim and Release. Waiting here
	// closes the committed-but-not-returned Claim and blocked Release shutdown races.
	if codeHost != nil {
		closeCtx, closeCancel := context.WithDeadline(context.Background(), cleanupDeadline)
		if err := codeHost.Close(closeCtx); err != nil {
			slog.Error("central sampler code-mode host close failed", "error", err)
		}
		closeCancel()
	}
	return nil
}

func (r *Runtime) recover(ctx context.Context, work <-chan struct{}) {
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	for {
		r.mu.Lock()
		excluded := make([]string, 0, len(r.tasks))
		tokens := make([]string, 0, len(r.tasks))
		for sessionID, task := range r.tasks {
			excluded = append(excluded, sessionID)
			if task.owner != nil {
				tokens = append(tokens, task.owner.Token)
			}
		}
		r.mu.Unlock()
		owned, err := r.store.OwnedWork(ctx, tokens)
		if err != nil && ctx.Err() == nil {
			slog.Error("central sampler owned work scan failed", "error", err)
		} else {
			for _, sessionID := range owned {
				r.wake(sessionID)
			}
		}
		r.mu.Lock()
		capacity := int(r.settings.GetMaxLiveSessions()) - r.busyLocked()
		r.mu.Unlock()
		if capacity > 0 {
			sessions, err := r.store.RecoverableSessions(ctx, excluded, capacity, r.codeHost.InstanceID())
			if err != nil && ctx.Err() == nil {
				slog.Error("central sampler recovery scan failed", "error", err)
			} else {
				for _, sessionID := range sessions {
					r.wake(sessionID)
				}
			}
		}
		select {
		case <-ctx.Done():
			return
		case <-r.changed:
		case <-work:
		case <-ticker.C:
		}
	}
}

func (r *Runtime) launchLocked(sessionID string) {
	if sessionID == "" || r.runCtx == nil || r.stopping {
		return
	}
	if task, exists := r.tasks[sessionID]; exists {
		// Provider backoff keeps a resident owner but reserves no execution capacity.
		// Repeated work-scan hints must not crowd out a ready Session.
		if !task.waitingProvider {
			task.busy = true
		}
		task.signal()
		return
	}
	if r.busyLocked() >= int(r.settings.GetMaxLiveSessions()) {
		return
	}
	task := &residentSession{wake: make(chan struct{}, 1), busy: true}
	r.tasks[sessionID] = task
	driver := r.newDriver(task)
	r.drivers.Add(1)
	go func() {
		defer r.drivers.Done()
		driver.Drive(r.runCtx, sessionID)
		r.mu.Lock()
		delete(r.tasks, sessionID)
		r.mu.Unlock()
		r.signal()
	}()
}

func (r *Runtime) busyLocked() int {
	count := 0
	for _, task := range r.tasks {
		if task.busy {
			count++
		}
	}
	return count
}

func (r *Runtime) acquireExecution(ctx context.Context, task *residentSession) bool {
	r.mu.Lock()
	task.busy = true
	r.mu.Unlock()
	select {
	case <-ctx.Done():
		return false
	case <-r.draining:
		return false
	case r.executing <- struct{}{}:
		return true
	}
}

func (r *Runtime) releaseExecution(task *residentSession) {
	<-r.executing
	r.mu.Lock()
	task.busy = false
	r.mu.Unlock()
	r.signal()
}

func (r *Runtime) signal() {
	select {
	case r.changed <- struct{}{}:
	default:
	}
}
