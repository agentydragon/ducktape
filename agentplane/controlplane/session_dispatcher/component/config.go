package component

import (
	"errors"
	"fmt"
	"maps"
	"net/url"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/agentydragon/ducktape/agentplane/controlplane/session_dispatcher/dispatcher"
	"github.com/agentydragon/ducktape/agentplane/controlplane/session_dispatcher/dispatcherconfig"
	"github.com/agentydragon/ducktape/agentplane/controlplane/session_dispatcher/internal/store"
	"github.com/agentydragon/ducktape/agentplane/identity/auth"
	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	"github.com/agentydragon/ducktape/agentplane/policy/client/identitycache"
	"github.com/agentydragon/ducktape/agentplane/postgres"
	"github.com/agentydragon/ducktape/agentplane/protosettings"
)

const (
	settingPrefix          = "AGENTPLANE_SESSIONS_"
	DatabaseURLEnv         = settingPrefix + "DISPATCHER_DATABASE_URL"
	identityClaimsEnabled  = "enabled"
	routeGrantCheckEnabled = "enabled"
)

// Config is the settings file (config.proto) plus the database URL, which a Secret supplies through
// AGENTPLANE_SESSIONS_DISPATCHER_DATABASE_URL.
type Config struct {
	settings    *dispatcherconfig.Settings
	databaseURL string
}

func (c Config) DatabasePoolLimits() (maxOpen, maxIdle int) {
	return postgres.PoolLimits(c.settings.GetDatabasePool())
}

func (c Config) DatabaseURL() string   { return c.databaseURL }
func (c Config) ListenAddress() string { return c.settings.GetRpc().GetListenAddress() }

func LoadConfig() (Config, error) {
	path := strings.TrimSpace(os.Getenv(settingPrefix + "CONFIG_FILE"))
	if path == "" {
		return Config{}, fmt.Errorf("%s is required", settingPrefix+"CONFIG_FILE")
	}
	settings := &dispatcherconfig.Settings{}
	if err := protosettings.Load(path, settings); err != nil {
		return Config{}, protosettings.Redact("Control Plane", err)
	}
	c := Config{settings: settings, databaseURL: os.Getenv(DatabaseURLEnv)}
	if err := c.validate(); err != nil {
		return Config{}, err
	}
	return c, nil
}

// validate checks what config.proto cannot express: SPIFFE caller grammar, the delegation method table, the
// PolicyService peer and the database URL. Its errors never echo the database URL.
func (c Config) validate() error {
	s := c.settings
	if err := auth.ValidateServiceCallers(s.GetDispatcherServiceCallers()); err != nil {
		return fmt.Errorf("dispatcher_service_callers: %w", err)
	}
	if s.GetServiceCallerMethods() != nil {
		if _, err := c.sessionMethods(nil); err != nil {
			return err
		}
	}
	if d := s.GetDispatcherServiceDelegation(); d != nil {
		if err := auth.ServiceDelegationFromConfig(d).Validate(); err != nil {
			return fmt.Errorf("dispatcher_service_delegation: %w", err)
		}
		dispatcherMethods := dispatcher.Methods(auth.Rule{})
		for _, method := range d.GetMethods() {
			if _, ok := dispatcherMethods[method]; !ok {
				return fmt.Errorf("dispatcher_service_delegation method %q must belong to SessionDispatcherService", method)
			}
		}
	}
	if c.databaseURL == "" {
		return errors.New("dispatcher_database_url is required")
	}
	databaseURL, err := url.Parse(c.databaseURL)
	if err != nil || (databaseURL.Scheme != "postgres" && databaseURL.Scheme != "postgresql") {
		return errors.New("dispatcher_database_url must be a PostgreSQL URL")
	}
	return c.policyService().Validate(peertls.SessionsURI)
}

// dispatcherServices retains the handler's component check; the listener enforces the exact RPC.
func (c Config) dispatcherServices() []string {
	if grant := c.settings.GetServiceCallerMethods(); grant != nil {
		return slices.Sorted(maps.Keys(grant.GetCallers()))
	}
	return c.settings.GetDispatcherServiceCallers()
}

func (c Config) policyService() identitycache.Peer {
	return identitycache.PeerFromConfig(c.settings.GetPolicyService())
}

func (c Config) runtimeGatewayTLS() *peertls.ClientTLS {
	return peertls.ClientTLSFromConfig(c.settings.GetGatewayTls())
}

func (c Config) wakePolicy() store.WakePolicy {
	budget := c.settings.GetWakeBudget()
	return store.WakePolicy{
		AttemptsPerCaller: int64(budget.GetAttemptsPerCaller()),
		Window:            budget.GetWindow().AsDuration(),
		Deadline:          budget.GetDeadline().AsDuration(),
	}
}

// durations reads each duration setting; the claim settings are zero when claims are disabled.
type durations struct {
	identityClaimSyncInterval, identityClaimTimeout, watchLease time.Duration
	mailboxNoticeQuiet, mailboxNoticeMaxWait                    time.Duration
	mailboxNoticeBatchableQuiet, mailboxNoticeBatchableMaxWait  time.Duration
	harnessHostRequestTimeout                                   time.Duration
}

func (c Config) durations() durations {
	s := c.settings
	return durations{
		identityClaimSyncInterval:     s.GetIdentityClaimSyncInterval().AsDuration(),
		identityClaimTimeout:          s.GetIdentityClaimTimeout().AsDuration(),
		watchLease:                    s.GetWatchLease().AsDuration(),
		mailboxNoticeQuiet:            s.GetMailboxNoticeQuiet().AsDuration(),
		mailboxNoticeBatchableQuiet:   s.GetMailboxNoticeBatchableQuiet().AsDuration(),
		mailboxNoticeBatchableMaxWait: s.GetMailboxNoticeBatchableMaxWait().AsDuration(),
		mailboxNoticeMaxWait:          s.GetMailboxNoticeMaxWait().AsDuration(),
		harnessHostRequestTimeout:     s.GetHarnessHostRequestTimeout().AsDuration(),
	}
}
