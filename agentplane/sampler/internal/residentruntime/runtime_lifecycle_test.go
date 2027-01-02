package residentruntime

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"log"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	runtimepkg "runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/code_mode/codemodepb"
	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	runtimetesting "github.com/agentydragon/ducktape/agentplane/sampler/internal/residentruntime/testing"
	"github.com/agentydragon/ducktape/agentplane/testing/channeltest"
	testwakeups "github.com/agentydragon/ducktape/agentplane/testing/wakeups"

	"github.com/agentydragon/ducktape/agentplane/sampler/internal/testsupport"

	"github.com/agentydragon/ducktape/agentplane/sampler/internal/sessionstore"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/storetest"

	"github.com/agentydragon/ducktape/agentplane/env/api/executorpb"
	"github.com/agentydragon/ducktape/agentplane/sampler/api/samplerpb"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/codemodepool"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/codestore"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/executor"
	samplersettings "github.com/agentydragon/ducktape/agentplane/sampler/internal/settings"
	"github.com/agentydragon/ducktape/agentplane/sampler/protocol"
	"github.com/agentydragon/ducktape/agentplane/sampler/providers/responses"
	"github.com/agentydragon/ducktape/agentplane/sampler/samplerconfig"
	"github.com/agentydragon/ducktape/agentplane/testing/eventually"
	"github.com/agentydragon/ducktape/agentplane/testing/grpcserver"
	"github.com/google/uuid"
	"google.golang.org/grpc"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/durationpb"
)

func startRuntimeForTest(t *testing.T, runtime *Runtime) (context.CancelFunc, <-chan error) {
	t.Helper()
	// Listen on the same per-test database as the runtime.
	dsn, err := url.Parse(integrationDatabase.URL)
	if err != nil {
		t.Fatal(err)
	}
	var databaseName string
	if err := runtime.store.DB().QueryRowContext(t.Context(), "SELECT current_database()").Scan(&databaseName); err != nil {
		t.Fatal(err)
	}
	dsn.Path = "/" + databaseName
	hub := testwakeups.NewHub(t, dsn.String(), sessionstore.WorkChannel, sessionstore.TurnChannel, codemodepool.ActivityChannel)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- runtime.Run(ctx, hub) }()

	deadline := time.NewTimer(5 * time.Second)
	defer deadline.Stop()
	ticker := time.NewTicker(time.Millisecond)
	defer ticker.Stop()
	for {
		runtime.mu.Lock()
		started := runtime.runCtx != nil
		runtime.mu.Unlock()
		if started {
			return cancel, done
		}
		select {
		case <-deadline.C:
			cancel()
			t.Fatal("runtime did not start")
		case <-ticker.C:
		}
	}
}

func assertRuntimeWaitsForGate(t *testing.T, done <-chan error, description string) {
	t.Helper()
	select {
	case err := <-done:
		t.Fatalf("runtime returned before %s completed: %v", description, err)
	case <-time.After(100 * time.Millisecond):
	}
}

func waitRuntimeDone(t *testing.T, done <-chan error) {
	t.Helper()
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("runtime returned an error: %v", err)
		}
	case <-time.After(5 * time.Second):
		runtimetesting.DumpGoroutines(t, "runtime-stop-timeout")
		t.Fatal("runtime did not stop")
	}
}

func poolSchedulerFixture(store *sessionstore.Store, rpcTimeout time.Duration) *Runtime {
	settings := samplersettings.Settings{Settings: testsupport.WithCodeModePoolLimits(testsupport.WithRequiredLimits(&samplerconfig.Settings{
		MaxLiveSessions: proto.Int32(1), RpcTimeout: durationpb.New(rpcTimeout), Lease: durationpb.New(time.Minute),
	}))}
	return NewPool(store, settings, nil)
}

func TestRuntimeShutdownWaitsForClaimReturnAndReleasesOwnership(t *testing.T) {
	store := storetest.New(t, integrationDatabase)
	session := storetest.OpenSession(t, store)
	runtime := poolSchedulerFixture(store, 5*time.Second)
	claimCommitted := make(chan sessionstore.Owner, 1)
	allowClaimReturn := make(chan struct{})
	runtime.claimLease = func(ctx context.Context, conversationID string, lease time.Duration) (sessionstore.Owner, error) {
		owner, err := store.Claim(ctx, conversationID, lease)
		if err == nil {
			claimCommitted <- owner
			<-allowClaimReturn
		}
		return owner, err
	}

	cancel, done := startRuntimeForTest(t, runtime)
	defer cancel()
	runtime.Wake(session.ID)

	owner := channeltest.ReceiveWithin(t, 5*time.Second, claimCommitted, "lease claim commit")
	cancel()
	assertRuntimeWaitsForGate(t, done, "the committed claim to return")
	close(allowClaimReturn)
	waitRuntimeDone(t, done)

	newOwner, err := store.Claim(t.Context(), session.ConversationID, time.Minute)
	if err != nil {
		t.Fatalf("fresh claim failed after runtime shutdown: %v", err)
	}
	if newOwner.Generation != owner.Generation+1 {
		t.Fatalf("fresh claim generation=%d, want %d", newOwner.Generation, owner.Generation+1)
	}
	if err := store.Release(t.Context(), newOwner); err != nil {
		t.Fatal(err)
	}
}

func TestRuntimeShutdownWaitsForReleaseReturn(t *testing.T) {
	store := storetest.New(t, integrationDatabase)
	session := storetest.OpenSession(t, store)
	logged := testsupport.CaptureLogs(t)
	runtime := poolSchedulerFixture(store, 5*time.Second)
	releaseCommitted := make(chan sessionstore.Owner, 1)
	allowReleaseReturn := make(chan struct{})
	runtime.releaseLease = func(ctx context.Context, owner sessionstore.Owner) error {
		if err := store.Release(ctx, owner); err != nil {
			return err
		}
		releaseCommitted <- owner
		<-allowReleaseReturn
		return nil
	}

	cancel, done := startRuntimeForTest(t, runtime)
	defer cancel()
	runtime.Wake(session.ID)
	// A committed claim can still return after shutdown begins, taking the stopping path.
	// Wait until the driver accepts ownership so this test exercises drain release.
	deadline := time.NewTimer(5 * time.Second)
	defer deadline.Stop()
	ticker := time.NewTicker(time.Millisecond)
	defer ticker.Stop()
	for {
		runtime.mu.Lock()
		task := runtime.tasks[session.ID]
		owned := task != nil && task.owner != nil
		runtime.mu.Unlock()
		if owned {
			break
		}
		select {
		case <-deadline.C:
			t.Fatal("runtime did not accept its lease claim")
		case <-ticker.C:
		}
	}
	cancel()

	owner := channeltest.ReceiveWithin(t, 5*time.Second, releaseCommitted, "lease release commit")
	assertRuntimeWaitsForGate(t, done, "the committed release to return")
	close(allowReleaseReturn)
	waitRuntimeDone(t, done)

	exit := logged("central sampler drain releasing Session")
	// slog widens int attributes to int64.
	generation := int64(owner.Generation)
	if exit["session_id"] != session.ID || exit["generation"] != generation || exit["active_command"] != "" ||
		exit["live_cells"] != int64(0) || exit["live_processes"] != int64(0) || exit["unresolved_intents"] != int64(0) || exit["pending"] != false {
		t.Fatalf("drain exit record=%v", exit)
	}
	released := logged("central sampler lease released")
	if released["session_id"] != session.ID || released["generation"] != generation || released["reason"] != "drain" {
		t.Fatalf("lease release record=%v", released)
	}

	newOwner, err := store.Claim(t.Context(), session.ConversationID, time.Minute)
	if err != nil {
		t.Fatalf("fresh claim failed after runtime shutdown: %v", err)
	}
	if newOwner.Generation != owner.Generation+1 {
		t.Fatalf("fresh claim generation=%d, want %d", newOwner.Generation, owner.Generation+1)
	}
	if err := store.Release(t.Context(), newOwner); err != nil {
		t.Fatal(err)
	}
}

func TestRuntimeShutdownKeepsEffectContextAliveUntilDriverSettles(t *testing.T) {
	runtime := poolSchedulerFixture(storetest.New(t, integrationDatabase), time.Second)
	seconds := 2
	runtime.settings.Settings.ShutdownDrainTimeout = durationpb.New(time.Duration(seconds) * time.Second)
	cancel, done := startRuntimeForTest(t, runtime)
	runtime.mu.Lock()
	runtime.drivers.Add(1)
	effectCtx := runtime.runCtx
	runtime.mu.Unlock()
	cancel()
	channeltest.ClosedWithin(t, time.Second, runtime.draining, "runtime drain")
	if err := effectCtx.Err(); err != nil {
		t.Fatalf("in-flight effect was canceled before drain deadline: %v", err)
	}
	assertRuntimeWaitsForGate(t, done, "the in-flight effect to settle")
	runtime.drivers.Done()
	waitRuntimeDone(t, done)
}

func TestRuntimeDrainDeadlineCancelsUnsettledEffect(t *testing.T) {
	runtime := poolSchedulerFixture(storetest.New(t, integrationDatabase), time.Second)
	seconds := 1
	runtime.settings.Settings.ShutdownDrainTimeout = durationpb.New(time.Duration(seconds) * time.Second)
	cancel, done := startRuntimeForTest(t, runtime)
	runtime.mu.Lock()
	runtime.drivers.Add(1)
	effectCtx := runtime.runCtx
	runtime.mu.Unlock()
	go func() {
		<-effectCtx.Done()
		runtime.drivers.Done()
	}()
	cancel()
	channeltest.ClosedWithin(t, 3*time.Second, effectCtx.Done(), "unsettled effect cancellation at the drain deadline")
	waitRuntimeDone(t, done)
}

// drainFixture serves one Session with a pending Code Mode tool call.
type drainFixture struct {
	store   *sessionstore.Store
	session *sessionstore.Session
	runtime *Runtime
}

type drainLogCapture struct {
	mu  sync.Mutex
	log bytes.Buffer
}

func (c *drainLogCapture) Write(data []byte) (int, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.log.Write(data)
}

func (c *drainLogCapture) snapshot() []byte {
	c.mu.Lock()
	defer c.mu.Unlock()
	return bytes.Clone(c.log.Bytes())
}

func captureDrainRuntimeLogs(t *testing.T) *drainLogCapture {
	t.Helper()
	capture := &drainLogCapture{}
	previous := slog.Default()
	standardWriter, standardFlags, standardPrefix := log.Writer(), log.Flags(), log.Prefix()
	slog.SetDefault(slog.New(slog.NewJSONHandler(capture, nil)))
	t.Cleanup(func() {
		slog.SetDefault(previous)
		log.SetOutput(standardWriter)
		log.SetFlags(standardFlags)
		log.SetPrefix(standardPrefix)
	})
	return capture
}

type capturedDrainLog struct {
	Message   string `json:"msg"`
	SessionID string `json:"session_id"`
	LiveCells int64  `json:"live_cells"`
}

func findDrainLog(t *testing.T, logs *drainLogCapture, message string) capturedDrainLog {
	t.Helper()
	scanner := bufio.NewScanner(bytes.NewReader(logs.snapshot()))
	for scanner.Scan() {
		var record capturedDrainLog
		if err := json.Unmarshal(scanner.Bytes(), &record); err != nil {
			t.Fatalf("decode runtime log record: %v", err)
		}
		if record.Message == message {
			return record
		}
	}
	if err := scanner.Err(); err != nil {
		t.Fatalf("read runtime log records: %v", err)
	}
	t.Fatalf("no runtime log record %q", message)
	return capturedDrainLog{}
}

type drainOwnerSnapshot struct {
	ConversationID string `json:"conversation_id"`
	Generation     int    `json:"generation"`
}

type drainFailureSnapshot struct {
	CapturedAt time.Time                    `json:"captured_at"`
	SessionID  string                       `json:"session_id"`
	Owner      *drainOwnerSnapshot          `json:"owner,omitempty"`
	Database   map[string][]json.RawMessage `json:"database"`
	Errors     []string                     `json:"capture_errors,omitempty"`
}

func (f *drainFixture) writeDrainDiagnostics(t *testing.T, logs *drainLogCapture) string {
	t.Helper()
	outputDirectory := os.Getenv("TEST_UNDECLARED_OUTPUTS_DIR")
	if outputDirectory == "" {
		outputDirectory = t.TempDir()
	}
	if err := os.MkdirAll(outputDirectory, 0o750); err != nil {
		t.Errorf("create diagnostics output directory: %v", err)
		return outputDirectory
	}
	testName := strings.NewReplacer("/", "_", " ", "_").Replace(t.Name())
	write := func(suffix string, data []byte) {
		path := filepath.Join(outputDirectory, testName+suffix)
		if err := os.WriteFile(path, data, 0o640); err != nil {
			t.Errorf("write drain diagnostics artifact %s: %v", path, err)
		}
	}
	write("-runtime.jsonl", logs.snapshot())
	stack := make([]byte, 4<<20)
	stackSize := runtimepkg.Stack(stack, true)
	write("-goroutines.txt", stack[:stackSize])

	snapshot := drainFailureSnapshot{
		CapturedAt: time.Now().UTC(), SessionID: f.session.ID,
		Database: map[string][]json.RawMessage{},
	}
	f.captureState(t, &snapshot)
	encoded, err := json.MarshalIndent(snapshot, "", "  ")
	if err != nil {
		t.Errorf("marshal drain failure snapshot: %v", err)
		return outputDirectory
	}
	write("-database.json", encoded)
	return outputDirectory
}

func (f *drainFixture) captureState(t *testing.T, snapshot *drainFailureSnapshot) {
	f.runtime.mu.Lock()
	var owner *sessionstore.Owner
	if task := f.runtime.tasks[f.session.ID]; task != nil && task.owner != nil {
		value := *task.owner
		owner = &value
	}
	f.runtime.mu.Unlock()
	if owner != nil {
		snapshot.Owner = &drainOwnerSnapshot{ConversationID: owner.ConversationID, Generation: owner.Generation}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	queries := []struct {
		name  string
		query string
		args  []any
	}{
		{"conversation", `SELECT to_jsonb(c) FROM sampler_conversation c WHERE c.id=$1`, []any{f.session.ConversationID}},
		{"session", `SELECT to_jsonb(s) FROM sampler_session s WHERE s.id=$1`, []any{f.session.ID}},
		{"intents", `SELECT to_jsonb(i) FROM sampler_intent i WHERE i.conversation_id=$1 ORDER BY i.id LIMIT 100`, []any{f.session.ConversationID}},
		{"cells", `SELECT to_jsonb(c) FROM code_mode_cell c WHERE c.session_id=$1 ORDER BY c.cell_id LIMIT 100`, []any{f.session.ID}},
		{"cell_events", `SELECT to_jsonb(e) FROM code_mode_cell_event e WHERE e.session_id=$1 ORDER BY e.cell_id,e.seq LIMIT 100`, []any{f.session.ID}},
		{"cell_call_results", `SELECT to_jsonb(r) FROM code_mode_call_result r WHERE r.session_id=$1 ORDER BY r.cell_id,r.seq LIMIT 100`, []any{f.session.ID}},
		{"processes", `SELECT to_jsonb(p) FROM sampler_process p WHERE p.conversation_id=$1 ORDER BY p.generation,p.id LIMIT 100`, []any{f.session.ConversationID}},
		{"commands", `SELECT to_jsonb(c) FROM sampler_command c WHERE c.session_id=$1 ORDER BY c.id LIMIT 100`, []any{f.session.ID}},
		{"events", `SELECT to_jsonb(e) FROM (SELECT * FROM sampler_event WHERE session_id=$1 ORDER BY sequence DESC LIMIT 100) e ORDER BY sequence`, []any{f.session.ID}},
		{"event_blocks", `SELECT to_jsonb(b) FROM (SELECT * FROM sampler_event_block WHERE session_id=$1 ORDER BY first_sequence DESC LIMIT 4) b ORDER BY first_sequence`, []any{f.session.ID}},
		{"model_requests", `SELECT json_build_object('id',a.intent_id,'position',a.request_position,'recipe',r)
			FROM sampler_provider_attempt a JOIN sampler_request_recipe r USING (step_id,recipe_id)
			WHERE a.conversation_id=$1 ORDER BY a.request_position DESC LIMIT 20`, []any{f.session.ConversationID}},
		// Each fixture has an isolated database; include referenced content, not only context nodes.
		{"contexts", `SELECT to_jsonb(c) FROM sampler_context c ORDER BY c.item_count,c.id LIMIT 100`, nil},
		{"context_content", `SELECT to_jsonb(c) FROM sampler_content c ORDER BY c.id LIMIT 1000`, nil},
	}
	for _, query := range queries {
		f.captureRows(ctx, snapshot, query.name, query.query, query.args...)
	}
}

func (f *drainFixture) captureRows(ctx context.Context, snapshot *drainFailureSnapshot, name, query string, args ...any) {
	rows, err := f.store.DB().QueryContext(ctx, query, args...)
	if err != nil {
		snapshot.Errors = append(snapshot.Errors, fmt.Sprintf("query %s rows: %v", name, err))
		return
	}
	defer rows.Close()
	for rows.Next() {
		var wire []byte
		if err := rows.Scan(&wire); err != nil {
			snapshot.Errors = append(snapshot.Errors, fmt.Sprintf("scan %s row: %v", name, err))
			return
		}
		snapshot.Database[name] = append(snapshot.Database[name], bytes.Clone(wire))
	}
	if err := rows.Err(); err != nil {
		snapshot.Errors = append(snapshot.Errors, fmt.Sprintf("iterate %s rows: %v", name, err))
	}
}

type drainExecutorServer struct {
	executorpb.UnimplementedExecutorServer
	startGate <-chan struct{}
	starts    atomic.Int32
}

func (s *drainExecutorServer) OpenSession(_ *executorpb.OpenSessionRequest, stream executorpb.Executor_OpenSessionServer) error {
	if err := stream.Send(&executorpb.OpenSessionResponse{
		Status:             &executorpb.ExecutionStatus{Outcome: executorpb.ExecutionStatus_OUTCOME_COMPLETED},
		ExecutionSessionId: "drain-executor-session",
		IncarnationUid:     "drain-executor-incarnation",
		Shell:              &executorpb.ExecutionShell{Name: "bash", Path: "/bin/bash"},
	}); err != nil {
		return err
	}
	<-stream.Context().Done()
	return stream.Context().Err()
}

func (s *drainExecutorServer) StartProcess(ctx context.Context, request *executorpb.StartProcessRequest) (*executorpb.StartProcessResponse, error) {
	s.starts.Add(1)
	select {
	case <-s.startGate:
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	return &executorpb.StartProcessResponse{
		Status:    &executorpb.ExecutionStatus{Outcome: executorpb.ExecutionStatus_OUTCOME_COMPLETED},
		ProcessId: request.GetProcessId(),
	}, nil
}

func (*drainExecutorServer) ReadProcess(context.Context, *executorpb.ReadProcessRequest) (*executorpb.ReadProcessResponse, error) {
	code := int32(0)
	return &executorpb.ReadProcessResponse{
		Status:   &executorpb.ExecutionStatus{Outcome: executorpb.ExecutionStatus_OUTCOME_COMPLETED},
		Exited:   true,
		Closed:   true,
		ExitCode: &code,
		NextSeq:  1,
	}, nil
}

func (*drainExecutorServer) TerminateProcess(context.Context, *executorpb.TerminateProcessRequest) (*executorpb.TerminateProcessResponse, error) {
	return &executorpb.TerminateProcessResponse{Status: &executorpb.ExecutionStatus{Outcome: executorpb.ExecutionStatus_OUTCOME_COMPLETED}}, nil
}

func TestDrainDuringPoolSetupHandsOffActiveCommand(t *testing.T) {
	f := newDrainFixture(t, nil)
	entered, proceed := make(chan struct{}), make(chan struct{})
	unblock := sync.OnceFunc(func() { close(proceed) })
	newExecutor := f.runtime.newExecutor
	f.runtime.newExecutor = func(ctx context.Context, store *sessionstore.Store, owner sessionstore.Owner, session *sessionstore.Session, settings samplersettings.Settings) (*executor.Executor, func() error, error) {
		close(entered)
		select {
		case <-proceed:
			return newExecutor(ctx, store, owner, session, settings)
		case <-ctx.Done():
			return nil, nil, ctx.Err()
		}
	}
	cancel, done := startRuntimeForTest(t, f.runtime)
	defer cancel()
	defer unblock()
	f.runtime.Wake(f.session.ID)
	channeltest.ClosedWithin(t, 5*time.Second, entered, "pool executor setup")
	cancel()
	channeltest.ClosedWithin(t, 5*time.Second, f.runtime.draining, "runtime drain")
	unblock()
	waitRuntimeDone(t, done)
	got, err := f.store.GetSession(t.Context(), f.session.ID, peertls.SessionsURI)
	if err != nil || got.Blocked || got.ActiveCommand == nil || *got.ActiveCommand != "fixture-drain-turn" {
		t.Fatalf("handoff lost active command or blocked Session: %+v err=%v", got, err)
	}
	owner, err := f.store.Claim(t.Context(), f.session.ConversationID, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	if command, err := f.store.NextCommand(t.Context(), owner, f.session.ID); err != nil || command == nil || command.ID != "fixture-drain-turn" {
		t.Fatalf("successor did not pick up active command: command=%v err=%v", command, err)
	}
	var cells int
	if err := f.store.DB().QueryRowContext(t.Context(), `SELECT count(*) FROM code_mode_cell WHERE session_id=$1`, f.session.ID).Scan(&cells); err != nil || cells != 0 {
		t.Fatalf("drain dispatched %d cells before handoff: %v", cells, err)
	}
}

func newDrainFixture(t *testing.T, handler http.HandlerFunc) *drainFixture {
	t.Helper()
	store, session, seed := storetest.ClaimedSession(t, integrationDatabase)
	storetest.AdmitInput(t, store, session.ID, "fixture-drain-turn", "run the cell")
	if _, err := store.NextCommand(t.Context(), seed, session.ID); err != nil {
		t.Fatal(err)
	}
	if err := store.PreparedWorkspace(t.Context(), seed, session.ID); err != nil {
		t.Fatal(err)
	}
	storetest.AppendModelToolCall(t, store, seed, protocol.ToolInvocation{
		Encoding: protocol.ExecEncodingJSON, Name: "exec", CallID: "fixture-drain-exec",
		Input: `{"code":"await notify('fixture-drain-notification')","yield_time_ms":4000}`,
	})
	if err := store.Release(t.Context(), seed); err != nil {
		t.Fatal(err)
	}

	if handler == nil {
		handler = func(w http.ResponseWriter, _ *http.Request) {
			t.Error("pool setup handoff sampled before releasing the Session")
			w.WriteHeader(http.StatusInternalServerError)
		}
	}
	provider := httptest.NewServer(handler)
	t.Cleanup(provider.Close)
	settings := providerSamplingSettings(provider.URL, 1)
	testsupport.WithCodeModePoolLimits(settings.Settings)
	settings.Models[session.Model].ExecToolEncoding = samplerconfig.ExecEncoding_EXEC_ENCODING_JSON.Enum()
	executorServer := grpc.NewServer()
	executorpb.RegisterExecutorServer(executorServer, &drainExecutorServer{})
	settings.Executor = &samplerconfig.Settings_InsecureLocaltestDirectExecutor{
		InsecureLocaltestDirectExecutor: &samplerconfig.DirectExecutor{Target: proto.String(grpcserver.Serve(t, executorServer))},
	}
	settings.Settings.ShutdownDrainTimeout = durationpb.New(20 * time.Second)
	return &drainFixture{store: store, session: session, runtime: NewPool(store, settings, nil)}
}

func TestRuntimeDrainServesLivePoolCellUntilNestedCommandSettles(t *testing.T) {
	testRuntimePoolDrain(t, false)
}

func TestRuntimeDrainDeadlineLeavesPoolCallForSuccessor(t *testing.T) {
	testRuntimePoolDrain(t, true)
}

func testRuntimePoolDrain(t *testing.T, expires bool) {
	t.Helper()
	ctx := t.Context()
	store, session, seed := storetest.ClaimedSession(t, integrationDatabase)
	const commandID = "fixture-pool-drain-turn"
	storetest.AdmitInput(t, store, session.ID, commandID, "run the fixture cell")
	if _, err := store.NextCommand(ctx, seed, session.ID); err != nil {
		t.Fatal(err)
	}
	if err := store.PreparedWorkspace(ctx, seed, session.ID); err != nil {
		t.Fatal(err)
	}
	storetest.AppendModelToolCall(t, store, seed, protocol.ToolInvocation{
		Encoding: protocol.ExecEncodingJSON, Name: "exec", CallID: "fixture-pool-drain-exec",
		Input: `{"code":"await tools.exec_command({cmd:'true'})"}`,
	})
	if err := store.Release(ctx, seed); err != nil {
		t.Fatal(err)
	}
	startGate := make(chan struct{})
	unblockExecutor := sync.OnceFunc(func() { close(startGate) })
	executorServer := grpc.NewServer()
	executorPeer := &drainExecutorServer{startGate: startGate}
	executorpb.RegisterExecutorServer(executorServer, executorPeer)
	executorTarget := grpcserver.Serve(t, executorServer)

	cellHandle := make(chan string, 1)
	provider := newMockProviderServer(t, 1, func(w http.ResponseWriter, r *http.Request, req recordedProviderRequest) {
		if expires && req.Number == 2 {
			if err := writeSamplingSuccess(w, "fixture-pool-drain-resumed", "resumed after the cell stopped"); err != nil && r.Context().Err() == nil {
				t.Errorf("write fixture continuation: %v", err)
			}
			return
		}
		select {
		case handle := <-cellHandle:
			item := responses.Item{
				Type: responses.ItemFunctionCall, ID: "fixture-pool-drain-wait-item",
				CallID: "fixture-pool-drain-wait", Name: "exec", Arguments: fmt.Sprintf(`{"cell_id":%q,"yield_time_ms":4000}`, handle),
			}
			if err := writeCompactionFixtureToolCall(w, item, 10); err != nil && r.Context().Err() == nil {
				t.Errorf("write fixture wait: %v", err)
			}
		case <-r.Context().Done():
		}
	})
	cfg := providerSamplingSettings(provider.URL, 1)
	testsupport.WithCodeModePoolLimits(cfg.Settings)
	cfg.Models[session.Model].ExecToolEncoding = samplerconfig.ExecEncoding_EXEC_ENCODING_JSON.Enum()
	cfg.Executor = &samplerconfig.Settings_InsecureLocaltestDirectExecutor{
		InsecureLocaltestDirectExecutor: &samplerconfig.DirectExecutor{Target: proto.String(executorTarget)},
	}
	cfg.Settings.ShutdownDrainTimeout = durationpb.New(20 * time.Second)
	if expires {
		cfg.Settings.ShutdownDrainTimeout = durationpb.New(2 * time.Second)
	}
	runtime := NewPool(store, cfg, nil)
	released := make(chan sessionstore.LiveWork, 1)
	runtime.releaseLease = func(ctx context.Context, owner sessionstore.Owner) error {
		work, err := store.LiveWork(ctx, owner)
		if err != nil {
			return err
		}
		released <- work
		return store.Release(ctx, owner)
	}
	logs := captureDrainRuntimeLogs(t)
	cancel, done := startRuntimeForTest(t, runtime)
	defer cancel()
	defer unblockExecutor()
	defer func() {
		if t.Failed() {
			t.Logf("pool drain runtime logs:\n%s", logs.snapshot())
			integrationDatabase.DumpWaitSnapshot(t, "pool-drain-settlement")
			runtimetesting.DumpGoroutines(t, "pool-drain-settlement")
		}
	}()
	runtime.Wake(session.ID)

	worker := codestore.New(store.DB())
	incarnation := uuid.New()
	var cell *codestore.Cell
	eventually.Within(t, 5*time.Second, func() (bool, string) {
		var err error
		cell, err = worker.Claim(ctx, incarnation, 1, 1, time.Minute)
		if err != nil {
			t.Fatal(err)
		}
		return cell != nil, "no pool cell was scheduled"
	})
	maxEventBytes := cfg.GetCodeModeCellLimits().GetUnreadOutputBytes()
	appendEvent := func(event *codemodepb.CellEvent) int64 {
		t.Helper()
		seq, err := worker.Append(ctx, cell, []*codemodepb.CellEvent{event}, maxEventBytes)
		if err != nil {
			t.Fatal(err)
		}
		return seq[0]
	}
	call := appendEvent(&codemodepb.CellEvent{Payload: &codemodepb.CellEvent_Call{Call: &codemodepb.Call{
		Request: &codemodepb.Call_InvokeTool{InvokeTool: &codemodepb.InvokeTool{
			Name: "exec_command", ArgumentsJson: []byte(`{"cmd":"true","yield_time_ms":10}`),
		}},
	}}})
	eventually.Within(t, 5*time.Second, func() (bool, string) {
		for _, start := range storetest.MatchingExecutorIntents(t, store, session.ConversationID, isProcessStart) {
			if start.Result == nil && executorPeer.starts.Load() == 1 {
				return true, ""
			}
		}
		return false, "no unsettled executor start from the pool cell"
	})
	appendEvent(&codemodepb.CellEvent{Payload: &codemodepb.CellEvent_YieldSignal{YieldSignal: &codemodepb.Yield{}}})
	_ = receiveProviderRequest(t, provider)
	cancel()
	channeltest.ClosedWithin(t, time.Second, runtime.draining, "runtime drain")
	cellHandle <- cell.ID
	const continuedMessage = "central sampler drain keeps serving Session with live work"
	eventually.Within(t, 5*time.Second, func() (bool, string) {
		return bytes.Contains(logs.snapshot(), []byte(continuedMessage)), "draining Sampler did not retain the live pool cell"
	})
	if expires {
		waitRuntimeDone(t, done)
		findDrainLog(t, logs, "central sampler drain deadline expired; canceling active effects")
		work := channeltest.ReceiveWithin(t, time.Second, released, "pool drain deadline lease release")
		if work.LiveCells != 1 || work.UnresolvedIntents == 0 || !work.Pending {
			t.Fatalf("deadline release lost the unsettled evidence: %+v", work)
		}
		// Move only the fixture's worker lease past its deadline; no worker can
		// answer this call once the successor recovers the expired cell.
		if _, err := store.DB().ExecContext(ctx, "UPDATE code_mode_cell SET lease_until=clock_timestamp() WHERE session_id=$1 AND cell_id=$2", session.ID, cell.ID); err != nil {
			t.Fatal(err)
		}
		unblockExecutor()

		successor := NewPool(store, cfg, nil)
		stopSuccessor, successorDone := startRuntimeForTest(t, successor)
		defer func() { stopSuccessor(); waitRuntimeDone(t, successorDone) }()
		successor.Wake(session.ID)
		continuation := receiveProviderRequest(t, provider)
		if !bytes.Contains(continuation, []byte("Script interrupted: worker lost")) {
			t.Fatal("successor did not report the interrupted cell to the model")
		}
		waitProviderCommandOutcome(t, store, session.ID, commandID, samplerpb.CommandOutcome_COMMAND_OUTCOME_APPLIED)

		// The expired worker cannot use its fenced inbox reader anymore.
		var payload []byte
		if err := store.DB().QueryRowContext(ctx, "SELECT result_proto FROM code_mode_call_result WHERE session_id=$1 AND cell_id=$2 AND seq=$3", session.ID, cell.ID, call).Scan(&payload); err != nil {
			t.Fatal(err)
		}
		var reply codemodepb.CallResult
		if err := proto.Unmarshal(payload, &reply); err != nil {
			t.Fatal(err)
		}
		if reply.GetOutcomeUnknown() == "" || executorPeer.starts.Load() != 1 {
			t.Fatalf("interrupted call = %v; executor starts = %d, want one start and an unknown outcome", &reply, executorPeer.starts.Load())
		}
		return
	}
	unblockExecutor()
	if reply := waitForPoolFixtureCall(t, worker, cell, call); reply.GetToolResultJson() == nil {
		t.Fatalf("pool callback during drain returned %v, want a tool result", reply)
	}
	if err := worker.Finish(ctx, cell, &codemodepb.Finished{Status: codemodepb.Finished_STATUS_SUCCEEDED}, maxEventBytes); err != nil {
		t.Fatal(err)
	}
	waitRuntimeDone(t, done)

	if work := channeltest.ReceiveWithin(t, time.Second, released, "pool drain lease release"); work != (sessionstore.LiveWork{}) {
		t.Fatalf("drain released the Session with live work: %+v", work)
	}
	continued := findDrainLog(t, logs, continuedMessage)
	if continued.SessionID != session.ID || continued.LiveCells != 1 {
		t.Fatalf("pool drain continuation record=%v", continued)
	}
	successor, err := store.Claim(ctx, session.ConversationID, time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	storetest.AssertNoUnresolvedNestedIntents(t, store, successor)
	command, err := store.NextCommand(ctx, successor, session.ID)
	if err != nil || command == nil || command.ID != commandID {
		t.Fatalf("successor did not resume the command: command=%+v err=%v", command, err)
	}
}

func TestDrainDiagnosticsRetainPoolEvidenceAfterDriverRelease(t *testing.T) {
	f := newDrainFixture(t, func(w http.ResponseWriter, r *http.Request) {
		if err := writeSamplingSuccess(w, "fixture-drain-diagnostics", "finished"); err != nil && r.Context().Err() == nil {
			t.Errorf("write provider response: %v", err)
		}
	})
	outputs := t.TempDir()
	t.Setenv("TEST_UNDECLARED_OUTPUTS_DIR", outputs)
	logs := captureDrainRuntimeLogs(t)
	releaseCompleted, finishRelease := make(chan error, 1), make(chan struct{})
	unblock := sync.OnceFunc(func() { close(finishRelease) })
	f.runtime.releaseLease = func(ctx context.Context, owner sessionstore.Owner) error {
		err := f.store.Release(ctx, owner)
		releaseCompleted <- err
		<-finishRelease
		return err
	}
	cancel, done := startRuntimeForTest(t, f.runtime)
	defer cancel()
	defer unblock()
	f.runtime.Wake(f.session.ID)

	worker := codestore.New(f.store.DB())
	var cell *codestore.Cell
	incarnation := uuid.New()
	eventually.Within(t, 5*time.Second, func() (bool, string) {
		var err error
		cell, err = worker.Claim(t.Context(), incarnation, 1, 1, time.Minute)
		if err != nil {
			t.Fatal(err)
		}
		return cell != nil, "no pool cell was scheduled"
	})
	maxEventBytes := f.runtime.settings.GetCodeModeCellLimits().GetUnreadOutputBytes()
	seq, err := worker.Append(t.Context(), cell, []*codemodepb.CellEvent{{Payload: &codemodepb.CellEvent_Call{
		Call: &codemodepb.Call{Request: &codemodepb.Call_Notify{Notify: &codemodepb.Notify{Text: "fixture-drain-notification"}}},
	}}}, maxEventBytes)
	if err != nil {
		t.Fatal(err)
	}
	if reply := waitForPoolFixtureCall(t, worker, cell, seq[0]); reply.GetCommitted() == nil {
		t.Fatalf("notification returned %v, want committed", reply)
	}
	if err := worker.Finish(t.Context(), cell, &codemodepb.Finished{
		Status:             codemodepb.Finished_STATUS_INTERRUPTED,
		InterruptionReason: codemodepb.Finished_INTERRUPTION_REASON_WORKER_LOST,
	}, maxEventBytes); err != nil {
		t.Fatal(err)
	}
	waitProviderCommandOutcome(t, f.store, f.session.ID, "fixture-drain-turn", samplerpb.CommandOutcome_COMMAND_OUTCOME_APPLIED)
	cancel()
	if err := channeltest.ReceiveWithin(t, 5*time.Second, releaseCompleted, "driver lease release"); err != nil {
		t.Fatalf("release driver lease: %v", err)
	}
	select {
	case err := <-done:
		t.Fatalf("runtime stopped before diagnostic capture: %v", err)
	default:
	}

	outputDirectory := f.writeDrainDiagnostics(t, logs)
	unblock()
	waitRuntimeDone(t, done)
	testName := strings.NewReplacer("/", "_", " ", "_").Replace(t.Name())
	readArtifact := func(suffix string) []byte {
		t.Helper()
		data, err := os.ReadFile(filepath.Join(outputDirectory, testName+suffix))
		if err != nil {
			t.Fatalf("read diagnostic artifact %s: %v", suffix, err)
		}
		return data
	}
	if got := string(readArtifact("-runtime.jsonl")); !strings.Contains(got, `"msg":"central sampler drain releasing Session"`) {
		t.Fatal("runtime log artifact omitted the drain exit")
	}
	if got := string(readArtifact("-goroutines.txt")); !strings.Contains(got, "goroutine ") {
		t.Fatal("goroutine stack artifact has no goroutine records")
	}
	var snapshot struct {
		Database map[string][]json.RawMessage `json:"database"`
		Errors   []string                     `json:"capture_errors"`
	}
	if err := json.Unmarshal(readArtifact("-database.json"), &snapshot); err != nil {
		t.Fatalf("decode database snapshot: %v", err)
	}
	if len(snapshot.Errors) != 0 {
		t.Fatalf("database snapshot had capture errors: %v", snapshot.Errors)
	}
	for _, table := range []string{"conversation", "session", "intents", "events", "cells", "cell_events", "cell_call_results"} {
		if len(snapshot.Database[table]) == 0 {
			t.Fatalf("database snapshot artifact has no %s rows", table)
		}
	}
	var conversation map[string]any
	if err := json.Unmarshal(snapshot.Database["conversation"][0], &conversation); err != nil {
		t.Fatalf("decode conversation row: %v", err)
	}
	if conversation["owner"] != nil {
		t.Fatalf("conversation owner is still set after driver release: %v", conversation["owner"])
	}
}
