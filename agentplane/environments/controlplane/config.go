package controlplane

import (
	"errors"
	"fmt"
	"os"
	"strings"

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

// Config is the settings file (config.proto) with its bind-address defaults applied, plus the database URL, which a
// Secret supplies through the environment.
type Config struct {
	settings    *environmentsconfig.Settings
	databaseURL string
	api         chan serving.API
	shared      *PolicyView
}

// PolicyView contains process-owned read feeds, never the controller's RPC credentials.
type PolicyView = serving.PolicyView

// SharePolicy keeps standalone or differently scoped PolicyService peers independent.
func (c *Config) SharePolicy(peer identitycache.Peer, namespace string, view *PolicyView) {
	c.shared = nil
	own := identitycache.PeerFromConfig(c.settings.GetPolicyService())
	if own.Target == peer.Target && own.TLS.ServerURI == peer.TLS.ServerURI &&
		own.TLS.CAFile == peer.TLS.CAFile && namespace == c.settings.GetEnvironmentService().GetPolicyNamespace() {
		c.shared = view
	}
}

// EnvironmentAPI is the management and lifecycle surface of the embedded controller.
type EnvironmentAPI = serving.API

// ShareAPI publishes the handlers once during manager construction. A buffered
// slot lets either startup path fail without blocking the other on shutdown.
func (c *Config) ShareAPI() <-chan EnvironmentAPI {
	c.api = make(chan serving.API, 1)
	return c.api
}

// LoadConfig reads the Environments settings and database secret.
func LoadConfig() (Config, error) {
	return loadConfig(os.Getenv(databaseURLEnv))
}

// LoadEmbeddedConfig accepts the duplicate Secret from older charts only if it agrees.
func LoadEmbeddedConfig(sessions string) (Config, error) {
	if raw, ok := os.LookupEnv(databaseURLEnv); ok && raw != sessions {
		return Config{}, fmt.Errorf("embedded %s must match the Sessions database", databaseURLEnv)
	}
	return loadConfig(sessions)
}

func loadConfig(raw string) (Config, error) {
	path := os.Getenv(configFileEnv)
	if strings.TrimSpace(path) == "" {
		return Config{}, fmt.Errorf("%s is required", configFileEnv)
	}
	settings := &environmentsconfig.Settings{}
	if err := protosettings.Load(path, settings); err != nil {
		return Config{}, fmt.Errorf("decode Sandbox Controller settings file: %w", err)
	}
	if settings.MetricsBindAddress == nil {
		settings.MetricsBindAddress = proto.String(":8080")
	}
	if settings.HealthProbeBindAddress == nil {
		settings.HealthProbeBindAddress = proto.String(":8081")
	}
	c := Config{settings: settings, databaseURL: raw}
	if err := validateConfig(c); err != nil {
		return Config{}, err
	}
	return c, nil
}

// validateConfig checks what config.proto cannot express; protosettings.Load has applied the schema's rules.
func validateConfig(c Config) error {
	s := c.settings
	if c.databaseURL == "" {
		return fmt.Errorf("record_store needs %s", databaseURLEnv)
	}
	if err := serving.Validate(s.GetEnvironmentService()); err != nil {
		return fmt.Errorf("environment_service: %w", err)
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
	if settings.GetDisabled() != nil {
		return sandboxclaims.Disabled(), nil
	}
	enabled := settings.GetEnabled()
	if enabled == nil {
		return nil, errors.New("identity_claims must be enabled or disabled")
	}
	claims, err := dial()
	if err != nil {
		return nil, err
	}
	return sandboxclaims.New(claims, enabled.GetRequestTimeout().AsDuration(), enabled.GetSyncInterval().AsDuration())
}

// ValidateEmbedded prevents starting a second controller without its management
// listener or for a different set of workloads than the host Dispatcher.
func (c Config) ValidateEmbedded(namespace string) error {
	if c.settings.EnvironmentService == nil {
		return errors.New("embedded Environments needs environment_service")
	}
	if !c.settings.GetEnvironmentService().GetSharedListenerOnly() {
		return errors.New("embedded Environments requires shared_listener_only")
	}
	if c.settings.GetNamespace() != namespace {
		return errors.New("embedded Environments namespace must match sandbox_namespace")
	}
	return nil
}
