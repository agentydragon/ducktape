package dispatcher

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"github.com/agentydragon/ducktape/agentplane/controlplane/session_dispatcher/internal/store"
	"github.com/agentydragon/ducktape/agentplane/postgres/wakeups"
)

// mailboxNoticeRetry is how long the worker waits before preparing again after a failure.
const mailboxNoticeRetry = 5 * time.Second

// MailboxNoticeWorker tells Sessions about mailbox entries they have not been told of: after the debounce
// window it submits one notice command per mailbox, from Caller, through the ordinary Dispatcher queue.
type MailboxNoticeWorker struct {
	Store    *store.Store
	Hub      *wakeups.Hub
	Debounce store.NoticeDebounce
	// Caller is the Dispatcher's own service identity, which the wake policy must admit for notices to
	// wake a suspended Environment.
	Caller store.ServiceCaller
	Logger *slog.Logger
}

// Run prepares due notices until ctx ends. Entries, acknowledgements and command outcomes wake it; a
// timer wakes it for the next debounce deadline.
func (w *MailboxNoticeWorker) Run(ctx context.Context) error {
	if w.Store == nil || w.Hub == nil {
		return errors.New("mailbox notice dependencies are required")
	}
	logger := w.Logger
	if logger == nil {
		logger = slog.Default()
	}
	// Subscribe before the first scan so a commit during it is not missed.
	changed, unsubscribe, err := w.Hub.Subscribe(store.MailboxNotifyChannel, store.NotifyChannel)
	if err != nil {
		return err
	}
	defer unsubscribe()
	// The first pass runs at once; later passes follow a notification or the next deadline.
	first := make(chan time.Time, 1)
	first <- time.Now()
	var deadline <-chan time.Time = first
	var timer *time.Timer
	defer func() {
		if timer != nil {
			timer.Stop()
		}
	}()
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-changed:
		case <-deadline:
		}
		if timer != nil {
			timer.Stop()
		}
		next, err := w.Store.PrepareDueMailboxNotices(ctx, time.Now(), w.Debounce, w.Caller)
		if ctx.Err() != nil {
			return ctx.Err()
		}
		var wait time.Duration
		switch {
		case err != nil:
			logger.Warn("mailbox notices unavailable; retrying", "error", err)
			wait = mailboxNoticeRetry
		case !next.IsZero():
			wait = max(time.Until(next), time.Millisecond)
		}
		deadline = nil
		if wait > 0 {
			timer = time.NewTimer(wait)
			deadline = timer.C
		}
	}
}
