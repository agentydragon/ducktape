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
		s.GetReaderServices(), s.GetWriterServices(), s.GetPolicyManagerServices(), slices.Sorted(maps.Keys(s.GetClaimOwners())),
	} {
		if err := auth.ValidateServiceCallers(callers); err != nil {
			return errors.New("invalid PolicyService service allowlist")
		}
	}
	// A CEL rule can't state this: protovalidate-py misreads ListValue items, so cdk8s could not evaluate it.
	return policyrpc.ValidateWorkloadReaders(c.workloadReaderNamespaces(), s.GetWorkloadNamespaces())
}

func bindingSweepInterval(s *policycontrollerconfig.Settings) time.Duration {
	return protosettings.Duration(s.GetBindingSweepInterval(), time.Duration(s.GetBindingSweepIntervalSeconds())*time.Second)
}

func environmentRequestTimeout(p *policycontrollerconfig.EnvironmentServicePeer) time.Duration {
	return protosettings.Duration(p.GetRequestTimeout(), time.Duration(p.GetRequestTimeoutS()*float64(time.Second)))
}

func (c config) claimOwners() map[string]policyrpc.ClaimOwnerKind {
	owners := make(map[string]policyrpc.ClaimOwnerKind, len(c.settings.GetClaimOwners()))
	for caller, kind := range c.settings.GetClaimOwners() {
		owners[caller] = policyrpc.ClaimOwnerKind(kind)
	}
	return owners
}

// workloadReaderNamespaces reads the ListValue scopes. A non-string item reads as "", which no issuer namespace is, so
// validate rejects it.
func (c config) workloadReaderNamespaces() map[string][]string {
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
