package coordinator

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/env/runtime/internal/cosistate"
	"github.com/agentydragon/ducktape/agentplane/testing/channeltest"

	"github.com/agentydragon/ducktape/agentplane/env/runtime/internal/lifecycle"
	"github.com/agentydragon/ducktape/agentplane/env/runtime/internal/retained"
	"github.com/agentydragon/ducktape/agentplane/env/runtime/journal"
	"github.com/agentydragon/ducktape/agentplane/env/runtime/session"
	harnesshostpb "github.com/agentydragon/ducktape/agentplane/harness_host/harnesshostpb"
	commandpb "github.com/agentydragon/ducktape/agentplane/proto/command"
	eventpb "github.com/agentydragon/ducktape/agentplane/proto/event"
	"github.com/cosi-project/runtime/pkg/resource"
	"github.com/cosi-project/runtime/pkg/state"
	"github.com/cosi-project/runtime/pkg/state/impl/inmem"

	identitypb "github.com/agentydragon/ducktape/agentplane/proto/identity"
	sessionpb "github.com/agentydragon/ducktape/agentplane/proto/session"
	"github.com/agentydragon/ducktape/agentplane/session_instructions"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
)

func closeRuntimeForTest(t *testing.T, r *Runtime) error {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	return r.Close(ctx)
}

func TestNativeSuccessorRequiresExportedOriginalConversation(t *testing.T) {
	owner := &identitypb.Identity{Name: "owner", Uid: "identity"}
	const old, next = "old", "new"
	guard := &harnesshostpb.DeliveryGuard{
		EnvironmentUid: old, PlacementGeneration: 1,
		Continuation: &harnesshostpb.NativeContinuation{Harness: sessionpb.Harness_HARNESS_CODEX, HarnessStoreUid: "store", NativeSessionId: "conversation"},
	}
	record := &retained.Record{
		ExecutionIdentity: owner, EventSourceId: "source", NativeSessionId: proto.String("conversation"),
		HarnessStoreUid: "store", Placement: &sessionpb.EnvironmentHostedPlacement{EnvironmentUid: old, Harness: sessionpb.Harness_HARNESS_CODEX},
		PlacementGeneration: 1, PlacementExport: true,
	}
	seal := cosistate.EnvironmentSeal{IncarnationUID: "sealer"}
	for _, mutate := range []func(*retained.Record){
		func(r *retained.Record) { r.NativeSessionId = nil },
		func(r *retained.Record) { r.HarnessStoreUid = "replacement" },
		func(r *retained.Record) { r.ExecutionIdentity.Uid = "replacement" },
		func(r *retained.Record) { r.PlacementGeneration = 2 },
		func(r *retained.Record) { r.PlacementExport = false },
	} {
		source := proto.CloneOf(record)
		mutate(source)
		if _, err := prepareSuccessor(source, seal, owner, guard, next); status.Code(err) != codes.FailedPrecondition {
			t.Fatalf("accepted incompatible source: %v", err)
		}
	}
	if _, err := prepareSuccessor(record, cosistate.EnvironmentSeal{}, owner, guard, next); status.Code(err) != codes.FailedPrecondition {
		t.Fatalf("unsealed previous Environment: %v", err)
	}
	extra := proto.CloneOf(record)
	extra.Placement.ProtoReflect().SetUnknown([]byte("\xa0\x06\x07"))
	moved, err := prepareSuccessor(extra, seal, owner, guard, next)
	if err != nil || moved.GetPlacement().GetEnvironmentUid() != next || string(moved.GetPlacement().ProtoReflect().GetUnknown()) != "\xa0\x06\x07" {
		t.Fatalf("handoff with unrelated unknown field = %v, %v", moved, err)
	}
	for _, uid := range []string{"", old} {
		legacy := proto.CloneOf(record)
		legacy.Placement.EnvironmentUid = uid
		legacy.Placement.ProtoReflect().SetUnknown([]byte("\x0a\x0b\x0a\x04host\x12\x03old"))
		if _, err := prepareSuccessor(legacy, seal, owner, guard, next); status.Code(err) != codes.FailedPrecondition {
			t.Fatalf("retired placement with direct UID %q: %v", uid, err)
		}
	}
	for _, progress := range []*retained.Acknowledgement{nil, {Cursor: 480}, {Cursor: 500, Sealed: true}} {
		if !validExportProgress(500, progress) {
			t.Fatalf("rejected consistent export state: %+v", progress)
		}
	}
	for _, bad := range []*retained.Acknowledgement{{Cursor: 501}, {Cursor: 480, Sealed: true}} {
		if validExportProgress(500, bad) {
			t.Fatalf("accepted inconsistent export state: %+v", bad)
		}
	}
	successor, err := prepareSuccessor(record, seal, owner, guard, next)
	if err != nil || successor.EventSourceId != "source" || successor.GetNativeSessionId() != "conversation" ||
		successor.PlacementGeneration != 2 || successor.Placement.EnvironmentUid != "new" || record.Placement.EnvironmentUid != "old" {
		t.Fatalf("handoff: %v, %v", successor, err)
	}
}

func TestSharedStoreQuiescesWithOneUnexportedJournal(t *testing.T) {
	workspace := t.TempDir()
	config := lifecycleConfig(t, workspace, "/bin/false")
	const host = "12c15980-b11d-4628-86a2-899d5660b621"
	config.Launch.Environment.Uid = proto.String(host)
	config.Launch.ScopeRuntimeState = proto.Bool(true)
	config.HarnessStoreUID = "0df7b14a-825d-4460-a9c9-4220045a7e24"
	r := newSessionTestRuntime(t, config)
	ctx := t.Context()
	for _, id := range []string{"session-1", "session-2"} {
		req := openLifecycleSession(id, filepath.Join(workspace, "project"))
		req.Spec.GetPlacement().GetEnvironmentHosted().EnvironmentUid = host
		req.Guard.EnvironmentUid = host
		if _, err := (&harnessHost{runtime: r}).CreateSession(sessionCallContext(r, ctx), req); err != nil {
			t.Fatal(err)
		}
		if err := r.store.UpdateNativeSessionID(id, "conversation-"+id); err != nil {
			t.Fatal(err)
		}
		s := r.sessions.Get(id)
		if err := s.Emit(ctx, &eventpb.Event{Observation: &eventpb.Event_HarnessStderr{HarnessStderr: &eventpb.HarnessStderr{Data: []byte("retained")}}}, nil); err != nil {
			t.Fatal(err)
		}
	}
	// Only the first Session has exported its entry. Neither needs to wait for
	// a remote seal; the Runtime must still close both local journals.
	first := r.sessions.Get("session-1").EventJournal()
	if err := r.store.WriteAcknowledgement("session-1", retained.Acknowledgement{Cursor: first.LastCursor()}); err != nil {
		t.Fatal(err)
	}
	if _, err := r.Quiesce(ctx, &sessionpb.QuiesceRequest{}); err != nil {
		t.Fatal(err)
	}
	waitLifecycle(t, r, func() bool { return currentSessionLifecycleStatus(r).Stage == lifecycle.Quiesced }, "local seals on shared store")
	for _, id := range []string{"session-1", "session-2"} {
		log := r.sessions.Get(id).EventJournal()
		if seal := log.SealState(); seal == nil || seal.Cursor == 0 || seal.Cursor != log.LastCursor() {
			t.Fatalf("%s: local seal %+v", id, seal)
		}
	}
	if ack, err := r.store.ReadAcknowledgement("session-2"); err != nil || ack != nil {
		t.Fatalf("unexpected acknowledgement: %+v, %v", ack, err)
	}
}

func TestOpenSessionReservesLazilyAndIsIdempotent(t *testing.T) {
	var lookups atomic.Int32
	workspace := t.TempDir()
	config := lifecycleConfig(t, workspace, "/bin/false")
	config.ModelConfigClient = fixtureModelConfig{beforeLookup: func(context.Context) error {
		lookups.Add(1)
		return nil
	}}
	r := newSessionTestRuntime(t, config)
	request := openLifecycleSession("session-1", filepath.Join(workspace, "project"))
	opened, err := (&harnessHost{runtime: r}).CreateSession(sessionCallContext(r, context.Background()), request)
	if err != nil {
		t.Fatal(err)
	}
	if opened.Attached == nil || opened.Attached.LastCursor != 0 {
		t.Fatalf("initial reservation = %v", opened.Attached)
	}
	if _, err := os.Stat(filepath.Join(r.config.StateDir, "sessions", "session-1", "journal.sqlite")); err != nil {
		t.Fatalf("reservation journal was not created: %v", err)
	}
	statusResponse, err := r.GetStatus(sessionCallContext(r, context.Background()), &sessionpb.GetStatusRequest{})
	if err != nil || len(statusResponse.Processes) != 0 {
		t.Fatalf("open started a native process: status=%v err=%v", statusResponse, err)
	}
	if _, err := (&harnessHost{runtime: r}).CreateSession(sessionCallContext(r, context.Background()), request); err != nil {
		t.Fatalf("identical open was not idempotent: %v", err)
	}
	if got := lookups.Load(); got != 1 {
		t.Fatalf("model config lookup count = %d, want one", got)
	}
	conflict := openLifecycleSession("session-1", filepath.Join(workspace, "project"))
	conflict.Spec.Model = "different-model"
	if _, err := (&harnessHost{runtime: r}).CreateSession(sessionCallContext(r, context.Background()), conflict); status.Code(err) != codes.AlreadyExists {
		t.Fatalf("conflicting reservation error = %v, want AlreadyExists", err)
	}
	if got := lookups.Load(); got != 1 {
		t.Fatalf("conflicting reservation queried model config; lookups=%d", got)
	}
}

func TestOpenSessionComposesInstructionsAndComparesThemOnReopen(t *testing.T) {
	workspace := t.TempDir()
	config := lifecycleConfig(t, workspace, "/bin/false")
	config.PlatformInstructions = "Test platform guide."
	r := newSessionTestRuntime(t, config)
	ctx := sessionCallContext(r, t.Context())
	request := openLifecycleSession("instructions-session", filepath.Join(workspace, "project"))
	request.Spec.Instructions = "Test standing order."
	opened, err := (&harnessHost{runtime: r}).CreateSession(ctx, request)
	if err != nil {
		t.Fatal(err)
	}
	instructions := opened.GetAttached().GetSpec().GetInstructions()
	if !strings.HasPrefix(instructions, "Test platform guide.") || !strings.Contains(instructions, "instructions-session") || !strings.HasSuffix(instructions, "Test standing order.") {
		t.Fatalf("instructions = %q, want the platform guide, the Session ID, then the standing order", instructions)
	}
	reopened, err := (&harnessHost{runtime: r}).CreateSession(ctx, request)
	if err != nil || !proto.Equal(reopened.GetAttached().GetSpec(), opened.GetAttached().GetSpec()) {
		t.Fatalf("reopen with the same spec = %v, %v; want the opened spec", reopened.GetAttached().GetSpec(), err)
	}
	other := proto.CloneOf(request)
	other.Spec.Instructions = "Another test standing order."
	if _, err := (&harnessHost{runtime: r}).CreateSession(ctx, other); status.Code(err) != codes.AlreadyExists {
		t.Fatalf("reopen with other instructions = %v, want AlreadyExists", err)
	}
}

func TestOpenSessionRetainsItsExecutionIdentity(t *testing.T) {
	workspace := t.TempDir()
	r := newSessionTestRuntime(t, lifecycleConfig(t, workspace, "/bin/false"))
	ctx := sessionCallContext(r, t.Context())
	request := openLifecycleSession("identity", filepath.Join(workspace, "project"))
	request.ExecutionIdentity = &identitypb.Identity{Name: "environment-identity", Uid: "identity-uid"}
	opened, err := (&harnessHost{runtime: r}).CreateSession(ctx, request)
	if err != nil || !proto.Equal(opened.GetAttached().GetExecutionIdentity(), request.ExecutionIdentity) {
		t.Fatalf("opened Session executes as %v (%v), want %v", opened.GetAttached().GetExecutionIdentity(), err, request.ExecutionIdentity)
	}
	replaced := proto.CloneOf(request)
	replaced.ExecutionIdentity.Uid = "replacement-identity-uid"
	if _, err := (&harnessHost{runtime: r}).CreateSession(ctx, replaced); status.Code(err) != codes.AlreadyExists {
		t.Fatalf("retry under another Identity = %v, want AlreadyExists", err)
	}
	missing := openLifecycleSession("missing-identity", filepath.Join(workspace, "project"))
	missing.ExecutionIdentity = nil
	if _, err := (&harnessHost{runtime: r}).CreateSession(ctx, missing); status.Code(err) != codes.InvalidArgument {
		t.Fatalf("new Session without an Identity = %v, want InvalidArgument", err)
	}
	incomplete := openLifecycleSession("incomplete-identity", filepath.Join(workspace, "project"))
	incomplete.ExecutionIdentity = &identitypb.Identity{Name: "environment-identity"}
	if _, err := (&harnessHost{runtime: r}).CreateSession(ctx, incomplete); status.Code(err) != codes.InvalidArgument {
		t.Fatalf("Identity without a UID = %v, want InvalidArgument", err)
	}
}

func TestOpenSessionComparesConfirmedConfiguration(t *testing.T) {
	workspace := t.TempDir()
	r := newSessionTestRuntime(t, lifecycleConfig(t, workspace, "/bin/false"))
	request := openLifecycleSession("configuration", filepath.Join(workspace, "project"))
	ctx := sessionCallContext(r, t.Context())
	if _, err := (&harnessHost{runtime: r}).CreateSession(ctx, request); err != nil {
		t.Fatal(err)
	}
	s := r.sessions.Get(request.SessionId)
	command := &commandpb.Command{CommandId: "model", Operation: &commandpb.Command_ChangeModel{ChangeModel: &commandpb.ChangeModel{Model: "confirmed-model"}}}
	if _, _, err := s.EventJournal().Admit(ctx, command, ""); err != nil {
		t.Fatal(err)
	}
	if err := s.ModelChanged(ctx, command.CommandId, "confirmed-model", nil); err != nil {
		t.Fatal(err)
	}
	if _, err := (&harnessHost{runtime: r}).CreateSession(ctx, request); status.Code(err) != codes.AlreadyExists {
		t.Fatalf("initial configuration accepted after confirmed change: %v", err)
	}
	request.Spec.Model = "confirmed-model"
	reopened, err := (&harnessHost{runtime: r}).CreateSession(ctx, request)
	if err != nil {
		t.Fatal(err)
	}
	if reopened.Attached.Spec.Model != "confirmed-model" {
		t.Fatalf("reopened configuration: %v", reopened)
	}
}

func TestOpenSessionRetryUsesPersistedSetupAfterAcknowledgementReadFailure(t *testing.T) {
	workspace := t.TempDir()
	failure := errors.New("injected acknowledgement read failure")
	resources := &failAcknowledgementReadOnce{
		State:   state.WrapCore(inmem.NewState()),
		failure: failure,
	}
	resources.fail.Store(true)
	r := newSessionTestRuntimeWithState(t, lifecycleConfig(t, workspace, "/bin/false"), resources)

	marker := filepath.Join(t.TempDir(), "setup-runs")
	script := fmt.Sprintf("printf setup >> %s", shellQuote(marker))
	request := openLifecycleSession("session-retry", filepath.Join(workspace, "project"))
	request.SetupScript = &script
	if _, err := (&harnessHost{runtime: r}).CreateSession(sessionCallContext(r, context.Background()), request); status.Code(err) != codes.Unavailable {
		t.Fatalf("first OpenSession error = %v, want injected Unavailable", err)
	}
	if resources.fail.Load() {
		t.Fatal("acknowledgement read failure was not injected")
	}
	if r.sessions.Get(request.SessionId) != nil {
		t.Fatal("failed OpenSession became visible in the Session registry")
	}
	if _, found, err := session.ReadReconcileSnapshot(r.lifecycleContext, r.lifecycleState, request.SessionId); err != nil || found {
		t.Fatalf("failed OpenSession published a Session reconcile snapshot: found=%t, err=%v", found, err)
	}
	record, err := r.store.Read(request.SessionId)
	if err != nil || string(record.SetupScript) != script {
		t.Fatalf("retained setup = %q, err=%v; want exact setup source", record.SetupScript, err)
	}
	wrongScript := "exit 1"
	conflict := openLifecycleSession(request.SessionId, filepath.Join(workspace, "project"))
	conflict.SetupScript = &wrongScript
	if _, err := (&harnessHost{runtime: r}).CreateSession(sessionCallContext(r, context.Background()), conflict); status.Code(err) != codes.AlreadyExists {
		t.Fatalf("conflicting setup source error = %v, want AlreadyExists", err)
	}

	if r.sessions.Get(request.SessionId) != nil {
		t.Fatal("rejected setup conflict loaded the retained Session")
	}
	if _, found, err := session.ReadReconcileSnapshot(r.lifecycleContext, r.lifecycleState, request.SessionId); err != nil || found {
		t.Fatalf("rejected setup conflict published a Session: found=%t, err=%v", found, err)
	}

	request.SetupScript = nil
	if _, err := (&harnessHost{runtime: r}).CreateSession(sessionCallContext(r, context.Background()), request); err != nil {
		t.Fatalf("omitted-script OpenSession retry: %v", err)
	}
	s := r.sessions.Get(request.SessionId)
	if s == nil {
		t.Fatal("successful OpenSession retry did not register the Session")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	var cursor uint64
	for {
		entries, err := s.EventJournal().Since(ctx, cursor, 128)
		if err != nil {
			t.Fatal(err)
		}
		finished := false
		for _, entry := range entries {
			cursor = entry.Cursor
			if entry.GetEvent().GetSetupInterrupted() != nil {
				t.Fatalf("fresh setup was marked interrupted during retry: %v", entries)
			}
			finished = finished || entry.GetEvent().GetSetupFinished() != nil
		}
		if finished {
			break
		}
		if err := s.EventJournal().WaitBeyond(ctx, cursor); err != nil {
			t.Fatalf("wait for retried setup: %v", err)
		}
	}
	output, err := os.ReadFile(marker)
	if err != nil || string(output) != "setup" {
		t.Fatalf("setup execution marker = %q, err=%v; want exactly one setup run", output, err)
	}
}

func TestFailedSetupIsTerminalAndReopenDoesNotRerunIt(t *testing.T) {
	workspace := t.TempDir()
	r := newSessionTestRuntime(t, lifecycleConfig(t, workspace, "/bin/false"))
	ctx := sessionCallContext(r, t.Context())
	runs := filepath.Join(t.TempDir(), "setup-runs")
	script := fmt.Sprintf("printf run >> %s\nexit 7", shellQuote(runs))
	request := openLifecycleSession("setup-failure", filepath.Join(workspace, "project"))
	request.SetupScript = &script
	if _, err := (&harnessHost{runtime: r}).CreateSession(ctx, request); err != nil {
		t.Fatal(err)
	}
	s := r.sessions.Get(request.SessionId)
	waitCtx, cancel := context.WithTimeout(ctx, lifecycleTestTimeout)
	defer cancel()
	var cursor uint64
	for finished := false; !finished; {
		entries, err := s.EventJournal().Since(waitCtx, cursor, 128)
		if err != nil {
			t.Fatal(err)
		}
		for _, entry := range entries {
			cursor = entry.Cursor
			if done := entry.GetEvent().GetSetupFinished(); done != nil {
				if done.GetExitCode() != 7 {
					t.Fatalf("setup finished with %d, want 7", done.GetExitCode())
				}
				finished = true
			}
		}
		if !finished {
			if err := s.EventJournal().WaitBeyond(waitCtx, cursor); err != nil {
				t.Fatalf("wait for setup to finish: %v", err)
			}
		}
	}

	request.SetupScript = nil
	reopened, err := (&harnessHost{runtime: r}).CreateSession(ctx, request)
	if err != nil {
		t.Fatal(err)
	}
	if attached := reopened.GetAttached(); attached.GetSetupState() != sessionpb.SetupState_SETUP_STATE_FAILED ||
		attached.GetLaunchOutcome() != sessionpb.LaunchOutcome_LAUNCH_OUTCOME_FAILED || attached.GetHarnessState() != sessionpb.HarnessState_HARNESS_STATE_STOPPED {
		t.Fatalf("reopened after failed setup = %v; want failed setup and launch, harness stopped", attached)
	}
	entries, err := s.EventJournal().Since(ctx, 0, 128)
	if err != nil {
		t.Fatal(err)
	}
	started, finished := 0, 0
	for _, entry := range entries {
		switch {
		case entry.GetEvent().GetSetupStarted() != nil:
			started++
		case entry.GetEvent().GetSetupFinished() != nil:
			finished++
		case entry.GetEvent().GetHarnessStarted() != nil:
			t.Fatalf("harness started after failed setup: %v", entries)
		}
	}
	if started != 1 || finished != 1 {
		t.Fatalf("setup events = %v; want one run", entries)
	}
	if output, err := os.ReadFile(runs); err != nil || string(output) != "run" {
		t.Fatalf("setup runs = %q, %v; want exactly one", output, err)
	}
}

func TestRuntimeRestartDoesNotReplayRetainedSetup(t *testing.T) {
	workspace := t.TempDir()
	config := lifecycleConfig(t, workspace, "/bin/false")
	config.StateDir = filepath.Join(t.TempDir(), "state")
	const sessionID = "setup-restart"
	marker := filepath.Join(t.TempDir(), "setup-ran")
	setupScript := fmt.Sprintf("touch %s", shellQuote(marker))
	spec := &sessionpb.SessionSpec{
		Placement: &sessionpb.SessionPlacement{Kind: &sessionpb.SessionPlacement_EnvironmentHosted{EnvironmentHosted: &sessionpb.EnvironmentHostedPlacement{
			EnvironmentUid: config.Launch.GetEnvironment().GetUid(), Harness: sessionpb.Harness_HARNESS_CLAUDE,
		}}}, Cwd: filepath.Join(workspace, "project"), Model: "test-model",
		Instructions: sessioninstructions.Compose(config.PlatformInstructions, sessionID, ""),
	}
	if err := retained.EnsureDirectory(config.StateDir); err != nil {
		t.Fatal(err)
	}
	resources, backing, err := cosistate.Open(lifecycle.Namespace, sessionStore(config.StateDir))
	if err != nil {
		t.Fatal(err)
	}
	store, err := retained.NewStore(filepath.Join(config.StateDir, "sessions"), resources)
	if err != nil {
		t.Fatal(err)
	}
	record, err := retained.NewRecord(spec, setupScript, nil, openLifecycleSession(sessionID, "").GetExecutionIdentity())
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Write(sessionID, record); err != nil {
		t.Fatal(err)
	}
	if err := backing.Close(); err != nil {
		t.Fatal(err)
	}
	directory, err := store.Directory(sessionID)
	if err != nil {
		t.Fatal(err)
	}
	eventJournal, err := journal.Open(context.Background(), filepath.Join(directory, "journal.sqlite"), record.EventSourceId)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := eventJournal.Append(context.Background(), &eventpb.Event{
		Observation: &eventpb.Event_SetupStarted{SetupStarted: &eventpb.SetupStarted{}},
	}, journal.AppendOptions{}); err != nil {
		t.Fatal(err)
	}
	if err := eventJournal.Close(); err != nil {
		t.Fatal(err)
	}

	resources, reopenedBacking, err := cosistate.Open(lifecycle.Namespace, sessionStore(config.StateDir))
	if err != nil {
		t.Fatal(err)
	}
	defer reopenedBacking.Close()
	config.testBacking = reopenedBacking
	r := newSessionTestRuntimeWithState(t, config, resources)
	request := openLifecycleSession(sessionID, filepath.Join(workspace, "project"))
	if _, err := (&harnessHost{runtime: r}).CreateSession(sessionCallContext(r, context.Background()), request); err != nil {
		t.Fatalf("open recovered Session without resupplying setup source: %v", err)
	}
	input, found, err := session.ReadReconcileSnapshot(r.lifecycleContext, r.lifecycleState, sessionID)
	if err != nil || !found || input.Setup != sessionpb.SetupState_SETUP_STATE_INTERRUPTED {
		t.Fatalf("recovered setup input = %+v, found=%t, err=%v; want interrupted", input, found, err)
	}
	if err := closeRuntimeForTest(t, r); err != nil {
		t.Fatalf("close recovered Host: %v", err)
	}
	if _, err := os.Stat(marker); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("retained setup source replayed after restart: stat marker err=%v", err)
	}
	eventJournal, err = journal.Open(context.Background(), filepath.Join(directory, "journal.sqlite"), record.EventSourceId)
	if err != nil {
		t.Fatal(err)
	}
	defer eventJournal.Close()
	entries, err := eventJournal.Since(context.Background(), 0, 10)
	if err != nil {
		t.Fatal(err)
	}
	started, interrupted := 0, 0
	for _, entry := range entries {
		if entry.GetEvent().GetSetupStarted() != nil {
			started++
		}
		if entry.GetEvent().GetSetupInterrupted() != nil {
			interrupted++
		}
	}
	if started != 1 || interrupted != 1 {
		t.Fatalf("setup recovery events = %v; want one started and one interrupted, with no replay", entries)
	}
}

func TestInvalidInputAndStaleTurnNeverAdmitCommands(t *testing.T) {
	workspace := t.TempDir()
	r := newSessionTestRuntime(t, lifecycleConfig(t, workspace, "/bin/false"))
	if _, err := (&harnessHost{runtime: r}).CreateSession(sessionCallContext(r, context.Background()), openLifecycleSession("bad/session", workspace)); status.Code(err) != codes.InvalidArgument {
		t.Fatalf("invalid session ID error = %v, want InvalidArgument", err)
	}
	if _, err := (&harnessHost{runtime: r}).CreateSession(sessionCallContext(r, context.Background()), openLifecycleSession("relative-cwd", "project/../elsewhere")); status.Code(err) != codes.InvalidArgument {
		t.Fatalf("relative cwd error = %v, want InvalidArgument", err)
	}
	if _, err := (&harnessHost{runtime: r}).CreateSession(sessionCallContext(r, context.Background()), openLifecycleSession("session-1", filepath.Join(workspace, "project"))); err != nil {
		t.Fatal(err)
	}
	if _, err := (&harnessHost{runtime: r}).SubmitInput(sessionCallContext(r, context.Background()), &harnesshostpb.SubmitInputRequest{Guard: initialGuard(), SessionId: "session-1", Text: "hello"}); status.Code(err) != codes.InvalidArgument {
		t.Fatalf("empty command ID error = %v, want InvalidArgument", err)
	}
	if _, err := (&harnessHost{runtime: r}).InterruptTurn(sessionCallContext(r, context.Background()), &harnesshostpb.InterruptTurnRequest{Guard: initialGuard(), SessionId: "session-1", CommandId: "stale", TurnId: "not-active"}); status.Code(err) != codes.FailedPrecondition {
		t.Fatalf("stale interrupt error = %v, want FailedPrecondition", err)
	}
	session := r.sessions.Get("session-1")
	if cursor := session.EventJournal().LastCursor(); cursor != 0 {
		t.Fatalf("rejected commands advanced journal to %d", cursor)
	}
	if record, err := session.EventJournal().GetCommand(context.Background(), "stale"); err != nil || record != nil {
		t.Fatalf("stale command record = %v, %v", record, err)
	}
}

func TestStartupFailureSettlesAdmissionAndReturnsToIdle(t *testing.T) {
	workspace := t.TempDir()
	r := newSessionTestRuntime(t, lifecycleConfig(t, workspace, filepath.Join(t.TempDir(), "missing-harness")))
	if _, err := (&harnessHost{runtime: r}).CreateSession(sessionCallContext(r, context.Background()), openLifecycleSession("session-1", filepath.Join(workspace, "project"))); err != nil {
		t.Fatal(err)
	}
	if _, err := (&harnessHost{runtime: r}).SubmitInput(sessionCallContext(r, context.Background()), &harnesshostpb.SubmitInputRequest{Guard: initialGuard(), SessionId: "session-1", CommandId: "input-1", Text: "hello"}); err != nil {
		t.Fatal(err)
	}
	session := r.sessions.Get("session-1")
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	for {
		changed := r.changesSince()
		record, err := session.EventJournal().GetCommand(ctx, "input-1")
		if err != nil {
			t.Fatal(err)
		}
		facts, err := r.facts()
		if err != nil {
			t.Fatal(err)
		}
		if record != nil && record.TerminalCursor != nil && facts.IdleSince != nil {
			break
		}
		select {
		case <-ctx.Done():
			t.Fatalf("startup did not settle admitted work: %v", ctx.Err())
		case <-changed:
		}
	}
	hostSessions, err := (&harnessHost{runtime: r}).ListSessions(sessionCallContext(r, ctx), &harnesshostpb.ListSessionsRequest{})
	if err != nil {
		t.Fatal(err)
	}
	if len(hostSessions.GetSessions()) != 1 || hostSessions.GetSessions()[0].GetEnvironmentHosted().GetHarness().FailureCursor == nil {
		t.Fatalf("failed launch status did not publish a failure cursor: %v", hostSessions.GetSessions())
	}
	entries, err := session.EventJournal().Since(ctx, 0, 16)
	if err != nil {
		t.Fatal(err)
	}
	var commandFailed, launchFailed bool
	for _, entry := range entries {
		commandFailed = commandFailed || entry.GetEvent().GetCommandFailed() != nil
		launchFailed = launchFailed || entry.GetEvent().GetHarnessLaunchFailed() != nil
	}
	if !commandFailed || !launchFailed {
		t.Fatalf("failed startup did not settle both work and launch: command=%t launch=%t", commandFailed, launchFailed)
	}
}

type initialOperationFailureState struct {
	state.State
	initialFailure  error
	teardownFailure error
	failInitial     atomic.Bool
	failTeardown    atomic.Bool
	failed          chan struct{}
	teardownFailed  chan struct{}
}

type failAcknowledgementReadOnce struct {
	state.State
	failure error
	fail    atomic.Bool
}

type failSessionOwnerPublication struct {
	state.State
	typ     string
	failure error
	armed   atomic.Bool
}

func (s *failSessionOwnerPublication) Modify(ctx context.Context, value resource.Resource, update func(resource.Resource) error, opts ...state.UpdateOption) error {
	if value.Metadata().Type() == s.typ && s.armed.CompareAndSwap(true, false) {
		return s.failure
	}
	return s.State.Modify(ctx, value, update, opts...)
}

func TestOpenSessionFailsWhenOwnerPublicationFails(t *testing.T) {
	for _, resourceType := range []string{session.ReconcileSnapshotType} {
		t.Run(resourceType, func(t *testing.T) {
			workspace := t.TempDir()
			failure := errors.New("injected Session publication failure")
			resources := &failSessionOwnerPublication{State: state.WrapCore(inmem.NewState()), typ: resourceType, failure: failure}
			config := lifecycleConfig(t, workspace, "/bin/false")
			config.expectCloseError = true
			r := newSessionTestRuntimeWithState(t, config, resources)
			resources.armed.Store(true)
			request := openLifecycleSession("publication-failure", filepath.Join(workspace, "project"))
			if _, err := (&harnessHost{runtime: r}).CreateSession(sessionCallContext(r, context.Background()), request); status.Code(err) != codes.Unavailable {
				t.Fatalf("OpenSession error = %v, want Unavailable", err)
			}
			select {
			case err := <-r.fatal:
				if !errors.Is(err, failure) {
					t.Fatalf("Runtime failure = %v, want %v", err, failure)
				}
			case <-time.After(3 * time.Second):
				t.Fatal("Session publication failure did not fail Runtime")
			}
		})
	}
}

func (s *failAcknowledgementReadOnce) Get(ctx context.Context, ptr resource.Pointer, opts ...state.GetOption) (resource.Resource, error) {
	if ptr.Type() == retained.IngressAckType && s.fail.CompareAndSwap(true, false) {
		return nil, s.failure
	}
	return s.State.Get(ctx, ptr, opts...)
}

func (s *initialOperationFailureState) Modify(ctx context.Context, value resource.Resource, update func(resource.Resource) error, opts ...state.UpdateOption) error {
	if value.Metadata().Type() != session.ReconcileSnapshotType {
		return s.State.Modify(ctx, value, update, opts...)
	}
	return s.State.Modify(ctx, value, func(current resource.Resource) error {
		snapshot := current.(interface {
			TypedSpec() *session.ReconcileSnapshot
		}).TypedSpec()
		before := snapshot.OperationRevision
		if err := update(current); err != nil {
			return err
		}
		// Normal snapshot writes preserve OperationRevision. Fault only a signal
		// that registers or completes a one-off operation.
		if snapshot.OperationRevision == before {
			return nil
		}
		desired, found, err := lifecycle.ReadEnvironmentDesired(ctx, s.State)
		if err != nil || !found {
			return err
		}
		var armed *atomic.Bool
		var failure error
		var failed chan struct{}
		switch desired.Mode {
		case lifecycle.Running:
			armed, failure, failed = &s.failInitial, s.initialFailure, s.failed
		case lifecycle.Closing:
			armed, failure, failed = &s.failTeardown, s.teardownFailure, s.teardownFailed
		}
		if armed != nil && armed.CompareAndSwap(true, false) {
			close(failed)
			return failure
		}
		return nil
	}, opts...)
}

func failedInitialOperationHost(t *testing.T, failTeardown bool) (*Runtime, *initialOperationFailureState) {
	t.Helper()
	workspace := t.TempDir()
	marker := filepath.Join(t.TempDir(), "harness-launched")
	binary := filepath.Join(t.TempDir(), "harness")
	script := fmt.Sprintf("#!/bin/sh\ntouch %s\nexec sleep 1000\n", shellQuote(marker))
	if err := os.WriteFile(binary, []byte(script), 0o700); err != nil {
		t.Fatal(err)
	}
	initialFailure := errors.New("injected initial operation publication failure")
	teardownFailure := errors.New("injected teardown operation publication failure")
	store := &initialOperationFailureState{
		State:           state.WrapCore(inmem.NewState()),
		initialFailure:  initialFailure,
		teardownFailure: teardownFailure,
		failed:          make(chan struct{}),
		teardownFailed:  make(chan struct{}),
	}
	store.failInitial.Store(true)
	store.failTeardown.Store(failTeardown)
	config := lifecycleConfig(t, workspace, binary)
	config.expectCloseError = true
	r := newLifecycleRuntimeWithState(t, config, store)
	startDirectExecutionTestClient(t, r, "test-incarnation")

	if _, err := (&harnessHost{runtime: r}).CreateSession(sessionCallContext(r, context.Background()), openLifecycleSession("session-1", filepath.Join(workspace, "project"))); err != nil {
		t.Fatal(err)
	}
	if _, err := (&harnessHost{runtime: r}).SubmitInput(sessionCallContext(r, context.Background()), &harnesshostpb.SubmitInputRequest{Guard: initialGuard(), SessionId: "session-1", CommandId: "input-1", Text: "hello"}); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), lifecycleTestTimeout)
	defer cancel()
	select {
	case <-store.failed:
	case <-ctx.Done():
		t.Fatal("initial operation publication was not attempted")
	}
	select {
	case err := <-r.fatal:
		if !strings.Contains(err.Error(), initialFailure.Error()) {
			t.Fatalf("Host failure = %v, want publication failure", err)
		}
	case <-ctx.Done():
		t.Fatal("initial operation publication failure was not reported")
	}
	t.Cleanup(func() {
		if _, err := os.Stat(marker); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("failed initial operation launched the native harness: stat err=%v", err)
		}
	})
	return r, store
}

func closeAfterPublicationFailure(t *testing.T, r *Runtime) error {
	t.Helper()
	// Bound the test independently of Close: the Runtime must settle without caller cancellation.
	closeDone := closeAsync(context.Background(), r)
	select {
	case err := <-closeDone:
		return err
	case <-time.After(2 * time.Second):
		r.lifecycleCancel()
		channeltest.ReceiveWithin(t, time.Second, closeDone, "Close after Host cancellation")
		t.Fatal("Close hung after operation publication failure")
		return nil
	}
}

func TestCloseSettlesAfterInitialOperationPublicationFailure(t *testing.T) {
	r, store := failedInitialOperationHost(t, false)
	if err := closeAfterPublicationFailure(t, r); !errors.Is(err, store.initialFailure) {
		t.Fatalf("Close after initial publication failure = %v, want original failure", err)
	}
	requireOwnerReleased(t, r.config.StateDir, "settled cleanup retained the environment owner")
}

func TestCloseReportsTeardownOperationPublicationFailure(t *testing.T) {
	r, store := failedInitialOperationHost(t, true)
	if err := closeAfterPublicationFailure(t, r); err == nil || !strings.Contains(err.Error(), "publish operation start") {
		t.Fatalf("Close error after teardown publication failure = %v, want publication error", err)
	}
	select {
	case <-store.teardownFailed:
	default:
		t.Fatal("Close returned before the teardown publication fault was injected")
	}
}

func testRevokedDuringLookup(t *testing.T, revoke func(*Runtime)) {
	t.Helper()
	modelConfig, started, releaseLookup := blockModelConfig()
	workspace := t.TempDir()
	config := lifecycleConfig(t, workspace, "/bin/false")
	config.ModelConfigClient = modelConfig
	r := newSessionTestRuntime(t, config)
	if !sessionAdmissionOpen(r) {
		t.Fatal("fixture did not establish Runtime admission")
	}

	ctx := sessionCallContext(r, context.Background())
	req := openLifecycleSession("late-session", filepath.Join(workspace, "project"))
	openDone := make(chan error, 1)
	go func() {
		defer close(openDone)
		_, err := (&harnessHost{runtime: r}).CreateSession(ctx, req)
		openDone <- err
	}()
	// A failure before release must still unblock and join CreateSession before Runtime cleanup.
	defer func() {
		releaseLookup()
		select {
		case <-openDone:
		case <-time.After(3 * time.Second):
			t.Error("CreateSession did not finish after releasing model lookup")
		}
	}()

	select {
	case <-started:
	case err := <-openDone:
		t.Fatalf("CreateSession returned before model lookup: %v", err)
	case <-time.After(3 * time.Second):
		t.Fatal("model lookup did not start")
	}
	revoke(r)
	releaseLookup()
	select {
	case err := <-openDone:
		if status.Code(err) != codes.Aborted {
			t.Fatalf("CreateSession after admission revocation = %v, want Aborted", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("CreateSession did not finish after model lookup was released")
	}
	if exists, err := r.store.Exists(req.GetSessionId()); err != nil || exists {
		t.Fatalf("late session was persisted: exists=%t err=%v", exists, err)
	}
}

func TestQuiesceDoesNotWaitForModelLookupOrCreateLateSession(t *testing.T) {
	testRevokedDuringLookup(t, func(r *Runtime) {
		quiesceCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
		defer cancel()
		quiesced := make(chan error, 1)
		go func() {
			_, err := r.Quiesce(quiesceCtx, &sessionpb.QuiesceRequest{})
			quiesced <- err
		}()
		select {
		case err := <-quiesced:
			if err != nil {
				t.Fatalf("quiesce failed while lookup was blocked: %v", err)
			}
		case <-quiesceCtx.Done():
			t.Fatal("quiesce waited for an in-flight model-config lookup")
		}
	})
}

func TestOpenSessionRevokedAdmissionDoesNotWriteAfterModelLookup(t *testing.T) {
	testRevokedDuringLookup(t, func(r *Runtime) {
		r.mu.Lock()
		r.admissionOpen = false
		r.mu.Unlock()
		if sessionAdmissionOpen(r) {
			t.Fatal("Runtime connection gate remained open after revocation")
		}
	})
}

func TestScriptOutputFailureStopsProcessAndReturnsCause(t *testing.T) {
	r := newBareRuntime(t)
	failure := errors.New("Session setup output storage failed")
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	_, err := r.sessionScripts.Run(ctx, "test-script-output-failure", "printf output; exec sleep 1000", t.TempDir(), func(bool, []byte) error { return failure })
	if !errors.Is(err, failure) {
		t.Fatalf("output failure was lost: %v", err)
	}
	if ctx.Err() != nil {
		t.Fatalf("script waited for timeout after output failed: %v", err)
	}
}

func TestScriptExitingBeforeReadingAllOfItsSourceKeepsItsExitStatus(t *testing.T) {
	r := newBareRuntime(t)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	// Larger than a pipe buffer, so writing the source is still pending when the shell exits.
	script := "exit 3\n" + strings.Repeat("# filler\n", 1<<15)
	code, err := r.sessionScripts.Run(ctx, "test-script-early-exit", script, t.TempDir(), func(bool, []byte) error { return nil })
	if err != nil || code != 3 {
		t.Fatalf("script = exit %d, %v; want exit 3 and no error", code, err)
	}
}

func TestScriptRunPreservesEnvironmentStreamsAndExitStatus(t *testing.T) {
	t.Setenv("SCRIPT_RUNNER_INHERITED", "before")
	t.Setenv("SCRIPT_RUNNER_CONFIG", "ambient")
	config := lifecycleConfig(t, t.TempDir(), "/bin/false")
	config.HarnessEnvironment = map[string]string{"SCRIPT_RUNNER_CONFIG": "configured"}
	r := newSessionTestRuntime(t, config)
	t.Setenv("SCRIPT_RUNNER_INHERITED", "after")

	var outputMu sync.Mutex
	var stdout, stderr strings.Builder
	script := `printf '%s|%s' "$SCRIPT_RUNNER_CONFIG" "$SCRIPT_RUNNER_INHERITED"; printf 'diagnostic' >&2; exit 23`
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	code, err := r.sessionScripts.Run(ctx, "test-script", script, t.TempDir(), func(isStdout bool, data []byte) error {
		outputMu.Lock()
		defer outputMu.Unlock()
		if isStdout {
			_, err := stdout.Write(data)
			return err
		}
		_, err := stderr.Write(data)
		return err
	})
	if err != nil {
		t.Fatalf("run script: %v", err)
	}
	if code != 23 {
		t.Fatalf("script exit code = %d, want 23", code)
	}
	outputMu.Lock()
	gotStdout, gotStderr := stdout.String(), stderr.String()
	outputMu.Unlock()
	if gotStdout != "configured|after" || gotStderr != "diagnostic" {
		t.Fatalf("script output = stdout %q, stderr %q; want stdout %q, stderr %q", gotStdout, gotStderr, "configured|after", "diagnostic")
	}
}
