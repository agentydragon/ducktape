package main

import (
	"errors"
	"fmt"
	"maps"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/agentydragon/ducktape/agentplane/identity/auth"
	policyrpc "github.com/agentydragon/ducktape/agentplane/policy/internal/rpc"
	"github.com/agentydragon/ducktape/agentplane/policy/policycontrollerconfig"
	"github.com/agentydragon/ducktape/agentplane/protosettings"
)

const (
	configFileEnv = "AGENTPLANE_POLICY_CONTROLLER_CONFIG_FILE"
	// databaseURLEnv is the runtime Secret input holding the Policy Controller database's URL.
	databaseURLEnv = "AGENTPLANE_POLICY_CONTROLLER_DATABASE_URL"
)

// config is the settings file (config.proto) plus the database URL, which a Secret supplies. Service settings have no
// environment overrides.
type config struct {
	settings    *policycontrollerconfig.Settings
	databaseURL string
}

func loadConfig() (config, error) {
	path := os.Getenv(configFileEnv)
	if strings.TrimSpace(path) == "" {
		return config{}, fmt.Errorf("%s is required", configFileEnv)
	}
	var settings policycontrollerconfig.Settings
	// Decoding errors can echo file contents, so they are redacted; rule violations name only fields and rules.
	if err := protosettings.Decode(path, &settings); err != nil {
		return config{}, protosettings.Redact("Policy Controller", err)
	}
	if err := protosettings.Validate(&settings); err != nil {
		return config{}, err
	}
	c := config{settings: &settings, databaseURL: os.Getenv(databaseURLEnv)}
	return c, c.validate()
}

// validate holds the rules config.proto can't state: service SPIFFE identities, workload reader scopes and the
// Secret-backed database URL.
func (c config) validate() error {
	if c.databaseURL == "" {
		return fmt.Errorf("%s is required", databaseURLEnv)
	}
	s := c.settings
	for _, callers := range [][]string{
		s.GetReaderServices(), s.GetWriterServices(), s.GetPolicyManagerServices(), slices.Sorted(maps.Keys(c.claimOwners())),
	} {
		if err := auth.ValidateServiceCallers(callers); err != nil {
			return errors.New("invalid PolicyService service allowlist")
		}
	}
	if direct := c.directServiceMethods(); direct != nil {
		if len(s.GetReaderServices()) != 0 || len(s.GetWriterServices()) != 0 || len(s.GetPolicyManagerServices()) != 0 {
			return errors.New("service_caller_methods cannot be combined with the legacy PolicyService caller lists")
		}
		if err := direct.Validate(); err != nil {
			return fmt.Errorf("service_caller_methods: %w", err)
		}
	}
	if d := s.GetServiceDelegation(); d != nil {
		if err := auth.ServiceDelegationFromConfig(d).Validate(); err != nil {
			return fmt.Errorf("service_delegation: %w", err)
		}
	}
	// config.proto checks workload_reader_scopes' namespaces; this also checks its callers' SPIFFE IDs.
	return policyrpc.ValidateWorkloadReaders(c.workloadReaderNamespaces(), c.workloadNamespaces())
}

func (c config) directServiceMethods() policyrpc.DirectServiceMethods {
	settings := c.settings.GetServiceCallerMethods()
	if settings == nil {
		return nil
	}
	direct := make(policyrpc.DirectServiceMethods, len(settings.GetCallers()))
	for caller, grant := range settings.GetCallers() {
		direct[caller] = grant.GetMethods()
	}
	return direct
}

// environmentService is the EnvironmentService peer; nil (API-only) leaves the Environment checks Unavailable.
func (c config) environmentService() *policycontrollerconfig.EnvironmentServicePeer {
	return c.settings.GetKubernetes().GetEnvironmentService()
}

// workloadNamespaces are the namespaces whose workload registrations this controller issues; empty issues none.
func (c config) workloadNamespaces() []string {
	return c.settings.GetKubernetes().GetWorkloadIssuance().GetNamespaces()
}

func bindingSweepInterval(s *policycontrollerconfig.Settings) time.Duration {
	return s.GetBindingSweepInterval().AsDuration()
}

func environmentRequestTimeout(p *policycontrollerconfig.EnvironmentServicePeer) time.Duration {
	return p.GetRequestTimeout().AsDuration()
}

var claimOwnerKinds = map[policycontrollerconfig.ClaimOwnerKind]policyrpc.ClaimOwnerKind{
	policycontrollerconfig.ClaimOwnerKind_CLAIM_OWNER_KIND_ENVIRONMENT: policyrpc.ClaimOwnerEnvironment,
	policycontrollerconfig.ClaimOwnerKind_CLAIM_OWNER_KIND_SESSION:     policyrpc.ClaimOwnerSession,
	policycontrollerconfig.ClaimOwnerKind_CLAIM_OWNER_KIND_CONNECTION:  policyrpc.ClaimOwnerConnection,
}

func (c config) claimOwners() map[string]policyrpc.ClaimOwnerKind {
	kinds := c.settings.GetClaimOwnerKinds()
	owners := make(map[string]policyrpc.ClaimOwnerKind, len(kinds))
	for caller, kind := range kinds {
		owners[caller] = claimOwnerKinds[kind]
	}
	return owners
}

// workloadReaderNamespaces is workload_reader_scopes as namespace lists.
func (c config) workloadReaderNamespaces() map[string][]string {
	scopes := make(map[string][]string, len(c.settings.GetWorkloadReaderScopes()))
	for caller, namespaces := range c.settings.GetWorkloadReaderScopes() {
		scopes[caller] = slices.Clone(namespaces.GetNamespaces())
	}
	return scopes
}

func (c config) workloadWriterNamespaces() policyrpc.WorkloadWriterNamespaces {
	writers := c.settings.GetWorkloadWriterNamespaces()
	return policyrpc.WorkloadWriterNamespaces{
		Environments: writers.GetEnvironmentController(), Actions: writers.GetActions(), Standing: writers.GetStanding(),
	}
}
