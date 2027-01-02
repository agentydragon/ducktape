package session

import (
	"context"

	"github.com/agentydragon/ducktape/agentplane/sampler/internal/executor"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/sessionconfig"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/sessionstore"
	"google.golang.org/protobuf/proto"
)

// liveHost is only supplied by direct advance fixtures for the retired stdio protocol.
type liveHost struct {
	host *CodeModeHost
	code *CodeMode
}

func (h *liveHost) instanceID() string {
	if h == nil {
		return sessionstore.RetiredCodeHostInstanceID
	}
	return h.host.InstanceID()
}

// ownerPool keeps the callback tools and one durable Executor binding for the
// Session owner.
type ownerPool struct {
	tools    *CodeMode
	executor *executor.Executor
	start    func()
	stop     func()
}

func (r *Driver) startOwnerPool(ctx context.Context, owner sessionstore.Owner, session *sessionstore.Session) (context.Context, func() error, error) {
	exec, closeTransport, err := r.bindExecutor(ctx, owner, session)
	if err != nil {
		return nil, nil, err
	}
	tools, err := r.poolTools.Bind(ctx, owner, exec)
	if err != nil {
		_ = closeTransport()
		return nil, nil, err
	}
	poolCtx, cancel := context.WithCancelCause(ctx)
	pool := &ownerPool{tools: tools, executor: exec}
	pool.start = func() {
		callsCtx, stopCalls := context.WithCancel(poolCtx)
		done := make(chan struct{})
		go func() {
			defer close(done)
			if err := r.servePoolCalls(callsCtx, tools, session.ID); err != nil && callsCtx.Err() == nil {
				cancel(&deferredError{cause: err})
			}
		}()
		pool.stop = func() {
			stopCalls()
			<-done
		}
	}
	r.pool = pool
	pool.start()
	return poolCtx, func() error {
		cancel(nil)
		pool.stop()
		r.pool = nil
		return closeTransport()
	}, nil
}

func (r *Driver) bindExecutor(ctx context.Context, owner sessionstore.Owner, session *sessionstore.Session) (*executor.Executor, func() error, error) {
	configuration := new(sessionconfig.Configuration)
	if err := proto.Unmarshal(session.Configuration, configuration); err != nil {
		return nil, nil, err
	}
	if configuration.GetExecutor() == nil {
		return nil, func() error { return nil }, nil
	}
	return r.newExecutor(ctx, r.store, owner, session, r.settings)
}
