package acceptance

import (
	"context"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/env/api/executorpb"
	"github.com/agentydragon/ducktape/agentplane/harness_host/harnesshostpb"
	backoffpb "github.com/agentydragon/ducktape/agentplane/proto/backoff"
	eventpb "github.com/agentydragon/ducktape/agentplane/proto/event"
	sessionpb "github.com/agentydragon/ducktape/agentplane/proto/session"
	"github.com/agentydragon/ducktape/agentplane/sampler/providers/responses"
	"github.com/agentydragon/ducktape/agentplane/sampler/samplerconfig"
	"github.com/agentydragon/ducktape/agentplane/testing/channeltest"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/durationpb"
)

// fifo makes a named pipe: a setup script reading it blocks until the test opens it for writing.
func fifo(t *testing.T) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "gate")
	if err := syscall.Mkfifo(path, 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

// count is how many journal events match.
func count(events []*eventpb.Event, matches func(*eventpb.Event) bool) int {
	n := 0
	for _, event := range events {
		if matches(event) {
			n++
		}
	}
	return n
}

func setupStarted(event *eventpb.Event) bool { return event.GetSetupStarted() != nil }

func harnessStarted(event *eventpb.Event) bool { return event.GetHarnessStarted() != nil }

func assertMissing(t *testing.T, path string) {
	t.Helper()
	if _, err := os.Stat(path); !errors.Is(err, fs.ErrNotExist) {
		t.Fatalf("%s exists (err=%v): setup ran past its failure", path, err)
	}
}

func (h *harness) assertBlocked(t *testing.T, sessionID string) {
	t.Helper()
	session, err := h.store.GetSession(t.Context(), sessionID, "")
	if err != nil {
		t.Fatal(err)
	}
	if !session.Blocked {
		t.Fatalf("Session %s is not blocked", sessionID)
	}
}

func TestSetupRunsAtOpenAndGatesQueuedSampling(t *testing.T) {
	h := newHarness(t)
	workspace := filepath.Join(t.TempDir(), "new-workspace")
	gate := fifo(t)
	request := sessionRequest(workspace)
	request.SetupScript = proto.String(`printf x >> attempts
printf 'setup stdout\n'
cat '` + gate + `' >/dev/null
printf 'setup stderr\n' >&2
pwd > setup-cwd
printf done > complete
`)
	if state := h.open(t, request).GetAttached().GetSetupState(); state != sessionpb.SetupState_SETUP_STATE_RUNNING {
		t.Fatalf("setup state at open = %v, want running", state)
	}
	h.followUntil(t, request.SessionId, "setup output", func(event *eventpb.Event) bool { return event.GetSetupOutput() != nil })
	if state := h.open(t, request).GetAttached().GetSetupState(); state != sessionpb.SetupState_SETUP_STATE_RUNNING {
		t.Fatalf("setup state on a repeated open = %v, want running", state)
	}
	command := &harnesshostpb.SubmitInputRequest{SessionId: request.SessionId, CommandId: "queued-during-setup", Text: "Read the prepared workspace."}
	submit := func() *harnesshostpb.SubmitInputResponse {
		t.Helper()
		response, err := h.replica.host.SubmitInput(h.caller, command)
		if err != nil {
			t.Fatal(err)
		}
		return response
	}
	admission := submit()
	if started := count(h.events(t, request.SessionId), harnessStarted); started != 0 || h.provider.requests.Load() != 0 {
		t.Fatalf("harness started %d times and the provider was asked %d times during setup", started, h.provider.requests.Load())
	}
	// Opening the pipe for writing releases the script; no timing decides the order.
	if err := os.WriteFile(gate, []byte("continue\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	exchange := h.provider.next(t)
	if _, err := os.Stat(filepath.Join(workspace, "complete")); err != nil {
		t.Fatalf("the provider was asked before setup completed: %v", err)
	}
	if cwd := readFile(t, filepath.Join(workspace, "setup-cwd")); cwd != workspace+"\n" {
		t.Fatalf("setup ran in %q, want the Session's workspace", cwd)
	}
	users := exchange.positions(func(item inputItem) bool { return item.Role == string(responses.RoleUser) })
	if len(users) == 0 || exchange.items[users[len(users)-1]].text() != command.Text {
		t.Fatal("the request does not end with the queued input")
	}
	exchange.respond(message(t, "Setup is ready."))
	h.assertTurnCompleted(t, request.SessionId, command.CommandId)

	events := h.events(t, request.SessionId)
	var stdout, stderr []byte
	finished, started := -1, -1
	for i, event := range events {
		stdout = append(stdout, event.GetSetupOutput().GetStdout()...)
		stderr = append(stderr, event.GetSetupOutput().GetStderr()...)
		if event.GetSetupFinished() != nil && finished < 0 {
			finished = i
		}
		if harnessStarted(event) && started < 0 {
			started = i
		}
	}
	if string(stdout) != "setup stdout\n" || string(stderr) != "setup stderr\n" {
		t.Fatalf("setup output = %q and %q", stdout, stderr)
	}
	if finished < 0 || events[finished].GetSetupFinished().GetExitCode() != 0 || started < finished || count(events, setupStarted) != 1 {
		t.Fatalf("setup finished at %d, harness started at %d, setup started %d times: want setup once, successfully, first", finished, started, count(events, setupStarted))
	}
	if again := submit(); !proto.Equal(again, admission) {
		t.Fatalf("repeated input receipt = %v, want %v", again, admission)
	}

	h.restart(t)
	if state := h.open(t, request).GetAttached().GetSetupState(); state != sessionpb.SetupState_SETUP_STATE_SUCCEEDED {
		t.Fatalf("setup state after restart = %v, want succeeded", state)
	}
	if started := count(h.events(t, request.SessionId), setupStarted); started != 1 || readFile(t, filepath.Join(workspace, "attempts")) != "x" {
		t.Fatalf("setup started %d times after restart, want once", started)
	}
	changed := proto.CloneOf(request)
	changed.SetupScript = proto.String(request.GetSetupScript() + "\nprintf changed\n")
	if _, err := h.replica.host.CreateSession(h.caller, changed); status.Code(err) != codes.AlreadyExists {
		t.Fatalf("open with a changed setup script: err=%v, want AlreadyExists", err)
	}
}

func TestSetupWaitsForExecutorReadiness(t *testing.T) {
	h := newHarness(t, func(config *samplerconfig.Settings) {
		config.SetupExecutorRetry = &backoffpb.ExponentialBackoff{
			Initial: durationpb.New(time.Millisecond), Max: durationpb.New(time.Millisecond),
		}
	})
	notReady, err := status.New(codes.Unavailable, "test Environment is not ready").WithDetails(
		&executorpb.ExecutionEnvironmentFailure{
			State:   executorpb.ExecutionEnvironmentFailure_STATE_NOT_READY,
			Outcome: executorpb.ExecutionEnvironmentFailure_OUTCOME_NOT_DISPATCHED,
		},
	)
	if err != nil {
		t.Fatal(err)
	}
	var opens atomic.Int32
	retry := make(chan string, 1)
	ready := make(chan struct{})
	h.executor.interceptOpen(func(ctx context.Context, request *executorpb.OpenSessionRequest) error {
		switch opens.Add(1) {
		case 1:
			return notReady.Err()
		case 2:
			retry <- request.GetEnvironmentUid()
			select {
			case <-ready:
			case <-ctx.Done():
				return ctx.Err()
			}
		}
		return nil
	})

	cwd := t.TempDir()
	request := sessionRequest(cwd)
	request.SetupScript = proto.String("printf x >> attempts")
	h.open(t, request)
	h.submitInput(t, request.SessionId, "test-input-before-readiness", "Wait for the workspace.")
	wantUID := request.GetSpec().GetPlacement().GetCentralSamplerV1().GetExecutorEnvironmentUid()
	if uid := channeltest.ReceiveWithin(t, 15*time.Second, retry, "retry of refused OpenSession"); uid != wantUID {
		t.Fatalf("retried Environment UID = %q, want %q", uid, wantUID)
	}
	session, err := h.store.GetSession(t.Context(), request.SessionId, "")
	if err != nil {
		t.Fatal(err)
	}
	if session.SetupState != sessionpb.SetupState_SETUP_STATE_RUNNING || h.provider.requests.Load() != 0 {
		t.Fatalf("while Executor is unavailable: setup=%s, provider requests=%d", session.SetupState, h.provider.requests.Load())
	}
	assertMissing(t, filepath.Join(cwd, "attempts"))
	close(ready)

	exchange := h.provider.next(t)
	if got := readFile(t, filepath.Join(cwd, "attempts")); got != "x" {
		t.Fatalf("setup attempts before sampling = %q, want one", got)
	}
	exchange.respond(message(t, "The workspace is ready."))
	h.assertTurnCompleted(t, request.SessionId, "test-input-before-readiness")
	events := h.events(t, request.SessionId)
	if count(events, setupStarted) != 1 || slices.ContainsFunc(events, func(event *eventpb.Event) bool {
		return event.GetSetupInterrupted() != nil
	}) {
		t.Fatal("want a single setup start and no interruption")
	}
}

func TestFailedSetupStaysTerminalAfterReopen(t *testing.T) {
	for _, test := range []struct {
		name, failure string
		exitCode      int32
	}{
		{name: "exit status", failure: "exit 23", exitCode: 23},
		{name: "failed command", failure: "false"},
		{name: "unset variable", failure: `printf '%s' "$CENTRAL_SETUP_UNSET_TEST_VARIABLE"`},
	} {
		t.Run(test.name, func(t *testing.T) {
			h := newHarness(t)
			cwd := t.TempDir()
			request := sessionRequest(cwd)
			request.SetupScript = proto.String("printf x >> attempts\n" + test.failure + "\nprintf done > unreachable\n")
			h.open(t, request)
			finished := h.followUntil(t, request.SessionId, "setup finish", func(event *eventpb.Event) bool { return event.GetSetupFinished() != nil }).GetSetupFinished()
			if finished.GetExitCode() == 0 || test.exitCode != 0 && finished.GetExitCode() != test.exitCode {
				t.Fatalf("setup exit code = %d, want a failure", finished.GetExitCode())
			}

			h.restart(t)
			if state := h.open(t, request).GetAttached().GetSetupState(); state != sessionpb.SetupState_SETUP_STATE_FAILED {
				t.Fatalf("setup state after restart = %v, want failed", state)
			}
			h.assertBlocked(t, request.SessionId)
			_, err := h.replica.host.SubmitInput(h.caller, &harnesshostpb.SubmitInputRequest{SessionId: request.SessionId, CommandId: "after-failed-setup", Text: "Must not sample."})
			if status.Code(err) != codes.FailedPrecondition {
				t.Fatalf("input after failed setup: err=%v, want FailedPrecondition", err)
			}
			events := h.events(t, request.SessionId)
			if count(events, setupStarted) != 1 || count(events, func(event *eventpb.Event) bool { return event.GetSetupFinished() != nil }) != 1 || count(events, harnessStarted) != 0 {
				t.Fatal("want one setup start and finish and no harness start")
			}
			if readFile(t, filepath.Join(cwd, "attempts")) != "x" || h.provider.requests.Load() != 0 {
				t.Fatalf("setup ran more than once or the provider was asked %d times", h.provider.requests.Load())
			}
			assertMissing(t, filepath.Join(cwd, "unreachable"))
		})
	}
}

func TestRestartDuringSetupInterruptsWithoutReplayingEffects(t *testing.T) {
	// The setup never finishes, so the replica's drain runs into this deadline.
	h := newHarness(t, func(config *samplerconfig.Settings) {
		config.ShutdownDrainTimeout = durationpb.New(100 * time.Millisecond)
	})
	cwd := t.TempDir()
	request := sessionRequest(cwd)
	request.SetupScript = proto.String("printf x >> attempts\nprintf ready\ncat '" + fifo(t) + "' >/dev/null\nprintf done > unreachable\n")
	h.open(t, request)
	h.followUntil(t, request.SessionId, "setup output", func(event *eventpb.Event) bool { return event.GetSetupOutput() != nil })
	command := &harnesshostpb.SubmitInputRequest{SessionId: request.SessionId, CommandId: "waiting-for-setup", Text: "Never sample this input."}
	receipt, err := h.replica.host.SubmitInput(h.caller, command)
	if err != nil {
		t.Fatal(err)
	}

	h.restart(t)
	h.followUntil(t, request.SessionId, "setup interruption", func(event *eventpb.Event) bool { return event.GetSetupInterrupted() != nil })
	if state := h.open(t, request).GetAttached().GetSetupState(); state != sessionpb.SetupState_SETUP_STATE_INTERRUPTED {
		t.Fatalf("setup state after restart = %v, want interrupted", state)
	}
	h.assertBlocked(t, request.SessionId)
	if again, err := h.replica.host.SubmitInput(h.caller, command); err != nil || !proto.Equal(again, receipt) {
		t.Fatalf("repeated input receipt = %v err=%v, want %v", again, err, receipt)
	}
	events := h.events(t, request.SessionId)
	if count(events, setupStarted) != 1 || count(events, func(event *eventpb.Event) bool { return event.GetSetupInterrupted() != nil }) != 1 ||
		slices.ContainsFunc(events, func(event *eventpb.Event) bool { return event.GetSetupFinished() != nil || harnessStarted(event) }) {
		t.Fatal("want one setup start and interruption, and no setup finish or harness start")
	}
	if readFile(t, filepath.Join(cwd, "attempts")) != "x" || h.provider.requests.Load() != 0 {
		t.Fatalf("setup ran more than once or the provider was asked %d times", h.provider.requests.Load())
	}
	assertMissing(t, filepath.Join(cwd, "unreachable"))
}
