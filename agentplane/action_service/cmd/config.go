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
	"github.com/agentydragon/ducktape/agentplane/action_service/internal/serviceexec"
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

// subscriptionDispatcher receives the events of subscribed Action requests; nil delivers none.
func (c *config) subscriptionDispatcher() *actionconfig.ServicePeer {
	if peer := c.settings.GetSubscriptionDispatcher(); peer != nil {
		return peer
	}
	return c.settings.GetSessionDispatcher()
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
	if err := c.validateSessionDelegation(); err != nil {
		return err
	}
	if err := c.validateExecutionProfilePeers(); err != nil {
		return err
	}
	if oidc := s.GetOperatorOidc(); oidc != nil {
		return operator.SettingsFromConfig(oidc).Validate()
	}
	return nil
}

func (c *config) serviceProfileRequirements() (needs serviceexec.ServicePeerRequirements) {
	for _, group := range c.actionGroups.Groups() {
		binding, ok := group.Executor.(catalog.ServiceBinding)
		if !ok {
			continue
		}
		for action, profileIDs := range group.ActionProfileOverrides {
			for _, id := range profileIDs {
				profile, found := c.actionGroups.Profile(id)
				if found && profile.Mode == executionprofile.ActionService {
					peers := serviceFactories[binding.Kind].requirements(action)
					needs.Environment = needs.Environment || peers.Environment
					needs.Dispatcher = needs.Dispatcher || peers.Dispatcher
					needs.History = needs.History || peers.History
				}
			}
		}
	}
	return needs
}

// calledPeer is a peer and whether anything calls it.
type calledPeer struct {
	key      string
	peer     *actionconfig.ServicePeer
	required bool
}

// requirePeers configures each peer exactly when something calls it; callers names what would.
func requirePeers(callers string, peers ...calledPeer) error {
	for _, called := range peers {
		switch {
		case called.required && called.peer == nil:
			return fmt.Errorf("%s is required by %s", called.key, callers)
		case !called.required && called.peer != nil:
			return fmt.Errorf("%s is set, but none of %s calls it", called.key, callers)
		}
	}
	return nil
}

// validateExecutionProfilePeers requires each direct peer its profiled Actions call.
func (c *config) validateExecutionProfilePeers() error {
	needs := c.serviceProfileRequirements()
	if needs.Environment && c.settings.GetEnvironmentService() == nil {
		return errors.New("environment_service is required by action_service execution profiles that call Environments")
	}
	return requirePeers("the Actions with an action_service profile",
		calledPeer{"session_service_dispatcher", c.settings.GetSessionServiceDispatcher(), needs.Dispatcher},
		calledPeer{"session_service_history", c.settings.GetSessionServiceHistory(), needs.History},
	)
}

// Caller delegation can reach Environment Service through the Dispatcher endpoint
// when the deployment has no dedicated Environment endpoint.
func (c *config) delegatedPeerRequirements() (needs serviceexec.ServicePeerRequirements) {
	for _, group := range c.actionGroups.Groups() {
		if binding, ok := group.Executor.(catalog.ServiceBinding); ok {
			switch binding.Kind {
			case catalog.Threads:
				needs.Threads = true
			case catalog.History:
				needs.History = true
			case catalog.SessionDispatcher:
				needs.Dispatcher = true
			case catalog.Environments:
				needs.Environment = true
			}
			continue
		}
		if _, ok := group.Executor.(catalog.OrchestrationBinding); !ok {
			continue
		}
		for _, profileIDs := range group.ActionProfileOverrides {
			for _, id := range profileIDs {
				profile, found := c.actionGroups.Profile(id)
				if found && profile.Mode == executionprofile.CallerIdentity {
					needs.Dispatcher, needs.History, needs.Environment = true, true, true
				}
			}
		}
	}
	if needs.Environment && c.settings.GetEnvironmentService() == nil {
		needs.Dispatcher = true
	}
	return needs
}

func (c *config) validateSessionDelegation() error {
	needs := c.delegatedPeerRequirements()
	return requirePeers("the service Actions and orchestration caller_identity profiles",
		calledPeer{"session_delegation_dispatcher", c.settings.GetSessionDelegationDispatcher(), needs.Dispatcher},
		calledPeer{"thread_service", c.settings.GetThreadService(), needs.Threads},
		calledPeer{"session_delegation_history", c.settings.GetSessionDelegationHistory(), needs.History},
	)
}
