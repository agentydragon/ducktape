package codemodepool

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/code_mode/codemodepb"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/sessionstore"
)

func TestWaitKeepsEventsAfterYieldUnread(t *testing.T) {
	req := WaitRequest{CellID: "fixture-window-cell", MaxEvents: 4}
	call := fixtureWaitCall()
	yield := &codemodepb.CellEvent{Payload: &codemodepb.CellEvent_YieldSignal{YieldSignal: &codemodepb.Yield{}}}
	finish := &codemodepb.CellEvent{Payload: &codemodepb.CellEvent_Finished{Finished: &codemodepb.Finished{Status: codemodepb.Finished_STATUS_SUCCEEDED}}}
	snapshot := sessionstore.CodeModeObservation{ReadSeq: 7, Finished: true, Events: []sessionstore.CodeModeEvent{
		{Seq: 8, Event: call}, {Seq: 9, Event: yield}, {Seq: 10, Event: finish},
	}}
	window, err := wait(t.Context(), req, func(_ context.Context) (sessionstore.CodeModeObservation, error) {
		return snapshot, nil
	}, nil, nil)
	if err != nil || window.Finished || len(window.Events) != 2 || window.Events[1] != yield {
		t.Fatalf("first window = %+v, %v", window, err)
	}
	want := sessionstore.CodeModeCursor{CellID: req.CellID, AfterSeq: 7, ThroughSeq: 9, MaxEvents: 4}
	if window.Cursor == nil || *window.Cursor != want {
		t.Fatalf("first cursor = %+v; want %+v", window.Cursor, want)
	}
	// The next tool reply, after the first cursor commits, includes the finish.
	snapshot.ReadSeq, snapshot.Events = 9, snapshot.Events[2:]
	window, err = wait(t.Context(), req, func(_ context.Context) (sessionstore.CodeModeObservation, error) {
		return snapshot, nil
	}, nil, nil)
	if err != nil || !window.Finished || len(window.Events) != 1 || window.Events[0] != finish ||
		window.Cursor == nil || window.Cursor.ThroughSeq != 10 {
		t.Fatalf("terminal window = %+v, %v", window, err)
	}
}

func TestWaitRereadsAfterWakeAndTimeout(t *testing.T) {
	for _, signal := range []string{"activity", "timeout"} {
		t.Run(signal, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
			defer cancel()
			req := WaitRequest{CellID: "fixture-wait-cell", MaxEvents: 4}
			wake, deadline := make(chan struct{}, 1), make(chan time.Time, 1)
			numberOfReads := 0
			window, err := wait(ctx, req, func(_ context.Context) (sessionstore.CodeModeObservation, error) {
				numberOfReads++
				if numberOfReads == 1 {
					if signal == "activity" {
						wake <- struct{}{}
					} else {
						deadline <- time.Time{}
					}
					return sessionstore.CodeModeObservation{}, nil
				}
				event := fixtureWaitCall()
				if signal == "activity" {
					event.Payload = &codemodepb.CellEvent_YieldSignal{YieldSignal: &codemodepb.Yield{}}
				}
				return sessionstore.CodeModeObservation{Events: []sessionstore.CodeModeEvent{{Seq: 1, Event: event}}}, nil
			}, wake, deadline)
			if err != nil || numberOfReads != 2 || len(window.Events) != 1 || window.Cursor == nil || window.Cursor.ThroughSeq != 1 {
				t.Fatalf("refreshed window = %+v after %d reads, %v", window, numberOfReads, err)
			}
		})
	}
}

func TestWaitPropagatesCancellation(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	req := WaitRequest{CellID: "fixture-cancelled-wait", MaxEvents: 2}
	window, err := wait(ctx, req, func(_ context.Context) (sessionstore.CodeModeObservation, error) {
		cancel()
		return sessionstore.CodeModeObservation{
			Events: []sessionstore.CodeModeEvent{{Seq: 1, Event: &codemodepb.CellEvent{
				Payload: &codemodepb.CellEvent_YieldSignal{YieldSignal: &codemodepb.Yield{}},
			}}},
		}, nil
	}, nil, make(chan time.Time))
	if !errors.Is(err, context.Canceled) || window.Cursor != nil {
		t.Fatalf("cancelled wait = %+v, %v", window, err)
	}
}

func fixtureWaitCall() *codemodepb.CellEvent {
	return &codemodepb.CellEvent{Payload: &codemodepb.CellEvent_Call{Call: &codemodepb.Call{
		Request: &codemodepb.Call_Notify{Notify: &codemodepb.Notify{Text: "fixture waiting"}},
	}}}
}
