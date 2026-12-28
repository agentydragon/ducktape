package component

import (
	"errors"
	"fmt"
	"net/url"
	"os"
	"strings"
	"time"

	dispatcherpb "github.com/agentydragon/ducktape/agentplane/controlplane/session_dispatcher/api/session_dispatcherpb"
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
	settingPrefix         = "AGENTPLANE_SESSIONS_"
	DatabaseURLEnv        = settingPrefix + "DISPATCHER_DATABASE_URL"
	identityClaimsEnabled = "enabled"
)

// Config is the settings file (config.proto) plus the database URL, which a Secret supplies through
// AGENTPLANE_SESSIONS_DISPATCHER_DATABASE_URL.
type Config struct {
	settings    *dispatcherconfig.Settings
	databaseURL string
}

func (c Config) DatabasePoolLimits() (maxOpen, maxIdle int) {
	return postgres.PoolLimitsOr(c.settings.GetDatabasePool(), 8, 4)
}

func (c Config) DatabaseURL() string   { return c.databaseURL }
func (c Config) Namespace() string     { return c.settings.GetSandboxNamespace() }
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

// CLEANUP(added 2026-12-27): Remove once control_plane_workload.py names SessionDispatcherService
//
//	methods in dispatcher_service_delegation and the staging sessions image serves that name.
//
// delegatedMethods reads methods named under SessionDispatcher, the service's name before it took the
// Service suffix, as the same methods of SessionDispatcherService. The staging settings keep the old
// names until this image is pinned, because an older image refuses methods it does not serve.
func delegatedMethods(methods []string) []string {
	const formerPrefix = "/agentplane.runner_gateway.dispatcher.SessionDispatcher/"
	resolved := make([]string, 0, len(methods))
	for _, method := range methods {
		if name, ok := strings.CutPrefix(method, formerPrefix); ok {
			method = "/" + dispatcherpb.SessionDispatcherService_ServiceDesc.ServiceName + "/" + name
		}
		resolved = append(resolved, method)
	}
	return resolved
}

// validate checks what config.proto cannot express: SPIFFE caller grammar, the delegation method table, the
// PolicyService peer and the database URL. Its errors never echo the database URL.
func (c Config) validate() error {
	s := c.settings
	if err := auth.ValidateServiceCallers(s.GetDispatcherServiceCallers()); err != nil {
		return fmt.Errorf("dispatcher_service_callers: %w", err)
	}
	if d := s.GetDispatcherServiceDelegation(); d != nil {
		if err := auth.ServiceDelegationFromConfig(d).Validate(); err != nil {
			return fmt.Errorf("dispatcher_service_delegation: %w", err)
		}
		dispatcherMethods := dispatcher.Methods(auth.Rule{})
		for _, method := range delegatedMethods(d.GetMethods()) {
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

func (c Config) policyService() identitycache.Peer {
	return identitycache.PeerFromConfig(c.settings.GetPolicyService())
}

func (c Config) runtimeGatewayTLS() *peertls.ClientTLS {
	return peertls.ClientTLSFromConfig(c.settings.GetGatewayTls())
}

func (c Config) wakePolicy() store.WakePolicy {
	budget := c.settings.GetWakeBudget()
	if budget == nil {
		// CLEANUP(added 2026-12-28): Require wake_budget once all settings files include it.
		return store.WakePolicy{AttemptsPerCaller: 10, Window: time.Minute, Deadline: 10 * time.Minute}
	}
	return store.WakePolicy{
		AttemptsPerCaller: int64(budget.GetAttemptsPerCaller()),
		Window:            budget.GetWindow().AsDuration(),
		Deadline:          budget.GetDeadline().AsDuration(),
	}
}

// durations resolves each duration setting, an absent one to its default; the claim settings have none.
type durations struct {
	identityClaimSyncInterval, identityClaimTimeout, dispatcherWatchLease time.Duration
	mailboxNoticeQuiet, mailboxNoticeMaxWait, runnerRequestTimeout        time.Duration
}

func (c Config) durations() durations {
	s := c.settings
	return durations{
		identityClaimSyncInterval: protosettings.DurationOr(s.GetIdentityClaimSyncInterval(), 0),
		identityClaimTimeout:      protosettings.DurationOr(s.GetIdentityClaimTimeout(), 0),
		dispatcherWatchLease:      protosettings.DurationOr(s.GetDispatcherWatchLease(), 300*time.Second),
		mailboxNoticeQuiet:        protosettings.DurationOr(s.GetMailboxNoticeQuiet(), 2*time.Second),
		mailboxNoticeMaxWait:      protosettings.DurationOr(s.GetMailboxNoticeMaxWait(), 10*time.Second),
		runnerRequestTimeout:      protosettings.DurationOr(s.GetRunnerRequestTimeout(), 10*time.Second),
	}
}
