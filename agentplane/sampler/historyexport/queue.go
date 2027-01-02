package historyexport

import (
	"context"
	"log/slog"
	"slices"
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
	hints     chan string

	mu      sync.Mutex
	pending map[string]*scheduledExport
	// A scan already in progress when a snapshot completes may still see
	// its old checkpoint. Recheck those Sessions against their new prefixes.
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
		hints:       make(chan string, exportListPage),
	}
}

// hint schedules a keyed read from the listener or an export recheck.
// Empty legacy hints and a full queue fall back to a database scan,
// so a burst cannot block the listener or lose work.
func (q *exportQueue) hint(id string) {
	// CLEANUP(added 2027-01-02): Remove the empty-hint fallback after the
	// keyed writer from #30497 is live everywhere and rollback to images
	// that send empty hints, including c098426, is unsupported.
	if id == "" {
		q.requestScan()
		return
	}
	select {
	case q.hints <- id:
	default:
		q.requestScan()
	}
}

// scanPending processes keyed changes and reconciles globally on gaps and the fallback tick.
func (q *exportQueue) scanPending(ctx context.Context, outbox Outbox, target string, gap <-chan struct{}, rescan <-chan time.Time, paging Paging) error {
	const scanKey = "pending-scan"
	catchUp := true
	var ids []string
	for {
		if err := q.enqueue(ctx, outbox, target, catchUp, paging, ids); err == nil {
			q.scanBackoff.Forget(scanKey)
		} else {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			delay := q.scanBackoff.When(scanKey)
			slog.Warn("History export pending-Session scan failed; retrying", "target", target, "error", err, "retry_in", delay)
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(delay):
				ids, catchUp = nil, true
				continue
			}
		}
		ids, catchUp = nil, false
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-gap:
			catchUp = true
		case <-q.scanAgain:
		case <-rescan:
			catchUp = true
		case id := <-q.hints:
			ids = append(ids, id)
			for range len(q.hints) {
				ids = append(ids, <-q.hints)
			}
			slices.Sort(ids)
			ids = slices.Compact(ids)
		}
	}
}

func (q *exportQueue) enqueue(ctx context.Context, outbox Outbox, target string, catchUp bool, paging Paging, ids []string) error {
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
	schedule := func(sessions []PendingSession) {
		for _, session := range sessions {
			var delay time.Duration
			if !catchUp && session.CoalesceTurn != "" && session.Entries > 0 && session.Entries < threshold {
				delay = time.Until(deadline)
			}
			q.schedule(session, delay)
		}
	}
	if len(ids) != 0 {
		sessions, err := outbox.PendingSessionsByID(ctx, target, ids)
		if err != nil {
			return err
		}
		schedule(sessions)
		return nil
	}
	after := ""
	for {
		sessions, err := outbox.PendingSessions(ctx, target, after, exportListPage, catchUp)
		if err != nil {
			return err
		}
		schedule(sessions)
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
		q.hint(id)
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
			q.hint(id)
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
