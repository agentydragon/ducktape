package historyexport

import (
	"context"
	"slices"
	"testing"
	"testing/synctest"
	"time"

	"k8s.io/client-go/util/workqueue"
)

type pendingPageOutbox struct {
	acknowledgementOutbox
	sessions []PendingSession
	onScan   func()
}

func (o *pendingPageOutbox) PendingSessions(context.Context, string, string, int, bool) ([]PendingSession, error) {
	if o.onScan != nil {
		o.onScan()
	}
	return o.sessions, nil
}

func enqueueTestPage(t *testing.T, queue *exportQueue, catchUp bool, paging Paging, sessions ...PendingSession) {
	t.Helper()
	outbox := &pendingPageOutbox{sessions: sessions}
	if err := queue.enqueue(t.Context(), outbox, "test-history", catchUp, paging, nil); err != nil {
		t.Fatal(err)
	}
}

func expectReadyExports(t *testing.T, queue *exportQueue, count int) {
	t.Helper()
	if got := queue.queue.Len(); got != count {
		t.Fatalf("ready exports=%d, want %d", got, count)
	}
	for range count {
		if !queue.processNext(t.Context()) {
			t.Fatal("export queue stopped")
		}
	}
}

func TestExportCollectionDeadlineKeepsWorkersFree(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		paging := Paging{PageEntries: 32, CoalesceEntries: 16, CoalesceWindow: 100 * time.Millisecond}
		var exported []string
		queue := newExportQueue(workqueue.TypedRateLimitingQueueConfig[string]{}, func(_ context.Context, id string) (exportTurn, error) {
			exported = append(exported, id)
			return exportTurn{caughtUp: true}, nil
		})
		defer queue.queue.ShutDown()
		defer queue.stopCollectionTimers()

		active := PendingSession{ID: "active", CoalesceTurn: "turn-1", Entries: 2}
		enqueueTestPage(t, queue, false, paging, active, PendingSession{ID: "new-session", Entries: 1})
		expectReadyExports(t, queue, 1)
		if !slices.Equal(exported, []string{"new-session"}) {
			t.Fatalf("exports during collection=%v", exported)
		}

		// Advance the virtual clock. A newer commit may add entries without extending the deadline.
		time.Sleep(paging.CoalesceWindow / 2)
		active.Entries++
		enqueueTestPage(t, queue, false, paging, active)
		expectReadyExports(t, queue, 0)
		time.Sleep(paging.CoalesceWindow / 2)
		synctest.Wait()
		expectReadyExports(t, queue, 1)
		if !slices.Equal(exported, []string{"new-session", "active"}) {
			t.Fatalf("exports after deadline=%v", exported)
		}
	})
}

func TestExportCollectionBypassesImmediateWork(t *testing.T) {
	for _, tt := range []struct {
		name    string
		next    PendingSession
		catchUp bool
	}{
		{name: "page cap", next: PendingSession{Entries: 8, CoalesceTurn: "turn-1"}},
		{name: "turn completed", next: PendingSession{Entries: 4}},
		{name: "next turn started", next: PendingSession{Entries: 4, CoalesceTurn: "turn-2"}},
		{name: "idle protection check", next: PendingSession{CoalesceTurn: "turn-1"}},
		{name: "catch-up", next: PendingSession{Entries: 4, CoalesceTurn: "turn-1"}, catchUp: true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			synctest.Test(t, func(t *testing.T) {
				paging := Paging{PageEntries: 8, CoalesceEntries: 16, CoalesceWindow: time.Second}
				queue := newExportQueue(workqueue.TypedRateLimitingQueueConfig[string]{}, func(context.Context, string) (exportTurn, error) {
					return exportTurn{caughtUp: true}, nil
				})
				defer queue.queue.ShutDown()
				defer queue.stopCollectionTimers()

				enqueueTestPage(t, queue, false, paging, PendingSession{ID: "active", Entries: 3, CoalesceTurn: "turn-1"})
				expectReadyExports(t, queue, 0)
				tt.next.ID = "active"
				enqueueTestPage(t, queue, tt.catchUp, paging, tt.next)
				expectReadyExports(t, queue, 1)

				// A subsequent window for this Session survives the old window's deadline.
				time.Sleep(paging.CoalesceWindow / 2)
				enqueueTestPage(t, queue, false, paging, PendingSession{ID: "active", Entries: 1, CoalesceTurn: "turn-2"})
				time.Sleep(paging.CoalesceWindow / 2)
				synctest.Wait()
				expectReadyExports(t, queue, 0)
				time.Sleep(paging.CoalesceWindow / 2)
				synctest.Wait()
				expectReadyExports(t, queue, 1)
			})
		})
	}
}

func TestExportCollectionKeepsWakeDuringExportAndYieldsQuantum(t *testing.T) {
	paging := Paging{PageEntries: 16, CoalesceEntries: 8, CoalesceWindow: time.Second}
	active := PendingSession{ID: "active", Entries: 1, CoalesceTurn: "turn-1"}
	var exported []string
	var queue *exportQueue
	queue = newExportQueue(workqueue.TypedRateLimitingQueueConfig[string]{}, func(_ context.Context, id string) (exportTurn, error) {
		exported = append(exported, id)
		if id == active.ID && len(exported) == 1 {
			enqueueTestPage(t, queue, false, paging, active)
		}
		return exportTurn{caughtUp: len(exported) != 3}, nil
	})
	defer queue.queue.ShutDown()
	defer queue.stopCollectionTimers()

	enqueueTestPage(t, queue, true, paging, active, PendingSession{ID: "other"})
	expectReadyExports(t, queue, 2)
	expectReadyExports(t, queue, 1)
	expectReadyExports(t, queue, 1)
	expectReadyExports(t, queue, 0)
	if !slices.Equal(exported, []string{"active", "other", "active", "active"}) {
		t.Fatalf("export order=%v", exported)
	}
}

type snapshotOutbox struct {
	pendingPageOutbox
	fresh PendingSession
	reads [][]string
}

func (o *snapshotOutbox) PendingSessionsByID(_ context.Context, _ string, ids []string) ([]PendingSession, error) {
	o.reads = append(o.reads, slices.Clone(ids))
	return []PendingSession{o.fresh}, nil
}

func TestExportCollectionRechecksFreshCommitsAfterEachSnapshot(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		paging := Paging{PageEntries: 32, CoalesceEntries: 16, CoalesceWindow: 100 * time.Millisecond}
		work := PendingSession{ID: "active", Entries: 2, CoalesceTurn: "turn-1"}
		var turns int
		queue := newExportQueue(workqueue.TypedRateLimitingQueueConfig[string]{}, func(context.Context, string) (exportTurn, error) {
			turns++
			return exportTurn{allowCollection: true, caughtUp: turns == 1}, nil
		})
		defer queue.queue.ShutDown()
		defer queue.stopCollectionTimers()

		// Catch-up gets a worker immediately. While it exports, the scan reads
		// the old checkpoint, including entries that already belong to this snapshot.
		enqueueTestPage(t, queue, true, paging, work)
		stale := work
		stale.Entries = paging.CoalesceEntries
		outbox := &snapshotOutbox{fresh: work}
		outbox.sessions = []PendingSession{stale}
		scans := 0
		outbox.onScan = func() {
			scans++
			if scans == 1 {
				queue.processNext(t.Context())
			}
		}
		ctx, cancel := context.WithCancel(t.Context())
		done := make(chan error, 1)
		go func() { done <- queue.scanPending(ctx, outbox, "test-history", nil, nil, paging) }()
		defer func() {
			cancel()
			if err := <-done; err != context.Canceled {
				t.Errorf("scanPending: %v", err)
			}
		}()
		for i := 1; i <= 2; i++ {
			// The stale row and then the unfinished snapshot each need a new
			// collection window, but neither should scan unrelated Sessions.
			synctest.Wait()
			if scans != 1 || len(outbox.reads) != i || !slices.Equal(outbox.reads[i-1], []string{work.ID}) {
				t.Fatalf("full scans=%d keyed reads=%v, want one scan and %d active-only reads", scans, outbox.reads, i)
			}
			expectReadyExports(t, queue, 0)
			time.Sleep(paging.CoalesceWindow)
			synctest.Wait()
			expectReadyExports(t, queue, 1)
		}
		if turns != 3 {
			t.Fatalf("exported %d snapshots, want 3", turns)
		}
	})
}

func TestExportCollectionDisabledByZeroWindow(t *testing.T) {
	paging := Paging{PageEntries: 16, CoalesceEntries: 8}
	queue := newExportQueue(workqueue.TypedRateLimitingQueueConfig[string]{}, func(context.Context, string) (exportTurn, error) {
		return exportTurn{caughtUp: true}, nil
	})
	defer queue.queue.ShutDown()
	defer queue.stopCollectionTimers()
	enqueueTestPage(t, queue, false, paging, PendingSession{ID: "active", Entries: 1, CoalesceTurn: "turn-1"})
	expectReadyExports(t, queue, 1)
}
