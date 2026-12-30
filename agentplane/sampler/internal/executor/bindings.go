package executor

import (
	"context"
	"fmt"
	"sync"
	"sync/atomic"

	eventpb "github.com/agentydragon/ducktape/agentplane/proto/event"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/executor/transport"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/executorintent"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/sessionstore"
)

// storeBindings binds transport journals and session transitions to one fenced owner.
// Durable process retirement remains in Store's existing session transactions.
type storeBindings struct {
	store             *sessionstore.Store
	owner             sessionstore.Owner
	workspacePrepared *atomic.Bool
}

func (b *storeBindings) BeginExecutorIntent(ctx context.Context, request *executorintent.Request) (string, error) {
	return b.store.RecordExecutorIntent(ctx, b.owner, request)
}

func (b *storeBindings) FinishExecutorIntent(ctx context.Context, intentID string, result *executorintent.Result) error {
	return b.store.FinishExecutorIntent(ctx, b.owner, intentID, result)
}

func (b *storeBindings) RecordExecutorNativeFrame(ctx context.Context, frame transport.NativeFrame) error {
	payload := map[string]any{
		"request_id": frame.OperationID, "execution_session_id": frame.ExecutionSession,
		"payload": frame.Payload,
	}
	if frame.OmitPayload {
		payload["payload_digest_sha256"] = frame.PayloadDigestSHA256
		payload["payload_bytes"] = frame.PayloadBytes
		delete(payload, "payload")
	}
	phase, err := nativeFramePhase(frame.Direction)
	if err != nil {
		return err
	}
	return b.store.ProtocolEvent(ctx, b.owner, frame.OperationID, eventpb.ExecutionProgress_KIND_EXECUTOR, phase, payload)
}

func nativeFramePhase(direction string) (eventpb.ExecutionProgress_Phase, error) {
	switch direction {
	case "request":
		return eventpb.ExecutionProgress_PHASE_REQUEST, nil
	case "response":
		return eventpb.ExecutionProgress_PHASE_RESPONSE, nil
	case "notification":
		return eventpb.ExecutionProgress_PHASE_NOTIFICATION, nil
	default:
		return eventpb.ExecutionProgress_PHASE_UNSPECIFIED, fmt.Errorf("executor native frame has unknown direction=%q", direction)
	}
}

func (b *storeBindings) CurrentSession(ctx context.Context) (string, bool, error) {
	return b.store.ExecutorSession(ctx, b.owner)
}

func (b *storeBindings) BindSession(ctx context.Context, sessionID string, shell *string) error {
	return b.store.SetExecutorSession(ctx, b.owner, sessionID, shell)
}

func (b *storeBindings) BindInitialSession(ctx context.Context, environmentUID, incarnationUID, sessionID string, shell *string) error {
	return b.store.BindInitialExecutorSession(ctx, b.owner, environmentUID, incarnationUID, sessionID, shell)
}

func (b *storeBindings) RetireLostSession(ctx context.Context, sessionID, notDispatchedProcessID string) error {
	return b.store.RetireLostExecutorSession(ctx, b.owner, sessionID, notDispatchedProcessID)
}

func (b *storeBindings) RebindIncarnation(ctx context.Context, environmentUID, previousUID, replacementUID, notDispatchedProcessID string) error {
	if err := b.store.RebindExecutorIncarnation(ctx, b.owner, environmentUID, previousUID, replacementUID, notDispatchedProcessID); err != nil {
		return err
	}
	b.workspacePrepared.Store(false)
	return nil
}

func (b *storeBindings) RebindIncarnationWithSession(ctx context.Context, environmentUID, previousUID, replacementUID, sessionID string, shell *string) error {
	if err := b.store.RebindExecutorIncarnationWithSession(ctx, b.owner, environmentUID, previousUID, replacementUID, sessionID, shell); err != nil {
		return err
	}
	b.workspacePrepared.Store(false)
	return nil
}

// processChangeBroadcaster coalesces stream and process wakeups. Stored cursors,
// rather than notification count, determine which output has been consumed.
type processChangeBroadcaster struct {
	mu      sync.Mutex
	changed chan struct{}
}

func (b *processChangeBroadcaster) Changes() <-chan struct{} {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.changed == nil {
		b.changed = make(chan struct{})
	}
	return b.changed
}

func (b *processChangeBroadcaster) SignalProcessChange() {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.changed != nil {
		close(b.changed)
	}
	b.changed = make(chan struct{})
}
