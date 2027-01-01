// Package acceptance runs the Sampler's production parts in one process with the real code-mode host, the
// native executor and PostgreSQL. Only the model provider is scripted.
package acceptance

import (
	"context"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/env/runtime/execution/testing/directexecutor"
	"github.com/agentydragon/ducktape/agentplane/harness_host/harnesshostpb"
	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	transporttesting "github.com/agentydragon/ducktape/agentplane/net/peertls/testing"
	eventpb "github.com/agentydragon/ducktape/agentplane/proto/event"
	eventlogpb "github.com/agentydragon/ducktape/agentplane/proto/event_log"
	identitypb "github.com/agentydragon/ducktape/agentplane/proto/identity"
	sessionpb "github.com/agentydragon/ducktape/agentplane/proto/session"
	sampleradminpb "github.com/agentydragon/ducktape/agentplane/sampler/api/sampleradminpb"
	samplerpb "github.com/agentydragon/ducktape/agentplane/sampler/api/samplerpb"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/codemode"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/residentruntime"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/residentruntime/session"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/rpc"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/sessionstore"
	samplersettings "github.com/agentydragon/ducktape/agentplane/sampler/internal/settings"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/testsupport"
	"github.com/agentydragon/ducktape/agentplane/sampler/samplerconfig"
	"github.com/agentydragon/ducktape/agentplane/testing/eventually"
	"github.com/agentydragon/ducktape/agentplane/testing/postgres"
	testwakeups "github.com/agentydragon/ducktape/agentplane/testing/wakeups"
	"github.com/bazelbuild/rules_go/go/runfiles"
	"github.com/google/uuid"
	"google.golang.org/grpc"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/durationpb"
)

const drainTimeout = 2 * time.Second

// codeModeHostRlocation and codexRlocation are set by x_defs to the pinned Codex CLI's binaries.
var codeModeHostRlocation, codexRlocation string

type harness struct {
	settings samplersettings.Settings
	dsn      string
	// store reads what the Sampler recorded, through its own connections.
	store    *sessionstore.Store
	provider *provider
	// caller authenticates HarnessHost calls as the Session Dispatcher.
	caller  context.Context
	replica *replica
	// executor records the Sampler's executor calls and can lose their replies.
	executor *executorTap
	// stopExecutor ends the native executor and its processes, as losing the Environment would.
	stopExecutor func()
}

// replica is one running Sampler: what cmd/main.go wires, without its listeners and History export.
type replica struct {
	host  *rpc.HarnessHost
	admin *rpc.SamplerAdmin
	stop  func()
}

// newHarness starts a replica; configure adjusts the settings first.
func newHarness(t *testing.T, configure ...func(*samplerconfig.Settings)) *harness {
	t.Helper()
	dsn := integrationDatabase.Clone(t)
	provider := newProvider(t)
	tap := &executorTap{}
	executor, stopExecutor := startExecutor(t, tap)
	config := testsupport.Settings()
	config.Connections["provider"].BaseUrl = proto.String(provider.server.URL)
	config.CodeModeHost = proto.String(runfile(t, codeModeHostRlocation))
	config.ExecutorCodex = proto.String(runfile(t, codexRlocation))
	config.Logs = proto.String(t.TempDir())
	config.Executor = &samplerconfig.Settings_InsecureLocaltestDirectExecutor{
		InsecureLocaltestDirectExecutor: &samplerconfig.DirectExecutor{Target: proto.String(executor)},
	}
	config.ServiceCallerMethods = &samplerconfig.ServiceCallerMethods{
		Callers: map[string]*samplerconfig.ServiceCallerMethods_Grant{
			peertls.SessionsURI: {Methods: []string{
				harnesshostpb.HarnessHost_CreateSession_FullMethodName,
				harnesshostpb.HarnessHost_SubmitInput_FullMethodName,
				harnesshostpb.HarnessHost_ChangeReasoningEffort_FullMethodName,
				harnesshostpb.HarnessHost_InterruptTurn_FullMethodName,
				sampleradminpb.SamplerAdminService_Compact_FullMethodName,
				sampleradminpb.SamplerAdminService_RecoverSession_FullMethodName,
			}},
		},
	}
	config.JournalCodeModeFrames = proto.Bool(true)
	// A failed case can leave a provider request unanswered; its drain gives up at this deadline.
	config.ShutdownDrainTimeout = durationpb.New(drainTimeout)
	config.ShutdownBudget = durationpb.New(drainTimeout + 15*time.Second)
	for _, adjust := range configure {
		adjust(config)
	}
	settings, err := samplersettings.New(config)
	if err != nil {
		t.Fatal(err)
	}
	h := &harness{
		settings:     settings,
		dsn:          dsn,
		store:        sessionstore.New(postgres.Open(t, dsn), settings.DatabaseOperationTimeout(), &settings),
		provider:     provider,
		caller:       transporttesting.PeerContext(t, t.Context(), transporttesting.NewCA(t).Issue(t, peertls.SessionsURI)),
		executor:     tap,
		stopExecutor: stopExecutor,
	}
	h.start(t)
	return h
}

// start runs a fresh replica on the harness database, as a new Pod would.
func (h *harness) start(t *testing.T) {
	t.Helper()
	store := sessionstore.New(postgres.Open(t, h.dsn), h.settings.DatabaseOperationTimeout(), &h.settings)
	hub := testwakeups.NewHub(t, h.dsn, sessionstore.OutboxChannel, sessionstore.WorkChannel, sessionstore.TurnChannel, sessionstore.ActivityChannel)
	manager := codemode.NewManager(context.Background(), h.settings.GetCodeModeHost(), h.settings.GetLogs(),
		h.settings.RPCTimeout(), h.settings.CodeModeMaxYieldTime(), h.settings.Buffers().JournalQueueEvents)
	runtime := residentruntime.New(store, h.settings, session.NewCodeModeHost(manager, store, nil, h.settings.GetJournalCodeModeFrames(), h.settings.Tools()))
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- runtime.Run(ctx, hub) }()
	watchStop := make(chan struct{})
	sampler := rpc.Sampler{Store: store, Runtime: runtime, Settings: h.settings, Wakeups: hub}
	h.replica = &replica{
		host:  &rpc.HarnessHost{Sampler: sampler, WatchStop: watchStop},
		admin: &rpc.SamplerAdmin{Sampler: sampler},
		// Like SIGTERM: the runtime drains its drivers and closes the code-mode host.
		stop: sync.OnceFunc(func() {
			stopping := time.Now()
			close(watchStop)
			cancel()
			if err := <-done; err != nil {
				t.Errorf("sampler runtime: %v", err)
			}
			if !t.Failed() && time.Since(stopping) >= drainTimeout {
				t.Error("the replica's drain ran into its deadline: work was still in flight when it stopped")
			}
		}),
	}
	// Registered after the hub and database, so it runs before they close.
	t.Cleanup(h.replica.stop)
}

// restart stops the running replica and starts its successor, as a rollout does.
func (h *harness) restart(t *testing.T) {
	t.Helper()
	h.replica.stop()
	h.start(t)
}

// startExecutor serves the native executor behind tap on a loopback listener until stop or the test's end.
func startExecutor(t *testing.T, tap *executorTap) (address string, stop func()) {
	t.Helper()
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		done <- directexecutor.Serve(ctx, listener, "test-incarnation-uid", grpc.ChainUnaryInterceptor(tap.unary), grpc.ChainStreamInterceptor(tap.stream))
	}()
	stop = sync.OnceFunc(func() {
		cancel()
		if err := <-done; err != nil {
			t.Errorf("native executor: %v", err)
		}
	})
	t.Cleanup(stop)
	return listener.Addr().String(), stop
}

func runfile(t *testing.T, rlocation string) string {
	t.Helper()
	path, err := runfiles.Rlocation(rlocation)
	if err != nil {
		t.Fatal(err)
	}
	return path
}

// createSession creates a central Session working in cwd on the Responses route test-model.
func (h *harness) createSession(t *testing.T, cwd string) string {
	t.Helper()
	request := sessionRequest(cwd)
	h.open(t, request)
	return request.SessionId
}

// sessionRequest asks for a new central Session working in cwd on the Responses route test-model.
func sessionRequest(cwd string) *harnesshostpb.CreateSessionRequest {
	return &harnesshostpb.CreateSessionRequest{
		SessionId: uuid.NewString(),
		Spec: &sessionpb.SessionSpec{
			Placement: &sessionpb.SessionPlacement{Kind: &sessionpb.SessionPlacement_CentralSamplerV1{
				CentralSamplerV1: &sessionpb.CentralSamplerV1Placement{ExecutorEnvironmentUid: "test-environment-uid"},
			}},
			Cwd:   cwd,
			Model: "test-model",
		},
		ExecutionIdentity: &identitypb.Identity{Name: "test-identity", Uid: "test-identity-uid"},
	}
}

// open sends CreateSession, which also attaches to the Session it already made.
func (h *harness) open(t *testing.T, request *harnesshostpb.CreateSessionRequest) *harnesshostpb.CreateSessionResponse {
	t.Helper()
	response, err := h.replica.host.CreateSession(h.caller, request)
	if err != nil {
		t.Fatal(err)
	}
	return response
}

// submitInput admits input and returns its admission.
func (h *harness) submitInput(t *testing.T, sessionID, commandID, text string) *eventlogpb.EventEntry {
	t.Helper()
	response, err := h.replica.host.SubmitInput(h.caller, &harnesshostpb.SubmitInputRequest{SessionId: sessionID, CommandId: commandID, Text: text})
	if err != nil {
		t.Fatal(err)
	}
	return response.GetAdmission()
}

// interrupt admits an interrupt of turnID and returns its admission.
func (h *harness) interrupt(t *testing.T, sessionID, commandID, turnID string) *eventlogpb.EventEntry {
	t.Helper()
	response, err := h.replica.host.InterruptTurn(h.caller, &harnesshostpb.InterruptTurnRequest{SessionId: sessionID, CommandId: commandID, TurnId: turnID})
	if err != nil {
		t.Fatal(err)
	}
	return response.GetAdmission()
}

func (h *harness) compact(t *testing.T, sessionID, commandID string) {
	t.Helper()
	if _, err := h.replica.admin.Compact(h.caller, &sampleradminpb.CompactRequest{SessionId: sessionID, CommandId: commandID}); err != nil {
		t.Fatal(err)
	}
}

// entries reads the Session's whole journal.
func (h *harness) entries(t *testing.T, sessionID string) []*eventlogpb.EventEntry {
	t.Helper()
	var all []*eventlogpb.EventEntry
	for {
		var cursor uint64
		if len(all) > 0 {
			cursor = all[len(all)-1].GetCursor()
		}
		entries, err := h.store.Events(t.Context(), sessionID, cursor, 256)
		if err != nil {
			t.Fatal(err)
		}
		if len(entries) == 0 {
			return all
		}
		all = append(all, entries...)
	}
}

func (h *harness) events(t *testing.T, sessionID string) []*eventpb.Event {
	t.Helper()
	var events []*eventpb.Event
	for _, entry := range h.entries(t, sessionID) {
		events = append(events, entry.GetEvent())
	}
	return events
}

// followUntil waits for the first journal event that matches.
func (h *harness) followUntil(t *testing.T, sessionID string, what string, matches func(*eventpb.Event) bool) *eventpb.Event {
	t.Helper()
	var cursor uint64
	var found *eventpb.Event
	eventually.Within(t, 15*time.Second, func() (bool, string) {
		entries, err := h.store.Events(t.Context(), sessionID, cursor, 256)
		if err != nil {
			t.Fatal(err)
		}
		for _, entry := range entries {
			cursor = entry.GetCursor()
			if matches(entry.GetEvent()) {
				found = entry.GetEvent()
				return true, ""
			}
		}
		return false, fmt.Sprintf("Session %s journal has no %s through cursor %d", sessionID, what, cursor)
	})
	return found
}

// turnCompleted waits for the turn that commandID started to complete.
func (h *harness) turnCompleted(t *testing.T, sessionID, commandID string) *eventpb.TurnCompleted {
	t.Helper()
	return h.followUntil(t, sessionID, "completion of turn "+commandID, func(event *eventpb.Event) bool {
		return event.GetTurnCompleted().GetTurnId() == commandID
	}).GetTurnCompleted()
}

func (h *harness) assertTurnCompleted(t *testing.T, sessionID, commandID string) {
	t.Helper()
	h.assertTurnStatus(t, sessionID, commandID, eventpb.TurnStatus_TURN_STATUS_COMPLETED)
}

func (h *harness) assertTurnStatus(t *testing.T, sessionID, commandID string, want eventpb.TurnStatus) {
	t.Helper()
	if completed := h.turnCompleted(t, sessionID, commandID); completed.GetStatus() != want {
		t.Fatalf("turn %s = %v, want %v", commandID, completed, want)
	}
}

// conversationID is the Session's durable conversation.
func (h *harness) conversationID(t *testing.T, sessionID string) string {
	t.Helper()
	state, err := h.store.GetSession(t.Context(), sessionID, "")
	if err != nil {
		t.Fatal(err)
	}
	return state.ConversationID
}

func (h *harness) commandOutcome(t *testing.T, sessionID, commandID string) samplerpb.CommandOutcome {
	t.Helper()
	command, err := h.store.GetCommand(t.Context(), sessionID, commandID)
	if err != nil {
		t.Fatal(err)
	}
	return command.Outcome
}

// killCodeModeHost kills the replica's code-mode host and its process group, as a crash would.
func (h *harness) killCodeModeHost(t *testing.T) {
	t.Helper()
	path := filepath.Join(h.settings.GetLogs(), "code-mode-host.pid")
	var pid int
	eventually.Within(t, 15*time.Second, func() (bool, string) {
		raw, err := os.ReadFile(path)
		if err != nil {
			return false, fmt.Sprintf("the code-mode host wrote no PID: %v", err)
		}
		pid, err = strconv.Atoi(strings.TrimSpace(string(raw)))
		return err == nil, fmt.Sprintf("code-mode host PID %q: %v", raw, err)
	})
	if err := syscall.Kill(-pid, syscall.SIGKILL); err != nil {
		t.Fatal(err)
	}
}
