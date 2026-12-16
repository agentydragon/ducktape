package app

import (
	"errors"
	"fmt"
	"net/url"
	"os"
	"strings"
	"time"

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
	settings    *dispatcherconfig.Settings
	databaseURL string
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

// durations resolves each duration setting from its google.protobuf.Duration field or its deprecated number of seconds.
type durations struct {
	identityClaimSyncInterval, identityClaimTimeout, dispatcherWatchLease time.Duration
	mailboxNoticeQuiet, mailboxNoticeMaxWait, runnerRequestTimeout        time.Duration
}

func (c config) durations() durations {
	s := c.settings
	return durations{
		identityClaimSyncInterval: protosettings.Duration(s.GetIdentityClaimSyncInterval(), time.Duration(s.GetIdentityClaimSyncIntervalSeconds())*time.Second),
		identityClaimTimeout:      protosettings.Duration(s.GetIdentityClaimTimeout(), time.Duration(s.GetIdentityClaimTimeoutSeconds())*time.Second),
		dispatcherWatchLease:      protosettings.Duration(s.GetDispatcherWatchLease(), time.Duration(s.GetDispatcherWatchLeaseSeconds())*time.Second),
		mailboxNoticeQuiet:        protosettings.Duration(s.GetMailboxNoticeQuiet(), time.Duration(s.GetMailboxNoticeQuietSeconds()*float64(time.Second))),
		mailboxNoticeMaxWait:      protosettings.Duration(s.GetMailboxNoticeMaxWait(), time.Duration(s.GetMailboxNoticeMaxWaitSeconds()*float64(time.Second))),
		runnerRequestTimeout:      protosettings.Duration(s.GetRunnerRequestTimeout(), time.Duration(s.GetRunnerRequestTimeoutSeconds())*time.Second),
	}
}
