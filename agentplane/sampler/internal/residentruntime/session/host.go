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

type liveHost struct {
	code           *CodeMode
	executor       *executor.Executor
	closeTransport func() error
	closeOnce      sync.Once
	closeErr       error
	stopPool       context.CancelFunc
	poolDone       chan struct{}
	poolErr        error
}

func (h *liveHost) Close(ctx context.Context) error {
	var errs []error
	if h.stopPool != nil {
		h.stopPool()
		<-h.poolDone
		if !errors.Is(h.poolErr, context.Canceled) {
			errs = append(errs, h.poolErr)
		}
	}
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
	session, err := r.store.GetSession(ctx, sessionID, "")
	if err != nil {
		return nil, err
	}
	configuration := new(sessionconfig.Configuration)
	if err := proto.Unmarshal(session.Configuration, configuration); err != nil {
		return nil, err
	}
	var executor *executor.Executor
	closeTransport := func() error { return nil }
	if configuration.GetExecutor() != nil {
		executor, closeTransport, err = r.newExecutor(ctx, r.store, owner, session, r.settings)
		if err != nil {
			return nil, err
		}
	}
	code, err := r.openCodeSession(ctx, owner.ConversationID, owner, executor)
	if err != nil {
		_ = closeTransport()
		return nil, err
	}
	live := &liveHost{code: code, executor: executor, closeTransport: closeTransport}
	if r.poolRead != nil && r.settings.GetCodeModeCellLimits() != nil {
		poolCtx, stop := context.WithCancel(ctx)
		live.stopPool = stop
		live.poolDone = make(chan struct{})
		go func() {
			defer close(live.poolDone)
			live.poolErr = r.servePoolCalls(poolCtx, code, sessionID)
		}()
	}
	return live, nil
}

func liveDone(live *liveHost) <-chan struct{} {
	if live == nil || live.code == nil {
		return nil
	}
	return live.code.Done()
}

func poolDone(live *liveHost) <-chan struct{} {
	if live == nil {
		return nil
	}
	return live.poolDone
}
