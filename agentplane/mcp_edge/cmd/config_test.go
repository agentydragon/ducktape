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
	if c.DatabaseURL != "postgres://edge" {
		t.Fatalf("database URL = %q", c.DatabaseURL)
	}
}

func TestOperatorServicesRequireAnAdditionalMutualTLSEndpoint(t *testing.T) {
	baseSettings := `actions_target: actions:8080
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
		if c.RPCTLS == nil || c.RPCTLS.ClientCAFile == "" || len(c.OperatorServices) != 1 || c.OperatorServices[0] != "spiffe://agentplane/app" {
			t.Fatalf("operator TLS settings = %+v / %v", c.RPCTLS, c.OperatorServices)
		}
	})
	for name, settings := range map[string]string{
		"no TLS listener": baseSettings + "operator_services: [spiffe://agentplane/app]\n",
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
		"duplicate service": baseSettings + validTLS + "  - spiffe://agentplane/app\n",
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

func TestIdentityClaimsSettingsAreRequiredAndValidated(t *testing.T) {
	claims := func(mode, timeout, period string) string {
		return fmt.Sprintf("identity_claims:\n  mode: %s\n  call_timeout_seconds: %s\n  sync_period_seconds: %s\n", mode, timeout, period)
	}
	for name, tc := range map[string]struct {
		claims  string
		enabled bool
		valid   bool
	}{
		"off":              {claims("off", "5", "60"), false, true},
		"on":               {claims("on", "5", "60"), true, true},
		"absent":           {"", false, false},
		"no mode":          {claims(`""`, "5", "60"), false, false},
		"unknown mode":     {claims("maybe", "5", "60"), false, false},
		"zero timeout":     {claims("on", "0", "60"), false, false},
		"negative period":  {claims("on", "5", "-1"), false, false},
		"unbounded period": {claims("on", "5", ".inf"), false, false},
	} {
		t.Run(name, func(t *testing.T) {
			settingsFile(t, strings.Replace(testSettings, identityClaimsOffSettings, tc.claims, 1))
			c, err := loadConfig()
			if tc.valid != (err == nil) {
				t.Fatalf("loadConfig error = %v, valid = %v", err, tc.valid)
			}
			if tc.valid && c.IdentityClaims.enabled() != tc.enabled {
				t.Fatalf("enabled = %v", c.IdentityClaims.enabled())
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

func TestConfigFileRejectsUnknownKeysAndAdditionalDocuments(t *testing.T) {
	t.Run("unknown key", func(t *testing.T) {
		settingsFile(t, testSettings+"unexpected_setting: true\n")
		if _, err := loadConfig(); err == nil {
			t.Fatal("accepted an unknown settings key")
		}
	})
	t.Run("removed plaintext gRPC port", func(t *testing.T) {
		settingsFile(t, testSettings+"port: 8080\n")
		if _, err := loadConfig(); err == nil {
			t.Fatal("accepted the removed plaintext gRPC port setting")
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
	if c.Host != "0.0.0.0" || c.HTTPPort != 8081 || c.ActionsTarget != "actions:8080" || c.OAuth != nil {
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
	if c.OAuth == nil || c.OAuth.UpstreamSubject != "SubjectCaseSensitive" || c.OAuth.ApprovingOperator.Subject != "OperatorCaseSensitive" {
		t.Fatalf("OAuth identity values were not preserved exactly: %+v", c.OAuth)
	}
	if c.OAuth.UpstreamClientSecretFile != "/etc/agentplane-mcp/client-secret" {
		t.Fatalf("OAuth client secret file = %q", c.OAuth.UpstreamClientSecretFile)
	}
}

func TestOAuthSettingsFileRejectsUnknownKeysAndAdditionalDocuments(t *testing.T) {
	for name, oauth := range map[string]string{
		"unknown key":     testOAuthSettings + "unknown: true\n",
		"second document": testOAuthSettings + "---\nupstream_subject: another\n",
	} {
		t.Run(name, func(t *testing.T) {
			settingsFile(t, testSettings+oauthFileSetting(t, oauth))
			if _, err := loadConfig(); err == nil {
				t.Fatal("accepted an invalid provider-owned OAuth settings file")
			}
		})
	}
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
	block := func(target, clientURI, serverURI string) string {
		return fmt.Sprintf(`policy_service:
  target: %q
  tls:
    ca_file: /etc/agentplane/tls/ca.crt
    server_uri: %s
    cert_file: /etc/agentplane/tls/tls.crt
    key_file: /etc/agentplane/tls/tls.key
    client_uri: %s
`, target, serverURI, clientURI)
	}
	edge, policy := peertls.MCPEdgeURI, peertls.PolicyControllerURI
	for _, tc := range []struct {
		name     string
		settings string
		valid    bool
	}{
		{"complete", block("policy-controller:8443", edge, policy), true},
		{"absent", "", false},
		{"no target", block("", edge, policy), false},
		{"another caller identity", block("policy-controller:8443", peertls.AppURI, policy), false},
		{"another server", block("policy-controller:8443", edge, peertls.ActionsURI), false},
		{"no client SVID", "policy_service:\n  target: policy-controller:8443\n  tls:\n    ca_file: /etc/agentplane/tls/ca.crt\n    server_uri: " + policy + "\n", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			settingsFile(t, settingsWithoutPolicyService+tc.settings)
			c, err := loadConfig()
			if tc.valid && (err != nil || c.PolicyService.Target != "policy-controller:8443") {
				t.Fatalf("loadConfig = %+v, %v", c.PolicyService, err)
			}
			if !tc.valid && err == nil {
				t.Fatal("loadConfig accepted an incomplete policy_service")
			}
		})
	}
}
