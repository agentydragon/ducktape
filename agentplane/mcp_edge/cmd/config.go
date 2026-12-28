package main

import (
	"errors"
	"fmt"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/agentydragon/ducktape/agentplane/identity/auth"
	"github.com/agentydragon/ducktape/agentplane/identity/operator"
	"github.com/agentydragon/ducktape/agentplane/mcp_edge/mcpedgeconfig"
	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	"github.com/agentydragon/ducktape/agentplane/policy/client/identitycache"
	"github.com/agentydragon/ducktape/agentplane/protosettings"
)

const (
	settingPrefix  = "AGENTPLANE_MCP_EDGE_"
	databaseURLEnv = settingPrefix + "DATABASE_URL"
)

// config is the settings file (config.proto) plus what the file does not hold: the database URL, which a Secret
// supplies, and the OAuth block when the settings name an oauth_file.
type config struct {
	settings *mcpedgeconfig.Settings
	// oauth is the inline oauth block or the oauth_file's; nil disables the OAuth facade.
	oauth       *mcpedgeconfig.OAuth
	databaseURL string
}

const identityClaimsOn = "on"

// identityClaimsEnabled is whether Connections claim the Identity incarnation they are bound to with PolicyService, so
// it refuses to delete that Identity. `off` makes no claim call at all.
func (c config) identityClaimsEnabled() bool {
	return c.settings.GetIdentityClaims().GetMode() == identityClaimsOn
}

func (c config) clientMetadataTimeout() time.Duration {
	if d := c.settings.GetClientMetadataTimeout(); d != nil {
		return d.AsDuration()
	}
	return 10 * time.Second
}

func (c config) upstreamTimeout() time.Duration {
	if d := c.settings.GetUpstreamTimeout(); d != nil {
		return d.AsDuration()
	}
	return 10 * time.Second
}

func (c config) docsTimeout() time.Duration {
	return c.settings.GetDocsTimeout().AsDuration()
}

// defaultWait is max_wait's and direct_wait's when absent.
const defaultWait = 30 * time.Second

func (c config) maxWait() time.Duration {
	if c.settings.GetMaxWait() == nil {
		return defaultWait
	}
	return c.settings.GetMaxWait().AsDuration()
}

func (c config) directWait() time.Duration {
	if c.settings.GetDirectWait() == nil {
		return defaultWait
	}
	return c.settings.GetDirectWait().AsDuration()
}

func (c config) claimCallTimeout() time.Duration {
	return c.settings.GetIdentityClaims().GetCallTimeout().AsDuration()
}

func (c config) claimSyncPeriod() time.Duration {
	return c.settings.GetIdentityClaims().GetSyncPeriod().AsDuration()
}

func (c config) policyService() identitycache.Peer {
	return identitycache.PeerFromConfig(c.settings.GetPolicyService())
}

func loadConfig() (config, error) {
	path := os.Getenv(settingPrefix + "CONFIG_FILE")
	if path == "" {
		return config{}, errors.New("MCP edge settings file path is required")
	}
	var settings mcpedgeconfig.Settings
	if err := protosettings.Load(path, &settings); err != nil {
		return config{}, protosettings.Redact("MCP edge", err)
	}
	oauth := settings.GetOauth()
	if source, ok := settings.GetOauthSource().(*mcpedgeconfig.Settings_OauthFile); ok {
		oauth = new(mcpedgeconfig.OAuth)
		if err := protosettings.Load(source.OauthFile, oauth); err != nil {
			return config{}, protosettings.Redact("MCP edge OAuth", err)
		}
	}
	c := config{settings: &settings, oauth: oauth, databaseURL: os.Getenv(databaseURLEnv)}
	if err := c.validate(); err != nil {
		return config{}, errors.New("invalid MCP edge settings")
	}
	return c, nil
}

// validate holds the rules config.proto can't state: URL shapes, SPIFFE identities and the Secret-backed database URL.
func (c config) validate() error {
	s := c.settings
	if strings.TrimSpace(c.databaseURL) == "" {
		return errors.New("database_url is required")
	}
	guideURL, err := url.Parse(s.GetDocsUrl())
	if err != nil || guideURL.Host == "" || guideURL.User != nil || guideURL.RawQuery != "" || guideURL.Fragment != "" || (guideURL.Scheme != "http" && guideURL.Scheme != "https") {
		return errors.New("docs_url must be an HTTP origin without credentials, query, or fragment")
	}
	if err := c.policyService().Validate(peertls.MCPEdgeURI); err != nil {
		return err
	}
	if err := operator.SettingsFromConfig(s.GetOperatorOidc()).Validate(); err != nil {
		return err
	}
	if err := auth.ValidateServiceCallers(s.GetOperatorServices()); err != nil {
		return fmt.Errorf("invalid operator_services: %w", err)
	}
	if c.oauth == nil {
		return nil
	}
	if err := peertls.ClientTLSFromConfig(s.GetActionsTls()).ValidateCaller(peertls.MCPEdgeURI); err != nil {
		return fmt.Errorf("Actions caller authentication: %w", err)
	}
	o := c.oauth
	for _, value := range []string{o.GetBaseUrl(), o.GetIntegrationAppUrl(), o.GetUpstreamIssuer(), o.GetApprovingOperator().GetIssuer()} {
		parsed, err := url.Parse(value)
		if err != nil || parsed.Host == "" || parsed.User != nil || parsed.Fragment != "" || (parsed.Scheme != "https" && !(parsed.Scheme == "http" && (parsed.Hostname() == "localhost" || parsed.Hostname() == "127.0.0.1" || parsed.Hostname() == "::1"))) {
			return errors.New("oauth endpoints must use https or loopback http")
		}
	}
	issuer, _ := url.Parse(o.GetBaseUrl())
	if issuer.Path != "" || issuer.RawQuery != "" {
		return errors.New("oauth.base_url must be an origin")
	}
	return nil
}

func (c config) httpAddress() string {
	return fmt.Sprintf("%s:%d", c.settings.GetHost(), c.settings.GetHttpPort())
}
