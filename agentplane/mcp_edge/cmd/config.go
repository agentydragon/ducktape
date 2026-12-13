package main

import (
	"errors"
	"fmt"
	"math"
	"net/url"
	"os"
	"strings"

	"github.com/agentydragon/ducktape/agentplane/configfile"
	"github.com/agentydragon/ducktape/agentplane/identity/auth"
	"github.com/agentydragon/ducktape/agentplane/identity/operator"
	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	"github.com/agentydragon/ducktape/agentplane/policy/identitycache"
)

const (
	settingPrefix  = "AGENTPLANE_MCP_EDGE_"
	databaseURLEnv = settingPrefix + "DATABASE_URL"
)

// config is the standalone edge's non-secret deployment contract. DatabaseURL is supplied separately from a Secret.
type config struct {
	ActionsTLS         *peertls.ClientTLS         `yaml:"actions_tls,omitempty"`
	RPCTLS             *peertls.ServerTLSListener `yaml:"rpc_tls,omitempty"`
	DatabaseURL        string                     `mapstructure:"-" yaml:"-"`
	ActionsTarget      string                     `yaml:"actions_target"`
	DocsURL            string                     `yaml:"docs_url"`
	DocsTimeoutSeconds float64                    `yaml:"docs_timeout_seconds"`
	// PolicyService supplies Identities through PolicyService.WatchIdentities.
	PolicyService identitycache.Peer `yaml:"policy_service"`
	// ActionsTokenFile is the rotating Action-audience token.
	ActionsTokenFile  string            `yaml:"actions_token_file"`
	Host              string            `yaml:"host"`
	HTTPPort          int               `yaml:"http_port"`
	OperatorOIDC      operator.Settings `yaml:"operator_oidc"`
	IdentityClaims    identityClaims    `yaml:"identity_claims"`
	OperatorServices  []string          `yaml:"operator_services,omitempty"`
	OAuthFile         string            `yaml:"oauth_file,omitempty"`
	OAuth             *oauthSettings    `yaml:"oauth,omitempty"`
	MaxWaitSeconds    float64           `yaml:"max_wait_seconds"`
	DirectWaitSeconds float64           `yaml:"direct_wait_seconds"`
}

// identityClaims is whether Connections claim the Identity incarnation they are bound to with PolicyService, so it
// refuses to delete that Identity. `off` makes no claim call at all. Every field is required, whatever the mode.
type identityClaims struct {
	Mode string `yaml:"mode"`
	// CallTimeoutSeconds ends each claim call, and a whole sync, so an unresponsive PolicyService fails a bind closed.
	CallTimeoutSeconds float64 `yaml:"call_timeout_seconds"`
	// SyncPeriodSeconds is the time between syncs that repair a stray or missing claim.
	SyncPeriodSeconds float64 `yaml:"sync_period_seconds"`
}

const (
	identityClaimsOff = "off"
	identityClaimsOn  = "on"
)

func (i identityClaims) enabled() bool { return i.Mode == identityClaimsOn }

func (i identityClaims) validate() error {
	if i.Mode != identityClaimsOff && i.Mode != identityClaimsOn {
		return fmt.Errorf("identity_claims.mode must be %q or %q", identityClaimsOff, identityClaimsOn)
	}
	for name, seconds := range map[string]float64{"call_timeout_seconds": i.CallTimeoutSeconds, "sync_period_seconds": i.SyncPeriodSeconds} {
		if seconds <= 0 || math.IsNaN(seconds) || math.IsInf(seconds, 0) {
			return fmt.Errorf("identity_claims.%s must be finite and positive", name)
		}
	}
	return nil
}

type oauthSettings struct {
	UpstreamClientID         string `yaml:"upstream_client_id"`
	UpstreamClientSecretFile string `yaml:"upstream_client_secret_file"`
	BaseURL                  string `yaml:"base_url"`
	IntegrationAppURL        string `yaml:"integration_app_url"`
	UpstreamIssuer           string `yaml:"upstream_issuer"`
	UpstreamSubject          string `yaml:"upstream_subject"`
	ApprovingOperator        struct {
		Issuer  string `yaml:"issuer"`
		Subject string `yaml:"subject"`
	} `yaml:"approving_operator"`
}

func loadConfig() (config, error) {
	c := config{
		Host: "0.0.0.0", HTTPPort: 8081, MaxWaitSeconds: 30, DirectWaitSeconds: 30,
		OperatorOIDC: operator.DefaultSettings(),
	}
	path := os.Getenv(settingPrefix + "CONFIG_FILE")
	if path == "" {
		return config{}, errors.New("MCP edge settings file path is required")
	}
	if err := configfile.DecodeFile(path, &c); err != nil {
		var readError *os.PathError
		if errors.As(err, &readError) {
			return config{}, errors.New("could not read MCP edge settings file")
		}
		return config{}, errors.New("invalid MCP edge settings file")
	}
	if c.OAuthFile != "" {
		if c.OAuth != nil {
			return config{}, errors.New("oauth_file and inline oauth settings are mutually exclusive")
		}
		c.OAuth = new(oauthSettings)
		if err := configfile.DecodeKnownFieldsFile(c.OAuthFile, c.OAuth); err != nil {
			return config{}, errors.New("invalid MCP edge OAuth settings file")
		}
	}
	c.DatabaseURL = os.Getenv(databaseURLEnv)
	if err := c.validate(); err != nil {
		return config{}, errors.New("invalid MCP edge settings")
	}
	return c, nil
}

func (c config) validate() error {
	for _, required := range []struct{ name, value string }{{"database_url", c.DatabaseURL}, {"actions_target", c.ActionsTarget}, {"docs_url", c.DocsURL}, {"host", c.Host}} {
		if strings.TrimSpace(required.value) == "" {
			return errors.New(required.name + " is required")
		}
	}
	guideURL, err := url.Parse(c.DocsURL)
	if err != nil || guideURL.Host == "" || guideURL.User != nil || guideURL.RawQuery != "" || guideURL.Fragment != "" || (guideURL.Scheme != "http" && guideURL.Scheme != "https") {
		return errors.New("docs_url must be an HTTP origin without credentials, query, or fragment")
	}
	if c.DocsTimeoutSeconds <= 0 || math.IsNaN(c.DocsTimeoutSeconds) || math.IsInf(c.DocsTimeoutSeconds, 0) {
		return errors.New("docs_timeout_seconds must be finite and positive")
	}
	if err := c.PolicyService.Validate(peertls.MCPEdgeURI); err != nil {
		return err
	}
	if c.HTTPPort < 1 || c.HTTPPort > 65535 {
		return errors.New("http_port must be between 1 and 65535")
	}
	for _, seconds := range []float64{c.MaxWaitSeconds, c.DirectWaitSeconds} {
		if seconds < 0 || math.IsNaN(seconds) || math.IsInf(seconds, 0) {
			return errors.New("MCP wait seconds must be finite and nonnegative")
		}
	}
	if err := c.IdentityClaims.validate(); err != nil {
		return err
	}
	if err := c.OperatorOIDC.Validate(); err != nil {
		return err
	}
	if c.RPCTLS == nil {
		return errors.New("rpc_tls is required")
	}
	if err := c.RPCTLS.Validate(); err != nil {
		return fmt.Errorf("rpc_tls: %w", err)
	}
	if c.RPCTLS.Listen == c.httpAddress() {
		return errors.New("rpc_tls.listen must differ from http_port")
	}
	if err := auth.ValidateServiceCallers(c.OperatorServices); err != nil {
		return fmt.Errorf("invalid operator_services: %w", err)
	}
	if len(c.OperatorServices) > 0 && c.RPCTLS.ClientCAFile == "" {
		return errors.New("operator_services requires rpc_tls.client_ca_file")
	}
	if c.RPCTLS.ClientCAFile != "" && len(c.OperatorServices) == 0 {
		return errors.New("rpc_tls.client_ca_file requires operator_services")
	}
	if c.OAuth == nil {
		return nil
	}
	if err := c.ActionsTLS.ValidateCaller(c.ActionsTokenFile, peertls.MCPEdgeURI); err != nil {
		return fmt.Errorf("Actions caller authentication: %w", err)
	}
	o := c.OAuth
	for _, value := range []string{o.UpstreamClientID, o.UpstreamClientSecretFile, o.UpstreamSubject, o.ApprovingOperator.Issuer, o.ApprovingOperator.Subject} {
		if strings.TrimSpace(value) == "" {
			return errors.New("oauth requires client, secret file, upstream subject and approving operator")
		}
	}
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
