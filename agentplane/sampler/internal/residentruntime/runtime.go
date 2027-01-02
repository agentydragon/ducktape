package residentruntime

import (
	"context"
	"sync"
	"time"

	"github.com/agentydragon/ducktape/agentplane/postgres/wakeups"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/executor"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/residentruntime/session"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/sessionstore"

	samplersettings "github.com/agentydragon/ducktape/agentplane/sampler/internal/settings"
)

type Runtime struct {
	turnWakeups     *wakeups.Hub
	poolReader      *session.CodeModePoolReader
	store           *sessionstore.Store
	settings        samplersettings.Settings
	providerClients *samplersettings.ProviderClients
	cutOnInput      func(context.Context, string) bool
	claimLease      func(context.Context, string, time.Duration) (sessionstore.Owner, error)
	releaseLease    func(context.Context, sessionstore.Owner) error
	newExecutor     func(context.Context, *sessionstore.Store, sessionstore.Owner, *sessionstore.Session, samplersettings.Settings) (*executor.Executor, func() error, error)
	openCodeSession func(context.Context, string, sessionstore.Owner, *executor.Executor) (*session.CodeMode, error)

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
	codeHost         *session.CodeModeHost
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

// New takes the shared Code Mode host it attaches logical sessions to and shuts down.
func New(store *sessionstore.Store, settings samplersettings.Settings, codeHost *session.CodeModeHost) *Runtime {
	return &Runtime{
		store: store, settings: settings, providerClients: samplersettings.NewProviderClients(settings.GetConnections()), codeHost: codeHost, claimLease: store.Claim, releaseLease: store.Release, newExecutor: executor.New,
		openCodeSession: codeHost.OpenSession,
		tasks:           map[string]*residentSession{}, executing: make(chan struct{}, settings.GetMaxLiveSessions()),
		changed: make(chan struct{}, 1), draining: make(chan struct{}),
	}
}
