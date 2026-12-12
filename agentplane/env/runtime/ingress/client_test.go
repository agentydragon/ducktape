package ingress

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"sync/atomic"
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/env/runtime/internal/retained"
	"github.com/agentydragon/ducktape/agentplane/env/runtime/journal"
	"github.com/agentydragon/ducktape/agentplane/env/runtime/stream"
	ingresspb "github.com/agentydragon/ducktape/agentplane/history_service/api/ingress/session_ingresspb"
	eventpb "github.com/agentydragon/ducktape/agentplane/proto/event"
	eventlogpb "github.com/agentydragon/ducktape/agentplane/proto/event_log"
	sessionpb "github.com/agentydragon/ducktape/agentplane/proto/session"
	"github.com/agentydragon/ducktape/agentplane/testing/grpcserver"
	"github.com/cosi-project/runtime/pkg/resource"
	"github.com/cosi-project/runtime/pkg/state"
	"github.com/cosi-project/runtime/pkg/state/impl/inmem"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"
)

const testSessionID = "ingress-session"

type ingressTestStore struct {
	*retained.Store
	resources state.State
}

func newTestStore(t *testing.T) ingressTestStore {
	t.Helper()
	resources := state.WrapCore(inmem.NewState())
	store, err := retained.NewStore(t.TempDir(), resources)
	if err != nil {
		t.Fatal(err)
	}
	return ingressTestStore{Store: store, resources: resources}
}

func newTestSource(t *testing.T, count int) (Source, ingressTestStore, []*eventlogpb.EventEntry) {
	t.Helper()
	journalPath := filepath.Join(t.TempDir(), "journal.sqlite")
	j, err := journal.Open(context.Background(), journalPath, "event-source")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := j.Close(); err != nil {
			t.Errorf("close journal: %v", err)
		}
	})
	store := newTestStore(t)
	entries := make([]*eventlogpb.EventEntry, 0, count)
	if err := j.WithBatch(context.Background(), func(ctx context.Context) error {
		for i := 1; i <= count; i++ {
			entry, err := j.Append(ctx, &eventpb.Event{
				Observation: &eventpb.Event_HarnessStderr{HarnessStderr: &eventpb.HarnessStderr{Data: []byte(fmt.Sprintf("line %d", i))}},
			}, journal.AppendOptions{})
			if err != nil {
				return err
			}
			if entry.GetCursor() != uint64(i) {
				return fmt.Errorf("appended entry %d at cursor %d", i, entry.GetCursor())
			}
			entries = append(entries, entry)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	source := Source{
		ID: testSessionID, Journal: j,
		Announce: func() *sessionpb.Attached {
			return &sessionpb.Attached{
				SessionId:  testSessionID,
				Spec:       &sessionpb.SessionSpec{Placement: &sessionpb.SessionPlacement{Kind: &sessionpb.SessionPlacement_EnvironmentHosted{EnvironmentHosted: &sessionpb.EnvironmentHostedPlacement{Environment: &sessionpb.ExactEnvironment{Name: "sandbox", Uid: "sandbox-uid"}, Harness: sessionpb.Harness_HARNESS_CLAUDE}}}, Cwd: "/workspace", Model: "test-model"},
				LastCursor: j.LastCursor(),
			}
		},
	}
	return source, store, entries
}

func (s ingressTestStore) connect(t *testing.T, service ingresspb.SessionJournalIngressServer) *Client {
	t.Helper()
	target := grpcserver.ServeRegistered(t, func(server *grpc.Server) {
		ingresspb.RegisterSessionJournalIngressServer(server, service)
	})
	conn, err := stream.NewConnection(target)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	return NewClient(ingresspb.NewSessionJournalIngressClient(conn), s.Store)
}

func deliveryContext(t *testing.T, timeout time.Duration) (context.Context, context.CancelFunc) {
	return context.WithTimeout(stream.Authenticated(t.Context(), "test-ingress-token"), timeout)
}

func pushOnceAsync(ctx context.Context, client *Client, source Source) <-chan error {
	delivered := make(chan error, 1)
	go func() {
		_, err := client.pushOnce(ctx, source)
		delivered <- err
	}()
	return delivered
}

func await[T any](t *testing.T, ctx context.Context, ch <-chan T, what string) T {
	t.Helper()
	select {
	case value := <-ch:
		return value
	case <-ctx.Done():
		t.Fatalf("timed out waiting for %s: %v", what, ctx.Err())
		var zero T
		return zero
	}
}

func (s ingressTestStore) waitForUnsealedCursor(t *testing.T, ctx context.Context, id string, cursor uint64) {
	t.Helper()
	ptr := retained.AcknowledgementResource(id, retained.Acknowledgement{}).Metadata()
	_, err := s.resources.WatchFor(ctx, ptr, state.WithCondition(func(value resource.Resource) (bool, error) {
		ack, ok := value.(*retained.IngressAckResource)
		return ok && ack.TypedSpec().Value.Cursor == cursor && !ack.TypedSpec().Value.Sealed, nil
	}))
	if err != nil {
		t.Fatalf("wait for unsealed acknowledgement at cursor %d: %v", cursor, err)
	}
}

type reconnectIngress struct {
	ingresspb.UnimplementedSessionJournalIngressServer
	calls      atomic.Int32
	announced  chan uint64
	entries    chan []*eventlogpb.EventEntry
	authorized chan string
	result     chan error
}

func (s *reconnectIngress) Push(stream grpc.BidiStreamingServer[ingresspb.PushFrame, ingresspb.Acknowledgement]) (resultErr error) {
	defer func() { s.result <- resultErr }()
	if values, ok := metadata.FromIncomingContext(stream.Context()); ok {
		s.authorized <- first(values.Get("authorization"))
	}
	frame, err := stream.Recv()
	if err != nil {
		return err
	}
	announce := frame.GetAnnounce()
	if announce == nil {
		return errors.New("first ingress frame was not Announce")
	}
	s.announced <- announce.GetLastCursor()
	if err := stream.Send(&ingresspb.Acknowledgement{Cursor: 1}); err != nil {
		return err
	}
	index := s.calls.Add(1)
	if index == 1 {
		frame, err := stream.Recv()
		if err != nil {
			return err
		}
		if entry := frame.GetEntry(); entry == nil || entry.GetCursor() != 2 {
			return errors.New("first attempt did not replay cursor 2")
		}
		return status.Error(codes.Unavailable, "history replica restarted")
	}
	var entries []*eventlogpb.EventEntry
	for cursor := uint64(2); cursor <= 4; cursor++ {
		frame, err = stream.Recv()
		if err != nil {
			return err
		}
		entry := frame.GetEntry()
		if entry == nil || entry.GetCursor() != cursor {
			return fmt.Errorf("reconnect cursor %d = %v", cursor, frame.GetFrame())
		}
		entries = append(entries, entry)
	}
	s.entries <- entries
	if err := stream.Send(&ingresspb.Acknowledgement{Cursor: 4}); err != nil {
		return err
	}
	<-stream.Context().Done()
	return stream.Context().Err()
}

func first(values []string) string {
	if len(values) == 0 {
		return ""
	}
	return values[0]
}

func TestDeliverReconnectsWithFreshAnnouncement(t *testing.T) {
	source, store, want := newTestSource(t, 3)
	service := &reconnectIngress{
		announced:  make(chan uint64, 2),
		entries:    make(chan []*eventlogpb.EventEntry, 1),
		authorized: make(chan string, 2),
		result:     make(chan error, 2),
	}
	client := store.connect(t, service)
	ctx, cancel := deliveryContext(t, 8*time.Second)
	defer cancel()

	secondAnnounce := make(chan struct{})
	continueAnnounce := make(chan struct{})
	var announceCalls atomic.Int32
	source.Announce = func() *sessionpb.Attached {
		if announceCalls.Add(1) == 2 {
			close(secondAnnounce)
			<-continueAnnounce
		}
		return &sessionpb.Attached{SessionId: testSessionID, LastCursor: source.Journal.LastCursor()}
	}

	delivered := make(chan error, 1)
	go func() { delivered <- client.Deliver(ctx, source) }()
	if got := await(t, ctx, service.announced, "first announcement"); got != 3 {
		t.Fatalf("first announcement last cursor = %d, want 3", got)
	}
	if got := await(t, ctx, service.authorized, "first authorization"); got != "Bearer test-ingress-token" {
		t.Fatalf("first ingress authorization = %q", got)
	}
	store.waitForUnsealedCursor(t, ctx, source.ID, 1)
	if err := await(t, ctx, service.result, "first failed stream"); status.Code(err) != codes.Unavailable {
		t.Fatalf("first stream error = %v, want Unavailable", err)
	}
	await(t, ctx, secondAnnounce, "reconnect announcement callback")
	newEntry, err := source.Journal.Append(ctx, &eventpb.Event{
		Observation: &eventpb.Event_HarnessStderr{HarnessStderr: &eventpb.HarnessStderr{Data: []byte("after reconnect")}},
	}, journal.AppendOptions{})
	if err != nil {
		t.Fatal(err)
	}
	close(continueAnnounce)
	if got := await(t, ctx, service.announced, "fresh reconnect announcement"); got != 4 {
		t.Fatalf("reconnect announcement last cursor = %d, want 4", got)
	}
	if got := await(t, ctx, service.authorized, "reconnect authorization"); got != "Bearer test-ingress-token" {
		t.Fatalf("reconnect ingress authorization = %q", got)
	}
	entries := await(t, ctx, service.entries, "replayed entries")
	if len(entries) != 3 {
		t.Fatalf("reconnect entries = %d, want cursors 2 through 4", len(entries))
	}
	wantReplay := append(append([]*eventlogpb.EventEntry(nil), want[1:]...), newEntry)
	for index, entry := range entries {
		wantEntry := wantReplay[index]
		if !proto.Equal(entry, wantEntry) {
			t.Fatalf("reconnect entry %d = %v, want %v", index, entry, wantEntry)
		}
	}
	store.waitForUnsealedCursor(t, ctx, source.ID, 4)
	cancel()
	joinCtx, joinCancel := context.WithTimeout(context.Background(), time.Second)
	defer joinCancel()
	if err := await(t, joinCtx, delivered, "delivery cancellation"); err != nil {
		t.Fatalf("delivery after cancellation = %v", err)
	}
	if err := await(t, joinCtx, service.result, "reconnected stream shutdown"); !errors.Is(err, context.Canceled) {
		t.Fatalf("reconnected server stream shutdown = %v", err)
	}
}

type testIngress struct {
	ingresspb.UnimplementedSessionJournalIngressServer
	calls chan *pushCall
}

type pushCall struct {
	grpc.BidiStreamingServer[ingresspb.PushFrame, ingresspb.Acknowledgement]
	finish chan error
}

// Keep Push alive while the test drives the server side of the RPC. Only an
// accepted call waits for finish. The test also releases it on early failure.
func (s *testIngress) Push(stream grpc.BidiStreamingServer[ingresspb.PushFrame, ingresspb.Acknowledgement]) error {
	call := &pushCall{BidiStreamingServer: stream, finish: make(chan error)}
	select {
	case s.calls <- call:
		return <-call.finish
	case <-stream.Context().Done():
		return stream.Context().Err()
	}
}

func (s *testIngress) accept(t *testing.T, ctx context.Context, tail, committed uint64) *pushCall {
	t.Helper()
	call := await(t, ctx, s.calls, "journal push")
	t.Cleanup(func() { close(call.finish) })
	if auth := metadata.ValueFromIncomingContext(call.Context(), "authorization"); len(auth) != 1 || auth[0] != "Bearer test-ingress-token" {
		t.Fatalf("ingress authorization = %q", auth)
	}
	frame := call.receive(t)
	if announce := frame.GetAnnounce(); announce.GetSessionId() != testSessionID || announce.GetLastCursor() != tail {
		t.Fatalf("first frame = %v, want announcement of %q at %d", frame, testSessionID, tail)
	}
	call.acknowledge(t, committed, false)
	return call
}

func (c *pushCall) acknowledge(t *testing.T, cursor uint64, sealed bool) {
	t.Helper()
	if err := c.Send(&ingresspb.Acknowledgement{Cursor: cursor, Sealed: sealed}); err != nil {
		t.Fatalf("acknowledge cursor %d: %v", cursor, err)
	}
}

func (c *pushCall) receive(t *testing.T) *ingresspb.PushFrame {
	t.Helper()
	frame, err := c.Recv()
	if err != nil {
		t.Fatalf("receive journal frame: %v", err)
	}
	return frame
}

func checkEntry(t *testing.T, frame *ingresspb.PushFrame, want *eventlogpb.EventEntry) {
	t.Helper()
	if got := frame.GetEntry(); got == nil || !proto.Equal(got, want) {
		t.Fatalf("journal frame = %v, want entry %v", frame, want)
	}
}

func (c *pushCall) expectEntries(t *testing.T, entries []*eventlogpb.EventEntry) {
	t.Helper()
	for _, entry := range entries {
		checkEntry(t, c.receive(t), entry)
	}
}

const testIncarnation = "test-incarnation"

func (c *pushCall) expectSeal(t *testing.T, cursor uint64) {
	t.Helper()
	frame := c.receive(t)
	if seal := frame.GetSealed(); seal == nil || seal.GetCursor() != cursor || seal.GetIncarnationUid() != testIncarnation {
		t.Fatalf("journal frame = %v, want seal at %d for %q", frame, cursor, testIncarnation)
	}
	c.acknowledge(t, cursor, true)
	c.finish <- nil
}

func (s ingressTestStore) checkAcknowledgement(t *testing.T, id string, cursor uint64, sealed bool) {
	t.Helper()
	ack, err := s.ReadAcknowledgement(id)
	if err != nil || ack == nil || ack.Cursor != cursor || ack.Sealed != sealed {
		t.Fatalf("stored acknowledgement = %+v, err %v, want cursor %d sealed=%t", ack, err, cursor, sealed)
	}
}

func TestIngressRejectsAcknowledgementBeyondSentCursor(t *testing.T) {
	source, store, entries := newTestSource(t, inFlightLimit+6)
	service := &testIngress{calls: make(chan *pushCall)}
	client := store.connect(t, service)
	ctx, cancel := deliveryContext(t, 8*time.Second)
	defer cancel()
	delivered := pushOnceAsync(ctx, client, source)
	call := service.accept(t, ctx, uint64(len(entries)), 0)
	call.expectEntries(t, entries[:inFlightLimit])
	call.acknowledge(t, inFlightLimit+1, false)
	call.finish <- nil
	if err := await(t, ctx, delivered, "acknowledgement beyond sent cursor"); status.Code(err) != codes.FailedPrecondition {
		t.Fatalf("ack beyond sent cursor = %v, want FailedPrecondition", err)
	}
	store.checkAcknowledgement(t, source.ID, 0, false)
}

func TestBackpressureSendsSealAfterTheFinalAcknowledgedWindow(t *testing.T) {
	const tail = inFlightLimit + 6
	source, store, entries := newTestSource(t, tail)
	sealCursor, err := source.Journal.Seal(t.Context(), testIncarnation)
	if err != nil || sealCursor != tail {
		t.Fatalf("journal seal = cursor %d, err %v", sealCursor, err)
	}
	service := &testIngress{calls: make(chan *pushCall)}
	client := store.connect(t, service)
	ctx, cancel := deliveryContext(t, 10*time.Second)
	defer cancel()
	delivered := pushOnceAsync(ctx, client, source)
	call := service.accept(t, ctx, tail, 0)
	call.expectEntries(t, entries[:inFlightLimit])

	// Keep the same receive pending across the acknowledgement. An early
	// frame violates backpressure, and a receive error must fail either way.
	type receivedFrame struct {
		frame *ingresspb.PushFrame
		err   error
	}
	next := make(chan receivedFrame, 1)
	joined := make(chan struct{})
	go func() {
		defer close(joined)
		frame, err := call.Recv()
		next <- receivedFrame{frame, err}
	}()
	defer func() { cancel(); <-joined }()
	select {
	case got := <-next:
		t.Fatalf("receive before window acknowledgement: frame=%v err=%v", got.frame, got.err)
	case <-time.After(200 * time.Millisecond):
	}
	store.checkAcknowledgement(t, source.ID, 0, false)
	call.acknowledge(t, inFlightLimit, false)
	got := await(t, ctx, next, "first entry after window acknowledgement")
	if got.err != nil {
		t.Fatal(got.err)
	}
	checkEntry(t, got.frame, entries[inFlightLimit])
	call.expectEntries(t, entries[inFlightLimit+1:])
	call.expectSeal(t, tail)
	if err := await(t, ctx, delivered, "sealed push"); err != nil {
		t.Fatalf("push failed: %v", err)
	}
	store.checkAcknowledgement(t, source.ID, tail, true)
}

type liveJournalIngress struct {
	ingresspb.UnimplementedSessionJournalIngressServer
	announced chan struct{}
	entrySeen chan *eventlogpb.EventEntry
	sealSeen  chan *sessionpb.Sealed
	result    chan error
}

func (s *liveJournalIngress) Push(stream grpc.BidiStreamingServer[ingresspb.PushFrame, ingresspb.Acknowledgement]) (resultErr error) {
	defer func() { s.result <- resultErr }()
	if frame, err := stream.Recv(); err != nil || frame.GetAnnounce() == nil {
		return errors.New("first ingress frame was not Announce")
	}
	if err := stream.Send(&ingresspb.Acknowledgement{Cursor: 0}); err != nil {
		return err
	}
	close(s.announced)
	frame, err := stream.Recv()
	if err != nil {
		return err
	}
	entry := frame.GetEntry()
	if entry == nil || entry.GetCursor() != 1 {
		return errors.New("append did not wake the journal publisher")
	}
	s.entrySeen <- entry
	if err := stream.Send(&ingresspb.Acknowledgement{Cursor: 1}); err != nil {
		return err
	}
	frame, err = stream.Recv()
	if err != nil {
		return err
	}
	sealed := frame.GetSealed()
	if sealed == nil || sealed.GetCursor() != 1 {
		return errors.New("seal did not wake the journal publisher")
	}
	s.sealSeen <- sealed
	return stream.Send(&ingresspb.Acknowledgement{Cursor: 1, Sealed: true})
}

func TestJournalAppendAndSealWakeDeliveryWithoutRuntimeNotification(t *testing.T) {
	source, store, _ := newTestSource(t, 0)
	service := &liveJournalIngress{announced: make(chan struct{}), entrySeen: make(chan *eventlogpb.EventEntry, 1), sealSeen: make(chan *sessionpb.Sealed, 1), result: make(chan error, 1)}
	client := store.connect(t, service)
	ctx, cancel := deliveryContext(t, 5*time.Second)
	defer cancel()
	delivered := pushOnceAsync(ctx, client, source)
	await(t, ctx, service.announced, "empty journal announcement")
	store.waitForUnsealedCursor(t, ctx, source.ID, 0)
	appended, err := source.Journal.Append(ctx, &eventpb.Event{
		Observation: &eventpb.Event_HarnessStderr{HarnessStderr: &eventpb.HarnessStderr{Data: []byte("live")}},
	}, journal.AppendOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if got := await(t, ctx, service.entrySeen, "appended journal entry"); !proto.Equal(got, appended) {
		t.Fatalf("live entry = %v, want %v", got, appended)
	}
	store.waitForUnsealedCursor(t, ctx, source.ID, 1)
	if cursor, err := source.Journal.Seal(ctx, "test-incarnation"); err != nil || cursor != 1 {
		t.Fatalf("journal seal = cursor %d, err %v", cursor, err)
	}
	if sealed := await(t, ctx, service.sealSeen, "journal seal frame"); sealed.GetCursor() != 1 {
		t.Fatalf("sealed frame = %v", sealed)
	}
	if err := await(t, ctx, delivered, "completed journal delivery"); err != nil {
		t.Fatalf("push failed: %v", err)
	}
	if err := await(t, ctx, service.result, "live journal server completion"); err != nil {
		t.Fatal(err)
	}
	if ack, err := store.ReadAcknowledgement(source.ID); err != nil || ack == nil || ack.Cursor != 1 || !ack.Sealed {
		t.Fatalf("persisted live sealed acknowledgement = %+v, err %v", ack, err)
	}
}

type emptySealIngress struct {
	ingresspb.UnimplementedSessionJournalIngressServer
	announced chan struct{}
	result    chan error
}

func (s *emptySealIngress) Push(stream grpc.BidiStreamingServer[ingresspb.PushFrame, ingresspb.Acknowledgement]) (resultErr error) {
	defer func() { s.result <- resultErr }()
	if frame, err := stream.Recv(); err != nil || frame.GetAnnounce() == nil {
		return errors.New("first ingress frame was not Announce")
	}
	if err := stream.Send(&ingresspb.Acknowledgement{Cursor: 0}); err != nil {
		return err
	}
	close(s.announced)
	frame, err := stream.Recv()
	if err != nil {
		return err
	}
	seal := frame.GetSealed()
	if seal == nil || seal.GetCursor() != 0 {
		return errors.New("empty journal seal did not wake the publisher")
	}
	return stream.Send(&ingresspb.Acknowledgement{Cursor: 0, Sealed: true})
}

func TestSealWakesDeliveryForAnEmptyJournal(t *testing.T) {
	source, store, _ := newTestSource(t, 0)
	service := &emptySealIngress{announced: make(chan struct{}), result: make(chan error, 1)}
	client := store.connect(t, service)
	ctx, cancel := deliveryContext(t, 5*time.Second)
	defer cancel()
	delivered := pushOnceAsync(ctx, client, source)
	await(t, ctx, service.announced, "empty journal announcement")
	store.waitForUnsealedCursor(t, ctx, source.ID, 0)
	if cursor, err := source.Journal.Seal(ctx, "test-incarnation"); err != nil || cursor != 0 {
		t.Fatalf("empty journal seal = cursor %d, err %v", cursor, err)
	}
	if err := await(t, ctx, delivered, "empty sealed journal delivery"); err != nil {
		t.Fatalf("push failed: %v", err)
	}
	if err := await(t, ctx, service.result, "empty seal server completion"); err != nil {
		t.Fatal(err)
	}
	if ack, err := store.ReadAcknowledgement(source.ID); err != nil || ack == nil || ack.Cursor != 0 || !ack.Sealed {
		t.Fatalf("persisted empty seal acknowledgement = %+v, err %v", ack, err)
	}
}

func TestJournalReadFailureStopsDelivery(t *testing.T) {
	source, store, _ := newTestSource(t, 0)
	service := &emptySealIngress{announced: make(chan struct{}), result: make(chan error, 1)}
	client := store.connect(t, service)
	ctx, cancel := deliveryContext(t, 5*time.Second)
	defer cancel()
	// The handshake metadata is available after Close, but reading the journal is not.
	if err := source.Journal.Close(); err != nil {
		t.Fatal(err)
	}
	delivered := make(chan error, 1)
	go func() { delivered <- client.Deliver(ctx, source) }()
	await(t, ctx, service.announced, "empty journal announcement")
	err := await(t, ctx, delivered, "local journal failure")
	var local *localError
	if !errors.As(err, &local) || ctx.Err() != nil {
		t.Fatalf("journal failure retried or timed out: err=%v ctxerr=%v", err, ctx.Err())
	}
	if ack, err := store.ReadAcknowledgement(source.ID); err != nil || ack == nil || ack.Cursor != 0 || ack.Sealed {
		t.Fatalf("persisted acknowledgement before journal read failure = %+v, err %v", ack, err)
	}
	if err := await(t, ctx, service.result, "journal failure stream cancellation"); err == nil {
		t.Fatal("ingress stream remained open after a local journal failure")
	}
}
