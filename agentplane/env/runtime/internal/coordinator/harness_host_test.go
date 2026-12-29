package coordinator

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/env/runtime/internal/lifecycle"
	"github.com/agentydragon/ducktape/agentplane/env/runtime/internal/retained"
	"github.com/agentydragon/ducktape/agentplane/grpc/streaming"
	"github.com/agentydragon/ducktape/agentplane/harness_host"
	harnesshostpb "github.com/agentydragon/ducktape/agentplane/harness_host/harnesshostpb"
	eventpb "github.com/agentydragon/ducktape/agentplane/proto/event"
	sessionpb "github.com/agentydragon/ducktape/agentplane/proto/session"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
)

type harnessHostWatchStream struct {
	grpc.ServerStream
	ctx       context.Context
	responses chan *harnesshostpb.WatchSessionsResponse
	header    metadata.MD
}

func newHarnessHostWatchStream(ctx context.Context) *harnessHostWatchStream {
	return &harnessHostWatchStream{ctx: ctx, responses: make(chan *harnesshostpb.WatchSessionsResponse, 16)}
}

func (s *harnessHostWatchStream) Context() context.Context { return s.ctx }

func (s *harnessHostWatchStream) SendHeader(header metadata.MD) error {
	s.header = header.Copy()
	return nil
}

type harnessHostTransport struct{ header metadata.MD }

func (*harnessHostTransport) Method() string {
	return harnesshostpb.HarnessHost_ListSessions_FullMethodName
}

func (s *harnessHostTransport) SetHeader(header metadata.MD) error {
	s.header = metadata.Join(s.header, header)
	return nil
}
func (s *harnessHostTransport) SendHeader(header metadata.MD) error { return s.SetHeader(header) }
func (*harnessHostTransport) SetTrailer(metadata.MD) error          { return nil }

func (s *harnessHostWatchStream) Send(response *harnesshostpb.WatchSessionsResponse) error {
	select {
	case s.responses <- response:
		return nil
	case <-s.ctx.Done():
		return s.ctx.Err()
	}
}

func nextHarnessHostUpdate(t *testing.T, stream *harnessHostWatchStream) *harnesshostpb.WatchSessionsResponse {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), lifecycleTestTimeout)
	defer cancel()
	select {
	case response := <-stream.responses:
		return response
	case <-ctx.Done():
		t.Fatalf("waiting for HarnessHost watch update: %v", ctx.Err())
		return nil
	}
}

func TestSessionWatchTimesOutBlockedCaughtUp(t *testing.T) {
	config := lifecycleConfig(t, t.TempDir(), "/bin/false")
	config.SessionWatchWriteTimeout = 25 * time.Millisecond
	r := newSessionTestRuntime(t, config)
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer cancel()
	ctx = sessionCallContext(r, ctx)
	stream := newHarnessHostWatchStream(ctx)
	stream.responses = make(chan *harnesshostpb.WatchSessionsResponse)
	err := r.watchSessions(ctx, false, stream.Send)
	if !errors.Is(err, streaming.ErrSendTimeout) || ctx.Err() != nil {
		t.Fatalf("blocked session watch: %v, caller: %v", err, ctx.Err())
	}
}

func TestHarnessHostCommandsAndCurrentStateWatch(t *testing.T) {
	workspace := t.TempDir()
	r := newSessionTestRuntime(t, lifecycleConfig(t, workspace, "/bin/false"))
	host := &harnessHost{runtime: r}
	callCtx, cancelCall := context.WithTimeout(t.Context(), lifecycleTestTimeout)
	defer cancelCall()
	transport := &harnessHostTransport{}
	ctx := grpc.NewContextWithServerTransportStream(sessionCallContext(r, callCtx), transport)

	request := openLifecycleSession("harness-host", filepath.Join(workspace, "project"))
	if _, err := host.CreateSession(ctx, &harnesshostpb.CreateSessionRequest{
		SessionId: request.SessionId, Spec: request.Spec, ExecutionIdentity: request.ExecutionIdentity,
	}); status.Code(err) != codes.FailedPrecondition {
		t.Fatalf("unguarded reservation: %v", err)
	}
	pinned := &harnesshostpb.DeliveryGuard{PlacementGeneration: 1, EnvironmentUid: r.config.Launch.GetEnvironment().GetUid(), Continuation: &harnesshostpb.NativeContinuation{
		HarnessStoreUid: "c806968a-ece4-4cad-a891-62f0ad175de9", NativeSessionId: "original", Harness: request.Spec.GetPlacement().GetEnvironmentHosted().GetHarness(),
	}}
	if _, err := host.CreateSession(ctx, &harnesshostpb.CreateSessionRequest{
		Guard: pinned, SessionId: request.SessionId, Spec: request.Spec, ExecutionIdentity: request.ExecutionIdentity,
	}); status.Code(err) != codes.FailedPrecondition {
		t.Fatalf("missing original store: %v", err)
	}
	created, err := host.CreateSession(ctx, &harnesshostpb.CreateSessionRequest{
		Guard: initialGuard(), SessionId: request.SessionId, Spec: request.Spec, SetupScript: request.SetupScript,
		ExecutionIdentity: request.ExecutionIdentity,
	})
	if err != nil || created.GetAttached().GetSessionId() != request.SessionId {
		t.Fatalf("HarnessHost CreateSession = %v, %v", created, err)
	}

	listed, err := host.ListSessions(ctx, &harnesshostpb.ListSessionsRequest{})
	if err != nil || len(listed.GetSessions()) != 1 || listed.GetSessions()[0].GetSessionId() != request.SessionId {
		t.Fatalf("HarnessHost ListSessions = %v, %v", listed, err)
	}
	if got := transport.header.Get(harnesshost.SessionVersionMetadataKey); len(got) != 1 || got[0] != harnesshost.SessionVersion {
		t.Fatalf("ListSessions version header = %q", got)
	}
	if _, err := host.ListSessions(context.Background(), &harnesshostpb.ListSessionsRequest{}); status.Code(err) != codes.Unauthenticated {
		t.Fatalf("unauthorized ListSessions = %v, want Unauthenticated", err)
	}
	unauthorizedStream := newHarnessHostWatchStream(context.Background())
	if err := host.WatchSessions(&harnesshostpb.WatchSessionsRequest{}, unauthorizedStream); status.Code(err) != codes.Unauthenticated {
		t.Fatalf("unauthorized HarnessHost WatchSessions = %v, want Unauthenticated", err)
	}

	s := r.sessions.Get(request.SessionId)
	watchCtx, cancelWatch := context.WithCancel(ctx)
	stream := newHarnessHostWatchStream(watchCtx)
	watchDone := make(chan error, 1)
	go func() {
		watchDone <- host.WatchSessions(&harnesshostpb.WatchSessionsRequest{}, stream)
	}()
	initial := nextHarnessHostUpdate(t, stream)
	if initial.GetUpsert().GetSessionId() != request.SessionId {
		t.Fatalf("initial HarnessHost watch update = %v, want the created Session", initial)
	}
	if got := stream.header.Get(harnesshost.SessionVersionMetadataKey); len(got) != 1 || got[0] != harnesshost.SessionVersion {
		t.Fatalf("WatchSessions version header = %q", got)
	}
	if caughtUp := nextHarnessHostUpdate(t, stream); caughtUp.GetCaughtUp() == nil {
		t.Fatalf("initial HarnessHost watch boundary = %v, want CaughtUp", caughtUp)
	}

	if err := s.Emit(ctx, &eventpb.Event{Observation: &eventpb.Event_TurnStarted{TurnStarted: &eventpb.TurnStarted{TurnId: "host-turn"}}}, nil); err != nil {
		t.Fatalf("record TurnStarted after watch snapshot: %v", err)
	}
	for {
		update := nextHarnessHostUpdate(t, stream)
		if update.GetUpsert() == nil || update.GetUpsert().GetActiveTurnId() != "host-turn" {
			continue
		}
		if caughtUp := nextHarnessHostUpdate(t, stream); caughtUp.GetCaughtUp() == nil {
			t.Fatalf("changed HarnessHost watch boundary = %v, want CaughtUp", caughtUp)
		}
		break
	}

	if _, err := host.SubmitInput(ctx, &harnesshostpb.SubmitInputRequest{
		Guard: pinned, SessionId: request.SessionId, CommandId: "host-input", Text: "wrong store",
	}); status.Code(err) != codes.FailedPrecondition {
		t.Fatalf("wrong continuation: %v", err)
	}
	input, err := host.SubmitInput(ctx, &harnesshostpb.SubmitInputRequest{
		Guard: initialGuard(), SessionId: request.SessionId, CommandId: "host-input", Text: "hello",
	})
	if err != nil || input.GetAdmission() == nil {
		t.Fatalf("HarnessHost SubmitInput = %v, %v", input, err)
	}
	model, err := host.ChangeModel(ctx, &harnesshostpb.ChangeModelRequest{
		Guard: initialGuard(), SessionId: request.SessionId, CommandId: "host-model", Model: "model-next",
	})
	if err != nil || model.GetAdmission() == nil {
		t.Fatalf("HarnessHost ChangeModel = %v, %v", model, err)
	}
	effort, err := host.ChangeReasoningEffort(ctx, &harnesshostpb.ChangeReasoningEffortRequest{
		Guard: initialGuard(), SessionId: request.SessionId, CommandId: "host-effort", Effort: "high",
	})
	if err != nil || effort.GetAdmission() == nil {
		t.Fatalf("HarnessHost ChangeReasoningEffort = %v, %v", effort, err)
	}
	if _, err := host.InterruptTurn(ctx, &harnesshostpb.InterruptTurnRequest{
		Guard: initialGuard(), SessionId: request.SessionId, CommandId: "host-stale-interrupt", TurnId: "missing-turn",
	}); status.Code(err) != codes.FailedPrecondition {
		t.Fatalf("HarnessHost stale InterruptTurn = %v, want FailedPrecondition", err)
	}
	if record, err := s.EventJournal().GetCommand(ctx, "host-stale-interrupt"); err != nil || record != nil {
		t.Fatalf("rejected HarnessHost interrupt record = %v, %v", record, err)
	}
	cancelWatch()
	watchEndCtx, cancelWatchEnd := context.WithTimeout(t.Context(), lifecycleTestTimeout)
	defer cancelWatchEnd()
	select {
	case err := <-watchDone:
		if err == nil {
			t.Fatal("HarnessHost watch returned without cancellation")
		}
	case <-watchEndCtx.Done():
		t.Fatalf("HarnessHost watch did not stop after cancellation: %v", watchEndCtx.Err())
	}
}

func TestHarnessHostQuiesceDrainsInFlightCommand(t *testing.T) {
	r, s := lifecycleTestSession(t)
	host := &harnessHost{runtime: r}
	ctx, cancel := context.WithTimeout(sessionCallContext(r, context.Background()), lifecycleTestTimeout)
	defer cancel()
	releaseBatch := holdJournalBatch(t, ctx, s)
	firstDone := make(chan error, 1)
	go func() {
		response, err := host.SubmitInput(ctx, &harnesshostpb.SubmitInputRequest{
			Guard: initialGuard(), SessionId: s.ID(), CommandId: "before-quiesce", Text: "accepted before quiesce",
		})
		if err == nil && response.GetAdmission() == nil {
			err = errors.New("HarnessHost SubmitInput returned no admission")
		}
		firstDone <- err
	}()
	if err := watchSessionResource(ctx, r.lifecycleState, lifecycle.EnvironmentResourceID, func(input environmentAdmissionCountSpec) (bool, error) {
		return input.Admissions == 1, nil
	}); err != nil {
		releaseBatch()
		t.Fatalf("wait for HarnessHost admission: %v", err)
	}
	if _, err := r.Quiesce(ctx, &sessionpb.QuiesceRequest{}); err != nil {
		releaseBatch()
		t.Fatalf("accept Quiesce: %v", err)
	}
	waitLifecycle(t, r, func() bool {
		current := currentSessionLifecycleStatus(r)
		return current.Stage == lifecycle.Draining && current.Blocker.Kind == lifecycle.AdmissionsPending
	}, "Quiesce to wait for the in-flight HarnessHost admission")
	if _, err := host.CreateSession(ctx, &harnesshostpb.CreateSessionRequest{
		Guard: initialGuard(), SessionId: "after-quiesce", Spec: s.Attached().Spec,
	}); status.Code(err) != codes.Aborted {
		releaseBatch()
		t.Fatalf("HarnessHost CreateSession after Quiesce = %v, want Aborted", err)
	}
	lateDone := make(chan error, 1)
	go func() {
		_, err := host.SubmitInput(ctx, &harnesshostpb.SubmitInputRequest{
			Guard: initialGuard(), SessionId: s.ID(), CommandId: "after-quiesce", Text: "rejected after quiesce",
		})
		lateDone <- err
	}()
	if err := watchSessionResource(ctx, r.lifecycleState, lifecycle.EnvironmentResourceID, func(input environmentAdmissionCountSpec) (bool, error) {
		return input.Admissions == 2, nil
	}); err != nil {
		releaseBatch()
		t.Fatalf("wait for post-Quiesce HarnessHost admission: %v", err)
	}
	if cursor := s.EventJournal().LastCursor(); cursor != 0 {
		releaseBatch()
		t.Fatalf("held admission changed journal cursor before release: %d", cursor)
	}
	select {
	case err := <-firstDone:
		releaseBatch()
		t.Fatalf("Quiesce allowed the held admission to settle early: %v", err)
	default:
	}
	releaseBatch()
	// Quiesce closes the Session fence before the waiting command reaches its durable write.
	if err := waitResult(t, firstDone, "in-flight HarnessHost admission"); status.Code(err) != codes.Aborted {
		t.Fatalf("in-flight HarnessHost admission = %v, want Aborted after draining", err)
	}
	if err := waitResult(t, lateDone, "late HarnessHost admission"); status.Code(err) != codes.Aborted {
		t.Fatalf("HarnessHost SubmitInput after Quiesce = %v, want Aborted", err)
	}
	if record, err := s.EventJournal().GetCommand(ctx, "after-quiesce"); err != nil || record != nil {
		t.Fatalf("post-Quiesce command record = %v, %v", record, err)
	}
	waitLifecycle(t, r, func() bool { return currentSessionLifecycleStatus(r).Stage == lifecycle.Flushing }, "Quiesce to seal the drained Session")
	seal := s.EventJournal().SealState()
	if seal == nil {
		t.Fatal("Quiesce did not seal the drained Session")
	}
	if err := r.store.WriteAcknowledgement(s.ID(), retained.Acknowledgement{Cursor: seal.Cursor, Sealed: true}); err != nil {
		t.Fatal(err)
	}
	waitLifecycle(t, r, func() bool { return currentSessionLifecycleStatus(r).Stage == lifecycle.Quiesced }, "Quiesce to finish after the exact seal acknowledgement")
}

func TestFenceRetiresOnlyTheExpectedPlacement(t *testing.T) {
	r, s := lifecycleTestSession(t)
	host := &harnessHost{runtime: r}
	ctx := sessionCallContext(r, t.Context())
	guard := &harnesshostpb.DeliveryGuard{EnvironmentUid: r.config.Launch.GetEnvironment().GetUid(), PlacementGeneration: 1}
	stale := &harnesshostpb.DeliveryGuard{EnvironmentUid: guard.EnvironmentUid, PlacementGeneration: 2}
	fence := func(g *harnesshostpb.DeliveryGuard) error {
		_, err := host.FenceSession(ctx, &harnesshostpb.FenceSessionRequest{SessionId: s.ID(), Guard: g})
		return err
	}
	submit := func(g *harnesshostpb.DeliveryGuard) error {
		_, err := host.SubmitInput(ctx, &harnesshostpb.SubmitInputRequest{SessionId: s.ID(), CommandId: "late", Text: "late", Guard: g})
		return err
	}
	if err := fence(stale); status.Code(err) != codes.FailedPrecondition {
		t.Fatalf("wrong fence: %v", err)
	}
	if err := submit(nil); status.Code(err) != codes.FailedPrecondition {
		t.Fatalf("unguarded command on initial placement: %v", err)
	}
	if err := submit(stale); status.Code(err) != codes.FailedPrecondition {
		t.Fatalf("wrong generation: %v", err)
	}
	for range 2 {
		if err := fence(guard); err != nil {
			t.Fatal(err)
		}
	}
	for _, g := range []*harnesshostpb.DeliveryGuard{guard, nil} {
		if err := submit(g); status.Code(err) != codes.FailedPrecondition {
			t.Fatalf("retired placement: %v", err)
		}
	}
	if cmd, err := s.EventJournal().GetCommand(ctx, "late"); err != nil || cmd != nil {
		t.Fatalf("late command reached journal: %v, %v", cmd, err)
	}
}
