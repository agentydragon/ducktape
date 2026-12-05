package main

import (
	"errors"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/agentydragon/ducktape/agentplane/configfile"
	"github.com/agentydragon/ducktape/agentplane/environments/internal/sandboxclaims"
	"github.com/agentydragon/ducktape/agentplane/environments/internal/serving"
	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	"github.com/agentydragon/ducktape/agentplane/policy/identitycache"
	"github.com/agentydragon/ducktape/agentplane/policy/identityclaims"
)

const (
	configFileEnv = "AGENTPLANE_ENVIRONMENTS_CONFIG_FILE"
	// databaseURLEnv is the runtime Secret input holding the Environments database's URL, for record_store.
	databaseURLEnv = "AGENTPLANE_ENVIRONMENTS_DATABASE_URL"

	maxDatabaseConnections = 100
)

// config is the Sandbox Controller's deployment contract. Keep its YAML keys in sync with settings.py,
// which renders the Deployment's required settings file.
type config struct {
	// PolicyServiceWorkloadWriter is ignored: registrations always go through PolicyService. CLEANUP(added
	// 2026-12-05): remove once the manifests stop setting `policy_service_workload_writer`.
	PolicyServiceWorkloadWriter bool            `mapstructure:"policy_service_workload_writer"`
	EnvironmentService          *serving.Config `mapstructure:"environment_service"`
	// PolicyService supplies the reconciler's and EnvironmentService's Identities through PolicyService.WatchIdentities.
	PolicyService          identitycache.Peer `mapstructure:"policy_service"`
	RunnerGatewayTLS       *peertls.ClientTLS `mapstructure:"runner_gateway_tls"`
	RunnerSecurity         peertls.Security   `mapstructure:"runner_security"`
	Namespace              string             `mapstructure:"namespace"`
	MetricsBindAddress     string             `mapstructure:"metrics_bind_address"`
	HealthProbeBindAddress string             `mapstructure:"health_probe_bind_address"`
	RunnerGatewayTarget    string             `mapstructure:"runner_gateway_target"`
	RunnerGatewayTokenFile string             `mapstructure:"runner_gateway_token_file"`
	// IdentityClaims turns the Sandboxes' claims on their Identities on or off; required.
	IdentityClaims identityClaimsConfig `mapstructure:"identity_claims"`
	// RecordStore turns on the Environments database, which copies every Sandbox record in Namespace while the
	// custom resources stay the authority, or holds the records itself. Enabled only after the accepting image is
	// pinned.
	RecordStore *recordStoreConfig `mapstructure:"record_store"`
	// DatabaseURL is the runtime Secret input for RecordStore; it is never in the settings file.
	DatabaseURL string `mapstructure:"-"`
}

// recordStoreConfig is the `record_store` block. The connection limit is required, and so is the sweep interval
// unless the rows are authoritative; serve_reads and authoritative default to off.
type recordStoreConfig struct {
	DatabaseMaxConnections int `mapstructure:"database_max_connections"`
	// SweepIntervalSeconds is the period of the mirror's sweep, which drops rows of Sandboxes deleted while no replica
	// led. Authoritative rows have no mirror and take none.
	SweepIntervalSeconds int `mapstructure:"sweep_interval_s"`
	// ServeReads answers EnvironmentService Get, List and Watch from the rows instead of the API server.
	ServeReads bool `mapstructure:"serve_reads"`
	// Authoritative makes the rows the Sandbox records: the controller, EnvironmentService and resume read and write
	// them, and nothing reads or copies the custom resources.
	Authoritative bool `mapstructure:"authoritative"`
}

// validateRecordStore requires the database URL exactly when the block is present, a service to serve reads, and the
// block for template writers.
func (c config) validateRecordStore() error {
	if c.RecordStore == nil {
		if c.DatabaseURL != "" {
			return fmt.Errorf("%s is set without record_store", databaseURLEnv)
		}
		if c.EnvironmentService != nil && len(c.EnvironmentService.TemplateWriters) != 0 {
			return errors.New("environment_service.template_writers needs record_store")
		}
		return nil
	}
	if c.DatabaseURL == "" {
		return fmt.Errorf("record_store needs %s", databaseURLEnv)
	}
	if c.RecordStore.DatabaseMaxConnections < 1 || c.RecordStore.DatabaseMaxConnections > maxDatabaseConnections {
		return fmt.Errorf("record_store.database_max_connections must be between 1 and %d", maxDatabaseConnections)
	}
	switch {
	case c.RecordStore.Authoritative && c.RecordStore.SweepIntervalSeconds != 0:
		return errors.New("record_store.sweep_interval_s is for the mirror, which authoritative rows turn off")
	case !c.RecordStore.Authoritative && c.RecordStore.SweepIntervalSeconds <= 0:
		return errors.New("record_store.sweep_interval_s must be positive")
	}
	if c.RecordStore.ServeReads && c.EnvironmentService == nil {
		return errors.New("record_store.serve_reads needs environment_service")
	}
	if c.RecordStore.Authoritative && !c.RecordStore.ServeReads {
		return errors.New("record_store.authoritative needs serve_reads")
	}
	return nil
}

// Identity claims modes.
const (
	identityClaimsEnabled  = "enabled"
	identityClaimsDisabled = "disabled"
)

// identityClaimsConfig is the `identity_claims` block. Disabled makes no claim call at all and takes no limits;
// enabled takes both. A partial block is refused.
type identityClaimsConfig struct {
	Mode string `mapstructure:"mode"`
	// RequestTimeoutSeconds bounds each claim call and a whole sync.
	RequestTimeoutSeconds int `mapstructure:"request_timeout_s"`
	// SyncIntervalSeconds is the period of the claim sync that repairs drift.
	SyncIntervalSeconds int `mapstructure:"sync_interval_s"`
}

func (c identityClaimsConfig) validate() error {
	switch c.Mode {
	case identityClaimsEnabled:
		if c.RequestTimeoutSeconds <= 0 || c.SyncIntervalSeconds <= 0 {
			return errors.New("identity_claims: enabled needs positive request_timeout_s and sync_interval_s")
		}
	case identityClaimsDisabled:
		if c.RequestTimeoutSeconds != 0 || c.SyncIntervalSeconds != 0 {
			return errors.New("identity_claims: disabled takes no request_timeout_s or sync_interval_s")
		}
	default:
		return fmt.Errorf("identity_claims.mode must be %q or %q, got %q", identityClaimsEnabled, identityClaimsDisabled, c.Mode)
	}
	return nil
}

// owner is the Sandbox Controller's claim owner: disabled without ever calling dial, otherwise over the connection
// dial returns.
func (c identityClaimsConfig) owner(dial func() (identityclaims.Claims, error)) (*sandboxclaims.Owner, error) {
	if c.Mode == identityClaimsDisabled {
		return sandboxclaims.Disabled(), nil
	}
	claims, err := dial()
	if err != nil {
		return nil, err
	}
	return sandboxclaims.New(claims, time.Duration(c.RequestTimeoutSeconds)*time.Second, time.Duration(c.SyncIntervalSeconds)*time.Second)
}

func defaultConfig() config {
	return config{MetricsBindAddress: ":8080", HealthProbeBindAddress: ":8081"}
}

func loadConfig() (config, error) {
	path := os.Getenv(configFileEnv)
	if strings.TrimSpace(path) == "" {
		return config{}, fmt.Errorf("%s is required", configFileEnv)
	}
	c := defaultConfig()
	if _, err := configfile.DecodeMapstructureFile(path, &c, configfile.MapstructureOptions{
		ExactFieldNames: true,
	}); err != nil {
		return config{}, fmt.Errorf("decode Sandbox Controller settings file: %w", err)
	}
	if c.EnvironmentService != nil {
		c.EnvironmentService.RuntimeCatalog.Models.NormalizeHarnessNames()
	}
	c.DatabaseURL = os.Getenv(databaseURLEnv)
	if err := c.validate(); err != nil {
		return config{}, err
	}
	return c, nil
}

func (c config) validate() error {
	if c.EnvironmentService != nil {
		if err := c.EnvironmentService.Validate(); err != nil {
			return fmt.Errorf("environment_service: %w", err)
		}
	}
	if err := c.PolicyService.Validate(peertls.SandboxControllerURI); err != nil {
		return err
	}
	if err := c.IdentityClaims.validate(); err != nil {
		return err
	}
	if err := c.validateRecordStore(); err != nil {
		return err
	}
	if err := c.RunnerSecurity.Validate(); err != nil {
		return fmt.Errorf("runner_security: %w", err)
	}
	if err := c.RunnerGatewayTLS.ValidateCaller(c.RunnerGatewayTokenFile, peertls.SandboxControllerURI); err != nil {
		return fmt.Errorf("runner_gateway caller authentication: %w", err)
	}
	for _, required := range []struct{ name, value string }{
		{"namespace", c.Namespace},
		{"metrics_bind_address", c.MetricsBindAddress},
		{"health_probe_bind_address", c.HealthProbeBindAddress},
		{"runner_gateway_target", c.RunnerGatewayTarget},
	} {
		if strings.TrimSpace(required.value) == "" {
			return fmt.Errorf("%s is required", required.name)
		}
	}
	return nil
}
