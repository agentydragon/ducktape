package residentruntime

import (
	"context"
	"sync"
	"time"

	"github.com/agentydragon/ducktape/agentplane/postgres/wakeups"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/actions"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/executor"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/residentruntime/session"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/sessionstore"

	samplersettings "github.com/agentydragon/ducktape/agentplane/sampler/internal/settings"
)

type Runtime struct {
	turnWakeups     *wakeups.Hub
	poolReader      *session.CodeModePoolReader
	poolTools       *session.CodeModeToolBinder
	store           *sessionstore.Store
	settings        samplersettings.Settings
	providerClients *samplersettings.ProviderClients
	cutOnInput      func(context.Context, string) bool
	claimLease      func(context.Context, string, time.Duration) (sessionstore.Owner, error)
	releaseLease    func(context.Context, sessionstore.Owner) error
	newExecutor     func(context.Context, *sessionstore.Store, sessionstore.Owner, *sessionstore.Session, samplersettings.Settings) (*executor.Executor, func() error, error)

	mu               sync.Mutex
	runCtx           context.Context
	cancel           context.CancelFunc
	started          bool
	stopping         bool
	draining         chan struct{}
	shutdownDeadline time.Time
	tasks            map[string]*residentSession
	executing        chan struct{}
	changed          chan struct{}
	drivers          sync.WaitGroup
}

type residentSession struct {
	// These fields are guarded by Runtime.mu; wake carries no authoritative work.
	wake            chan struct{}
	owner           *sessionstore.Owner
	busy            bool
	waitingProvider bool
}

func (s *residentSession) signal() {
	select {
	case s.wake <- struct{}{}:
	default:
	}
}

// NewPool constructs the serving Sampler, which runs cells through its supervisor.
func NewPool(store *sessionstore.Store, settings samplersettings.Settings, actionClient *actions.Client) *Runtime {
	r := newRuntime(store, settings)
	r.poolTools = session.NewCodeModeToolBinder(store, actionClient, settings.Tools())
	return r
}

func newRuntime(store *sessionstore.Store, settings samplersettings.Settings) *Runtime {
	return &Runtime{
		store: store, settings: settings, providerClients: samplersettings.NewProviderClients(settings.GetConnections()),
		claimLease: store.Claim, releaseLease: store.Release, newExecutor: executor.New,
		tasks: map[string]*residentSession{}, executing: make(chan struct{}, settings.GetMaxLiveSessions()),
		changed: make(chan struct{}, 1), draining: make(chan struct{}),
	}
}
