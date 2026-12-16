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
	"github.com/agentydragon/ducktape/agentplane/policy/identitycache"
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

func (c config) docsTimeout() time.Duration {
	return protosettings.Duration(c.settings.GetDocsTimeout(), secondsDuration(c.settings.GetDocsTimeoutSeconds()))
}

func (c config) maxWait() time.Duration {
	return protosettings.Duration(c.settings.GetMaxWait(), secondsDuration(c.settings.GetMaxWaitSeconds()))
}

func (c config) directWait() time.Duration {
	return protosettings.Duration(c.settings.GetDirectWait(), secondsDuration(c.settings.GetDirectWaitSeconds()))
}

func (c config) claimCallTimeout() time.Duration {
	claims := c.settings.GetIdentityClaims()
	return protosettings.Duration(claims.GetCallTimeout(), secondsDuration(claims.GetCallTimeoutSeconds()))
}

func (c config) claimSyncPeriod() time.Duration {
	claims := c.settings.GetIdentityClaims()
	return protosettings.Duration(claims.GetSyncPeriod(), secondsDuration(claims.GetSyncPeriodSeconds()))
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
	if settings.OauthFile != nil {
		oauth = new(mcpedgeconfig.OAuth)
		if err := protosettings.Load(settings.GetOauthFile(), oauth); err != nil {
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
	if err := peertls.ServerTLSListenerFromConfig(s.GetRpcTls()).Validate(); err != nil {
		return fmt.Errorf("rpc_tls: %w", err)
	}
	if err := auth.ValidateServiceCallers(s.GetOperatorServices()); err != nil {
		return fmt.Errorf("invalid operator_services: %w", err)
	}
	if c.oauth == nil {
		return nil
	}
	if err := peertls.ClientTLSFromConfig(s.GetActionsTls()).ValidateCaller(s.GetActionsTokenFile(), peertls.MCPEdgeURI); err != nil {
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
