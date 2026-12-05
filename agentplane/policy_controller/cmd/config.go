package main

import (
	"errors"
	"fmt"
	"math"
	"os"
	"strings"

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

	maxDatabaseConnections = 100

	minBindingSweepIntervalSeconds = 1
	maxBindingSweepIntervalSeconds = 3600
)

// workloadRegistrationStore selects where workload registrations live. CLEANUP(added 2026-12-05): remove
// with the native WorkloadCredential path once staging runs "database".
type workloadRegistrationStore string

const (
	// kubernetesWorkloadRegistrations keeps registrations in WorkloadCredential custom resources.
	kubernetesWorkloadRegistrations workloadRegistrationStore = "kubernetes"
	// databaseWorkloadRegistrations keeps them in this controller's PostgreSQL database. The first start
	// abandons the native records: their workloads request new registrations.
	databaseWorkloadRegistrations workloadRegistrationStore = "database"
)

// config is the Policy Controller's complete non-secret deployment contract. The required YAML
// file is authored through settings.py; service settings have no environment overrides.
type config struct {
	KubernetesEnabled        bool                                `yaml:"kubernetes_enabled"`
	PolicyNamespace          string                              `yaml:"policy_namespace"`
	SubjectNamespaces        []string                            `yaml:"subject_namespaces"`
	AccountsNamespace        string                              `yaml:"accounts_namespace"`
	MetricsBindAddress       string                              `yaml:"metrics_bind_address"`
	HealthProbeBindAddress   string                              `yaml:"health_probe_bind_address"`
	GRPCTLS                  *peertls.ServerTLSListener          `yaml:"grpc_tls"`
	ReaderServices           []string                            `yaml:"reader_services"`
	WriterServices           []string                            `yaml:"writer_services"`
	PolicyManagerServices    []string                            `yaml:"policy_manager_services"`
	ClaimOwners              map[string]policyrpc.ClaimOwnerKind `yaml:"claim_owners"`
	WorkloadReaderNamespaces map[string][]string                 `yaml:"workload_reader_namespaces"`
	WorkloadWriterNamespaces policyrpc.WorkloadWriterNamespaces  `yaml:"workload_writer_namespaces"`
	WorkloadIssuer           string                              `yaml:"workload_issuer"`
	WorkloadNamespaces       []string                            `yaml:"workload_namespaces"`
	WorkloadRegistrations    workloadRegistrationStore           `yaml:"workload_registrations"`
	// EnvironmentService answers the Sandbox checks. CLEANUP(added 2026-12-05): required once staging sets it;
	// without it the checks read Sandbox custom resources.
	EnvironmentService *environmentService `yaml:"environment_service"`
	// DatabaseMaxConnections bounds the Policy Controller's database pool. Required.
	DatabaseMaxConnections int `yaml:"database_max_connections"`
	// BindingSweepIntervalSeconds bounds the retry interval for expiry and (in Kubernetes mode) owner checks. Required.
	BindingSweepIntervalSeconds int `yaml:"binding_sweep_interval_seconds"`
	// DatabaseURL is the runtime Secret input; it is never in the settings file.
	DatabaseURL string `yaml:"-"`
}

// environmentService is EnvironmentService over mutual TLS with the Policy Controller's SVID.
type environmentService struct {
	Target                string            `yaml:"target"`
	RequestTimeoutSeconds float64           `yaml:"request_timeout_s"`
	TLS                   peertls.ClientTLS `yaml:"tls"`
}

func (e environmentService) validate() error {
	if strings.TrimSpace(e.Target) == "" || !(e.RequestTimeoutSeconds > 0) || math.IsInf(e.RequestTimeoutSeconds, 1) {
		return errors.New("environment_service requires target and a finite positive request_timeout_s")
	}
	if e.TLS.ServerURI != peertls.SandboxControllerURI {
		return fmt.Errorf("environment_service.tls.server_uri must be %q", peertls.SandboxControllerURI)
	}
	if err := e.TLS.ValidateCaller("", peertls.PolicyControllerURI); err != nil {
		return fmt.Errorf("environment_service.tls: %w", err)
	}
	return nil
}

func defaultConfig() config {
	return config{
		KubernetesEnabled: true, MetricsBindAddress: ":8080", HealthProbeBindAddress: ":8081",
		WorkloadRegistrations: kubernetesWorkloadRegistrations,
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
	if c.DatabaseURL == "" {
		return fmt.Errorf("%s is required", databaseURLEnv)
	}
	if c.DatabaseMaxConnections < 1 || c.DatabaseMaxConnections > maxDatabaseConnections {
		return fmt.Errorf("database_max_connections must be between 1 and %d", maxDatabaseConnections)
	}
	if c.BindingSweepIntervalSeconds < minBindingSweepIntervalSeconds || c.BindingSweepIntervalSeconds > maxBindingSweepIntervalSeconds {
		return fmt.Errorf("binding_sweep_interval_seconds must be between %d and %d", minBindingSweepIntervalSeconds, maxBindingSweepIntervalSeconds)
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
	type namespaceSetting struct {
		name       string
		namespaces []string
	}
	namespaces := []namespaceSetting{{"policy_namespace", []string{c.PolicyNamespace}}}
	if c.KubernetesEnabled {
		namespaces = append(
			namespaces,
			namespaceSetting{"subject_namespaces", c.SubjectNamespaces},
			namespaceSetting{"accounts_namespace", []string{c.AccountsNamespace}},
		)
	} else if len(c.SubjectNamespaces) != 0 || c.AccountsNamespace != "" || c.WorkloadIssuer != "" || len(c.WorkloadNamespaces) != 0 {
		return errors.New("Kubernetes settings require kubernetes_enabled")
	}
	for _, setting := range namespaces {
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
	switch c.WorkloadRegistrations {
	case kubernetesWorkloadRegistrations:
	case databaseWorkloadRegistrations:
		if c.WorkloadIssuer == "" {
			return errors.New("database workload_registrations requires workload_issuer")
		}
	default:
		return fmt.Errorf("workload_registrations must be %q or %q", kubernetesWorkloadRegistrations, databaseWorkloadRegistrations)
	}
	for _, callers := range [][]string{c.ReaderServices, c.WriterServices, c.PolicyManagerServices} {
		if err := auth.ValidateServiceCallers(callers); err != nil {
			return fmt.Errorf("invalid PolicyService service allowlist")
		}
	}
	if err := policyrpc.ValidateClaimOwners(c.ClaimOwners); err != nil {
		return err
	}
	if c.EnvironmentService != nil {
		if err := c.EnvironmentService.validate(); err != nil {
			return err
		}
	}
	if err := policyrpc.ValidateWorkloadReaders(c.WorkloadReaderNamespaces, c.WorkloadNamespaces); err != nil {
		return err
	}
	if (len(c.ReaderServices) > 0 || len(c.WriterServices) > 0 || len(c.PolicyManagerServices) > 0 || len(c.ClaimOwners) > 0 || len(c.WorkloadReaderNamespaces) > 0) && c.GRPCTLS.ClientCAFile == "" {
		return errors.New("PolicyService service allowlists require grpc_tls.client_ca_file")
	}
	return nil
}
