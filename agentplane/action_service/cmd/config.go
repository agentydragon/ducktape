package main

import (
	"errors"
	"fmt"
	"maps"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/agentydragon/ducktape/agentplane/action_service/actionconfig"
	"github.com/agentydragon/ducktape/agentplane/action_service/internal/admission/catalog"
	"github.com/agentydragon/ducktape/agentplane/action_service/internal/linkage"
	"github.com/agentydragon/ducktape/agentplane/action_service/internal/mcpexec"
	"github.com/agentydragon/ducktape/agentplane/action_service/internal/push"
	"github.com/agentydragon/ducktape/agentplane/action_service/internal/worker"
	"github.com/agentydragon/ducktape/agentplane/identity/auth"
	"github.com/agentydragon/ducktape/agentplane/identity/operator"
	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	"github.com/agentydragon/ducktape/agentplane/policy/client/identitycache"
	"github.com/agentydragon/ducktape/agentplane/protosettings"
)

const (
	settingPrefix        = "AGENTPLANE_ACTIONS_"
	databaseURLSecretEnv = settingPrefix + "DATABASE_URL"
	webPushPrivateKeyEnv = settingPrefix + "WEB_PUSH__PRIVATE_KEY_PEM"
)

// config is the settings file (config.proto), the catalog derived from it, and the Secrets the file never holds, each
// read from its own environment variable.
type config struct {
	// settings has each MCP server's client_id_file read into its client_id.
	settings          *actionconfig.Settings
	databaseURL       string
	webPushPrivateKey string
	// actionGroups is the catalog the settings describe, with each Action's input schema compiled.
	actionGroups *catalog.Catalog
}

func loadConfig() (config, error) {
	path := os.Getenv(settingPrefix + "CONFIG_FILE")
	if path == "" {
		return config{}, errors.New("AGENTPLANE_ACTIONS_CONFIG_FILE is required")
	}
	var settings actionconfig.Settings
	if err := protosettings.Decode(path, &settings, (&actionconfig.Executor{}).ProtoReflect().Descriptor().FullName()); err != nil {
		return config{}, protosettings.Redact("Action Service", err)
	}
	// Violations name fields and rules, never values.
	if err := protosettings.Validate(&settings); err != nil {
		return config{}, err
	}
	for _, key := range slices.Sorted(maps.Keys(settings.GetMcpServers())) {
		server := settings.GetMcpServers()[key]
		if server.ClientIdFile == nil {
			continue
		}
		contents, err := os.ReadFile(server.GetClientIdFile())
		if err != nil {
			return config{}, fmt.Errorf("mcp_servers.%s: could not read client_id_file", key)
		}
		clientID := strings.TrimSpace(string(contents))
		if clientID == "" {
			return config{}, fmt.Errorf("mcp_servers.%s: client_id_file is empty", key)
		}
		server.ClientId = &clientID
		server.ClientIdFile = nil
	}
	c := config{
		settings: &settings, databaseURL: os.Getenv(databaseURLSecretEnv), webPushPrivateKey: os.Getenv(webPushPrivateKeyEnv),
	}
	var err error
	// The catalog compiles its Action input schemas within the pattern budget the settings give.
	if c.actionGroups, err = catalog.New(settings.GetActionGroups(), settings.GetExecutionProfiles()); err != nil {
		return config{}, fmt.Errorf("action_groups: %w", err)
	}
	if err := c.validate(); err != nil {
		return config{}, err
	}
	return c, nil
}

func (c *config) argumentPatternBudget() time.Duration {
	if budget := c.settings.GetArgumentPatternBudget(); budget != nil {
		return budget.AsDuration()
	}
	return time.Second
}

func (c *config) workerTiming() worker.Timing {
	w := c.settings.GetWorkerTiming()
	return worker.Timing{
		Lease:                 w.GetLease().AsDuration(),
		Sweep:                 w.GetSweep().AsDuration(),
		ExecutorHeartbeat:     w.GetExecutorHeartbeat().AsDuration(),
		ExecutorHealthTimeout: w.GetExecutorHealthTimeout().AsDuration(),
		Drain:                 w.GetDrain().AsDuration(),
		Stop:                  w.GetStop().AsDuration(),
	}
}

func (c *config) mcpExecutorTiming() mcpexec.Timing {
	t := c.settings.GetMcpExecutorTiming()
	// CLEANUP(added 2026-12-31): Remove the fallback once staging Actions' rendered and live settings
	// include both timing blocks and the required-settings release can use that config on rollback.
	if t == nil {
		return mcpexec.DefaultTiming()
	}
	return mcpexec.Timing{
		Refresh: t.GetRefresh().AsDuration(), Lifecycle: t.GetLifecycle().AsDuration(),
		Execution: t.GetExecution().AsDuration(), Stable: t.GetStable().AsDuration(),
	}
}

func (c *config) pushTiming() push.Timing {
	t := c.settings.GetPushTiming()
	// CLEANUP(added 2026-12-31): Remove the fallback at the same rendered and live settings gate as mcpExecutorTiming.
	if t == nil {
		return push.DefaultTiming()
	}
	return push.Timing{
		Sweep: t.GetSweep().AsDuration(), Retry: t.GetRetry().AsDuration(), Send: t.GetSend().AsDuration(),
	}
}

func requestTimeout(p *actionconfig.ServicePeer) time.Duration {
	return p.GetRequestTimeout().AsDuration()
}

func (c *config) policyService() identitycache.Peer {
	return identitycache.PeerFromConfig(c.settings.GetPolicyService())
}

// validate holds the rules config.proto can't state: SPIFFE caller grammar, URL shapes, the Secrets and the peers the
// catalog's Actions call. Its errors name the setting, never its value.
func (c *config) validate() error {
	s := c.settings
	if c.databaseURL == "" {
		return errors.New("database_url is required")
	}
	// Each list may name a service another also names; config.proto keeps each list unique.
	for _, callers := range [][]string{s.GetServiceReaders(), s.GetOperatorServices()} {
		if err := auth.ValidateServiceCallers(callers); err != nil {
			return err
		}
	}
	for _, single := range []string{s.GetConnectionDelegationService(), s.GetSessionDelegationService()} {
		if single != "" {
			if err := auth.ValidateServiceCallers([]string{single}); err != nil {
				return err
			}
		}
	}
	if err := c.policyService().Validate(peertls.ActionsURI); err != nil {
		return err
	}
	switch {
	case s.GetWebPush() != nil:
		if _, err := push.NewIdentity(s.GetWebPush(), c.webPushPrivateKey); err != nil {
			return err
		}
	case c.webPushPrivateKey != "":
		return errors.New("the Web Push private key requires web_push")
	}
	if err := linkage.Validate(s.GetMcpServers(), s.GetMcpClientMetadata()); err != nil {
		return err
	}
	if err := c.validateEndpoints(); err != nil {
		return err
	}
	if oidc := s.GetOperatorOidc(); oidc != nil {
		return operator.SettingsFromConfig(oidc).Validate()
	}
	return nil
}

// validateEndpoints refuses a grpc_endpoints entry that no group names, before startup dials it.
func (c *config) validateEndpoints() error {
	unused := maps.Clone(c.settings.GetGrpcEndpoints())
	for _, group := range c.actionGroups.Groups() {
		if binding, ok := group.Executor.(catalog.ServiceBinding); ok {
			delete(unused, binding.Endpoint)
		}
	}
	for _, name := range slices.Sorted(maps.Keys(unused)) {
		return fmt.Errorf("grpc_endpoints %s is set, but no ActionGroup names it", name)
	}
	return nil
}
