// Package serving composes EnvironmentService independently of leader-only reconciliation.
package serving

import (
	"errors"
	"fmt"
	"slices"

	"github.com/agentydragon/ducktape/agentplane/environments/internal/resourcemetrics"
	environmentpb "github.com/agentydragon/ducktape/agentplane/environments/v1"
	"github.com/agentydragon/ducktape/agentplane/identity/auth"
	"github.com/agentydragon/ducktape/agentplane/identity/auth/listener"
	"github.com/agentydragon/ducktape/agentplane/sandboxes/runtimeconfig"
)

// Config is opt-in until the accepting Controller image is pinned before deployment settings.
type Config struct {
	RPC                   listener.Config               `mapstructure:"rpc"`
	PolicyNamespace       string                        `mapstructure:"policy_namespace"`
	ServiceReaders        []string                      `mapstructure:"service_readers"`
	ServiceManagers       []string                      `mapstructure:"service_managers"`
	ServiceLaunchers      []string                      `mapstructure:"service_launchers"`
	ServiceOperators      []string                      `mapstructure:"service_operators"`
	ActionsServiceMethods []string                      `mapstructure:"actions_service_methods"`
	WakeServiceCallers    []string                      `mapstructure:"wake_service_callers"`
	WakeExecutors         []string                      `mapstructure:"wake_executors"`
	ServiceDelegation     *auth.ServiceDelegationConfig `mapstructure:"service_delegation"`
	ResourceMetrics       *resourcemetrics.Config       `mapstructure:"resource_metrics"`
	RuntimeProxy          *RuntimeProxyConfig           `mapstructure:"runtime_proxy"`
	RuntimeCatalog        runtimeconfig.Catalog         `mapstructure:"runtime_catalog"`
	// TemplateWriters read and write templates through the template RPCs; they need the record store.
	TemplateWriters []string `mapstructure:"template_writers"`
}

func (c Config) Validate() error {
	if c.PolicyNamespace == "" {
		return errors.New("policy_namespace is required")
	}
	if c.ResourceMetrics != nil {
		if err := c.ResourceMetrics.Validate(); err != nil {
			return fmt.Errorf("resource_metrics: %w", err)
		}
	}
	if c.RuntimeProxy != nil {
		if err := c.RuntimeProxy.Validate(); err != nil {
			return fmt.Errorf("runtime_proxy: %w", err)
		}
	}
	if err := c.RPC.Validate(); err != nil {
		return fmt.Errorf("rpc: %w", err)
	}
	for _, callers := range [][]string{c.ServiceReaders, c.ServiceManagers, c.ServiceLaunchers, c.ServiceOperators, c.WakeServiceCallers, c.WakeExecutors, c.TemplateWriters} {
		if err := auth.ValidateServiceCallers(callers); err != nil {
			return err
		}
	}
	seenActionMethods := map[string]struct{}{}
	for _, method := range c.ActionsServiceMethods {
		if method != environmentpb.EnvironmentService_ListEnvironments_FullMethodName &&
			method != environmentpb.EnvironmentService_GetEnvironment_FullMethodName &&
			method != environmentpb.EnvironmentService_ResumeEnvironment_FullMethodName {
			return fmt.Errorf("actions_service_methods method %q is not supported", method)
		}
		if _, duplicate := seenActionMethods[method]; duplicate {
			return fmt.Errorf("actions_service_methods repeats %q", method)
		}
		seenActionMethods[method] = struct{}{}
	}
	if d := c.ServiceDelegation; d != nil {
		if err := d.Validate(); err != nil {
			return fmt.Errorf("service_delegation: %w", err)
		}
		allowed := []string{
			environmentpb.EnvironmentService_ListEnvironments_FullMethodName,
			environmentpb.EnvironmentService_WatchEnvironments_FullMethodName,
			environmentpb.EnvironmentService_GetEnvironment_FullMethodName,
			environmentpb.EnvironmentService_WatchEnvironment_FullMethodName,
			environmentpb.EnvironmentService_ResumeEnvironment_FullMethodName,
		}
		for _, method := range d.Methods {
			if !slices.Contains(allowed, method) {
				return fmt.Errorf("service_delegation method %q is not delegatable", method)
			}
		}
		for _, actor := range d.Actors {
			if actor.ConnectionProvenance {
				return errors.New("EnvironmentService delegation requires Action provenance")
			}
		}
	}

	return nil
}
