package main

import (
	"errors"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/agentydragon/ducktape/agentplane/environments/environmentsconfig"
	"github.com/agentydragon/ducktape/agentplane/environments/internal/sandboxclaims"
	"github.com/agentydragon/ducktape/agentplane/environments/internal/serving"
	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	"github.com/agentydragon/ducktape/agentplane/policy/identitycache"
	"github.com/agentydragon/ducktape/agentplane/policy/identityclaims"
	"github.com/agentydragon/ducktape/agentplane/protosettings"
	"google.golang.org/protobuf/proto"
)

const (
	configFileEnv = "AGENTPLANE_ENVIRONMENTS_CONFIG_FILE"
	// databaseURLEnv is the runtime Secret input holding the Environments database's URL.
	databaseURLEnv = "AGENTPLANE_ENVIRONMENTS_DATABASE_URL"
)

// config is the settings file (config.proto) with its bind-address defaults applied, plus the database URL, which a
// Secret supplies through the environment.
type config struct {
	settings    *environmentsconfig.Settings
	databaseURL string
}

func loadConfig() (config, error) {
	path := os.Getenv(configFileEnv)
	if strings.TrimSpace(path) == "" {
		return config{}, fmt.Errorf("%s is required", configFileEnv)
	}
	settings := &environmentsconfig.Settings{}
	if err := protosettings.Load(path, settings); err != nil {
		return config{}, fmt.Errorf("decode Sandbox Controller settings file: %w", err)
	}
	if settings.MetricsBindAddress == nil {
		settings.MetricsBindAddress = proto.String(":8080")
	}
	if settings.HealthProbeBindAddress == nil {
		settings.HealthProbeBindAddress = proto.String(":8081")
	}
	c := config{settings: settings, databaseURL: os.Getenv(databaseURLEnv)}
	if err := validateConfig(c); err != nil {
		return config{}, err
	}
	return c, nil
}

// validateConfig checks what config.proto cannot express; protosettings.Load has applied the schema's rules.
func validateConfig(c config) error {
	s := c.settings
	if c.databaseURL == "" {
		return fmt.Errorf("record_store needs %s", databaseURLEnv)
	}
	if s.EnvironmentService != nil {
		if err := serving.Validate(s.GetEnvironmentService()); err != nil {
			return fmt.Errorf("environment_service: %w", err)
		}
	}
	if err := identitycache.PeerFromConfig(s.GetPolicyService()).Validate(peertls.SandboxControllerURI); err != nil {
		return err
	}
	if err := peertls.SecurityFromConfig(s.GetRunnerSecurity()).Validate(); err != nil {
		return fmt.Errorf("runner_security: %w", err)
	}
	gatewayTLS := peertls.ClientTLSFromConfig(s.GetRunnerGatewayTls())
	if err := gatewayTLS.ValidateCaller(peertls.SandboxControllerURI); err != nil {
		return fmt.Errorf("runner_gateway caller authentication: %w", err)
	}
	return nil
}

// identityClaimsOwner is the Sandbox Controller's claim owner: disabled without ever calling dial, otherwise over the
// connection dial returns.
func identityClaimsOwner(
	settings *environmentsconfig.IdentityClaims, dial func() (identityclaims.Claims, error),
) (*sandboxclaims.Owner, error) {
	requestTimeout, syncInterval, enabled, err := identityClaimsLimits(settings)
	if err != nil {
		return nil, err
	}
	if !enabled {
		return sandboxclaims.Disabled(), nil
	}
	claims, err := dial()
	if err != nil {
		return nil, err
	}
	return sandboxclaims.New(claims, requestTimeout, syncInterval)
}

// identityClaimsLimits reads the enabled/disabled oneof, else the deprecated mode string and its flat limits.
// CLEANUP(added 2026-12-17): read the oneof alone once mode is reserved.
func identityClaimsLimits(settings *environmentsconfig.IdentityClaims) (requestTimeout, syncInterval time.Duration, enabled bool, err error) {
	switch {
	case settings.GetEnabled() != nil:
		return settings.GetEnabled().GetRequestTimeout().AsDuration(), settings.GetEnabled().GetSyncInterval().AsDuration(), true, nil
	case settings.GetDisabled() != nil || settings.GetMode() == "disabled":
		return 0, 0, false, nil
	case settings.GetMode() == "enabled":
		return protosettings.Duration(settings.GetRequestTimeout(), settings.GetRequestTimeoutS(), time.Second),
			protosettings.Duration(settings.GetSyncInterval(), settings.GetSyncIntervalS(), time.Second), true, nil
	default:
		return 0, 0, false, errors.New("identity_claims must be enabled or disabled")
	}
}
