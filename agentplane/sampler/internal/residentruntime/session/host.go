package session

import (
	"context"
	"errors"
	"sync"

	"github.com/agentydragon/ducktape/agentplane/sampler/internal/executor"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/sessionconfig"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/sessionstore"
	"google.golang.org/protobuf/proto"
)

var errLegacyHostDetached = errors.New("legacy Code Mode host detached")

type liveHost struct {
	code           *CodeMode
	executor       *executor.Executor
	closeTransport func() error
	closeOnce      sync.Once
	closeErr       error
}

// ownerPool keeps the callback tools and one durable Executor binding for the
// Session owner, even when a legacy host attachment is replaced.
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
	tools, err := r.codeHost.bindTools(ctx, owner, exec)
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

func (r *Driver) sessionExecutor(live *liveHost) *executor.Executor {
	if r.pool != nil {
		return r.pool.executor
	}
	if live != nil {
		return live.executor
	}
	return nil
}

func (h *liveHost) Close(ctx context.Context) error {
	var errs []error
	if h.code != nil {
		errs = append(errs, h.code.Detach(ctx))
	}
	errs = append(errs, h.CloseTransport())
	return errors.Join(errs...)
}

func (h *liveHost) CloseTransport() error {
	h.closeOnce.Do(func() {
		if h.closeTransport != nil {
			h.closeErr = h.closeTransport()
		}
	})
	return h.closeErr
}

func (r *Driver) connectHost(ctx context.Context, sessionID string, owner sessionstore.Owner) (*liveHost, error) {
	if r.pool != nil {
		code, err := r.openCodeSession(ctx, owner.ConversationID, owner, r.pool.executor)
		if err != nil {
			return nil, err
		}
		return &liveHost{code: code, executor: r.pool.executor}, nil
	}
	session, err := r.store.GetSession(ctx, sessionID, "")
	if err != nil {
		return nil, err
	}
	exec, closeTransport, err := r.bindExecutor(ctx, owner, session)
	if err != nil {
		return nil, err
	}
	code, err := r.openCodeSession(ctx, owner.ConversationID, owner, exec)
	if err != nil {
		_ = closeTransport()
		return nil, err
	}
	return &liveHost{code: code, executor: exec, closeTransport: closeTransport}, nil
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

func liveDone(live *liveHost) <-chan struct{} {
	if live == nil || live.code == nil {
		return nil
	}
	return live.code.Done()
}
