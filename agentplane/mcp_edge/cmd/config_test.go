package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	"github.com/agentydragon/ducktape/agentplane/testing/configtest"
)

const policyServiceSettings = `policy_service:
  target: policy-controller:8443
  tls:
    ca_file: /etc/agentplane/tls/ca.crt
    server_uri: spiffe://agentplane/policy-controller
    cert_file: /etc/agentplane/tls/tls.crt
    key_file: /etc/agentplane/tls/tls.key
    client_uri: spiffe://agentplane/mcp-edge
`

const identityClaimsOffSettings = `identity_claims:
  mode: "off"
  call_timeout_seconds: 5
  sync_period_seconds: 60
`

const settingsWithoutPolicyService = `actions_target: actions:8080
docs_url: http://docs:8080
docs_timeout_seconds: 10
actions_token_file: /run/agentplane/action-token/token
rpc_tls:
  listen: 0.0.0.0:8443
  cert_file: /etc/agentplane/tls/tls.crt
  key_file: /etc/agentplane/tls/tls.key
operator_oidc:
  issuer: https://operator.example
  audience: edge
  jwks_uri: https://operator.example/jwks
` + identityClaimsOffSettings

const testSettings = settingsWithoutPolicyService + policyServiceSettings

func clearSettingsEnv(t *testing.T) {
	t.Helper()
	for _, entry := range os.Environ() {
		name, _, _ := strings.Cut(entry, "=")
		if strings.HasPrefix(name, settingPrefix) {
			t.Setenv(name, "")
		}
	}
}

func settingsFile(t *testing.T, contents string) {
	t.Helper()
	clearSettingsEnv(t)
	path := configtest.WriteSettings(t, contents)
	t.Setenv(settingPrefix+"CONFIG_FILE", path)
	t.Setenv(settingPrefix+"DATABASE_URL", "postgres://edge")
}

// testOAuthSettings is a complete provider-owned OAuth settings file. The identity values keep their case.
const testOAuthSettings = `upstream_client_id: client
upstream_client_secret_file: /etc/agentplane-mcp/client-secret
base_url: https://edge.example
integration_app_url: https://app.example
upstream_issuer: https://operator.example/issuer
upstream_subject: SubjectCaseSensitive
approving_operator:
  issuer: https://operator.example
  subject: OperatorCaseSensitive
`

// oauthFileSetting writes contents as the OAuth settings file and returns the settings line that names it.
func oauthFileSetting(t *testing.T, contents string) string {
	t.Helper()
	path := configtest.WriteSettings(t, contents)
	return fmt.Sprintf("oauth_file: %q\n", path)
}

func TestLoadConfigReadsDatabaseURLFromExplicitSecretInput(t *testing.T) {
	settingsFile(t, testSettings)
	c, err := loadConfig()
	if err != nil {
		t.Fatal(err)
	}
	if c.databaseURL != "postgres://edge" {
		t.Fatalf("database URL = %q", c.databaseURL)
	}
}

func TestOperatorServicesRequireAnAdditionalMutualTLSEndpoint(t *testing.T) {
	baseSettings := `actions_target: actions:8080
docs_url: http://docs:8080
docs_timeout_seconds: 10
actions_token_file: /run/agentplane/action-token/token
operator_oidc:
  issuer: https://operator.example
  audience: edge
  jwks_uri: https://operator.example/jwks
` + identityClaimsOffSettings + policyServiceSettings
	validTLS := `rpc_tls:
  listen: 0.0.0.0:8082
  cert_file: /etc/agentplane/tls/tls.crt
  key_file: /etc/agentplane/tls/tls.key
  client_ca_file: /etc/agentplane/tls/client-ca.crt
operator_services:
  - spiffe://agentplane/app
`
	t.Run("allowlisted service", func(t *testing.T) {
		settingsFile(t, baseSettings+validTLS)
		c, err := loadConfig()
		if err != nil {
			t.Fatal(err)
		}
		if s := c.settings; s.GetRpcTls().GetClientCaFile() == "" || len(s.GetOperatorServices()) != 1 || s.GetOperatorServices()[0] != "spiffe://agentplane/app" {
			t.Fatalf("operator TLS settings = %v / %v", s.GetRpcTls(), s.GetOperatorServices())
		}
	})
	for name, settings := range map[string]string{
		"no client CA": baseSettings + `rpc_tls:
  listen: 0.0.0.0:8082
  cert_file: /etc/agentplane/tls/tls.crt
  key_file: /etc/agentplane/tls/tls.key
operator_services: [spiffe://agentplane/app]
`,
		"unsupported service": baseSettings + `rpc_tls:
  listen: 0.0.0.0:8082
  cert_file: /etc/agentplane/tls/tls.crt
  key_file: /etc/agentplane/tls/tls.key
  client_ca_file: /etc/agentplane/tls/client-ca.crt
operator_services: [spiffe://agentplane/not-a-service]
`,
		"client CA without allowlist": baseSettings + `rpc_tls:
  listen: 0.0.0.0:8082
  cert_file: /etc/agentplane/tls/tls.crt
  key_file: /etc/agentplane/tls/tls.key
  client_ca_file: /etc/agentplane/tls/client-ca.crt
`,
	} {
		t.Run(name, func(t *testing.T) {
			settingsFile(t, settings)
			if _, err := loadConfig(); err == nil {
				t.Fatal("accepted invalid operator TLS settings")
			}
		})
	}
}

func TestIdentityClaimsModeSelectsClaiming(t *testing.T) {
	for mode, enabled := range map[string]bool{"off": false, "on": true} {
		t.Run(mode, func(t *testing.T) {
			claims := fmt.Sprintf("identity_claims:\n  mode: %q\n  call_timeout_seconds: 5\n  sync_period_seconds: 60\n", mode)
			settingsFile(t, strings.Replace(testSettings, identityClaimsOffSettings, claims, 1))
			c, err := loadConfig()
			if err != nil {
				t.Fatal(err)
			}
			if c.identityClaimsEnabled() != enabled {
				t.Fatalf("enabled = %v", c.identityClaimsEnabled())
			}
		})
	}
}

func TestLoadConfigRequiresSettingsFileAndDatabaseURL(t *testing.T) {
	t.Run("missing settings file", func(t *testing.T) {
		clearSettingsEnv(t)
		if _, err := loadConfig(); err == nil {
			t.Fatal("accepted a missing settings file path")
		}
	})

	t.Run("unreadable settings file", func(t *testing.T) {
		settingsFile(t, testSettings)
		t.Setenv(settingPrefix+"CONFIG_FILE", filepath.Join(t.TempDir(), "missing.yaml"))
		if _, err := loadConfig(); err == nil {
			t.Fatal("accepted an unreadable settings file")
		}
	})

	t.Run("missing database URL", func(t *testing.T) {
		settingsFile(t, testSettings)
		t.Setenv(settingPrefix+"DATABASE_URL", "")
		if _, err := loadConfig(); err == nil {
			t.Fatal("accepted a missing Secret-backed database URL")
		}
	})
}

func TestConfigFileIgnoresAdditionsAndRejectsAdditionalDocuments(t *testing.T) {
	t.Run("unknown key", func(t *testing.T) {
		settingsFile(t, testSettings+"unexpected_setting: true\n")
		if _, err := loadConfig(); err != nil {
			t.Fatal(err)
		}
	})

	t.Run("second document", func(t *testing.T) {
		settingsFile(t, testSettings+"---\nport: 9000\n")
		if _, err := loadConfig(); err == nil {
			t.Fatal("accepted a second settings document")
		}
	})
}

func TestStaticEnvironmentDoesNotOverrideFileSettings(t *testing.T) {
	settingsFile(t, testSettings)
	t.Setenv(settingPrefix+"HOST", "invalid host")
	t.Setenv(settingPrefix+"PORT", "9000")
	t.Setenv(settingPrefix+"ACTIONS_TARGET", "overridden:9999")
	t.Setenv(settingPrefix+"OAUTH", "not-json")
	t.Setenv(settingPrefix+"OAUTH__UPSTREAM_SUBJECT", "overridden")

	c, err := loadConfig()
	if err != nil {
		t.Fatal(err)
	}
	if c.settings.GetHost() != "0.0.0.0" || c.settings.GetHttpPort() != 8081 || c.settings.GetActionsTarget() != "actions:8080" || c.oauth != nil {
		t.Fatalf("static settings were changed by environment variables: %+v", c)
	}
}

func TestOAuthSettingsComeFromFileAndValidateWithProjectedToken(t *testing.T) {
	settingsFile(t, testSettings+oauthFileSetting(t, testOAuthSettings))
	t.Setenv(settingPrefix+"OAUTH_FILE", filepath.Join(t.TempDir(), "ignored.yaml"))
	t.Setenv(settingPrefix+"OAUTH__UPSTREAM_SUBJECT", "overridden")
	c, err := loadConfig()
	if err != nil {
		t.Fatal(err)
	}
	if c.oauth.GetUpstreamSubject() != "SubjectCaseSensitive" || c.oauth.GetApprovingOperator().GetSubject() != "OperatorCaseSensitive" {
		t.Fatalf("OAuth identity values were not preserved exactly: %v", c.oauth)
	}
	if c.oauth.GetUpstreamClientSecretFile() != "/etc/agentplane-mcp/client-secret" {
		t.Fatalf("OAuth client secret file = %q", c.oauth.GetUpstreamClientSecretFile())
	}
}

func TestOAuthSettingsFileIgnoresAdditionsAndRejectsAdditionalDocuments(t *testing.T) {
	t.Run("unknown key", func(t *testing.T) {
		settingsFile(t, testSettings+oauthFileSetting(t, testOAuthSettings+"unknown: true\n"))
		if _, err := loadConfig(); err != nil {
			t.Fatal(err)
		}
	})
	t.Run("second document", func(t *testing.T) {
		settingsFile(t, testSettings+oauthFileSetting(t, testOAuthSettings+"---\nupstream_subject: another\n"))
		if _, err := loadConfig(); err == nil {
			t.Fatal("accepted a second provider-owned OAuth settings document")
		}
	})
}

func TestOAuthSettingsFileMustExist(t *testing.T) {
	settingsFile(t, testSettings+fmt.Sprintf("oauth_file: %q\n", filepath.Join(t.TempDir(), "missing.yaml")))
	if _, err := loadConfig(); err == nil {
		t.Fatal("accepted an unreadable provider-owned OAuth settings file")
	}
}

func TestOAuthFileAndInlineSettingsAreMutuallyExclusive(t *testing.T) {
	// Both forms are complete, so only the exclusion can reject them.
	inline := "oauth:\n  " + strings.ReplaceAll(strings.TrimSuffix(testOAuthSettings, "\n"), "\n", "\n  ") + "\n"
	settingsFile(t, testSettings+oauthFileSetting(t, testOAuthSettings)+inline)
	if _, err := loadConfig(); err == nil {
		t.Fatal("accepted inline and provider-owned OAuth settings together")
	}
}

func TestOAuthRequiresExactlyOneActionCallerCredential(t *testing.T) {
	base := strings.Replace(testSettings, "actions_token_file: /run/agentplane/action-token/token\n", "", 1)
	oauthFile := oauthFileSetting(t, testOAuthSettings)
	serverTLS := `actions_tls:
  ca_file: /etc/agentplane/ca/ca.crt
  server_uri: spiffe://agentplane/actions
`
	svid := `actions_tls:
  ca_file: /etc/agentplane/ca/ca.crt
  server_uri: spiffe://agentplane/actions
  cert_file: /var/run/secrets/agentplane-mcp/tls.crt
  key_file: /var/run/secrets/agentplane-mcp/tls.key
  client_uri: spiffe://agentplane/mcp-edge
`

	t.Run("service SVID with typed delegation", func(t *testing.T) {
		settingsFile(t, base+svid+oauthFile)
		if _, err := loadConfig(); err != nil {
			t.Fatalf("accepted exact MCP edge SVID configuration: %v", err)
		}
	})
	t.Run("server TLS with projected bearer", func(t *testing.T) {
		settingsFile(t, testSettings+serverTLS+oauthFile)
		if _, err := loadConfig(); err != nil {
			t.Fatalf("accepted verified server TLS with the projected token: %v", err)
		}
	})
	for name, settings := range map[string]string{
		"missing caller credential":               base + oauthFile,
		"server TLS without caller credential":    base + serverTLS + oauthFile,
		"mixed token and service SVID":            testSettings + svid + oauthFile,
		"wrong service identity cannot fall back": base + strings.Replace(svid, "spiffe://agentplane/mcp-edge", "spiffe://agentplane/app", 1) + oauthFile,
	} {
		t.Run(name, func(t *testing.T) {
			settingsFile(t, settings)
			if _, err := loadConfig(); err == nil {
				t.Fatal("accepted an invalid Action caller authentication configuration")
			}
		})
	}
}

func TestPolicyServiceMustBeACompleteMutualTLSCallerAsTheEdge(t *testing.T) {
	configtest.CheckPolicyService(t, peertls.MCPEdgeURI, peertls.AppURI, func(t *testing.T, block string) (string, error) {
		settingsFile(t, settingsWithoutPolicyService+block)
		c, err := loadConfig()
		return c.settings.GetPolicyService().GetTarget(), err
	})
}
