package settings

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/identity/operator"
	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	"github.com/agentydragon/ducktape/agentplane/testing/configtest"
	"gopkg.in/yaml.v3"
)

func appSVIDTLS(serverURI string) map[string]any {
	return map[string]any{
		"ca_file": "/run/agentplane/workload-trust/ca.pem", "server_uri": serverURI,
		"cert_file": "/run/agentplane/app/tls.crt", "key_file": "/run/agentplane/app/tls.key", "client_uri": peertls.AppURI,
	}
}

func requiredSettings() map[string]any {
	return map[string]any{
		"database_pool": map[string]any{"max_open": 16, "max_idle": 8},
		"models": map[string]any{
			"models": []any{map[string]any{
				"model": "model-a", "display_name": "Model A", "reasoning_efforts": []string{"low"},
				"default_reasoning_effort": "low",
			}},
			"harnesses": map[string]any{"HARNESS_CLAUDE": []string{"model-a"}, "HARNESS_CODEX": []string{}},
		},
		"session_presets": map[string]any{
			"default-session": map[string]any{"title": "Default", "harness": "HARNESS_CLAUDE", "model": "model-a"},
		},
		"environment_preset_list": []any{
			map[string]any{"name": "work-space", "session_preset": "default-session", "new_identity": map[string]any{}},
		},
		"egress_admin_url":       "http://egress.test.invalid:8080",
		"connection_service_url": "http://connection.test.invalid:8080",
		"action_federation": map[string]any{
			"direct": map[string]any{}, "service_url": "https://actions.example.test",
			"login_jwks_uri": "https://login.example.test/jwks", "scope": "actions:operator",
			"target": map[string]any{
				"issuer": "https://actions.example.test", "audience": "agentplane",
				"jwks_uri": "https://actions.example.test/jwks",
			},
		},
		"session_dispatcher_target": "session-dispatcher.test.invalid:9090",
		"session_dispatcher_tls":    appSVIDTLS(peertls.SessionDispatcherURI),
		"policy_service_target":     "policy-controller.test.invalid:8083",
		"policy_service_tls":        appSVIDTLS(peertls.PolicyControllerURI),
		"history_service_target":    "history.test.invalid:9090",
		"history_service_tls":       appSVIDTLS(peertls.HistoryIngressURI),
		"environment_service": map[string]any{
			"target": "environment-controller.test.invalid:8082", "request_timeout": "12s",
			"tls": appSVIDTLS(peertls.EnvironmentControllerURI),
		},
		"egress_admin_tls":                   appSVIDTLS(peertls.EgressProxyURI),
		"session_dispatcher_request_timeout": "20s", "history_service_request_timeout": "20s",
		"system_status_timeout": "5s", "http_read_header_timeout": "10s",
		"egress_admin_request_timeout": "5s", "shutdown_drain_timeout": "5s",
	}
}

func writeSettings(t *testing.T, settings map[string]any) {
	t.Helper()
	content, err := yaml.Marshal(settings)
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv(configFileEnv, configtest.WriteSettings(t, string(content)))
	t.Setenv(databaseURLEnv, "postgresql://test-user@db.test.invalid/agentplane")
}

// refused writes settings changed by change and requires Load to fail naming want.
func refused(t *testing.T, change func(map[string]any), want string) {
	t.Helper()
	settings := requiredSettings()
	change(settings)
	writeSettings(t, settings)
	if _, err := Load(); err == nil || !strings.Contains(err.Error(), want) {
		t.Fatalf("Load() error = %v, want substring %q", err, want)
	}
}

func section(settings map[string]any, name string) map[string]any {
	return settings[name].(map[string]any)
}

func TestLoadReadsTheFileTheSecretAndDefaults(t *testing.T) {
	settings := requiredSettings()
	settings["kubevirt_console_namespace"] = "environments"
	writeSettings(t, settings)
	c, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	s := c.Settings
	if c.DatabaseURL != "postgresql://test-user@db.test.invalid/agentplane" || s.GetKubevirtConsoleNamespace() != "environments" ||
		c.EnvironmentServiceRequestTimeout() != 12*time.Second || s.GetHistoryServiceTarget() != "history.test.invalid:9090" {
		t.Fatalf("settings were not read: %v", s)
	}
	if s.GetSessionPageSize() != 200 || s.GetNoticePageSize() != 100 || s.GetListenAddress() != "127.0.0.1:8080" {
		t.Fatalf("omitted defaults changed: %v", s)
	}
	if thread := s.GetSessionPresets()["default-session"]; thread.GetCwd() != "/state/workspaces/{session_id}" {
		t.Fatalf("SessionPreset cwd default = %q", thread.GetCwd())
	}
	federation := s.GetActionFederation()
	if operator.ProfileFromConfig(federation.GetLoginProfile()) != operator.ProfileAuthentik ||
		operator.ProfileFromConfig(federation.GetTarget().GetProfile()) != operator.ProfileAuthentik {
		t.Fatalf("federation profile defaults = %v", federation)
	}
	if c.Models.Harnesses["HARNESS_CLAUDE"][0] != "model-a" || *c.Models.Models[0].DefaultReasoningEffort != "low" {
		t.Fatalf("models = %+v", c.Models)
	}
	if c.OIDC != nil {
		t.Fatalf("OIDC without an oidc section = %+v", c.OIDC)
	}
}

func TestLoadRequiresTheFileAndTheDatabaseSecret(t *testing.T) {
	t.Setenv(configFileEnv, "")
	if _, err := Load(); err == nil || !strings.Contains(err.Error(), configFileEnv) {
		t.Fatalf("missing settings path error = %v", err)
	}
	writeSettings(t, requiredSettings())
	t.Setenv(databaseURLEnv, "")
	if _, err := Load(); err == nil || !strings.Contains(err.Error(), databaseURLEnv) {
		t.Fatalf("missing database URL error = %v", err)
	}
}

func TestUnknownAndRetiredKeysAreIgnored(t *testing.T) {
	settings := requiredSettings()
	settings["future_setting"] = map[string]any{"mode": "future"}
	settings["token_subjects"] = []string{}
	settings["database_url"] = "postgresql://ignored@db.test.invalid/agentplane"
	writeSettings(t, settings)
	c, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if c.DatabaseURL != "postgresql://test-user@db.test.invalid/agentplane" {
		t.Fatalf("the file replaced the database Secret: %q", c.DatabaseURL)
	}
}

func TestMissingDatabasePool(t *testing.T) {
	refused(t, func(s map[string]any) { delete(s, "database_pool") }, "database_pool")
}

func TestServiceCallersPresentTheAppSVIDToTheirService(t *testing.T) {
	settings := requiredSettings()
	settings["actions_tls"] = appSVIDTLS(peertls.ActionsURI)
	settings["connection_service_tls"] = appSVIDTLS(peertls.MCPEdgeURI)
	writeSettings(t, settings)
	if _, err := Load(); err != nil {
		t.Fatalf("SVID callers rejected: %v", err)
	}

	serverOnly := map[string]any{"ca_file": "/run/agentplane/workload-trust/ca.pem", "server_uri": peertls.SessionDispatcherURI}
	for name, test := range map[string]struct {
		change func(map[string]any)
		want   string
	}{
		"no SVID": {func(s map[string]any) { delete(s, "session_dispatcher_tls") }, "settings.session_dispatcher_caller"},
		"server-only TLS": {
			func(s map[string]any) { s["session_dispatcher_tls"] = serverOnly },
			"settings.session_dispatcher_caller",
		},
		"another caller's SVID": {
			func(s map[string]any) { section(s, "session_dispatcher_tls")["client_uri"] = peertls.GitHubObserverURI },
			"settings.session_dispatcher_caller",
		},
		"another service": {
			func(s map[string]any) { s["history_service_tls"] = appSVIDTLS(peertls.SessionDispatcherURI) },
			"settings.history_service_server",
		},
		"missing Policy Service TLS": {func(s map[string]any) { delete(s, "policy_service_tls") }, "policy_service_tls"},
		"Policy Service TLS for another service": {
			func(s map[string]any) { s["policy_service_tls"] = appSVIDTLS(peertls.CentralSamplerURI) },
			"settings.policy_service_server",
		},
		"facade presents another caller's SVID": {
			func(s map[string]any) {
				s["connection_service_tls"] = appSVIDTLS(peertls.MCPEdgeURI)
				section(s, "connection_service_tls")["client_uri"] = peertls.GitHubObserverURI
			},
			"settings.connection_service_peer",
		},
	} {
		t.Run(name, func(t *testing.T) { refused(t, test.change, test.want) })
	}
}

func TestOperatorFacadesMayOmitTheAppSVID(t *testing.T) {
	settings := requiredSettings()
	settings["actions_tls"] = map[string]any{"ca_file": "/run/agentplane/workload-trust/ca.pem", "server_uri": peertls.ActionsURI}
	writeSettings(t, settings)
	if _, err := Load(); err != nil {
		t.Fatalf("server-only facade TLS rejected: %v", err)
	}
}

func TestEnvironmentServiceRequiresExpectedPeerAndAppIdentity(t *testing.T) {
	for name, test := range map[string]struct {
		change func(map[string]any)
		want   string
	}{
		"missing":    {func(s map[string]any) { delete(s, "environment_service") }, "environment_service"},
		"no timeout": {func(s map[string]any) { delete(section(s, "environment_service"), "request_timeout") }, "environment_service.request_timeout.required"},
		"wrong server": {
			func(s map[string]any) {
				section(s, "environment_service")["tls"] = appSVIDTLS(peertls.GitHubObserverURI)
			},
			"environment_service.server_uri",
		},
		"wrong caller": {
			func(s map[string]any) {
				section(section(s, "environment_service"), "tls")["client_uri"] = peertls.GitHubObserverURI
			},
			"environment_service.caller_svid",
		},
	} {
		t.Run(name, func(t *testing.T) { refused(t, test.change, test.want) })
	}
}

func TestCatalogAndPresetReferences(t *testing.T) {
	for name, test := range map[string]struct {
		change func(map[string]any)
		want   string
	}{
		"missing native harness": {
			func(s map[string]any) { delete(section(section(s, "models"), "harnesses"), "HARNESS_CLAUDE") },
			"settings.native_harnesses",
		},
		"unknown harness": {
			func(s map[string]any) { section(section(s, "models"), "harnesses")["HARNESS_UNKNOWN"] = []string{} },
			"harnesses",
		},
		"no offered model": {
			func(s map[string]any) { section(section(s, "models"), "harnesses")["HARNESS_CLAUDE"] = []string{} },
			"offer at least one model",
		},
		"unknown grouped model": {
			func(s map[string]any) {
				section(s, "models")["route_groups"] = []any{
					map[string]any{"id": "api", "display_name": "API", "models": []string{"model-z"}},
				}
			},
			"model_catalog.route_groups",
		},
		"model in two groups": {
			func(s map[string]any) {
				section(s, "models")["route_groups"] = []any{
					map[string]any{"id": "api", "display_name": "API", "models": []string{"model-a"}},
					map[string]any{"id": "local", "display_name": "Local", "models": []string{"model-a"}},
				}
			},
			"model_catalog.route_groups",
		},
		"unknown model": {
			func(s map[string]any) {
				section(section(s, "models"), "harnesses")["HARNESS_CODEX"] = []string{"model-z"}
			},
			"unknown model",
		},
		"unsupported default effort": {
			func(s map[string]any) {
				section(s, "models")["models"].([]any)[0].(map[string]any)["default_reasoning_effort"] = "high"
			},
			"model_option.default_reasoning_effort",
		},
		"SessionPreset model not offered": {
			func(s map[string]any) {
				section(section(s, "session_presets"), "default-session")["harness"] = "HARNESS_CODEX"
			},
			"is not offered",
		},
		"unsupported SessionPreset effort": {
			func(s map[string]any) {
				section(section(s, "session_presets"), "default-session")["reasoning_effort"] = "extra-high"
			},
			"not supported",
		},
		"unknown SessionPreset": {
			func(s map[string]any) {
				s["environment_preset_list"].([]any)[0].(map[string]any)["session_preset"] = "missing"
			},
			"settings.environment_preset_session",
		},
		"oversized setup script": {
			func(s map[string]any) {
				section(section(s, "session_presets"), "default-session")["setup_script"] = strings.Repeat("é", 65_537)
			},
			"setup_script",
		},
	} {
		t.Run(name, func(t *testing.T) { refused(t, test.change, test.want) })
	}
}

func TestActionFederationExchangeEndpointIsAnHTTPSOrLoopbackURL(t *testing.T) {
	for endpoint, ok := range map[string]bool{
		"https://login.example.test/token": true,
		"http://127.0.0.1:8080/token":      true,
		"http://login.example.test/token":  false,
	} {
		settings := requiredSettings()
		federation := section(settings, "action_federation")
		delete(federation, "direct")
		federation["exchange"] = map[string]any{"token_endpoint": endpoint}
		writeSettings(t, settings)
		if _, err := Load(); (err == nil) != ok {
			t.Errorf("%s: Load() error = %v, want accepted %t", endpoint, err, ok)
		}
	}
}

func TestValidateHTTPURLRejectsUnsafeForms(t *testing.T) {
	for _, endpoint := range []string{
		"https://user:pass@example.test",
		"https://example.test/path?token=x",
		"https://example.test/path?",
		"https://example.test/path#fragment",
		"https://example.test/path#",
		"https://example.test:invalid/path",
		"https://example.test:65536/path",
		"relative",
	} {
		if err := validateHTTPURL("endpoint", endpoint); err == nil {
			t.Errorf("validateHTTPURL(%q) unexpectedly passed", endpoint)
		}
	}
}

func TestFrontendConfig(t *testing.T) {
	langfuse := func() map[string]any {
		return map[string]any{"base_url": "https://langfuse.example.test/", "project_id": "fixture-project"}
	}
	for name, test := range map[string]struct {
		frontend map[string]any
		want     string
	}{
		"plain HTTP Grafana": {
			map[string]any{"trace_search": map[string]any{
				"grafana_base_url": "http://grafana.example.test/", "tempo_datasource_uid": "tempo", "deployment_environment": "fixture",
			}},
			"must use HTTPS",
		},
		"trace search without its datasource": {
			map[string]any{"trace_search": map[string]any{
				"grafana_base_url": "https://grafana.example.test/", "deployment_environment": "fixture",
			}},
			"tempo_datasource_uid",
		},
		"one Environment Identity key": {
			map[string]any{"langfuse_search": func() map[string]any {
				l := langfuse()
				l["environment_identity_metadata_key"] = "identity"
				return l
			}()},
			"langfuse_search.environment_identity_keys",
		},
		"Headlamp without a cluster": {
			map[string]any{"headlamp": map[string]any{"base_url": "https://headlamp.example.test/"}},
			"cluster_name",
		},
		"Headlamp URL with a query": {
			map[string]any{"headlamp": map[string]any{"base_url": "https://headlamp.example.test/?x=1", "cluster_name": "fixture"}},
			"headlamp.base_url",
		},
	} {
		t.Run(name, func(t *testing.T) {
			refused(t, func(s map[string]any) { s["frontend_config"] = test.frontend }, test.want)
		})
	}

	settings := requiredSettings()
	settings["frontend_config"] = map[string]any{"langfuse_search": langfuse()}
	writeSettings(t, settings)
	c, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if got := c.Settings.GetFrontendConfig().GetLangfuseSearch(); got.GetSessionMetadataKey() != "attributes.litellm.metadata.spend_logs_metadata.agentplane.session_id" ||
		got.EnvironmentIdentityMetadataKey != nil {
		t.Fatalf("Langfuse settings = %v, want the Session key default and no Environment Identity filter", got)
	}
}

func TestOIDCComesFromTheFileAndSecretInputs(t *testing.T) {
	settings := requiredSettings()
	settings["oidc"] = map[string]any{
		"issuer": "https://auth.example.test/application/o/agentplane/", "public_base_url": "https://app.example.test",
		"session_max": "3600s", "session_idle": "600s", "session_activity_step": "60s", "token_renew_before": "0s",
	}
	writeSettings(t, settings)
	t.Setenv("AGENTPLANE_OIDC_CLIENT_ID", "client")
	t.Setenv("AGENTPLANE_OIDC_CLIENT_SECRET", "client-secret")
	t.Setenv("AGENTPLANE_OIDC_SESSION_SECRET", "session-secret")
	c, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if c.OIDC == nil || c.OIDC.Issuer != "https://auth.example.test/application/o/agentplane/" || c.OIDC.ClientSecret != "client-secret" ||
		c.OIDC.SessionMaxSeconds != 3600 || c.OIDC.TokenRenewBeforeSeconds != 0 {
		t.Fatalf("OIDC settings = %+v", c.OIDC)
	}
}

func TestPageSizes(t *testing.T) {
	settings := requiredSettings()
	settings["session_page_size"], settings["notice_page_size"] = 2, 1
	writeSettings(t, settings)
	c, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if c.Settings.GetSessionPageSize() != 2 || c.Settings.GetNoticePageSize() != 1 {
		t.Fatal("configured page sizes were not loaded")
	}
	for field, maximum := range map[string]int{"session_page_size": 200, "notice_page_size": 100} {
		for _, invalid := range []int{0, maximum + 1} {
			refused(t, func(s map[string]any) { s[field] = invalid }, field)
		}
	}
}

func TestInvalidSettingsFilesAreRefused(t *testing.T) {
	for name, contents := range map[string]string{
		"second document": "kubevirt_console_namespace: first\n---\nkubevirt_console_namespace: other\n",
		"malformed YAML":  "session_presets: [\n",
		"wrong type":      "system_status_timeout: soon\n",
	} {
		t.Run(name, func(t *testing.T) {
			t.Setenv(configFileEnv, configtest.WriteSettings(t, contents))
			if _, err := Load(); err == nil {
				t.Fatal("accepted an invalid settings file")
			}
		})
	}
	refused(t, func(s map[string]any) { s["http_read_header_timeout"] = "61s" }, "http_read_header_timeout")
}

func TestEnvironmentPresetsKeepTheListOrder(t *testing.T) {
	preset := func(name string) map[string]any {
		return map[string]any{"name": name, "session_preset": "default-session", "new_identity": map[string]any{}}
	}
	grouped := func(name string) map[string]any {
		return map[string]any{"name": name, "session_preset": "default-session", "existing_identity": "test-group"}
	}
	settings := requiredSettings()
	settings["environment_preset_list"] = []any{preset("zeta"), grouped("alpha")}
	writeSettings(t, settings)
	c, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	var got []string
	for _, preset := range c.Settings.GetEnvironmentPresetList() {
		got = append(got, preset.GetName()+"/"+preset.GetExistingIdentity())
	}
	if !slices.Equal(got, []string{"zeta/", "alpha/test-group"}) {
		t.Fatalf("list order and Identities = %v", got)
	}

	for name, test := range map[string]struct {
		change func(map[string]any)
		want   string
	}{
		"duplicate name": {
			func(s map[string]any) { s["environment_preset_list"] = []any{preset("alpha"), preset("alpha")} },
			"settings.environment_preset_names",
		},
		"Pod without memory": {
			func(s map[string]any) {
				entry := preset("small")
				size := map[string]any{"cpu": "1"}
				entry["kubernetes_pod"] = map[string]any{"resources": map[string]any{"requests": size, "limits": size}}
				s["environment_preset_list"] = []any{entry}
			},
			"memory",
		},
		"unnamed entry": {
			func(s map[string]any) { s["environment_preset_list"] = []any{preset("")} },
			"settings.environment_preset_names",
		},
		"no Identity": {
			func(s map[string]any) {
				entry := preset("unset")
				delete(entry, "new_identity")
				s["environment_preset_list"] = []any{entry}
			},
			"identity",
		},
		"empty Identity name": {
			func(s map[string]any) {
				entry := grouped("blank")
				entry["existing_identity"] = ""
				s["environment_preset_list"] = []any{entry}
			},
			"existing_identity",
		},
	} {
		t.Run(name, func(t *testing.T) { refused(t, test.change, test.want) })
	}
}

func TestVolumeDefaults(t *testing.T) {
	configure := func(settings map[string]any, capacity int64) {
		settings["environment_preset_list"] = []any{map[string]any{
			"name": "pooled", "session_preset": "default-session", "new_identity": map[string]any{},
			"workspace": map[string]any{"pool_name": "builds", "capacity_bytes": capacity},
		}}
	}
	const bytes = 1<<53 + 1
	settings := requiredSettings()
	configure(settings, bytes)
	writeSettings(t, settings)
	c, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if got := c.Settings.GetEnvironmentPresetList()[0].GetWorkspace().GetCapacityBytes(); got != bytes {
		t.Fatalf("capacity_bytes = %d, want %d", got, bytes)
	}
	for _, capacity := range []int64{-1, 0} {
		refused(t, func(s map[string]any) { configure(s, capacity) }, "capacity_bytes")
	}
}

func TestSettingsRejectWorkDirectoryAndSetupOnSamplerPreset(t *testing.T) {
	for _, tc := range []struct {
		name, field, value              string
		referenced, identity, wantError bool
	}{
		{name: "unpinned", identity: true},
		{name: "explicit cwd", field: "cwd", value: "/state/workspaces/{session_id}", identity: true, wantError: true},
		{name: "explicit empty setup", field: "setup_script", identity: true, wantError: true},
		{name: "unused preset with cwd", field: "cwd", value: "/state/test", wantError: true},
		{name: "referenced preset with setup", field: "setup_script", value: "echo hello", referenced: true, wantError: true},
		{name: "referenced preset with cwd", field: "cwd", value: "/state/test", referenced: true, wantError: true},
		{name: "referenced preset with own Identity", field: "setup_script", value: "echo hello", referenced: true, identity: true, wantError: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg := requiredSettings()
			section(section(cfg, "models"), "harnesses")["HARNESS_CENTRAL_SAMPLER"] = []string{"model-a"}
			preset := map[string]any{"title": "Sampler test preset", "harness": "HARNESS_CENTRAL_SAMPLER", "model": "model-a"}
			if tc.identity {
				preset["existing_identity"] = "test-identity"
			}
			if tc.field != "" {
				preset[tc.field] = tc.value
			}
			section(cfg, "session_presets")["test-sampler"] = preset
			if tc.referenced {
				cfg["environment_preset_list"].([]any)[0].(map[string]any)["session_preset"] = "test-sampler"
			}
			writeSettings(t, cfg)
			_, err := Load()
			if tc.wantError {
				if err == nil || !strings.Contains(err.Error(), `Sampler SessionPreset "test-sampler" cannot set setup_script or cwd`) {
					t.Fatalf("Load = %v, want Sampler preset validation error", err)
				}
			} else if err != nil {
				t.Fatal(err)
			}
		})
	}
}
