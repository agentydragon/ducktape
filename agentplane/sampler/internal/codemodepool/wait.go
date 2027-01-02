package codemodepool

import (
	"context"
	"time"

	"github.com/agentydragon/ducktape/agentplane/code_mode/codemodepb"
	"github.com/agentydragon/ducktape/agentplane/postgres/wakeups"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/sessionstore"
	"github.com/agentydragon/ducktape/agentplane/sampler/protocol"
)

const ActivityChannel = "code_mode_cell_activity"

type Observer struct {
	store         *sessionstore.Store
	wakes         *wakeups.Hub
	recoveryBatch int32
}

// NewObserver takes the maximum number of lost cells to reconcile per wait.
func NewObserver(store *sessionstore.Store, wakes *wakeups.Hub, recoveryBatch int32) *Observer {
	return &Observer{store: store, wakes: wakes, recoveryBatch: recoveryBatch}
}

// Subscribe returns the wakeups for a Session's durable cells.
func (o *Observer) Subscribe(sessionID string) (<-chan struct{}, func(), error) {
	return o.wakes.SubscribeKey(ActivityChannel, sessionID)
}

// SubscribeWithRescan distinguishes activity notifications from a listener gap.
func (o *Observer) SubscribeWithRescan(sessionID string) (notify, rescan <-chan struct{}, end func(), err error) {
	return o.wakes.SubscribeKeyWithRescan(ActivityChannel, sessionID)
}

type WaitRequest struct {
	CellID    string
	MaxEvents int32
	// Timeout bounds waiting for events. Zero takes one snapshot.
	Timeout time.Duration
	// Yield lets a queued input stop a foreground observation without stopping the worker.
	Yield <-chan struct{}
}

// Window contains the unread prefix to render. The caller can commit the
// cursor with its tool reply. A nil cursor means there is nothing to consume.
type Window struct {
	Events    []*codemodepb.CellEvent
	Cursor    *sessionstore.CodeModeCursor
	Finished  bool
	Collected bool
	Expired   bool
}

// Wait reads to the first yield or finish, the event limit, or the timeout.
// The same owner determines the Session to read and the activity key.
func (o *Observer) Wait(ctx context.Context, owner sessionstore.Owner, req WaitRequest) (Window, error) {
	if req.CellID == "" || req.MaxEvents <= 0 || req.Timeout < 0 || o.recoveryBatch <= 0 {
		return Window{}, protocol.ErrInvalid
	}
	read := func(ctx context.Context) (sessionstore.CodeModeObservation, error) {
		return o.store.ReadCodeModeCell(ctx, owner, req.CellID, req.MaxEvents)
	}
	recoverLost := func(ctx context.Context) error {
		_, err := o.store.RecoverLostCodeModeCells(ctx, owner, o.recoveryBatch)
		return err
	}
	if req.Timeout == 0 {
		return wait(ctx, req, read, recoverLost, nil, nil)
	}
	session, err := o.store.GetSessionForConversation(ctx, owner)
	if err != nil {
		return Window{}, err
	}
	// Subscribe before reading so a commit between the read and select wakes us.
	wake, unsubscribe, err := o.Subscribe(session.ID)
	if err != nil {
		return Window{}, err
	}
	defer unsubscribe()
	timer := time.NewTimer(req.Timeout)
	defer timer.Stop()
	return wait(ctx, req, read, recoverLost, wake, timer.C)
}

type readCell func(context.Context) (sessionstore.CodeModeObservation, error)

func wait(ctx context.Context, req WaitRequest, read readCell, recoverLost func(context.Context) error, wake <-chan struct{}, deadline <-chan time.Time) (Window, error) {
	finalRead := deadline == nil
	recovered := false
	for {
		if err := ctx.Err(); err != nil {
			return Window{}, err
		}
		observation, err := read(ctx)
		if err != nil {
			return Window{}, err
		}
		if err := ctx.Err(); err != nil {
			return Window{}, err
		}
		window, ready := observedWindow(req, observation)
		if ready || recovered {
			return window, nil
		}
		if finalRead {
			// A dead supervisor can't publish Finished. Reconcile its expired
			// claim under this Session's owner before the final read.
			if err := recoverLost(ctx); err != nil {
				return Window{}, err
			}
			recovered = true
			continue
		}
		select {
		case <-ctx.Done():
			return Window{}, ctx.Err()
		case <-wake:
			// A wakeup is only a hint. Recheck the stored cursor and output.
		case <-req.Yield:
			finalRead = true
		case <-deadline:
			// An event may have committed without a notification. Read before sweeping.
			finalRead = true
		}
	}
}

func observedWindow(req WaitRequest, observation sessionstore.CodeModeObservation) (Window, bool) {
	window := Window{Collected: observation.Collected, Expired: observation.Expired}
	if observation.Collected || observation.Expired {
		return window, true
	}
	if len(observation.Events) == 0 {
		// A previous reply may have consumed the terminal event.
		window.Finished = observation.Finished
		return window, window.Finished
	}
	window.Cursor = &sessionstore.CodeModeCursor{
		CellID: req.CellID, AfterSeq: observation.ReadSeq, MaxEvents: req.MaxEvents,
	}
	for _, row := range observation.Events {
		window.Events = append(window.Events, row.Event)
		window.Cursor.ThroughSeq = row.Seq
		window.Finished = row.Event.GetFinished() != nil
		if window.Finished || row.Event.GetYieldSignal() != nil || len(window.Events) == int(req.MaxEvents) {
			return window, true
		}
	}
	return window, false
}
