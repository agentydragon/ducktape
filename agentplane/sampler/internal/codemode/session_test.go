package codemode

import (
	"context"
	"errors"
	"testing"
	"time"

	eventpb "github.com/agentydragon/ducktape/agentplane/proto/event"
)

type gatedJournal struct {
	Journal
	started chan struct{}
	release chan struct{}
}

func (j *gatedJournal) ProtocolEvent(ctx context.Context, _ string, _ eventpb.ExecutionProgress_Phase, _ map[string]any) error {
	select {
	case j.started <- struct{}{}:
	default:
	}
	select {
	case <-j.release:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func TestJournalBackpressureAndCanceledDetach(t *testing.T) {
	manager := NewManager(t.Context(), "", "", time.Minute, time.Minute, 1)
	sink := &gatedJournal{started: make(chan struct{}, 1), release: make(chan struct{})}
	session := newSession(t.Context(), manager, nil, sink, nil, "test")
	frame := []byte(`{"id":1,"result":{}}`)
	first, ok := session.enqueueProtocol(frame, 1)
	if !ok {
		t.Fatal("first event rejected")
	}
	<-sink.started
	queued, ok := session.enqueueProtocol(frame, 2)
	if !ok {
		t.Fatal("event rejected with room in queue")
	}
	if done, ok := session.enqueueProtocol(frame, 3); ok || done != nil {
		t.Fatal("full queue accepted another event")
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := session.Detach(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("detach while writer blocked: %v", err)
	}
	close(sink.release)
	if err := session.Detach(t.Context()); err != nil {
		t.Fatal(err)
	}
	for _, done := range []<-chan error{first, queued} {
		if err := <-done; err != nil {
			t.Fatalf("accepted event failed to drain: %v", err)
		}
	}
}
