package main

import (
	"errors"
	"fmt"
	"net/url"
	"os"
	"strings"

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

// config is the standalone edge's runtime settings: the settings file (config.proto) in runtime types, plus the
// database URL, which is supplied separately from a Secret.
type config struct {
	ActionsTLS         *peertls.ClientTLS
	RPCTLS             *peertls.ServerTLSListener
	DatabaseURL        string
	ActionsTarget      string
	DocsURL            string
	DocsTimeoutSeconds float64
	// PolicyService supplies Identities through PolicyService.WatchIdentities.
	PolicyService identitycache.Peer
	// ActionsTokenFile is the rotating Action-audience token.
	ActionsTokenFile  string
	Host              string
	HTTPPort          int
	OperatorOIDC      operator.Settings
	IdentityClaims    identityClaims
	OperatorServices  []string
	OAuth             *oauthSettings
	MaxWaitSeconds    float64
	DirectWaitSeconds float64
}

// identityClaims is whether Connections claim the Identity incarnation they are bound to with PolicyService, so it
// refuses to delete that Identity. `off` makes no claim call at all.
type identityClaims struct {
	Mode string
	// CallTimeoutSeconds ends each claim call, and a whole sync, so an unresponsive PolicyService fails a bind closed.
	CallTimeoutSeconds float64
	// SyncPeriodSeconds is the time between syncs that repair a stray or missing claim.
	SyncPeriodSeconds float64
}

const identityClaimsOn = "on"

func (i identityClaims) enabled() bool { return i.Mode == identityClaimsOn }

type oauthSettings struct {
	UpstreamClientID         string
	UpstreamClientSecretFile string
	BaseURL                  string
	IntegrationAppURL        string
	UpstreamIssuer           string
	UpstreamSubject          string
	ApprovingOperator        operatorPrincipal
}

type operatorPrincipal struct {
	Issuer  string
	Subject string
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
	claims := settings.GetIdentityClaims()
	c := config{
		ActionsTLS:         peertls.ClientTLSFromConfig(settings.GetActionsTls()),
		RPCTLS:             peertls.ServerTLSListenerFromConfig(settings.GetRpcTls()),
		DatabaseURL:        os.Getenv(databaseURLEnv),
		ActionsTarget:      settings.GetActionsTarget(),
		DocsURL:            settings.GetDocsUrl(),
		DocsTimeoutSeconds: settings.GetDocsTimeoutSeconds(),
		PolicyService:      identitycache.PeerFromConfig(settings.GetPolicyService()),
		ActionsTokenFile:   settings.GetActionsTokenFile(),
		Host:               settings.GetHost(),
		HTTPPort:           int(settings.GetHttpPort()),
		OperatorOIDC:       operator.SettingsFromConfig(settings.GetOperatorOidc()),
		IdentityClaims: identityClaims{
			Mode: claims.GetMode(), CallTimeoutSeconds: claims.GetCallTimeoutSeconds(), SyncPeriodSeconds: claims.GetSyncPeriodSeconds(),
		},
		OperatorServices:  settings.GetOperatorServices(),
		MaxWaitSeconds:    settings.GetMaxWaitSeconds(),
		DirectWaitSeconds: settings.GetDirectWaitSeconds(),
	}
	if oauth != nil {
		c.OAuth = &oauthSettings{
			UpstreamClientID: oauth.GetUpstreamClientId(), UpstreamClientSecretFile: oauth.GetUpstreamClientSecretFile(),
			BaseURL: oauth.GetBaseUrl(), IntegrationAppURL: oauth.GetIntegrationAppUrl(),
			UpstreamIssuer: oauth.GetUpstreamIssuer(), UpstreamSubject: oauth.GetUpstreamSubject(),
			ApprovingOperator: operatorPrincipal{
				Issuer: oauth.GetApprovingOperator().GetIssuer(), Subject: oauth.GetApprovingOperator().GetSubject(),
			},
		}
	}
	if err := c.validate(); err != nil {
		return config{}, errors.New("invalid MCP edge settings")
	}
	return c, nil
}

// validate holds the rules config.proto can't state: URL shapes, SPIFFE identities and the Secret-backed database URL.
func (c config) validate() error {
	if strings.TrimSpace(c.DatabaseURL) == "" {
		return errors.New("database_url is required")
	}
	guideURL, err := url.Parse(c.DocsURL)
	if err != nil || guideURL.Host == "" || guideURL.User != nil || guideURL.RawQuery != "" || guideURL.Fragment != "" || (guideURL.Scheme != "http" && guideURL.Scheme != "https") {
		return errors.New("docs_url must be an HTTP origin without credentials, query, or fragment")
	}
	if err := c.PolicyService.Validate(peertls.MCPEdgeURI); err != nil {
		return err
	}
	if err := c.OperatorOIDC.Validate(); err != nil {
		return err
	}
	if err := c.RPCTLS.Validate(); err != nil {
		return fmt.Errorf("rpc_tls: %w", err)
	}
	if err := auth.ValidateServiceCallers(c.OperatorServices); err != nil {
		return fmt.Errorf("invalid operator_services: %w", err)
	}
	if c.OAuth == nil {
		return nil
	}
	if err := c.ActionsTLS.ValidateCaller(c.ActionsTokenFile, peertls.MCPEdgeURI); err != nil {
		return fmt.Errorf("Actions caller authentication: %w", err)
	}
	o := c.OAuth
	for _, value := range []string{o.BaseURL, o.IntegrationAppURL, o.UpstreamIssuer, o.ApprovingOperator.Issuer} {
		parsed, err := url.Parse(value)
		if err != nil || parsed.Host == "" || parsed.User != nil || parsed.Fragment != "" || (parsed.Scheme != "https" && !(parsed.Scheme == "http" && (parsed.Hostname() == "localhost" || parsed.Hostname() == "127.0.0.1" || parsed.Hostname() == "::1"))) {
			return errors.New("oauth endpoints must use https or loopback http")
		}
	}
	issuer, _ := url.Parse(o.BaseURL)
	if issuer.Path != "" || issuer.RawQuery != "" {
		return errors.New("oauth.base_url must be an origin")
	}
	return nil
}

func (c config) httpAddress() string { return fmt.Sprintf("%s:%d", c.Host, c.HTTPPort) }
