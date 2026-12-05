package codex

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/agentydragon/ducktape/agentplane/env/jsonrpc"
	"github.com/agentydragon/ducktape/agentplane/env/runtime/harness"
	"github.com/agentydragon/ducktape/agentplane/env/runtime/internal/harnesses/codex/protocol"
)

// InitializeRequestID names the handshake request the Environment Runtime sends once per shared app-server.
const InitializeRequestID = "agentplane-initialize"

// fixedOverrides are the `-c` settings Agentplane owns: provider wiring and the Sandbox, approval and feature
// policy its design depends on. `-c` is Codex's highest-precedence config layer, above the user and project
// `config.toml` files, so a Session's workspace cannot change them.
// TODO: Consider moving the flags that are preferences, not design constraints (`skills.*`, `include_*`,
// `web_search`, `features.*` other than the Sandbox and egress ones), out of this list into defaults that
// `codex.config` may override. Needs a split between reserved keys and overridable defaults in `ValidateConfig`.
func fixedOverrides(baseURL, catalogURL string) []codexOverride {
	return []codexOverride{
		// TODO: Consider exporting native Codex OpenTelemetry to an Agentplane collector.
		{"analytics.enabled", false},
		{"feedback.enabled", false},
		{"check_for_update_on_startup", false},
		{"model_provider", "agentplane"},
		{"model_providers.agentplane.name", "Agentplane LiteLLM"},
		{"model_providers.agentplane.base_url", baseURL},
		{"model_providers.agentplane.env_key", "OPENAI_API_KEY"},
		{"model_providers.agentplane.wire_api", "responses"},
		{"model_providers.agentplane.model_catalog_url", catalogURL},
		{"approval_policy", "never"},
		{"sandbox_mode", "danger-full-access"},
		{"skills.bundled.enabled", false},
		{"skills.include_instructions", false},
		{"include_permissions_instructions", false},
		{"include_apps_instructions", false},
		{"include_collaboration_mode_instructions", false},
		{"include_environment_context", false},
		{"web_search", "disabled"},
		// Agentplane does not use plugins; avoid their background Git sync and scratch-file churn.
		{"features.plugins", false},
		{"features.apps", false},
		{"features.hooks", false},
		{"features.skill_mcp_dependency_install", false},
		{"features.multi_agent", true},
		{"features.view_image", true},
		// TODO: Consider enabling unbounded connection retries, so upstream overload ("Our servers are currently
		// overloaded") never fails a turn after the bounded retries in `codex.config` are spent.
		{"features.unbounded_connection_retries", false},
	}
}

type codexOverride struct {
	key   string
	value any
}

// ValidateConfig rejects `config` keys that Agentplane owns, or whose value is not a scalar or an array
// of scalars. Codex ignores unknown keys silently and fails a bad value only when it starts, so this is the one
// place a mistake in the overrides is caught early.
func ValidateConfig(config map[string]any) error {
	reserved := fixedOverrides("", "")
	for key, value := range config {
		if key == "" || strings.ContainsAny(key, "= \t\n\x00") || slices.Contains(strings.Split(key, "."), "") {
			return fmt.Errorf("Codex config key %q must be a dotted path of nonempty segments", key)
		}
		for _, fixed := range reserved {
			if key == fixed.key || strings.HasPrefix(fixed.key, key+".") || strings.HasPrefix(key, fixed.key+".") {
				return fmt.Errorf("Codex config key %q overlaps %q, which Agentplane sets", key, fixed.key)
			}
		}
		if !isScalarOrScalarArray(value) {
			return fmt.Errorf("Codex config %q must be a string, number, boolean or an array of them", key)
		}
	}
	return nil
}

func isScalarOrScalarArray(value any) bool {
	switch value := value.(type) {
	case string, bool, float64, int:
		return true
	case []any:
		return !slices.ContainsFunc(value, func(element any) bool {
			switch element.(type) {
			case string, bool, float64, int:
				return false
			}
			return true
		})
	}
	return false
}

// ServerCommand is the command line of the Environment Runtime's shared app-server. Every option in it applies to
// every hosted Session; per-Session settings go in each thread's own parameters.
func ServerCommand(launch harness.LaunchConfig, config map[string]any) ([]string, error) {
	catalogURL, err := launch.PlatformURL(codexCatalogPath)
	if err != nil {
		return nil, err
	}
	if err := ValidateConfig(config); err != nil {
		return nil, err
	}
	overrides := fixedOverrides(launch.BaseURL, catalogURL.String())
	for _, key := range slices.Sorted(maps.Keys(config)) {
		overrides = append(overrides, codexOverride{key, config[key]})
	}
	args := []string{launch.Binary}
	for _, override := range overrides {
		encoded, err := json.Marshal(override.value)
		if err != nil {
			return nil, err
		}
		args = append(args, "-c", override.key+"="+string(encoded))
	}
	return append(args, "app-server", "--listen", "stdio://"), nil
}

// ServerEnvironment is the shared app-server's own environment: its Codex home and model credentials.
// The Host adds it to the shared harness environment.
func ServerEnvironment(launch harness.LaunchConfig, store string) map[string]string {
	return map[string]string{"CODEX_HOME": store, "OPENAI_API_KEY": launch.Token, "OPENAI_BASE_URL": launch.BaseURL}
}

// InitializeFrames are the shared app-server's handshake: the `initialize` request, named
// InitializeRequestID, and the `initialized` notification that follows its response.
func InitializeFrames(turnDiffNotifications bool) (request, notification json.RawMessage, err error) {
	params := protocol.InitializeParams{ClientInfo: protocol.ClientInfo{Name: codexClientName, Version: "0.1"}}
	if !turnDiffNotifications {
		params.Capabilities = &protocol.InitializeCapabilities{OptOutNotificationMethods: []string{"turn/diff/updated"}}
	}
	request, err = json.Marshal(jsonrpc.Request[protocol.InitializeParams]{
		ID: InitializeRequestID, Method: "initialize",
		Params: params,
	})
	if err != nil {
		return nil, nil, err
	}
	notification, err = json.Marshal(jsonrpc.Request[any]{Method: "initialized"})
	return request, notification, err
}

// InitializeResponse reports whether `frame` answers the `initialize` request, and its refusal if it does.
func InitializeResponse(frame json.RawMessage) (bool, error) {
	response, err := jsonrpc.Parse(frame)
	if err != nil || !response.Answers(InitializeRequestID) {
		return false, nil
	}
	if err := codexResponseError(response); err != nil {
		return true, fmt.Errorf("Codex initialize failed: %w", err)
	}
	if len(response.Result) == 0 || string(response.Result) == "null" {
		return true, errors.New("Codex initialize returned no result")
	}
	return true, nil
}

// threadEnvironment is the thread configuration that gives the thread's tools the Session's own
// variables. The shared process environment is every Session's, so it cannot carry them.
func threadEnvironment(environment map[string]string) map[string]any {
	return map[string]any{"shell_environment_policy.set": environment}
}
