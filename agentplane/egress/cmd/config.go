package main

import (
	"errors"
	"fmt"
	"math"
	"net/netip"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/agentydragon/ducktape/agentplane/configfile"
	"github.com/agentydragon/ducktape/agentplane/egress/internal/history"
	"github.com/agentydragon/ducktape/agentplane/egress/internal/proxy"
	"github.com/agentydragon/ducktape/agentplane/identity/auth/listener"
	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	"github.com/agentydragon/ducktape/agentplane/policy/identitycache"
)

const (
	configFileEnv  = "AGENTPLANE_EGRESS_CONFIG_FILE"
	databaseURLEnv = "AGENTPLANE_EGRESS_DATABASE_URL"
)

// config is the proxy's complete, non-secret deployment contract. It comes from the required
// YAML file named by configFileEnv. DatabaseURL is supplied separately from a Secret-backed
// environment variable and is deliberately excluded from the file decoder.
//
// The gRPC listener serves rules and health, and the admin API beside them when
// admin_grpc_service_callers lists the exact service SVIDs admitted to its methods.
//
// local_api_server is where kubernetesServiceAccount credentials naming the `local` API server act,
// and the token file holding the proxy's own bearer for it; unset, those credentials are unavailable.
//
// policy_service is where every Identity read goes: workload authentication and the rules watch.
type config struct {
	RulesNamespace                  string             `mapstructure:"rules_namespace"`
	CredentialsNamespace            string             `mapstructure:"credentials_namespace"`
	AllowedServiceAccountNamespaces []string           `mapstructure:"allowed_service_account_namespaces"`
	Forward                         listener.Config    `mapstructure:"forward"`
	IdleTimeoutSeconds              int64              `mapstructure:"idle_timeout_seconds"`
	ReadHeaderTimeoutSeconds        int64              `mapstructure:"read_header_timeout_seconds"`
	Postgres                        *postgresConfig    `mapstructure:"postgres"`
	FeatureGates                    proxy.FeatureGates `mapstructure:"feature_gates"`
	GitHubAuthorTimeoutSeconds      int64              `mapstructure:"github_author_timeout_seconds"`
	GitHubStackPRLookupParallelism  int                `mapstructure:"github_stack_pr_lookup_parallelism"`
	TLSPassthroughTargets           []string           `mapstructure:"tls_passthrough_targets"`
	AdminListenAddress              string             `mapstructure:"admin_listen_address"`
	AdminGRPCServiceCallers         []string           `mapstructure:"admin_grpc_service_callers"`
	CACert                          string             `mapstructure:"ca_cert"`
	CAKey                           string             `mapstructure:"ca_key"`
	UpstreamCAFile                  string             `mapstructure:"upstream_ca_file"`
	Kubeconfig                      string             `mapstructure:"kubeconfig"`
	LogLevels                       map[string]string  `mapstructure:"log_levels"`
	DatabaseURL                     string             `mapstructure:"-"`
	DecisionHistorySize             int                `mapstructure:"decision_history_size"`
	DecisionRetentionDays           int                `mapstructure:"decision_retention_days"`
	DecisionQueueSize               int                `mapstructure:"decision_queue_size"`
	DecisionBatchSize               int                `mapstructure:"decision_batch_size"`
	ExemptNetworks                  []netip.Prefix     `mapstructure:"exempt_networks"`
	LocalAPIServer                  *apiServerConfig   `mapstructure:"local_api_server"`
	PolicyService                   identitycache.Peer `mapstructure:"policy_service"`
}

// apiServerConfig is an API server the proxy impersonates ServiceAccounts on: the host and port
// requests to it name, and the file holding the proxy's bearer for it, read on every use.
type apiServerConfig struct {
	Host      string `mapstructure:"host"`
	Port      int    `mapstructure:"port"`
	TokenFile string `mapstructure:"token_file"`
}

// postgresConfig enables PostgreSQL egress with explicit setup and cancellation limits.
type postgresConfig struct {
	CancelCapacity       int   `mapstructure:"cancel_capacity"`
	CancelWorkers        int   `mapstructure:"cancel_workers"`
	CancelTimeoutSeconds int64 `mapstructure:"cancel_timeout_seconds"`
	SetupTimeoutSeconds  int64 `mapstructure:"setup_timeout_seconds"`
	DrainGraceSeconds    int64 `mapstructure:"drain_grace_seconds"`
}

func defaultConfig() config {
	return config{
		AdminListenAddress: "0.0.0.0:8081", DecisionHistorySize: 200,
		DecisionRetentionDays: 7, DecisionQueueSize: 2000, DecisionBatchSize: 100,
	}
}

func loadConfig() (config, error) {
	path, ok := os.LookupEnv(configFileEnv)
	if !ok || strings.TrimSpace(path) == "" {
		return config{}, fmt.Errorf("%s is required", configFileEnv)
	}
	c := defaultConfig()
	settings, err := configfile.DecodeMapstructureFile(path, &c, configfile.MapstructureOptions{
		IgnoreUnknownFields: true, ForbiddenPaths: []string{"resolve_workloads_via_policy_service", "database_url", "listen_port"},
		ExactFieldNames: true,
	})
	if err != nil {
		return config{}, fmt.Errorf("decode egress settings file: %w", err)
	}
	const maxTimeoutSeconds = math.MaxInt64 / int64(time.Second)
	for _, timeout := range []struct {
		name    string
		seconds int64
	}{
		{"idle_timeout_seconds", c.IdleTimeoutSeconds},
		{"read_header_timeout_seconds", c.ReadHeaderTimeoutSeconds},
	} {
		// Mapstructure accepts floats for integer fields by truncation.
		switch settings[timeout.name].(type) {
		case int, int64:
		default:
			return config{}, fmt.Errorf("%s is required and must be an integer", timeout.name)
		}
		if timeout.seconds < 1 || timeout.seconds > maxTimeoutSeconds {
			return config{}, fmt.Errorf("%s must be between %d and %d", timeout.name, 1, maxTimeoutSeconds)
		}
	}
	if _, present := settings["postgres"]; present && c.Postgres == nil {
		return config{}, errors.New("postgres must be an object when set")
	}
	if c.Postgres != nil {
		value, ok := settings["postgres"].(map[string]any)
		if !ok {
			return config{}, errors.New("postgres must be an object")
		}
		for _, key := range []string{"cancel_capacity", "cancel_workers", "cancel_timeout_seconds", "setup_timeout_seconds", "drain_grace_seconds"} {
			switch value[key].(type) {
			case int, int64:
			default:
				return config{}, fmt.Errorf("postgres.%s is required and must be an integer", key)
			}
		}
		if c.Postgres.CancelCapacity < 1 || c.Postgres.CancelCapacity > 100000 ||
			c.Postgres.CancelWorkers < 1 || c.Postgres.CancelWorkers > 32 || c.Postgres.CancelWorkers > c.Postgres.CancelCapacity ||
			c.Postgres.CancelTimeoutSeconds < 1 || c.Postgres.CancelTimeoutSeconds > maxTimeoutSeconds ||
			c.Postgres.SetupTimeoutSeconds < 1 || c.Postgres.SetupTimeoutSeconds > maxTimeoutSeconds ||
			c.Postgres.DrainGraceSeconds < 1 || c.Postgres.DrainGraceSeconds > maxTimeoutSeconds {
			return config{}, errors.New("postgres capacity or timeout out of range")
		}
	}
	if v, present := settings["github_author_timeout_seconds"]; present {
		switch v.(type) {
		case int, int64:
		default:
			return config{}, errors.New("github_author_timeout_seconds must be an integer")
		}
		if c.GitHubAuthorTimeoutSeconds < 1 || c.GitHubAuthorTimeoutSeconds > maxTimeoutSeconds {
			return config{}, errors.New("github_author_timeout_seconds out of range")
		}
	}
	const parallelismKey = "github_stack_pr_lookup_parallelism"
	v, present := settings[parallelismKey]
	if !present && c.FeatureGates.GitHubAPI {
		return config{}, fmt.Errorf("%s is required when enabling the GitHub API gate", parallelismKey)
	}
	if present {
		switch v.(type) {
		case int, int64:
		default:
			return config{}, fmt.Errorf("%s must be an integer", parallelismKey)
		}
		if c.GitHubStackPRLookupParallelism < 1 || c.GitHubStackPRLookupParallelism > 16 {
			return config{}, fmt.Errorf("%s must be between 1 and 16", parallelismKey)
		}
	}
	c.DatabaseURL = os.Getenv(databaseURLEnv)
	if err := c.validate(); err != nil {
		return config{}, err
	}
	return c, nil
}

// bounded is an integer setting and the inclusive range it must fall in.
type bounded struct {
	name          string
	value, lo, hi int
}

func (c *config) validate() error {
	for _, required := range []struct{ name, value string }{
		{"rules_namespace", c.RulesNamespace},
		{"credentials_namespace", c.CredentialsNamespace},
		{"ca_cert", c.CACert},
		{"ca_key", c.CAKey},
		{"database_url", c.DatabaseURL},
	} {
		if strings.TrimSpace(required.value) == "" {
			return fmt.Errorf("%s is required", required.name)
		}
	}
	if len(c.AllowedServiceAccountNamespaces) == 0 || slices.Contains(c.AllowedServiceAccountNamespaces, "") {
		return errors.New("allowed_service_account_namespaces must list at least one namespace, none of them empty")
	}
	if err := c.Forward.Validate(); err != nil {
		return fmt.Errorf("forward listener: %w", err)
	}
	for _, limit := range []bounded{
		{"decision_history_size", c.DecisionHistorySize, 1, history.MaxCapacity},
		{"decision_retention_days", c.DecisionRetentionDays, 1, 365},
		{"decision_queue_size", c.DecisionQueueSize, 1, 100000},
		{"decision_batch_size", c.DecisionBatchSize, 1, 1000},
	} {
		if limit.value < limit.lo || limit.value > limit.hi {
			return fmt.Errorf("%s must be between %d and %d", limit.name, limit.lo, limit.hi)
		}
	}
	if err := c.validateAdminGRPC(); err != nil {
		return err
	}
	if server := c.LocalAPIServer; server != nil &&
		(server.Host == "" || server.TokenFile == "" || server.Port < 1 || server.Port > 65535) {
		return errors.New("local_api_server needs a host, a port between 1 and 65535 and a token_file")
	}
	if err := c.PolicyService.Validate(peertls.EgressProxyURI); err != nil {
		return err
	}
	for logger, level := range c.LogLevels {
		if logger != "root" {
			return errors.New(`log_levels may only name "root"`)
		}
		if _, err := logLevel(level); err != nil {
			return err
		}
	}
	return nil
}
