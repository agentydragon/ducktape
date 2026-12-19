package app

import (
	"errors"
	"fmt"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/agentydragon/ducktape/agentplane/environments/controlplane"
	"github.com/agentydragon/ducktape/agentplane/identity/auth"
	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	"github.com/agentydragon/ducktape/agentplane/policy/identitycache"
	"github.com/agentydragon/ducktape/agentplane/protosettings"
	"github.com/agentydragon/ducktape/agentplane/session_dispatcher/dispatcher"
	"github.com/agentydragon/ducktape/agentplane/session_dispatcher/dispatcherconfig"
)

const (
	settingPrefix            = "AGENTPLANE_SESSIONS_"
	dispatcherDatabaseURLEnv = settingPrefix + "DISPATCHER_DATABASE_URL"
	identityClaimsEnabled    = "enabled"
)

// config is the settings file (config.proto) plus the database URL, which a Secret supplies through
// AGENTPLANE_SESSIONS_DISPATCHER_DATABASE_URL.
type config struct {
	settings     *dispatcherconfig.Settings
	databaseURL  string
	environments *controlplane.Config
}

func loadConfig() (config, error) {
	path := strings.TrimSpace(os.Getenv(settingPrefix + "CONFIG_FILE"))
	if path == "" {
		return config{}, fmt.Errorf("%s is required", settingPrefix+"CONFIG_FILE")
	}
	settings := &dispatcherconfig.Settings{}
	if err := protosettings.Load(path, settings); err != nil {
		return config{}, protosettings.Redact("Runner Gateway", err)
	}
	c := config{settings: settings, databaseURL: os.Getenv(dispatcherDatabaseURLEnv)}
	if err := c.validate(); err != nil {
		return config{}, err
	}
	if settings.GetEmbedEnvironments() || settings.GetEmbedEnvironmentApiOnly() {
		env, err := controlplane.LoadConfig()
		if err != nil {
			return config{}, fmt.Errorf("embedded Environments: %w", err)
		}
		if err := env.ValidateEmbedded(settings.GetSandboxNamespace()); err != nil {
			return config{}, err
		}
		c.environments = &env
	}
	return c, nil
}

// validate checks what config.proto cannot express: SPIFFE caller grammar, the delegation method table, the
// PolicyService peer and the database URL. Its errors never echo the database URL.
func (c config) validate() error {
	s := c.settings
	if err := auth.ValidateServiceCallers(s.GetDispatcherServiceCallers()); err != nil {
		return fmt.Errorf("dispatcher_service_callers: %w", err)
	}
	if d := s.GetDispatcherServiceDelegation(); d != nil {
		if err := auth.ServiceDelegationFromConfig(d).Validate(); err != nil {
			return fmt.Errorf("dispatcher_service_delegation: %w", err)
		}
		dispatcherMethods := dispatcher.Methods(auth.Rule{})
		for _, method := range d.GetMethods() {
			if _, ok := dispatcherMethods[method]; !ok {
				return fmt.Errorf("dispatcher_service_delegation method %q must belong to SessionDispatcher", method)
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

func (c config) policyService() identitycache.Peer {
	return identitycache.PeerFromConfig(c.settings.GetPolicyService())
}

func (c config) gatewayTLS() *peertls.ClientTLS {
	return peertls.ClientTLSFromConfig(c.settings.GetGatewayTls())
}

func (c config) environmentServiceTarget() string {
	return strings.ReplaceAll(c.settings.GetEnvironmentServiceTarget(), "{namespace}", c.settings.GetSandboxNamespace())
}

// durations resolves each duration setting, an absent one to its default; the claim settings have none.
type durations struct {
	identityClaimSyncInterval, identityClaimTimeout, dispatcherWatchLease time.Duration
	mailboxNoticeQuiet, mailboxNoticeMaxWait, runnerRequestTimeout        time.Duration
}

func (c config) durations() durations {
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

func loadShadowCanary() (*dispatcherconfig.ShadowCanary, error) {
	settings := &dispatcherconfig.ShadowCanary{}
	if err := protosettings.Load(os.Getenv(settingPrefix+"CONFIG_FILE"), settings); err != nil {
		return nil, protosettings.Redact("Environment shadow", err)
	}
	return settings, nil
}
