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
	"github.com/agentydragon/ducktape/agentplane/action_service/client/executionprofile"
	"github.com/agentydragon/ducktape/agentplane/action_service/internal/admission/catalog"
	"github.com/agentydragon/ducktape/agentplane/action_service/internal/linkage"
	"github.com/agentydragon/ducktape/agentplane/action_service/internal/push"
	"github.com/agentydragon/ducktape/agentplane/action_service/internal/services"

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
	if err := protosettings.Decode(path, &settings); err != nil {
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
	if c.actionGroups, err = catalog.New(settings.GetActionGroups(), settings.GetExecutionProfiles(), c.argumentPatternBudget()); err != nil {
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

func (c *config) directWait() time.Duration {
	if wait := c.settings.GetDirectWait(); wait != nil {
		return wait.AsDuration()
	}
	return 30 * time.Second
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
	if err := c.validateServicePeers(); err != nil {
		return err
	}
	if oidc := s.GetOperatorOidc(); oidc != nil {
		return operator.SettingsFromConfig(oidc).Validate()
	}
	return nil
}

func (c *config) usesMode(group *catalog.Group, mode executionprofile.Mode) bool {
	if mode == executionprofile.ActionService && group.ServiceProfileID != "" {
		return true
	}
	if mode == executionprofile.CallerIdentity && group.CallerProfileID != "" {
		return true
	}
	for _, ids := range group.ActionProfileOverrides {
		for _, id := range ids {
			if profile, ok := c.actionGroups.Profile(id); ok && profile.Mode == mode {
				return true
			}
		}
	}
	return false
}

// Validate the same peers startup will dial. More than one group can use a peer.
func (c *config) validateServicePeers() error {
	registry := services.ByGroup(c.settings)
	required := map[string]bool{}
	for key, group := range c.actionGroups.Groups() {
		switch group.Executor.(type) {
		case catalog.ServiceBinding:
			service, ok := registry[key]
			if !ok {
				return fmt.Errorf("no service for ActionGroup %s", key)
			}
			required[service.Caller.Key] = true
			if c.usesMode(group, executionprofile.ActionService) {
				if service.Direct.Key == "" {
					return fmt.Errorf("ActionGroup %s has no service authority", key)
				}
				required[service.Direct.Key] = true
			}
		case catalog.OrchestrationBinding:
			if c.usesMode(group, executionprofile.CallerIdentity) {
				for _, name := range []string{"sessions", "history", "environments"} {
					required[registry[name].Caller.Key] = true
				}
			}
		}
	}
	// Check missing peers first, in stable order. The Environment endpoint
	// may also serve orchestration independently of these groups.
	peers := map[string]*actionconfig.ServicePeer{}
	for _, service := range registry {
		peers[service.Caller.Key] = service.Caller.Config
		if service.Direct.Key != "" {
			peers[service.Direct.Key] = service.Direct.Config
		}
	}
	for _, key := range slices.Sorted(maps.Keys(required)) {
		if peers[key] == nil {
			return fmt.Errorf("%s is required by the configured Actions", key)
		}
	}
	for _, key := range slices.Sorted(maps.Keys(peers)) {
		if key != "environment_service" && peers[key] != nil && !required[key] {
			return fmt.Errorf("%s is set, but no Action calls it", key)
		}
	}
	return nil
}
