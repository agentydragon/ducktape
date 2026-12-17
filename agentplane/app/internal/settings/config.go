package settings

import (
	"errors"
	"fmt"
	"maps"
	"net/url"
	"os"
	"slices"
	"strconv"
	"strings"

	"github.com/agentydragon/ducktape/agentplane/app/appconfig"
	"github.com/agentydragon/ducktape/agentplane/app/internal/auth"
	"github.com/agentydragon/ducktape/agentplane/app/publicconfig"
	"github.com/agentydragon/ducktape/agentplane/protosettings"
	"github.com/agentydragon/ducktape/agentplane/sandboxes/runtimeconfig"
)

const (
	configFileEnv = "AGENTPLANE_CONFIG_FILE"
	// databaseURLEnv is the runtime Secret input holding the app database's URL.
	databaseURLEnv = "AGENTPLANE_DATABASE_URL"
)

// Config is the settings file (agentplane/app/config.proto) plus what Load derives from it or reads beside it.
type Config struct {
	Settings *appconfig.Settings
	// Models is the settings' model catalog with its harness lists parsed.
	Models runtimeconfig.ModelCatalog
	// OIDC is the oidc section completed with its Secret inputs; nil when OIDC is unconfigured.
	OIDC        *auth.OIDCConfig
	DatabaseURL string
}

// Load reads the required settings file and the explicit runtime Secret inputs.
func Load() (Config, error) {
	path := os.Getenv(configFileEnv)
	if path == "" {
		return Config{}, fmt.Errorf("%s is required", configFileEnv)
	}
	var settings appconfig.Settings
	if err := protosettings.Load(path, &settings); err != nil {
		return Config{}, fmt.Errorf("app settings: %w", err)
	}
	if err := listSandboxPresets(&settings); err != nil {
		return Config{}, err
	}
	models, err := runtimeconfig.ModelCatalogFromConfig(settings.GetModels())
	if err != nil {
		return Config{}, fmt.Errorf("models: %w", err)
	}
	oidc, err := auth.LoadOIDC(settings.GetOidc())
	if err != nil {
		return Config{}, fmt.Errorf("invalid OIDC settings: %w", err)
	}
	c := Config{Settings: &settings, Models: models, OIDC: oidc, DatabaseURL: os.Getenv(databaseURLEnv)}
	return c, c.validate()
}

// listSandboxPresets moves the deprecated sandbox_presets map into sandbox_preset_list, by name, so readers see one
// shape.
// CLEANUP(added 2026-12-16): Delete with config.proto's sandbox_presets map.
func listSandboxPresets(settings *appconfig.Settings) error {
	for _, name := range slices.Sorted(maps.Keys(settings.GetSandboxPresets())) {
		preset := settings.GetSandboxPresets()[name]
		if preset.Name != nil {
			return fmt.Errorf("sandbox_presets[%q].name must be absent: the map key names the preset", name)
		}
		preset.Name = &name
		settings.SandboxPresetList = append(settings.SandboxPresetList, preset)
	}
	settings.SandboxPresets = nil
	return nil
}

// validate holds the rules config.proto can't state: URL shapes, the presets' references into the catalog's parsed
// harness lists, and the Secret-backed database URL.
func (c Config) validate() error {
	s := c.Settings
	if c.DatabaseURL == "" {
		return fmt.Errorf("%s is required", databaseURLEnv)
	}
	federation := s.GetActionFederation()
	for name, raw := range map[string]string{
		"notifications_url":                 s.GetNotificationsUrl(),
		"connection_service_url":            s.GetConnectionServiceUrl(),
		"egress_admin_url":                  s.GetEgressAdminUrl(),
		"action_federation.service_url":     federation.GetServiceUrl(),
		"action_federation.target.issuer":   federation.GetTarget().GetIssuer(),
		"action_federation.target.jwks_uri": federation.GetTarget().GetJwksUri(),
	} {
		if err := validateHTTPURL(name, raw); err != nil {
			return err
		}
	}
	if s.ElectricUrl != nil {
		if err := validateHTTPURL("electric_url", s.GetElectricUrl()); err != nil {
			return err
		}
	}
	if federation.TokenEndpoint != nil {
		if err := validateHTTPSOrLoopbackURL("action_federation.token_endpoint", federation.GetTokenEndpoint()); err != nil {
			return err
		}
	}
	if exchange := federation.GetExchange(); exchange != nil {
		if err := validateHTTPSOrLoopbackURL("action_federation.exchange.token_endpoint", exchange.GetTokenEndpoint()); err != nil {
			return err
		}
	}
	frontend := s.GetFrontendConfig()
	for name, raw := range map[string]string{
		"frontend_config.trace_search.grafana_base_url": frontend.GetTraceSearch().GetGrafanaBaseUrl(),
		"frontend_config.langfuse_search.base_url":      frontend.GetLangfuseSearch().GetBaseUrl(),
		"frontend_config.headlamp.base_url":             frontend.GetHeadlamp().GetBaseUrl(),
	} {
		if raw != "" {
			if err := validateHTTPSURL(name, raw); err != nil {
				return err
			}
		}
	}
	return validateCatalog(c.Models, s.GetThreadPresets())
}

func validateHTTPURL(name, raw string) error {
	parsed, err := url.Parse(raw)
	if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Hostname() == "" || parsed.User != nil || parsed.ForceQuery || parsed.RawQuery != "" || strings.Contains(raw, "#") {
		return fmt.Errorf("%s must be an absolute HTTP(S) URL without credentials, query, or fragment", name)
	}
	if port := parsed.Port(); port != "" {
		if _, err := strconv.ParseUint(port, 10, 16); err != nil {
			return fmt.Errorf("%s must use a port between 0 and 65535", name)
		}
	}
	return nil
}

func validateHTTPSURL(name, raw string) error {
	if err := validateHTTPURL(name, raw); err != nil {
		return err
	}
	if parsed, _ := url.Parse(raw); parsed.Scheme != "https" {
		return fmt.Errorf("%s must use HTTPS", name)
	}
	return nil
}

func validateHTTPSOrLoopbackURL(name, raw string) error {
	if err := validateHTTPURL(name, raw); err != nil {
		return err
	}
	parsed, _ := url.Parse(raw)
	if parsed.Scheme == "https" {
		return nil
	}
	host := strings.Trim(parsed.Hostname(), "[]")
	if host == "localhost" || strings.HasSuffix(host, ".localhost") || strings.HasPrefix(host, "127.") || host == "::1" {
		return nil
	}
	return fmt.Errorf("%s must use HTTPS or a loopback HTTP host", name)
}

// validateCatalog checks what reads the parsed harness lists: protovalidate-py has no ListValue-to-list conversion.
func validateCatalog(catalog runtimeconfig.ModelCatalog, threadPresets map[string]*publicconfig.ThreadPreset) error {
	hasOffer := false
	for _, models := range catalog.Harnesses {
		hasOffer = hasOffer || len(models) > 0
	}
	if !hasOffer {
		return errors.New("models.harnesses must offer at least one model")
	}
	for name, preset := range threadPresets {
		offered, exists := catalog.Harnesses[preset.GetHarness().String()]
		if !exists {
			return fmt.Errorf("ThreadPreset %q harness %s is not in models.harnesses", name, preset.GetHarness())
		}
		if !slices.Contains(offered, preset.GetModel()) {
			return fmt.Errorf("ThreadPreset %q model %q is not offered by %s", name, preset.GetModel(), preset.GetHarness())
		}
		if preset.ReasoningEffort == nil {
			continue
		}
		// ModelCatalogFromConfig has checked every offered model is configured.
		model := catalog.Models[slices.IndexFunc(catalog.Models, func(option runtimeconfig.ModelOption) bool {
			return option.Model == preset.GetModel()
		})]
		if !slices.Contains(model.ReasoningEfforts, preset.GetReasoningEffort()) {
			return fmt.Errorf("ThreadPreset %q reasoning effort %q is not supported by %q", name, preset.GetReasoningEffort(), preset.GetModel())
		}
	}
	return nil
}
