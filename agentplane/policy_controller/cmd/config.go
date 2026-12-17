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
	policyrpc "github.com/agentydragon/ducktape/agentplane/policy_controller/internal/rpc"
	"github.com/agentydragon/ducktape/agentplane/policy_controller/policycontrollerconfig"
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
	settings *policycontrollerconfig.Settings
	// kubernetes is Kubernetes mode's settings; nil means API-only.
	kubernetes  *policycontrollerconfig.Kubernetes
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
	c := config{settings: &settings, kubernetes: kubernetesSettings(&settings), databaseURL: os.Getenv(databaseURLEnv)}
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
	// config.proto checks workload_reader_scopes' namespaces but can't check the deprecated ListValue form's:
	// protovalidate-py misreads ListValue items, so cdk8s could not evaluate it.
	return policyrpc.ValidateWorkloadReaders(c.workloadReaderNamespaces(), c.workloadNamespaces())
}

// kubernetesSettings is settings.kubernetes, else one built from the deprecated flat fields unless kubernetes_enabled is
// false; nil means API-only.
// CLEANUP(added 2026-12-17): return settings.kubernetes alone once the flat fields are reserved.
func kubernetesSettings(s *policycontrollerconfig.Settings) *policycontrollerconfig.Kubernetes {
	if k := s.GetKubernetes(); k != nil {
		return k
	}
	if !s.GetKubernetesEnabled() {
		return nil
	}
	k := &policycontrollerconfig.Kubernetes{
		SubjectNamespaces: s.GetSubjectNamespaces(), AccountsNamespace: s.AccountsNamespace,
		EnvironmentService: s.GetEnvironmentService(),
	}
	if s.WorkloadIssuer != nil {
		k.WorkloadIssuance = &policycontrollerconfig.WorkloadIssuance{Issuer: s.WorkloadIssuer, Namespaces: s.GetWorkloadNamespaces()}
	}
	return k
}

// environmentService is the EnvironmentService peer; nil leaves the Sandbox checks Unavailable. The deprecated flat
// environment_service may be set without Kubernetes mode.
// CLEANUP(added 2026-12-17): read c.kubernetes alone once the flat fields are reserved.
func (c config) environmentService() *policycontrollerconfig.EnvironmentServicePeer {
	if c.kubernetes != nil {
		return c.kubernetes.GetEnvironmentService()
	}
	return c.settings.GetEnvironmentService()
}

// workloadNamespaces are the namespaces whose workload registrations this controller issues; empty issues none.
func (c config) workloadNamespaces() []string {
	return c.kubernetes.GetWorkloadIssuance().GetNamespaces()
}

func bindingSweepInterval(s *policycontrollerconfig.Settings) time.Duration {
	return protosettings.Duration(s.GetBindingSweepInterval(), s.GetBindingSweepIntervalSeconds(), time.Second)
}

func environmentRequestTimeout(p *policycontrollerconfig.EnvironmentServicePeer) time.Duration {
	return protosettings.Duration(p.GetRequestTimeout(), p.GetRequestTimeoutS(), time.Second)
}

var claimOwnerKinds = map[policycontrollerconfig.ClaimOwnerKind]policyrpc.ClaimOwnerKind{
	policycontrollerconfig.ClaimOwnerKind_CLAIM_OWNER_KIND_SANDBOX:    policyrpc.ClaimOwnerSandbox,
	policycontrollerconfig.ClaimOwnerKind_CLAIM_OWNER_KIND_SESSION:    policyrpc.ClaimOwnerSession,
	policycontrollerconfig.ClaimOwnerKind_CLAIM_OWNER_KIND_CONNECTION: policyrpc.ClaimOwnerConnection,
}

// claimOwners reads claim_owner_kinds, else the deprecated claim_owners strings.
// CLEANUP(added 2026-12-17): read claim_owner_kinds alone once claim_owners is reserved.
func (c config) claimOwners() map[string]policyrpc.ClaimOwnerKind {
	if kinds := c.settings.GetClaimOwnerKinds(); len(kinds) > 0 {
		owners := make(map[string]policyrpc.ClaimOwnerKind, len(kinds))
		for caller, kind := range kinds {
			owners[caller] = claimOwnerKinds[kind]
		}
		return owners
	}
	owners := make(map[string]policyrpc.ClaimOwnerKind, len(c.settings.GetClaimOwners()))
	for caller, kind := range c.settings.GetClaimOwners() {
		owners[caller] = policyrpc.ClaimOwnerKind(kind)
	}
	return owners
}

// workloadReaderNamespaces reads workload_reader_scopes, else the deprecated ListValue scopes. A non-string item reads
// as "", which no issuer namespace is, so validate rejects it.
// CLEANUP(added 2026-12-17): read workload_reader_scopes alone once workload_reader_namespaces is reserved.
func (c config) workloadReaderNamespaces() map[string][]string {
	if typed := c.settings.GetWorkloadReaderScopes(); len(typed) > 0 {
		scopes := make(map[string][]string, len(typed))
		for caller, namespaces := range typed {
			scopes[caller] = slices.Clone(namespaces.GetNamespaces())
		}
		return scopes
	}
	scopes := make(map[string][]string, len(c.settings.GetWorkloadReaderNamespaces()))
	for caller, namespaces := range c.settings.GetWorkloadReaderNamespaces() {
		// Kept even when empty, so validate refuses an empty scope.
		scopes[caller] = make([]string, 0, len(namespaces.GetValues()))
		for _, namespace := range namespaces.GetValues() {
			scopes[caller] = append(scopes[caller], namespace.GetStringValue())
		}
	}
	return scopes
}

func (c config) workloadWriterNamespaces() policyrpc.WorkloadWriterNamespaces {
	writers := c.settings.GetWorkloadWriterNamespaces()
	return policyrpc.WorkloadWriterNamespaces{
		Sandboxes: writers.GetSandboxController(), Actions: writers.GetActions(), Standing: writers.GetStanding(),
	}
}
