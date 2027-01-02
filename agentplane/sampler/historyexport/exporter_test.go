package historyexport

import (
	"context"
	"errors"
	"fmt"
	"io"
	"slices"
	"testing"
	"time"

	ingresspb "github.com/agentydragon/ducktape/agentplane/history_service/api/session_ingresspb"
	eventlogpb "github.com/agentydragon/ducktape/agentplane/proto/event_log"
	identitypb "github.com/agentydragon/ducktape/agentplane/proto/identity"
	sessionpb "github.com/agentydragon/ducktape/agentplane/proto/session"
	sampleradminpb "github.com/agentydragon/ducktape/agentplane/sampler/api/sampleradminpb"
	"github.com/agentydragon/ducktape/agentplane/testing/channeltest"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
	"k8s.io/client-go/util/workqueue"
)

type acknowledgementOutbox struct {
	cursor   uint64
	attached *sessionpb.Attached
}

func (o acknowledgementOutbox) ExportSnapshot(context.Context, string) (Snapshot, error) {
	return Snapshot{Description: &sampleradminpb.SessionDescription{Attached: o.attached}, Cursor: o.cursor - 1}, nil
}

func (o acknowledgementOutbox) CurrentCursor(context.Context, string) (uint64, error) {
	return o.cursor, nil
}

func (acknowledgementOutbox) Events(context.Context, string, uint64, int) ([]*eventlogpb.EventEntry, error) {
	return nil, errors.New("unexpected event read")
}

func (acknowledgementOutbox) Checkpoint(context.Context, string, string) (*uint64, error) {
	return nil, errors.New("unexpected checkpoint read")
}

func (acknowledgementOutbox) CommitCheckpoint(context.Context, string, string, uint64) error {
	return errors.New("unexpected checkpoint write")
}

func (acknowledgementOutbox) PendingSessions(context.Context, string, string, int, bool) ([]PendingSession, error) {
	return nil, errors.New("unexpected pending-session read")
}

func (acknowledgementOutbox) PendingSessionsByID(context.Context, string, []string) ([]PendingSession, error) {
	return nil, errors.New("unexpected keyed pending-session read")
}

// Force the ordering where History rejects the caller before the first Send.
type rejectedAnnouncementConn struct{ grpc.ClientConnInterface }

func (rejectedAnnouncementConn) NewStream(context.Context, *grpc.StreamDesc, string, ...grpc.CallOption) (grpc.ClientStream, error) {
	return rejectedAnnouncementStream{}, nil
}

type rejectedAnnouncementStream struct{ grpc.ClientStream }

func (rejectedAnnouncementStream) SendMsg(any) error { return io.EOF }
func (rejectedAnnouncementStream) RecvMsg(any) error {
	return status.Error(codes.PermissionDenied, "retired Identity")
}

func TestAnnouncementReadsRejectionAfterSendEOF(t *testing.T) {
	session := &sessionpb.Attached{
		SessionId:         "8757a27d-7c27-4375-9d16-6cfbf5459c8b",
		ExecutionIdentity: &identitypb.Identity{Name: "test-identity", Uid: "test-uid"},
	}
	outbox := acknowledgementOutbox{cursor: 1, attached: session}
	turn, err := exportSession(t.Context(), outbox, session.SessionId, "test-history", rejectedAnnouncementConn{}, nil, Paging{PagesPerTurn: 1})
	if status.Code(err) != codes.PermissionDenied {
		t.Fatalf("announcement error = %v, want PermissionDenied", err)
	}
	if turn.identityUID != "test-uid" {
		t.Fatalf("rejected export reported Identity UID %q, want test-uid", turn.identityUID)
	}
}

func TestAcknowledgementValidatesTheSessionJournal(t *testing.T) {
	const journalCursor = 4
	outbox := acknowledgementOutbox{cursor: journalCursor + 1}
	for _, test := range []struct {
		name    string
		ack     *ingresspb.PushResponse
		invalid bool
	}{
		{"unchanged", &ingresspb.PushResponse{Cursor: journalCursor}, false},
		{"newer source commit", &ingresspb.PushResponse{Cursor: journalCursor + 1}, false},
		{"backwards", &ingresspb.PushResponse{Cursor: journalCursor - 1}, true},
		{"beyond journal", &ingresspb.PushResponse{Cursor: journalCursor + 2}, true},
		{"sealed", &ingresspb.PushResponse{Cursor: journalCursor, Sealed: true}, true},
	} {
		t.Run(test.name, func(t *testing.T) {
			err := validateAcknowledgement(t.Context(), outbox, "session", test.ack, journalCursor, journalCursor)
			if (err != nil) != test.invalid {
				t.Fatalf("ack=%v err=%v invalid=%v", test.ack, err, test.invalid)
			}
		})
	}
}

// recordingDelayingQueue stands in for the queue's clock: it records each
// requested retry delay and makes the item ready at once.
type recordingDelayingQueue struct {
	workqueue.TypedDelayingInterface[string]
	delays []time.Duration
}

func (q *recordingDelayingQueue) AddAfter(item string, delay time.Duration) {
	q.delays = append(q.delays, delay)
	q.Add(item)
}

type exportOutcome struct {
	caughtUp bool
	err      error
}

func TestExportQueueBacksOffFailuresAndResetsAfterProgress(t *testing.T) {
	delaying := &recordingDelayingQueue{TypedDelayingInterface: workqueue.NewTypedDelayingQueue[string]()}
	unavailable := errors.New("History unavailable")
	outcomes := []exportOutcome{{err: unavailable}, {err: unavailable}, {caughtUp: false}, {err: unavailable}, {caughtUp: true}}
	queue := newExportQueue(workqueue.TypedRateLimitingQueueConfig[string]{DelayingQueue: delaying}, func(context.Context, string) (exportTurn, error) {
		outcome := outcomes[0]
		outcomes = outcomes[1:]
		return exportTurn{caughtUp: outcome.caughtUp}, outcome.err
	})
	defer queue.queue.ShutDown()
	queue.schedule(PendingSession{ID: "backoff-session"}, 0)
	for range 5 {
		if !queue.processNext(t.Context()) {
			t.Fatal("export queue shut down")
		}
	}
	// Failures double the delay; an exhausted quantum is progress, so the next failure starts over.
	if expected := []time.Duration{exportRetryBase, 2 * exportRetryBase, exportRetryBase}; !slices.Equal(delaying.delays, expected) {
		t.Fatalf("retry delays=%v expected=%v", delaying.delays, expected)
	}
	if queue.queue.Len() != 0 || queue.queue.NumRequeues("backoff-session") != 0 {
		t.Fatalf("caught-up Session left queued=%d requeues=%d", queue.queue.Len(), queue.queue.NumRequeues("backoff-session"))
	}
}

// flakyScanOutbox fails the first pending-Session scans, then lists one Session and ends the run.
type flakyScanOutbox struct {
	acknowledgementOutbox
	failures int
	scans    int
	cancel   context.CancelFunc
}

func (o *flakyScanOutbox) PendingSessions(context.Context, string, string, int, bool) ([]PendingSession, error) {
	o.scans++
	if o.scans <= o.failures {
		return nil, errors.New("database failover")
	}
	o.cancel()
	return []PendingSession{{ID: "pending-session"}}, nil
}

type periodicScanOutbox struct {
	acknowledgementOutbox
	scans chan struct{}
}

func (o periodicScanOutbox) PendingSessions(context.Context, string, string, int, bool) ([]PendingSession, error) {
	o.scans <- struct{}{}
	return []PendingSession{{ID: "pending-session"}}, nil
}

func TestPendingScanSurvivesTransientErrors(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	outbox := &flakyScanOutbox{failures: 2, cancel: cancel}
	queue := newExportQueue(workqueue.TypedRateLimitingQueueConfig[string]{}, func(context.Context, string) (exportTurn, error) {
		return exportTurn{caughtUp: true}, nil
	})
	defer queue.queue.ShutDown()
	queue.scanBackoff = workqueue.NewTypedItemExponentialFailureRateLimiter[string](time.Millisecond, time.Millisecond)
	if err := queue.scanPending(ctx, outbox, "history", nil, nil, Paging{}); !errors.Is(err, context.Canceled) {
		t.Fatalf("scanPending err=%v, expected context.Canceled", err)
	}
	if outbox.scans != 3 || queue.queue.Len() != 1 {
		t.Fatalf("scans=%d queued=%d, expected 3 scans and the pending Session queued", outbox.scans, queue.queue.Len())
	}
}

func TestPendingScanRepeatsOnPeriodicFallbackWithoutActivity(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	outbox := periodicScanOutbox{scans: make(chan struct{}, 2)}
	ticks := make(chan time.Time, 1)
	queue := newExportQueue(workqueue.TypedRateLimitingQueueConfig[string]{}, func(context.Context, string) (exportTurn, error) {
		return exportTurn{caughtUp: true}, nil
	})
	defer queue.queue.ShutDown()
	done := make(chan error, 1)
	go func() {
		done <- queue.scanPending(ctx, outbox, "history", nil, ticks, Paging{})
	}()

	for scan := 0; scan < 2; scan++ {
		if scan == 1 {
			ticks <- time.Now()
		}
		channeltest.ReceiveWithin(t, time.Second, outbox.scans, fmt.Sprintf("pending scan %d", scan+1))
	}
	cancel()
	if err := <-done; !errors.Is(err, context.Canceled) {
		t.Fatalf("scanPending err=%v, expected context.Canceled", err)
	}
	if queue.queue.Len() != 1 {
		t.Fatalf("periodic scan did not enqueue the pending Session: queue length=%d", queue.queue.Len())
	}
}

type observedScan struct {
	ids       []string
	reconcile bool
}

type hintOutbox struct {
	acknowledgementOutbox
	scans chan observedScan
}

func (o hintOutbox) PendingSessions(_ context.Context, _ string, _ string, _ int, reconcile bool) ([]PendingSession, error) {
	o.scans <- observedScan{reconcile: reconcile}
	return nil, nil
}

func (o hintOutbox) PendingSessionsByID(_ context.Context, _ string, ids []string) ([]PendingSession, error) {
	o.scans <- observedScan{ids: ids}
	return []PendingSession{{ID: ids[0]}}, nil
}

func TestPendingScanHandlesKeyedLegacyAndGapWakeups(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	outbox := hintOutbox{scans: make(chan observedScan, 8)}
	queue := newExportQueue(workqueue.TypedRateLimitingQueueConfig[string]{}, nil)
	defer queue.queue.ShutDown()
	gap := make(chan struct{}, 1)
	for _, id := range []string{"second", "first", "second"} {
		queue.hint(id)
	}
	done := make(chan error, 1)
	go func() {
		done <- queue.scanPending(ctx, outbox, "history", gap, nil, Paging{})
	}()
	defer func() {
		cancel()
		if err := <-done; !errors.Is(err, context.Canceled) {
			t.Errorf("scanPending: %v", err)
		}
	}()
	expect := func(ids []string, reconcile bool) {
		t.Helper()
		scan := channeltest.ReceiveWithin(t, time.Second, outbox.scans, "pending outbox read")
		if !slices.Equal(scan.ids, ids) || scan.reconcile != reconcile {
			t.Fatalf("scan = %+v, want ids=%v reconcile=%v", scan, ids, reconcile)
		}
	}
	expect(nil, true)
	expect([]string{"first", "second"}, false)
	queue.hint("")
	expect(nil, false)
	gap <- struct{}{}
	expect(nil, true)
}

type pageRecorder struct {
	grpc.BidiStreamingClient[ingresspb.PushRequest, ingresspb.PushResponse]
	frames []*ingresspb.PushRequest
}

func (r *pageRecorder) Send(frame *ingresspb.PushRequest) error {
	r.frames = append(r.frames, frame)
	return nil
}

func TestExportRequiresBatchLimits(t *testing.T) {
	for _, limits := range []*ingresspb.BatchLimits{nil, {MaxEntries: 1}, {MaxEntryBytes: 1}} {
		recorder := &pageRecorder{}
		if err := sendExportPage(recorder, []*eventlogpb.EventEntry{{Cursor: 1}}, limits); err == nil || len(recorder.frames) != 0 {
			t.Fatalf("invalid limits %v: got %v and %d frames", limits, err, len(recorder.frames))
		}
	}
}

func TestExportPageFraming(t *testing.T) {
	// Cursors 1–4 each occupy two bytes. The last entry exceeds the byte limit.
	page := []*eventlogpb.EventEntry{{Cursor: 1}, {Cursor: 2}, {Cursor: 3}, {Cursor: 4}, {Cursor: 5, Origin: &eventlogpb.EventOrigin{SourceId: "oversized"}}}
	for _, tc := range []struct {
		name   string
		limits *ingresspb.BatchLimits
		want   []int
	}{
		{"entry bound", &ingresspb.BatchLimits{MaxEntries: 3, MaxEntryBytes: 100}, []int{3, 2}},
		{"byte bound and oversized entry", &ingresspb.BatchLimits{MaxEntries: 5, MaxEntryBytes: 4}, []int{2, 2, 1, 0}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			recorder := &pageRecorder{}
			if err := sendExportPage(recorder, page, tc.limits); err != nil {
				t.Fatal(err)
			}
			var sizes []int
			var received []*eventlogpb.EventEntry
			for _, frame := range recorder.frames {
				switch body := frame.GetFrame().(type) {
				case *ingresspb.PushRequest_Batch:
					sizes = append(sizes, len(body.Batch.Entries))
					received = append(received, body.Batch.Entries...)
				case *ingresspb.PushRequest_Entry:
					sizes = append(sizes, 1)
					received = append(received, body.Entry)
				case *ingresspb.PushRequest_Heartbeat:
					sizes = append(sizes, 0)
				default:
					t.Fatalf("unexpected frame %T", body)
				}
			}
			if !slices.Equal(sizes, tc.want) || !slices.Equal(received, page) {
				t.Fatalf("frame sizes %v, want %v with original entries in order", sizes, tc.want)
			}
		})
	}
}
