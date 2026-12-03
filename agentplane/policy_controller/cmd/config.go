package main

import (
	"errors"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/agentydragon/ducktape/agentplane/configfile"
	"github.com/agentydragon/ducktape/agentplane/identity/auth"
	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	policyrpc "github.com/agentydragon/ducktape/agentplane/policy_controller/internal/rpc"
	"k8s.io/apimachinery/pkg/util/validation"
)

const (
	configFileEnv = "AGENTPLANE_POLICY_CONTROLLER_CONFIG_FILE"
	// databaseURLEnv is the runtime Secret input holding the Policy Controller database's URL.
	databaseURLEnv = "AGENTPLANE_POLICY_CONTROLLER_DATABASE_URL"

	identityStoreDatabase = "database"

	maxDatabaseConnections = 100

	minBindingSweepIntervalSeconds = 1
	maxBindingSweepIntervalSeconds = 3600
	maxWatchRecheckIntervalSeconds = 3600
)

// config is the Policy Controller's complete non-secret deployment contract. The required YAML
// file is authored through settings.py; service settings have no environment overrides.
type config struct {
	PolicyNamespace        string                              `yaml:"policy_namespace"`
	SubjectNamespaces      []string                            `yaml:"subject_namespaces"`
	AccountsNamespace      string                              `yaml:"accounts_namespace"`
	MetricsBindAddress     string                              `yaml:"metrics_bind_address"`
	HealthProbeBindAddress string                              `yaml:"health_probe_bind_address"`
	GRPCTLS                *peertls.ServerTLSListener          `yaml:"grpc_tls"`
	ReaderServices         []string                            `yaml:"reader_services"`
	WriterServices         []string                            `yaml:"writer_services"`
	PolicyManagerServices  []string                            `yaml:"policy_manager_services"`
	ClaimOwners            map[string]policyrpc.ClaimOwnerKind `yaml:"claim_owners"`
	WorkloadIssuer         string                              `yaml:"workload_issuer"`
	WorkloadNamespaces     []string                            `yaml:"workload_namespaces"`
	// IdentityStore is retained in rendered config; database is the only accepted value.
	IdentityStore string `yaml:"identity_store"`
	// DatabaseMaxConnections bounds the Policy Controller's database pool. Required.
	DatabaseMaxConnections int `yaml:"database_max_connections"`
	// BindingSweepIntervalSeconds is the leader's retry interval for checking policy owners. Required.
	BindingSweepIntervalSeconds int `yaml:"binding_sweep_interval_seconds"`
	// A missing field retains the previous watch cadence while old configs roll forward.
	WatchRecheckIntervalSeconds int `yaml:"watch_recheck_interval_seconds"`
	// DatabaseURL is the runtime Secret input; it is never in the settings file.
	DatabaseURL string `yaml:"-"`
}

func defaultConfig() config {
	return config{
		MetricsBindAddress: ":8080", HealthProbeBindAddress: ":8081",
		WatchRecheckIntervalSeconds: int(policyrpc.DefaultWatchRecheckInterval / time.Second),
	}
}

func loadConfig() (config, error) {
	path := os.Getenv(configFileEnv)
	if strings.TrimSpace(path) == "" {
		return config{}, fmt.Errorf("%s is required", configFileEnv)
	}
	c := defaultConfig()
	if err := configfile.DecodeKnownFieldsFile(path, &c); err != nil {
		var pathError *os.PathError
		switch {
		case errors.As(err, &pathError):
			return config{}, errors.New("could not read Policy Controller settings file")
		case errors.Is(err, configfile.ErrMultipleDocuments):
			return config{}, errors.New("Policy Controller settings file must contain one YAML document")
		default:
			return config{}, errors.New("invalid Policy Controller settings")
		}
	}
	c.DatabaseURL = os.Getenv(databaseURLEnv)
	return c, c.validate()
}

func (c config) validate() error {
	if c.IdentityStore != identityStoreDatabase {
		return errors.New("identity_store must be database")
	}
	if c.DatabaseURL == "" {
		return fmt.Errorf("%s is required", databaseURLEnv)
	}
	if c.DatabaseMaxConnections < 1 || c.DatabaseMaxConnections > maxDatabaseConnections {
		return fmt.Errorf("database_max_connections must be between 1 and %d", maxDatabaseConnections)
	}
	if c.BindingSweepIntervalSeconds < minBindingSweepIntervalSeconds || c.BindingSweepIntervalSeconds > maxBindingSweepIntervalSeconds {
		return fmt.Errorf("binding_sweep_interval_seconds must be between %d and %d", minBindingSweepIntervalSeconds, maxBindingSweepIntervalSeconds)
	}
	if c.WatchRecheckIntervalSeconds < 1 || c.WatchRecheckIntervalSeconds > maxWatchRecheckIntervalSeconds {
		return fmt.Errorf("watch_recheck_interval_seconds must be between 1 and %d", maxWatchRecheckIntervalSeconds)
	}
	if c.GRPCTLS == nil {
		return errors.New("grpc_tls is required")
	}
	if err := c.GRPCTLS.Validate(); err != nil {
		return fmt.Errorf("grpc_tls: %w", err)
	}
	if c.GRPCTLS.Listen == c.MetricsBindAddress || c.GRPCTLS.Listen == c.HealthProbeBindAddress {
		return errors.New("grpc_tls.listen must differ from metrics and health listeners")
	}
	for _, setting := range []struct {
		name       string
		namespaces []string
	}{
		{"policy_namespace", []string{c.PolicyNamespace}},
		{"subject_namespaces", c.SubjectNamespaces},
		{"accounts_namespace", []string{c.AccountsNamespace}},
	} {
		if len(setting.namespaces) == 0 {
			return fmt.Errorf("%s is required", setting.name)
		}
		for _, namespace := range setting.namespaces {
			if len(validation.IsDNS1123Label(namespace)) > 0 {
				return fmt.Errorf("%s holds an invalid namespace name", setting.name)
			}
		}
	}
	if (c.WorkloadIssuer == "") != (len(c.WorkloadNamespaces) == 0) {
		return errors.New("workload_issuer and workload_namespaces are set together")
	}
	for _, namespace := range c.WorkloadNamespaces {
		if len(validation.IsDNS1123Label(namespace)) > 0 {
			return errors.New("workload_namespaces holds an invalid namespace name")
		}
	}
	for _, callers := range [][]string{c.ReaderServices, c.WriterServices, c.PolicyManagerServices} {
		if err := auth.ValidateServiceCallers(callers); err != nil {
			return fmt.Errorf("invalid PolicyService service allowlist")
		}
	}
	if err := policyrpc.ValidateClaimOwners(c.ClaimOwners); err != nil {
		return err
	}
	if (len(c.ReaderServices) > 0 || len(c.WriterServices) > 0 || len(c.PolicyManagerServices) > 0 || len(c.ClaimOwners) > 0) && c.GRPCTLS.ClientCAFile == "" {
		return errors.New("PolicyService service allowlists require grpc_tls.client_ca_file")
	}
	return nil
}
