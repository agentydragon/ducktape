package ingress

import (
	"context"
	"errors"
	"fmt"
	"net"
	"path/filepath"
	"sync/atomic"
	"testing"
	"testing/synctest"
	"time"

	"github.com/agentydragon/ducktape/agentplane/env/runtime/internal/retained"
	"github.com/agentydragon/ducktape/agentplane/env/runtime/journal"
	"github.com/agentydragon/ducktape/agentplane/env/runtime/stream"
	ingresspb "github.com/agentydragon/ducktape/agentplane/history_service/api/ingress/session_ingresspb"
	eventpb "github.com/agentydragon/ducktape/agentplane/proto/event"
	eventlogpb "github.com/agentydragon/ducktape/agentplane/proto/event_log"
	sessionpb "github.com/agentydragon/ducktape/agentplane/proto/session"
	"github.com/agentydragon/ducktape/agentplane/testing/channeltest"
	"github.com/agentydragon/ducktape/agentplane/testing/grpcserver"
	"github.com/cosi-project/runtime/pkg/resource"
	"github.com/cosi-project/runtime/pkg/state"
	"github.com/cosi-project/runtime/pkg/state/impl/inmem"
	"google.golang.org/grpc"
	"google.golang.org/grpc/backoff"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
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

func (s ingressTestStore) connect(t *testing.T) (*Client, *testIngress) {
	t.Helper()
	service := &testIngress{calls: make(chan *pushCall)}
	target := grpcserver.ServeRegistered(t, func(server *grpc.Server) {
		ingresspb.RegisterSessionJournalIngressServer(server, service)
	})
	conn, err := stream.NewConnection(target)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = conn.Close() })
	return NewClient(ingresspb.NewSessionJournalIngressClient(conn), s.Store), service
}

func deliveryContext(t *testing.T, timeout time.Duration) (context.Context, context.CancelFunc) {
	return context.WithTimeout(stream.Authenticated(t.Context(), "test-ingress-token"), timeout)
}

func deliverAsync(ctx context.Context, client *Client, source Source) <-chan error {
	delivered := make(chan error, 1)
	go func() { delivered <- client.Deliver(ctx, source) }()
	return delivered
}

func pushOnceAsync(ctx context.Context, client *Client, source Source) <-chan error {
	delivered := make(chan error, 1)
	go func() {
		_, err := client.pushOnce(ctx, source)
		delivered <- err
	}()
	return delivered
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

type testIngress struct {
	ingresspb.UnimplementedSessionJournalIngressServer
	calls chan *pushCall
}

type pushCall struct {
	grpc.BidiStreamingServer[ingresspb.PushRequest, ingresspb.Acknowledgement]
	finish chan error
}

// Keep Push alive while the test drives the server side of the RPC. Only an
// accepted call waits for finish. The test also releases it on early failure.
func (s *testIngress) Push(stream grpc.BidiStreamingServer[ingresspb.PushRequest, ingresspb.Acknowledgement]) error {
	call := &pushCall{BidiStreamingServer: stream, finish: make(chan error)}
	select {
	case s.calls <- call:
		return <-call.finish
	case <-stream.Context().Done():
		return stream.Context().Err()
	}
}

func (s *testIngress) accept(t *testing.T, ctx context.Context, tail uint64) *pushCall {
	t.Helper()
	call := channeltest.Receive(t, ctx, s.calls, "journal push")
	t.Cleanup(func() { close(call.finish) })
	if auth := metadata.ValueFromIncomingContext(call.Context(), "authorization"); len(auth) != 1 || auth[0] != "Bearer test-ingress-token" {
		t.Fatalf("ingress authorization = %q", auth)
	}
	frame := call.receive(t)
	if announce := frame.GetAnnounce(); announce.GetSessionId() != testSessionID || announce.GetLastCursor() != tail {
		t.Fatalf("first frame = %v, want announcement of %q at %d", frame, testSessionID, tail)
	}
	return call
}

func (c *pushCall) acknowledge(t *testing.T, cursor uint64, sealed bool) {
	t.Helper()
	if err := c.Send(&ingresspb.Acknowledgement{Cursor: cursor, Sealed: sealed}); err != nil {
		t.Fatalf("acknowledge cursor %d: %v", cursor, err)
	}
}

func (c *pushCall) receive(t *testing.T) *ingresspb.PushRequest {
	t.Helper()
	frame, err := c.Recv()
	if err != nil {
		t.Fatalf("receive journal frame: %v", err)
	}
	return frame
}

func checkEntry(t *testing.T, frame *ingresspb.PushRequest, want *eventlogpb.EventEntry) {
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
}

func (c *pushCall) confirmSeal(t *testing.T, cursor uint64) {
	t.Helper()
	c.expectSeal(t, cursor)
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

type unavailableIngress struct{}

func (unavailableIngress) Push(ctx context.Context, _ ...grpc.CallOption) (grpc.BidiStreamingClient[ingresspb.PushRequest, ingresspb.Acknowledgement], error) {
	<-ctx.Done()
	return nil, ctx.Err()
}

func TestPushBoundsTheTransportWait(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		client := NewClient(unavailableIngress{}, nil)
		start := time.Now()
		progress, err := client.pushOnce(t.Context(), Source{})
		if elapsed := time.Since(start); err == nil || progress || elapsed != streamLiveness {
			t.Fatalf("blocked push returned progress=%v, err=%v after %v", progress, err, elapsed)
		}
	})
}

func TestPushWaitsForTransportRecovery(t *testing.T) {
	source, store, entries := newTestSource(t, 1)
	if _, err := source.Journal.Seal(t.Context(), testIncarnation); err != nil {
		t.Fatal(err)
	}
	service := &testIngress{calls: make(chan *pushCall)}
	target := grpcserver.ServeRegistered(t, func(server *grpc.Server) {
		ingresspb.RegisterSessionJournalIngressServer(server, service)
	})
	var failed atomic.Bool
	conn := grpcserver.NewClient(t, "passthrough:///"+target,
		grpc.WithTransportCredentials(insecure.NewCredentials()),
		grpc.WithConnectParams(grpc.ConnectParams{
			Backoff:           backoff.Config{BaseDelay: 20 * time.Millisecond, Multiplier: 1, MaxDelay: 20 * time.Millisecond},
			MinConnectTimeout: time.Second,
		}),
		grpc.WithContextDialer(func(ctx context.Context, address string) (net.Conn, error) {
			if !failed.Swap(true) {
				return nil, errors.New("History transport unavailable")
			}
			return (&net.Dialer{}).DialContext(ctx, "tcp", address)
		}),
	)
	client := NewClient(ingresspb.NewSessionJournalIngressClient(conn), store.Store)
	ctx, cancel := deliveryContext(t, 5*time.Second)
	defer cancel()

	// A single attempt must survive the failed dial without a Session retry.
	delivered := pushOnceAsync(ctx, client, source)
	call := service.accept(t, ctx, 1)
	call.acknowledge(t, 0, false)
	call.expectEntries(t, entries)
	call.confirmSeal(t, 1)
	if err := channeltest.Receive(t, ctx, delivered, "push after transport recovery"); err != nil {
		t.Fatal(err)
	}
	store.checkAcknowledgement(t, source.ID, 1, true)
}

func TestDeliverReconnectsWithFreshAnnouncement(t *testing.T) {
	source, store, entries := newTestSource(t, 3)
	client, service := store.connect(t)
	ctx, cancel := deliveryContext(t, 8*time.Second)
	defer cancel()

	// Append after the first RPC ends but before the retry takes its snapshot.
	announce := source.Announce
	secondAnnounce := make(chan struct{})
	continueAnnounce := make(chan struct{})
	var announceCalls atomic.Int32
	source.Announce = func() *sessionpb.Attached {
		if announceCalls.Add(1) == 2 {
			close(secondAnnounce)
			select {
			case <-continueAnnounce:
			case <-ctx.Done():
			}
		}
		return announce()
	}

	delivered := deliverAsync(ctx, client, source)
	first := service.accept(t, ctx, 3)
	first.acknowledge(t, 1, false)
	checkEntry(t, first.receive(t), entries[1])
	store.waitForUnsealedCursor(t, ctx, source.ID, 1)
	first.finish <- status.Error(codes.Unavailable, "history replica restarted")
	channeltest.Closed(t, ctx, secondAnnounce, "reconnect announcement callback")
	newEntry, err := source.Journal.Append(ctx, &eventpb.Event{
		Observation: &eventpb.Event_HarnessStderr{HarnessStderr: &eventpb.HarnessStderr{Data: []byte("after reconnect")}},
	}, journal.AppendOptions{})
	if err != nil {
		t.Fatal(err)
	}
	close(continueAnnounce)
	second := service.accept(t, ctx, 4)
	second.acknowledge(t, 1, false)
	second.expectEntries(t, append(entries[1:], newEntry))
	second.acknowledge(t, 4, false)
	store.waitForUnsealedCursor(t, ctx, source.ID, 4)

	cancel()
	joinCtx, joinCancel := context.WithTimeout(context.Background(), time.Second)
	defer joinCancel()
	if err := channeltest.Receive(t, joinCtx, delivered, "delivery cancellation"); err != nil {
		t.Fatalf("delivery after cancellation = %v", err)
	}
	channeltest.Closed(t, joinCtx, second.Context().Done(), "reconnected stream shutdown")
	if err := second.Context().Err(); !errors.Is(err, context.Canceled) {
		t.Fatalf("reconnected server stream shutdown = %v", err)
	}
	second.finish <- second.Context().Err()
}

func TestDeliverRecoversLostSealAcknowledgement(t *testing.T) {
	source, store, entries := newTestSource(t, 1)
	if cursor, err := source.Journal.Seal(t.Context(), testIncarnation); err != nil || cursor != 1 {
		t.Fatalf("journal seal = cursor %d, err %v", cursor, err)
	}
	client, service := store.connect(t)
	ctx, cancel := deliveryContext(t, 8*time.Second)
	defer cancel()
	delivered := deliverAsync(ctx, client, source)

	first := service.accept(t, ctx, 1)
	first.acknowledge(t, 0, false)
	first.expectEntries(t, entries)
	first.expectSeal(t, 1)
	first.finish <- status.Error(codes.Unavailable, "lost response after committing seal")

	retry := service.accept(t, ctx, 1)
	store.checkAcknowledgement(t, source.ID, 0, false)
	retry.acknowledge(t, 1, true)
	if err := channeltest.Receive(t, ctx, delivered, "delivery with a previously committed seal"); err != nil || ctx.Err() != nil {
		t.Fatalf("seal recovery = %v, context = %v", err, ctx.Err())
	}
	store.checkAcknowledgement(t, source.ID, 1, true)
	if frame, err := retry.Recv(); err == nil {
		t.Fatalf("replayed frame after seal confirmation: %v", frame)
	}
	retry.finish <- nil
}

func TestIngressRejectsInitialCursorBeyondLocalJournal(t *testing.T) {
	source, store, _ := newTestSource(t, 1)
	client, service := store.connect(t)
	ctx, cancel := deliveryContext(t, 5*time.Second)
	defer cancel()
	delivered := pushOnceAsync(ctx, client, source)
	call := service.accept(t, ctx, 1)
	call.acknowledge(t, 2, false)
	call.finish <- nil
	if err := channeltest.Receive(t, ctx, delivered, "cursor beyond journal"); status.Code(err) != codes.FailedPrecondition {
		t.Fatalf("initial cursor beyond journal = %v, want FailedPrecondition", err)
	}
	if ack, err := store.ReadAcknowledgement(source.ID); err != nil || ack != nil {
		t.Fatalf("stored acknowledgement = %+v, err %v, want no record", ack, err)
	}
}

func TestIngressRejectsAcknowledgementBeyondSentCursor(t *testing.T) {
	source, store, entries := newTestSource(t, inFlightLimit+6)
	client, service := store.connect(t)
	ctx, cancel := deliveryContext(t, 8*time.Second)
	defer cancel()
	delivered := pushOnceAsync(ctx, client, source)
	call := service.accept(t, ctx, uint64(len(entries)))
	call.acknowledge(t, 0, false)
	call.expectEntries(t, entries[:inFlightLimit])
	call.acknowledge(t, inFlightLimit+1, false)
	call.finish <- nil
	if err := channeltest.Receive(t, ctx, delivered, "acknowledgement beyond sent cursor"); status.Code(err) != codes.FailedPrecondition {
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
	client, service := store.connect(t)
	ctx, cancel := deliveryContext(t, 10*time.Second)
	defer cancel()
	delivered := pushOnceAsync(ctx, client, source)
	call := service.accept(t, ctx, tail)
	call.acknowledge(t, 0, false)
	call.expectEntries(t, entries[:inFlightLimit])

	// Keep the same receive pending across the acknowledgement. An early
	// frame violates backpressure, and a receive error must fail either way.
	type receivedFrame struct {
		frame *ingresspb.PushRequest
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
	got := channeltest.Receive(t, ctx, next, "first entry after window acknowledgement")
	if got.err != nil {
		t.Fatal(got.err)
	}
	checkEntry(t, got.frame, entries[inFlightLimit])
	call.expectEntries(t, entries[inFlightLimit+1:])
	call.confirmSeal(t, tail)
	if err := channeltest.Receive(t, ctx, delivered, "sealed push"); err != nil {
		t.Fatalf("push failed: %v", err)
	}
	store.checkAcknowledgement(t, source.ID, tail, true)
}

func TestJournalChangesWakeDeliveryWithoutRuntimeNotification(t *testing.T) {
	for _, test := range []struct {
		name        string
		appendEntry bool
	}{
		{name: "seal empty journal"},
		{name: "append then seal", appendEntry: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			source, store, _ := newTestSource(t, 0)
			client, service := store.connect(t)
			ctx, cancel := deliveryContext(t, 5*time.Second)
			defer cancel()
			delivered := pushOnceAsync(ctx, client, source)
			call := service.accept(t, ctx, 0)
			call.acknowledge(t, 0, false)
			store.waitForUnsealedCursor(t, ctx, source.ID, 0)

			var tail uint64
			if test.appendEntry {
				appended, err := source.Journal.Append(ctx, &eventpb.Event{
					Observation: &eventpb.Event_HarnessStderr{HarnessStderr: &eventpb.HarnessStderr{Data: []byte("live")}},
				}, journal.AppendOptions{})
				if err != nil {
					t.Fatal(err)
				}
				tail = 1
				checkEntry(t, call.receive(t), appended)
				call.acknowledge(t, tail, false)
				store.waitForUnsealedCursor(t, ctx, source.ID, tail)
			}
			if cursor, err := source.Journal.Seal(ctx, testIncarnation); err != nil || cursor != tail {
				t.Fatalf("journal seal = cursor %d, err %v, want %d", cursor, err, tail)
			}
			call.confirmSeal(t, tail)
			if err := channeltest.Receive(t, ctx, delivered, "sealed push"); err != nil {
				t.Fatalf("push failed: %v", err)
			}
			store.checkAcknowledgement(t, source.ID, tail, true)
		})
	}
}

func TestJournalReadFailureStopsDelivery(t *testing.T) {
	for _, test := range []struct {
		name          string
		closeWhenIdle bool
	}{
		{name: "before handshake"},
		{name: "after acknowledgement", closeWhenIdle: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			source, store, entries := newTestSource(t, 1)
			client, service := store.connect(t)
			ctx, cancel := deliveryContext(t, 5*time.Second)
			defer cancel()
			if !test.closeWhenIdle {
				if err := source.Journal.Close(); err != nil {
					t.Fatal(err)
				}
			}
			delivered := deliverAsync(ctx, client, source)
			call := service.accept(t, ctx, 1)
			call.acknowledge(t, 0, false)
			var cursor uint64
			if test.closeWhenIdle {
				call.expectEntries(t, entries)
				cursor = 1
				call.acknowledge(t, cursor, false)
				// The client drains its page before processing the acknowledgement.
				// Closing the journal must wake it without another remote frame.
				store.waitForUnsealedCursor(t, ctx, source.ID, cursor)
				if err := source.Journal.Close(); err != nil {
					t.Fatal(err)
				}
			}
			err := channeltest.Receive(t, ctx, delivered, "local journal failure")
			var local *localError
			if !errors.As(err, &local) || ctx.Err() != nil {
				t.Fatalf("journal failure retried or timed out: err=%v ctxerr=%v", err, ctx.Err())
			}
			store.checkAcknowledgement(t, source.ID, cursor, false)
			if frame, err := call.Recv(); err == nil {
				t.Fatalf("unexpected frame after a local journal failure: %v", frame)
			}
			channeltest.Closed(t, ctx, call.Context().Done(), "journal failure stream cancellation")
			call.finish <- call.Context().Err()
		})
	}
}
