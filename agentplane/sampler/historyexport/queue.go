package historyexport

import (
	"context"
	"log/slog"
	"sync"
	"time"

	"k8s.io/client-go/util/workqueue"
)

// exportQueue schedules Sessions with pending outbox entries. One worker at a
// time exports a Session; one that exhausts its quantum goes to the back of
// the queue, and one that fails waits out a per-Session exponential backoff
// that resets on success.
type exportQueue struct {
	queue  workqueue.TypedRateLimitingInterface[string]
	export func(ctx context.Context, sessionID string) (exportTurn, error)
	// scanBackoff spaces pending-Session scans after a failed one; success resets it.
	scanBackoff workqueue.TypedRateLimiter[string]

	scanAgain chan struct{}

	mu      sync.Mutex
	pending map[string]*scheduledExport
	// A scan already in progress when a snapshot completes may still see
	// its old checkpoint. Ignore those rows and scan against the new prefix.
	completedDuringScan map[string]struct{}
}

type scheduledExport struct {
	// A non-nil timer means the Session is still collecting. Otherwise it is
	// queued, in flight, or waiting for a retry.
	timer *time.Timer
	turn  string
	dirty bool
}

func newExportQueue(config workqueue.TypedRateLimitingQueueConfig[string], export func(context.Context, string) (exportTurn, error)) *exportQueue {
	return &exportQueue{
		queue:       workqueue.NewTypedRateLimitingQueueWithConfig(workqueue.NewTypedItemExponentialFailureRateLimiter[string](exportRetryBase, exportRetryMax), config),
		export:      export,
		scanBackoff: workqueue.NewTypedItemExponentialFailureRateLimiter[string](exportRetryBase, exportRetryMax),
		pending:     make(map[string]*scheduledExport),
		scanAgain:   make(chan struct{}, 1),
	}
}

// scanPending enqueues pending Sessions after each outbox change and periodic rescan until
// ctx ends. A failed scan (a DB timeout or failover) is retried after a backoff rather than ending
// the export loop.
func (q *exportQueue) scanPending(ctx context.Context, outbox Outbox, target string, changed <-chan struct{}, rescan <-chan time.Time, generation func() uint64, paging Paging) error {
	const scanKey = "pending-scan"
	catchUp := true
	var lastGeneration uint64
	for {
		currentGeneration := generation()
		catchUp = catchUp || currentGeneration != lastGeneration
		wake, again := changed, (<-chan struct{})(q.scanAgain)
		rescanWake := rescan
		var retry <-chan time.Time
		if err := q.enqueuePending(ctx, outbox, target, catchUp, paging); err == nil {
			q.scanBackoff.Forget(scanKey)
			lastGeneration, catchUp = currentGeneration, false
		} else if ctx.Err() == nil {
			delay := q.scanBackoff.When(scanKey)
			slog.Warn("History export pending-Session scan failed; retrying", "target", target, "error", err, "retry_in", delay)
			wake, again, rescanWake, retry = nil, nil, nil, time.After(delay)
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-wake:
		case <-again:
		case <-rescanWake:
			catchUp = true
		case <-retry:
		}
	}
}

func (q *exportQueue) enqueuePending(ctx context.Context, outbox Outbox, target string, catchUp bool, paging Paging) error {
	if paging.CoalesceWindow > 0 {
		q.mu.Lock()
		q.completedDuringScan = make(map[string]struct{})
		q.mu.Unlock()
		defer func() {
			q.mu.Lock()
			q.completedDuringScan = nil
			q.mu.Unlock()
		}()
	}
	deadline := time.Now().Add(paging.CoalesceWindow)
	threshold := min(paging.PageEntries, paging.CoalesceEntries)
	after := ""
	for {
		sessions, err := outbox.PendingSessions(ctx, target, after, exportListPage, catchUp)
		if err != nil {
			return err
		}
		for _, session := range sessions {
			var delay time.Duration
			if !catchUp && session.CoalesceTurn != "" && session.Entries > 0 && session.Entries < threshold {
				delay = time.Until(deadline)
			}
			q.schedule(session, delay)
		}
		if len(sessions) < exportListPage {
			return nil
		}
		after = sessions[len(sessions)-1].ID
	}
}

func (q *exportQueue) schedule(session PendingSession, delay time.Duration) {
	q.mu.Lock()
	defer q.mu.Unlock()
	id := session.ID
	if _, stale := q.completedDuringScan[id]; stale {
		q.requestScan()
		return
	}
	if pending := q.pending[id]; pending != nil {
		switch {
		case pending.timer == nil:
			// Preserve a wake racing a worker's final catch-up check.
			pending.dirty = true
		case delay <= 0 || pending.turn != session.CoalesceTurn:
			pending.timer.Stop()
			pending.timer = nil
			q.queue.Add(id)
		}
		return
	}
	pending := &scheduledExport{turn: session.CoalesceTurn}
	q.pending[id] = pending
	if delay <= 0 {
		q.queue.Add(id)
		return
	}
	pending.timer = time.AfterFunc(delay, func() {
		q.mu.Lock()
		defer q.mu.Unlock()
		// An early flush or shutdown can win even after this callback starts.
		if q.pending[id] == pending && pending.timer != nil {
			pending.timer = nil
			q.queue.Add(id)
		}
	})
}

func (q *exportQueue) stopCollectionTimers() {
	q.mu.Lock()
	defer q.mu.Unlock()
	for _, pending := range q.pending {
		if pending.timer != nil {
			pending.timer.Stop()
			pending.timer = nil
		}
	}
}

func (q *exportQueue) requestScan() {
	select {
	case q.scanAgain <- struct{}{}:
	default:
	}
}

// processNext exports one queued Session; it returns false once the queue shuts down.
func (q *exportQueue) processNext(ctx context.Context) bool {
	id, shutdown := q.queue.Get()
	if shutdown {
		return false
	}
	defer q.queue.Done(id)
	q.mu.Lock()
	pending := q.pending[id]
	pending.dirty = false
	q.mu.Unlock()

	result, err := q.export(ctx, id)

	q.mu.Lock()
	defer q.mu.Unlock()
	switch {
	case ctx.Err() != nil:
		delete(q.pending, id)
	case err != nil:
		slog.Warn("History export failed; retaining outbox for replay", "session_id", id, "identity_uid", result.identityUID, "error", err, "failures", q.queue.NumRequeues(id)+1)
		q.queue.AddRateLimited(id)
	case result.allowCollection:
		q.queue.Forget(id)
		delete(q.pending, id)
		if q.completedDuringScan != nil {
			q.completedDuringScan[id] = struct{}{}
		}
		if !result.caughtUp || pending.dirty {
			q.requestScan()
		}
	default:
		q.queue.Forget(id)
		if !result.caughtUp || pending.dirty {
			q.queue.Add(id)
		} else {
			delete(q.pending, id)
		}
	}
	return true
}
