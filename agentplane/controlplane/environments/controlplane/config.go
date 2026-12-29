package controlplane

import (
	"errors"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/environmentsconfig"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/internal/environmentclaims"
	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/internal/serving"
	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	"github.com/agentydragon/ducktape/agentplane/policy/client/identitycache"
	"github.com/agentydragon/ducktape/agentplane/policy/client/identityclaims"
	"github.com/agentydragon/ducktape/agentplane/protosettings"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/durationpb"
)

const configFileEnv = "AGENTPLANE_ENVIRONMENTS_CONFIG_FILE"

// Config is the settings file (config.proto) with its defaults applied, plus the URL of the Sessions
// database, which holds the Environment records.
type Config struct {
	settings    *environmentsconfig.Settings
	databaseURL string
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

// EnvironmentAPI is the management and lifecycle surface of the control plane.
type EnvironmentAPI = serving.API

// LoadControlPlaneConfig reads the Environments settings, which keep their records in the Sessions database.
func LoadControlPlaneConfig(sessions string) (Config, error) {
	path := os.Getenv(configFileEnv)
	if strings.TrimSpace(path) == "" {
		return Config{}, fmt.Errorf("%s is required", configFileEnv)
	}
	settings := &environmentsconfig.Settings{}
	if err := protosettings.Load(path, settings); err != nil {
		return Config{}, fmt.Errorf("decode Environment Controller settings file: %w", err)
	}
	if settings.MetricsBindAddress == nil {
		settings.MetricsBindAddress = proto.String(":8080")
	}
	if settings.HealthProbeBindAddress == nil {
		settings.HealthProbeBindAddress = proto.String(":8081")
	}
	// Older settings files omit these deadlines during a rolling update.
	if settings.RuntimeWatchHeartbeatTimeout == nil {
		settings.RuntimeWatchHeartbeatTimeout = durationpb.New(30 * time.Second)
	}
	if settings.QuiesceTimeout == nil {
		settings.QuiesceTimeout = durationpb.New(30 * time.Second)
	}
	c := Config{settings: settings, databaseURL: sessions}
	if err := validateConfig(c); err != nil {
		return Config{}, err
	}
	return c, nil
}

// validateConfig checks what config.proto cannot express; protosettings.Load has applied the schema's rules.
func validateConfig(c Config) error {
	s := c.settings
	if c.databaseURL == "" {
		return errors.New("record_store needs the Sessions database URL")
	}
	if err := serving.Validate(s.GetEnvironmentService()); err != nil {
		return fmt.Errorf("environment_service: %w", err)
	}
	if err := identitycache.PeerFromConfig(s.GetPolicyService()).Validate(peertls.EnvironmentControllerURI); err != nil {
		return err
	}
	if err := peertls.SecurityFromConfig(s.GetRunnerSecurity()).Validate(); err != nil {
		return fmt.Errorf("runner_security: %w", err)
	}
	gatewayTLS := peertls.ClientTLSFromConfig(s.GetRunnerGatewayTls())
	if err := gatewayTLS.ValidateCaller(peertls.EnvironmentControllerURI); err != nil {
		return fmt.Errorf("runner_gateway caller authentication: %w", err)
	}
	return nil
}

// identityClaimsOwner is the Environment Controller's claim owner: disabled without ever calling dial, otherwise over the
// connection dial returns.
func identityClaimsOwner(
	settings *environmentsconfig.IdentityClaims, dial func() (identityclaims.Claims, error),
) (*environmentclaims.Owner, error) {
	if settings.GetDisabled() != nil {
		return environmentclaims.Disabled(), nil
	}
	enabled := settings.GetEnabled()
	if enabled == nil {
		return nil, errors.New("identity_claims must be enabled or disabled")
	}
	claims, err := dial()
	if err != nil {
		return nil, err
	}
	return environmentclaims.New(claims, enabled.GetRequestTimeout().AsDuration(), enabled.GetSyncInterval().AsDuration())
}

// ValidateControlPlane prevents starting a second controller without environment_service
// or for a different set of workloads than the Dispatcher.
func (c Config) ValidateControlPlane(namespace string) error {
	if c.settings.EnvironmentService == nil {
		return errors.New("Environments needs environment_service")
	}
	if namespace != "" && c.settings.GetNamespace() != namespace {
		return errors.New("Environments namespace must match sandbox_namespace")
	}
	return nil
}
