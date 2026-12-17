package server

import (
	"log/slog"
	"slices"
	"strings"
	"testing"

	"buf.build/go/protovalidate"
	"github.com/agentydragon/ducktape/agentplane/llm_ingress/llmingressconfig"
	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	"github.com/agentydragon/ducktape/agentplane/protosettings"
	"github.com/agentydragon/ducktape/agentplane/protosettings/settingstest"
	"github.com/agentydragon/ducktape/agentplane/testing/configtest"
	"google.golang.org/protobuf/proto"
)

const testLiteLLMKey = "test-provider-secret"

const settingsWithoutPolicyService = `allowed_service_account_namespaces: [yaml-namespace]
litellm_url: http://127.0.0.1:8100/prefix
log_llm_requests: true
rpc: {listen_address: "127.0.0.1:6060", tls: {cert_file: /tls/cert, key_file: /tls/key}, auth: [{mode: spiffe, ca_file: /tls/ca}]}
codex_model_catalog_file: /yaml/codex_models.json
log_levels: {root: INFO}
models:
  - model: test/model
    total_context_budget_tokens: 8192
`

var validSettings = settingsWithoutPolicyService + configtest.PolicyServiceSettings(peertls.LLMIngressURI)

func loadSettings(t *testing.T, contents string, extra ...string) (config, error) {
	t.Helper()
	path := configtest.WriteSettings(t, contents)
	environ := append([]string{configFileEnv + "=" + path, liteLLMKeyEnv + "=" + testLiteLLMKey}, extra...)
	return configtest.Load(t, "AGENTPLANE_LLM_INGRESS_", loadConfig, environ)
}

func TestStaticSettingsComeOnlyFromFileAndProviderKeyIsExplicit(t *testing.T) {
	c, err := loadSettings(
		t, validSettings,
		"AGENTPLANE_LLM_INGRESS_LITELLM_URL=http://env.invalid",
		"AGENTPLANE_LLM_INGRESS_LOG_LLM_REQUESTS=false",
	)
	if err != nil {
		t.Fatal(err)
	}
	s := c.settings
	if s.GetRpc().GetListenAddress() != "127.0.0.1:6060" || c.liteLLMKey != testLiteLLMKey || !s.GetLogLlmRequests() ||
		len(s.GetAllowedServiceAccountNamespaces()) != 1 || s.GetAllowedServiceAccountNamespaces()[0] != "yaml-namespace" ||
		s.GetLitellmUrl() != "http://127.0.0.1:8100/prefix" || len(s.GetModels()) != 1 ||
		s.GetModels()[0].GetTotalContextBudgetTokens() != 8192 || s.GetCodexModelCatalogFile() != "/yaml/codex_models.json" ||
		s.GetLogLevels()["root"] != "INFO" {
		t.Fatalf("unexpected file settings: %v", s)
	}
}

// CLEANUP(added 2026-12-17): drop the log_levels forms once the field is reserved.
func TestLogLevelReadsEitherFormButNotBoth(t *testing.T) {
	withoutLevels := strings.Replace(validSettings, "log_levels: {root: INFO}\n", "", 1)
	for form, want := range map[string]slog.Level{
		"log_levels: {root: DEBUG}\n":                                  slog.LevelDebug,
		"log_levels: {root: ERROR, agentplane.llm_ingress: WARNING}\n": slog.LevelWarn,
		"log_level: LOG_LEVEL_WARNING\n":                               slog.LevelWarn,
		"log_level: LOG_LEVEL_DEBUG\n":                                 slog.LevelDebug,
		"":                                                             slog.LevelInfo,
	} {
		c, err := loadSettings(t, withoutLevels+form)
		if err != nil {
			t.Fatal(err)
		}
		if got := logLevel(c.settings); got != want {
			t.Errorf("%q read as %v, want %v", form, got, want)
		}
	}
	for form, rule := range map[string]string{
		"log_levels: {root: INFO}\nlog_level: LOG_LEVEL_INFO\n": "message.oneof",
		"log_level: 99\n":                    "enum.defined_only",
		"log_level: LOG_LEVEL_UNSPECIFIED\n": "enum.not_in",
	} {
		err := protosettings.Load(configtest.WriteSettings(t, withoutLevels+form), &llmingressconfig.Settings{})
		if got := settingstest.RuleIDs(t, err); !slices.Equal(got, []string{rule}) {
			t.Errorf("%q violated rules %v, want [%s]", form, got, rule)
		}
	}
}

func TestSettingsFileIsRequiredReadableAndSingleDocument(t *testing.T) {
	for name, environ := range map[string][]string{
		"missing":    {liteLLMKeyEnv + "=" + testLiteLLMKey},
		"blank":      {configFileEnv + "= ", liteLLMKeyEnv + "=" + testLiteLLMKey},
		"unreadable": {configFileEnv + "=/missing/llm-ingress.yaml", liteLLMKeyEnv + "=" + testLiteLLMKey},
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := configtest.Load(t, "AGENTPLANE_LLM_INGRESS_", loadConfig, environ); err == nil {
				t.Fatal("loaded without a readable settings file")
			}
		})
	}
	if _, err := loadSettings(t, validSettings+"---\n{}\n"); err == nil {
		t.Fatal("accepted multiple YAML documents")
	}
	path := configtest.WriteSettings(t, validSettings)
	if _, err := configtest.Load(t, "AGENTPLANE_LLM_INGRESS_", loadConfig, []string{configFileEnv + "=" + path}); err == nil {
		t.Fatal("started without the explicit provider Secret input")
	}
}

func TestProviderKeyIsNotDecodedFromTheSettingsFile(t *testing.T) {
	path := configtest.WriteSettings(t, validSettings+"litellm_key: file-secret\n")
	if _, err := configtest.Load(t, "AGENTPLANE_LLM_INGRESS_", loadConfig, []string{configFileEnv + "=" + path}); err == nil {
		t.Fatal("took the provider credential from the settings file")
	}
}

func TestAttributionConfig(t *testing.T) {
	for _, test := range []struct {
		name  string
		yaml  string
		fails bool
	}{
		{name: "default"},
		{name: "baggage only", yaml: "attribution:\n  json_headers: []\n  baggage:\n    - key: Custom.PodUid\n      source: pod_uid\n    - key: Custom.Identity\n      source: identity\n"},
		{name: "session_id source", yaml: "attribution:\n  json_headers:\n    - name: x-verified\n      fields:\n        - key: custom.session\n          source: session_id\n  baggage:\n    - key: langfuse.session.id\n      source: session_id\n"},
		{name: "provider call claims", yaml: "attribution:\n  baggage:\n    - key: call.step\n      claim: VERIFIED_CLAIM_STEP_ID\n    - key: call.attempt\n      claim: VERIFIED_CLAIM_ATTEMPT_ID\n    - key: call.number\n      claim: VERIFIED_CLAIM_ATTEMPT_NO\n"},
		{name: "strip headers", yaml: "attribution:\n  baggage:\n    - key: k\n      claim: VERIFIED_CLAIM_IDENTITY\n  strip_headers: [x-litellm-trace-id, session-id]\n"},
		{name: "strip header upper case", yaml: "attribution:\n  baggage:\n    - key: k\n      claim: VERIFIED_CLAIM_IDENTITY\n  strip_headers: [X-Litellm-Trace-Id]\n", fails: true},
		{name: "strip header repeated", yaml: "attribution:\n  baggage:\n    - key: k\n      claim: VERIFIED_CLAIM_IDENTITY\n  strip_headers: [x-a, x-a]\n", fails: true},
		{name: "strip header an output", yaml: "attribution:\n  headers:\n    - key: x-litellm-session-id\n      claim: VERIFIED_CLAIM_SESSION_ID\n  strip_headers: [x-litellm-session-id]\n", fails: true},
		{name: "strip essential header", yaml: "attribution:\n  baggage:\n    - key: k\n      claim: VERIFIED_CLAIM_IDENTITY\n  strip_headers: [content-type]\n", fails: true},
		{name: "plain header", yaml: "attribution:\n  headers:\n    - key: x-litellm-session-id\n      source: session_id\n"},
		{name: "plain header reserved name", yaml: "attribution:\n  headers:\n    - key: x-litellm-spend-logs-metadata\n      source: session_id\n", fails: true},
		{name: "plain header without x- prefix", yaml: "attribution:\n  headers:\n    - key: session-id\n      source: session_id\n", fails: true},
		{name: "plain header duplicated", yaml: "attribution:\n  headers:\n    - key: x-a\n      source: session_id\n    - key: x-a\n      source: identity\n", fails: true},
		{name: "plain header not lowercase", yaml: "attribution:\n  headers:\n    - key: X-A\n      source: session_id\n", fails: true},
		{name: "plain header shares JSON header name", yaml: "attribution:\n  json_headers:\n    - name: x-a\n      fields:\n        - key: k\n          source: identity\n  headers:\n    - key: x-a\n      source: session_id\n", fails: true},
		{name: "mixed-case custom key", yaml: "attribution:\n  json_headers:\n    - name: X-Custom-Verified\n      fields:\n        - key: Agentplane.PodName\n          source: pod_name\n        - key: Agentplane.Identity\n          source: identity\n"},
		{name: "empty", yaml: "attribution: {json_headers: [], baggage: []}\n", fails: true},
		{name: "empty JSON fields", yaml: "attribution:\n  json_headers:\n    - name: x-custom-verified\n      fields: []\n", fails: true},
		{name: "duplicate key", yaml: "attribution:\n  json_headers: []\n  baggage:\n    - key: same\n      source: pod_uid\n    - key: same\n      source: namespace\n", fails: true},
		{name: "unknown source", yaml: "attribution:\n  json_headers: []\n  baggage:\n    - key: claim\n      source: body_metadata\n", fails: true},
		{name: "credential header", yaml: "attribution:\n  baggage: []\n  json_headers:\n    - name: X-Api-Key\n      fields:\n        - key: a\n          source: pod_name\n", fails: true},
		{name: "routing header", yaml: "attribution:\n  baggage: []\n  json_headers:\n    - name: X-Forwarded-For\n      fields:\n        - key: a\n          source: pod_name\n", fails: true},
		{name: "header without x- prefix", yaml: "attribution:\n  json_headers:\n    - name: verified\n      fields:\n        - key: a\n          source: identity\n", fails: true},
		{name: "duplicate JSON key", yaml: "attribution:\n  json_headers:\n    - name: x-verified\n      fields:\n        - key: a\n          source: identity\n        - key: a\n          source: pod_name\n", fails: true},
		{name: "header duplicated across case", yaml: "attribution:\n  json_headers:\n    - name: x-verified\n      fields:\n        - key: a\n          source: identity\n    - name: X-Verified\n      fields:\n        - key: a\n          source: identity\n", fails: true},
		{name: "claim enum", yaml: "attribution:\n  headers:\n    - key: x-litellm-session-id\n      claim: VERIFIED_CLAIM_SESSION_ID\n"},
		{name: "claim and source", yaml: "attribution:\n  headers:\n    - key: x-litellm-session-id\n      claim: VERIFIED_CLAIM_SESSION_ID\n      source: session_id\n", fails: true},
		{name: "baggage key not a token", yaml: "attribution:\n  baggage:\n    - key: not a token\n      source: identity\n", fails: true},
	} {
		t.Run(test.name, func(t *testing.T) {
			settings := strings.Replace(validSettings, "log_llm_requests: true\n", test.yaml+"log_llm_requests: true\n", 1)
			c, err := loadSettings(t, settings)
			if test.fails {
				if err == nil {
					t.Fatalf("invalid attribution accepted: %v", c.settings.GetAttribution())
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			a := c.settings.GetAttribution()
			switch test.name {
			case "default":
				if len(a.GetJsonHeaders()) != 1 || a.GetJsonHeaders()[0].GetName() != "x-litellm-spend-logs-metadata" || len(a.GetBaggage()) != 0 {
					t.Fatalf("default attribution = %v", a)
				}
			case "baggage only":
				if len(a.GetJsonHeaders()) != 0 || len(a.GetBaggage()) != 2 || a.GetBaggage()[0].GetKey() != "Custom.PodUid" {
					t.Fatalf("baggage-only attribution = %v", a)
				}
			case "mixed-case custom key":
				if len(a.GetJsonHeaders()) != 1 || a.GetJsonHeaders()[0].GetName() != "X-Custom-Verified" ||
					a.GetJsonHeaders()[0].GetFields()[0].GetKey() != "Agentplane.PodName" {
					t.Fatalf("custom attribution lost spelling: %v", a)
				}
			}
		})
	}
}

// The provider call claims exist only as enum values; the deprecated source strings never name them.
func TestFieldClaimReadsProviderCallClaims(t *testing.T) {
	for claim, want := range map[llmingressconfig.VerifiedClaim]verifiedClaim{
		llmingressconfig.VerifiedClaim_VERIFIED_CLAIM_STEP_ID:    verifiedStepID,
		llmingressconfig.VerifiedClaim_VERIFIED_CLAIM_ATTEMPT_ID: verifiedAttemptID,
		llmingressconfig.VerifiedClaim_VERIFIED_CLAIM_ATTEMPT_NO: verifiedAttemptNo,
	} {
		field := &llmingressconfig.Field{Key: proto.String("k"), Claim: claim.Enum()}
		if err := protovalidate.Validate(field); err != nil {
			t.Fatal(err)
		}
		if got := fieldClaim(field); got != want {
			t.Errorf("%v read as %q, want %q", claim, got, want)
		}
	}
}

// CLEANUP(added 2026-12-17): drop the source forms once the field is reserved.
func TestFieldClaimReadsEitherFormButNotBoth(t *testing.T) {
	for claim, source := range map[llmingressconfig.VerifiedClaim]verifiedClaim{
		llmingressconfig.VerifiedClaim_VERIFIED_CLAIM_NAMESPACE:       "namespace",
		llmingressconfig.VerifiedClaim_VERIFIED_CLAIM_SERVICE_ACCOUNT: "service_account",
		llmingressconfig.VerifiedClaim_VERIFIED_CLAIM_POD_NAME:        "pod_name",
		llmingressconfig.VerifiedClaim_VERIFIED_CLAIM_POD_UID:         "pod_uid",
		llmingressconfig.VerifiedClaim_VERIFIED_CLAIM_IDENTITY:        "identity",
		llmingressconfig.VerifiedClaim_VERIFIED_CLAIM_IDENTITY_UID:    "identity_uid",
		llmingressconfig.VerifiedClaim_VERIFIED_CLAIM_SESSION_ID:      "session_id",
	} {
		for _, field := range []*llmingressconfig.Field{
			{Key: proto.String("k"), Source: proto.String(string(source))},
			{Key: proto.String("k"), Claim: claim.Enum()},
		} {
			if err := protovalidate.Validate(field); err != nil {
				t.Fatal(err)
			}
			if got := fieldClaim(field); got != source {
				t.Errorf("%v read as %q, want %q", field, got, source)
			}
		}
	}
	for _, tc := range []struct {
		field *llmingressconfig.Field
		rule  string
	}{
		{&llmingressconfig.Field{Key: proto.String("k"), Source: proto.String("identity"), Claim: llmingressconfig.VerifiedClaim_VERIFIED_CLAIM_IDENTITY.Enum()}, "message.oneof"},
		{&llmingressconfig.Field{Key: proto.String("k")}, "message.oneof"},
		{&llmingressconfig.Field{Key: proto.String("k"), Claim: llmingressconfig.VerifiedClaim(99).Enum()}, "enum.defined_only"},
		{&llmingressconfig.Field{Key: proto.String("k"), Claim: llmingressconfig.VerifiedClaim_VERIFIED_CLAIM_UNSPECIFIED.Enum()}, "enum.not_in"},
	} {
		if got := settingstest.RuleIDs(t, protovalidate.Validate(tc.field)); !slices.Equal(got, []string{tc.rule}) {
			t.Errorf("%v violated rules %v, want [%s]", tc.field, got, tc.rule)
		}
	}
}

func TestLoadConfigRejectsInvalidModelBudgets(t *testing.T) {
	for _, value := range []string{`"not-a-budget"`, "0", "-1"} {
		t.Run(value, func(t *testing.T) {
			settings := strings.Replace(validSettings, "total_context_budget_tokens: 8192", "total_context_budget_tokens: "+value, 1)
			if _, err := loadSettings(t, settings); err == nil || strings.Contains(err.Error(), testLiteLLMKey) {
				t.Fatalf("got unsafe or missing config error: %v", err)
			}
		})
	}
}

func TestSharedListenerRequiresTLS(t *testing.T) {
	plaintext := strings.Replace(validSettings, "tls: {cert_file: /tls/cert, key_file: /tls/key}, ", "", 1)
	if plaintext == validSettings {
		t.Fatal("fixture no longer configures listener TLS")
	}
	if _, err := loadSettings(t, plaintext); err == nil {
		t.Fatal("shared HTTP/2 listener accepted plaintext")
	}
}

// CLEANUP(added 2026-12-17): drop the central_sampler_identity_callers forms once the field is reserved.
func TestSamplerDelegationIsGrantedByTheServiceList(t *testing.T) {
	const services = "central_sampler_services: [spiffe://agentplane/central-sampler]\n"
	for _, form := range []string{services, services + "central_sampler_identity_callers: true\n", "central_sampler_identity_callers: false\n"} {
		if _, err := loadSettings(t, validSettings+form); err != nil {
			t.Errorf("%q: %v", form, err)
		}
	}
	for _, form := range []string{"central_sampler_identity_callers: true\n", services + "central_sampler_identity_callers: false\n"} {
		err := protosettings.Load(configtest.WriteSettings(t, validSettings+form), &llmingressconfig.Settings{})
		if got := settingstest.RuleIDs(t, err); !slices.Equal(got, []string{"settings.central_sampler_delegation"}) {
			t.Errorf("%q violated rules %v, want [settings.central_sampler_delegation]", form, got)
		}
	}
}

func TestPolicyServiceMustBeACompleteMutualTLSCallerAsTheIngress(t *testing.T) {
	configtest.CheckPolicyService(t, peertls.LLMIngressURI, peertls.MCPEdgeURI, func(t *testing.T, block string) (string, error) {
		c, err := loadSettings(t, settingsWithoutPolicyService+block)
		return c.settings.GetPolicyService().GetTarget(), err
	})
	c, err := loadSettings(t, validSettings+"  surprise: true\n")
	if err != nil || c.settings.GetPolicyService().GetTarget() != "policy-controller:8443" {
		t.Fatalf("future policy_service setting: %v, %v", c.settings.GetPolicyService(), err)
	}
}

func TestSettingsIgnoreAdditions(t *testing.T) {
	if _, err := loadSettings(t, validSettings+"future_setting: {mode: future}\n"); err != nil {
		t.Fatal(err)
	}
}
