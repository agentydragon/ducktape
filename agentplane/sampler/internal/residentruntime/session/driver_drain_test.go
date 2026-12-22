package session

import (
	"context"
	"testing"
	"time"

	executorpb "github.com/agentydragon/ducktape/agentplane/env/runtime/execution/executorpb"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/executionstate"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/executor"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/sessionstore"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/storetest"
	"github.com/agentydragon/ducktape/agentplane/sampler/samplerconfig"
	"github.com/agentydragon/ducktape/agentplane/testing/channeltest"
	"github.com/agentydragon/ducktape/agentplane/testing/grpcserver"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/durationpb"
)

// drainOnlySlot schedules nothing: only the test's drain can end a driver's wait.
type drainOnlySlot struct {
	testSlot
	drain chan struct{}
}

func (drainOnlySlot) Wake() <-chan struct{}       { return nil }
func (slot drainOnlySlot) Drain() <-chan struct{} { return slot.drain }
func (slot drainOnlySlot) IsStopping() bool       { return isClosed(slot.drain) }
func (drainOnlySlot) ShutdownDeadline() time.Time { return time.Time{} }
func (drainOnlySlot) SetOwner(sessionstore.Owner) {}
func (drainOnlySlot) SetWaitingProvider(bool)     {}
func (drainOnlySlot) ReleaseExecution()           {}
func (slot drainOnlySlot) AcquireExecution(ctx context.Context) bool {
	return ctx.Err() == nil && !isClosed(slot.drain)
}

func isClosed(signal <-chan struct{}) bool {
	select {
	case <-signal:
		return true
	default:
		return false
	}
}

func notify(signal chan<- struct{}) {
	select {
	case signal <- struct{}{}:
	default:
	}
}

const (
	drainExecutorSession     = "drain-executor-session"
	drainExecutorIncarnation = "drain-executor-incarnation"
)

// runningProcessExecutor resumes the retained session and reports each process still running.
type runningProcessExecutor struct {
	executorpb.UnimplementedExecutorServer
	read chan<- struct{}
}

func (*runningProcessExecutor) OpenSession(_ *executorpb.OpenSessionRequest, stream executorpb.Executor_OpenSessionServer) error {
	if err := stream.Send(&executorpb.OpenSessionResponse{
		Status:             &executorpb.ExecutionStatus{Outcome: executorpb.ExecutionStatus_OUTCOME_COMPLETED},
		ExecutionSessionId: drainExecutorSession, IncarnationUid: drainExecutorIncarnation,
	}); err != nil {
		return err
	}
	<-stream.Context().Done()
	return stream.Context().Err()
}

func (s *runningProcessExecutor) ReadProcess(context.Context, *executorpb.ReadProcessRequest) (*executorpb.ReadProcessResponse, error) {
	notify(s.read)
	return &executorpb.ReadProcessResponse{Status: &executorpb.ExecutionStatus{Outcome: executorpb.ExecutionStatus_OUTCOME_COMPLETED}}, nil
}

// unreachableExecutor refuses every session open as retryable, as the Gateway does once the
// Sandbox behind a retained session is gone.
type unreachableExecutor struct {
	executorpb.UnimplementedExecutorServer
	opened chan<- struct{}
}

func (s *unreachableExecutor) OpenSession(*executorpb.OpenSessionRequest, executorpb.Executor_OpenSessionServer) error {
	notify(s.opened)
	return status.Error(codes.Unavailable, "fixture executor destination is gone")
}

// An idle Session whose only work is a background process handle leaves a drain nothing to wait
// for: a successor resumes the same handle. Its owner releases when the drain starts, both while
// it waits on a reachable process and while it retries resuming the executor session.
func TestDrainReleasesIdleSessionWithBackgroundProcess(t *testing.T) {
	for _, test := range []struct {
		name     string
		executor func(reached chan<- struct{}) executorpb.ExecutorServer
	}{
		{name: "waiting", executor: func(reached chan<- struct{}) executorpb.ExecutorServer {
			return &runningProcessExecutor{read: reached}
		}},
		{name: "resuming", executor: func(reached chan<- struct{}) executorpb.ExecutorServer {
			return &unreachableExecutor{opened: reached}
		}},
	} {
		t.Run(test.name, func(t *testing.T) {
			store, session, seed := storetest.ClaimedSession(t, integrationDatabase)
			const processID = "background-process"
			if err := store.RegisterProcess(t.Context(), seed, processID, false); err != nil {
				t.Fatal(err)
			}
			if err := store.ProcessResult(t.Context(), seed, processID, nil, executionstate.ProcessRunning, nil, false); err != nil {
				t.Fatal(err)
			}
			if err := store.BindInitialExecutorSession(t.Context(), seed, "fixture-sandbox-uid", drainExecutorIncarnation, drainExecutorSession, nil); err != nil {
				t.Fatal(err)
			}
			if err := store.Release(t.Context(), seed); err != nil {
				t.Fatal(err)
			}

			reached := make(chan struct{}, 1)
			server := grpc.NewServer()
			executorpb.RegisterExecutorServer(server, test.executor(reached))
			settings := fixtureSettings()
			settings.Settings.Executor = &samplerconfig.Settings_InsecureLocaltestDirectExecutor{InsecureLocaltestDirectExecutor: &samplerconfig.DirectExecutor{
				Target: proto.String(grpcserver.Serve(t, server)),
			}}
			// Far beyond the wait for release below, which fails if the owner waits for it.
			settings.Settings.ExecutorReconnectTimeout = durationpb.New(2 * time.Minute)
			host, _ := newFakeCodeModeManager(t)
			host.store = store
			released := make(chan sessionstore.LiveWork, 1)
			drain := make(chan struct{})
			driver := New(Dependencies{
				Store: store, Settings: settings, ClaimLease: store.Claim,
				ReleaseLease: func(ctx context.Context, owner sessionstore.Owner) error {
					work, err := store.LiveWork(ctx, owner)
					if err != nil {
						return err
					}
					released <- work
					return store.Release(ctx, owner)
				},
				NewExecutor: executor.New, OpenCodeSession: host.OpenSession, CodeHost: host,
			}, drainOnlySlot{drain: drain})

			ctx, cancel := context.WithCancel(t.Context())
			done := make(chan struct{})
			go func() {
				defer close(done)
				driver.Drive(ctx, session.ID)
			}()
			defer func() {
				cancel()
				<-done
			}()
			channeltest.ReceiveWithin(t, 5*time.Second, reached, "background process executor call")
			close(drain)
			select {
			case work := <-released:
				if work.LiveProcesses != 1 || work.KeepsOwner(false) {
					t.Fatalf("drain released live work %+v, want the running process and nothing in flight", work)
				}
			case <-time.After(5 * time.Second):
				t.Fatal("the owner kept its Session after the drain started")
			}
		})
	}
}
