package main

import (
	"fmt"
	"maps"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	policyrpc "github.com/agentydragon/ducktape/agentplane/policy_controller/internal/rpc"
	"github.com/agentydragon/ducktape/agentplane/protosettings/settingstest"
	"github.com/agentydragon/ducktape/agentplane/testing/configtest"
	"gopkg.in/yaml.v3"
)

func requiredSettings() map[string]any {
	return map[string]any{
		"policy_namespace": "policies", "database_max_connections": 8, "binding_sweep_interval": "60s",
		"grpc_tls": map[string]any{
			"listen": ":8083", "cert_file": "/run/server/tls.crt", "key_file": "/run/server/tls.key",
		},
		"kubernetes": map[string]any{
			"subject_namespaces": []string{"agents", "tools"}, "accounts_namespace": "accounts",
			"environment_service": environmentServicePeer(peertls.SandboxControllerURI, peertls.PolicyControllerURI, 5),
		},
	}
}

func kubernetesSettings(settings map[string]any) map[string]any {
	return settings["kubernetes"].(map[string]any)
}

// issuing is requiredSettings issuing workload registrations in agents and tools.
func issuing() map[string]any {
	settings := requiredSettings()
	kubernetesSettings(settings)["workload_issuance"] = map[string]any{"issuer": "test-workload-issuer", "namespaces": []string{"agents", "tools"}}
	return settings
}

func environmentServicePeer(serverURI, clientURI string, timeoutSeconds float64) map[string]any {
	return map[string]any{"target": "environments.test.invalid:8082", "request_timeout": fmt.Sprintf("%gs", timeoutSeconds), "tls": map[string]any{
		"ca_file": "/run/test-ca/ca.crt", "server_uri": serverURI, "cert_file": "/run/test-svid/tls.crt",
		"key_file": "/run/test-svid/tls.key", "client_uri": clientURI,
	}}
}

func writeSettings(t *testing.T, settings map[string]any) {
	t.Helper()
	content, err := yaml.Marshal(settings)
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv(configFileEnv, configtest.WriteSettings(t, string(content)))
	t.Setenv(databaseURLEnv, "postgresql://test-user:test-password@db.test.invalid/policy")
}

func TestSettingsComeFromTheFile(t *testing.T) {
	settings := requiredSettings()
	settings["metrics_bind_address"] = ":9090"
	settings["health_probe_bind_address"] = ":9091"
	settings["grpc_tls"] = map[string]any{
		"listen": ":9092", "cert_file": "/run/server/tls.crt", "key_file": "/run/server/tls.key",
	}
	writeSettings(t, settings)
	// Generic environment overrides cannot change file values.
	t.Setenv("AGENTPLANE_POLICY_CONTROLLER_POLICY_NAMESPACE", "other")
	t.Setenv("AGENTPLANE_POLICY_CONTROLLER_SUBJECT_NAMESPACES", "other")
	c, err := loadConfig()
	if err != nil {
		t.Fatal(err)
	}
	if s, k := c.settings, c.settings.GetKubernetes(); s.GetPolicyNamespace() != "policies" || !slices.Equal(k.GetSubjectNamespaces(), []string{"agents", "tools"}) || k.GetAccountsNamespace() != "accounts" ||
		s.GetMetricsBindAddress() != ":9090" || s.GetHealthProbeBindAddress() != ":9091" || s.GetGrpcTls().GetListen() != ":9092" {
		t.Fatalf("settings were not read: %v", s)
	}
}

// Kubernetes mode requires it: its owner checks read EnvironmentService.
func TestEnvironmentServiceIsEnvironmentsReachedWithThePolicyControllerSVID(t *testing.T) {
	for name, test := range map[string]struct {
		peer map[string]any
		ok   bool
	}{
		"Environments":        {environmentServicePeer(peertls.SandboxControllerURI, peertls.PolicyControllerURI, 5), true},
		"another server":      {environmentServicePeer(peertls.AppURI, peertls.PolicyControllerURI, 5), false},
		"another client SVID": {environmentServicePeer(peertls.SandboxControllerURI, peertls.AppURI, 5), false},
		"no request timeout":  {environmentServicePeer(peertls.SandboxControllerURI, peertls.PolicyControllerURI, 0), false},
		"absent":              {nil, false},
	} {
		t.Run(name, func(t *testing.T) {
			settings := requiredSettings()
			kubernetesSettings(settings)["environment_service"] = test.peer
			if test.peer == nil {
				delete(kubernetesSettings(settings), "environment_service")
			}
			writeSettings(t, settings)
			c, err := loadConfig()
			if (err == nil) != test.ok {
				t.Fatalf("loadConfig() error = %v, want accepted %t", err, test.ok)
			}
			if test.ok && c.environmentService().GetTarget() != "environments.test.invalid:8082" {
				t.Fatalf("environment_service = %v", c.environmentService())
			}
		})
	}
}

func TestNonGRPCBindAddressesDefaultWhenOmitted(t *testing.T) {
	writeSettings(t, requiredSettings())
	c, err := loadConfig()
	if err != nil {
		t.Fatal(err)
	}
	if s := c.settings; s.GetMetricsBindAddress() != ":8080" || s.GetHealthProbeBindAddress() != ":8081" || s.GetGrpcTls().GetListen() != ":8083" {
		t.Fatalf("defaults were lost: %v", s)
	}
}

func TestRequiredGRPCTLSListenerUsesAbsoluteFiles(t *testing.T) {
	settings := requiredSettings()
	delete(settings, "grpc_tls")
	writeSettings(t, settings)
	if _, err := loadConfig(); err == nil {
		t.Fatal("accepted missing grpc_tls")
	}

	settings = requiredSettings()
	settings["grpc_tls"] = map[string]any{
		"listen": ":8083", "cert_file": "/run/agentplane/workload-tls/tls.crt", "key_file": "/run/agentplane/workload-tls/tls.key",
	}
	writeSettings(t, settings)
	c, err := loadConfig()
	if err != nil || c.settings.GetGrpcTls().GetListen() != ":8083" {
		t.Fatalf("TLS listener settings = %v, error %v", c.settings.GetGrpcTls(), err)
	}

	for name, tlsSettings := range map[string]map[string]any{
		"missing key":          {"listen": ":8083", "cert_file": "/run/cert.pem"},
		"relative certificate": {"listen": ":8083", "cert_file": "cert.pem", "key_file": "/run/key.pem"},
		"same health listener": {"listen": ":8081", "cert_file": "/run/cert.pem", "key_file": "/run/key.pem"},
	} {
		t.Run(name, func(t *testing.T) {
			settings := requiredSettings()
			settings["grpc_tls"] = tlsSettings
			writeSettings(t, settings)
			if _, err := loadConfig(); err == nil {
				t.Fatal("accepted invalid TLS listener settings")
			}
		})
	}
}

func TestPolicyServiceServiceAllowlistRequiresExplicitClientCA(t *testing.T) {
	for name, tlsSettings := range map[string]map[string]any{
		"no client CA": {
			"listen": ":8083", "cert_file": "/run/server/tls.crt", "key_file": "/run/server/tls.key",
		},
	} {
		t.Run(name, func(t *testing.T) {
			settings := requiredSettings()
			settings["reader_services"] = []string{"spiffe://agentplane/actions"}
			settings["grpc_tls"] = tlsSettings
			writeSettings(t, settings)
			if _, err := loadConfig(); err == nil {
				t.Fatal("accepted service callers without grpc_tls.client_ca_file")
			}
		})
	}

	settings := requiredSettings()
	settings["reader_services"] = []string{"spiffe://agentplane/actions"}
	settings["writer_services"] = []string{"spiffe://agentplane/egress-proxy"}
	settings["grpc_tls"] = map[string]any{
		"listen": ":8083", "cert_file": "/run/server/tls.crt", "key_file": "/run/server/tls.key",
		"client_ca_file": "/run/client-ca/ca.crt",
	}
	writeSettings(t, settings)
	c, err := loadConfig()
	if err != nil || c.settings.GetGrpcTls().GetClientCaFile() != "/run/client-ca/ca.crt" {
		t.Fatalf("service caller settings = %v, error %v", c.settings, err)
	}

	settings["reader_services"] = []string{"spiffe://agentplane/agents/worker"}
	writeSettings(t, settings)
	if _, err := loadConfig(); err == nil {
		t.Fatal("accepted a workload ID in the service caller allowlist")
	}
}

func TestScopedWorkloadReaderSettings(t *testing.T) {
	const scopedCaller = "spiffe://agentplane/llm-ingress"
	for _, tc := range []struct {
		name, caller  string
		namespaces    []any
		trust, accept bool
	}{
		{"valid scope", scopedCaller, []any{"agents"}, true, true},
		{"missing client CA", scopedCaller, []any{"agents"}, false, false},
		{"empty scope", scopedCaller, []any{}, true, false},
		{"unknown namespace", scopedCaller, []any{"other"}, true, false},
		{"non-string namespace", scopedCaller, []any{7}, true, false},
		{"workload URI", "spiffe://agentplane/agents/worker/test-id", []any{"agents"}, true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			settings := issuing()
			settings["workload_reader_namespaces"] = map[string][]any{tc.caller: tc.namespaces}
			if tc.trust {
				settings["grpc_tls"].(map[string]any)["client_ca_file"] = "/run/client-ca/ca.crt"
			}
			writeSettings(t, settings)
			c, err := loadConfig()
			if tc.accept {
				if err != nil || !slices.Equal(c.workloadReaderNamespaces()[tc.caller], []string{"agents"}) {
					t.Fatalf("scoped readers = %v, %v", c.workloadReaderNamespaces(), err)
				}
			} else if err == nil {
				t.Fatal("accepted an invalid workload reader scope")
			}
		})
	}
}

// CLEANUP(added 2026-12-17): drop the workload_reader_namespaces form once the field is reserved.
func TestWorkloadReaderScopesReadLikeTheListValueForm(t *testing.T) {
	const scopedCaller = "spiffe://agentplane/llm-ingress"
	withReaders := func(readers map[string]any) map[string]any {
		settings := issuing()
		settings["grpc_tls"].(map[string]any)["client_ca_file"] = "/run/client-ca/ca.crt"
		maps.Copy(settings, readers)
		return settings
	}
	for _, readers := range []map[string]any{
		{"workload_reader_namespaces": map[string][]string{scopedCaller: {"agents", "tools"}}},
		{"workload_reader_scopes": map[string]any{scopedCaller: map[string][]string{"namespaces": {"agents", "tools"}}}},
	} {
		writeSettings(t, withReaders(readers))
		c, err := loadConfig()
		if err != nil || !slices.Equal(c.workloadReaderNamespaces()[scopedCaller], []string{"agents", "tools"}) {
			t.Errorf("%v read as %v, %v", readers, c.workloadReaderNamespaces(), err)
		}
	}
	for _, tc := range []struct {
		readers map[string]any
		rule    string
	}{
		{map[string]any{
			"workload_reader_namespaces": map[string][]string{scopedCaller: {"agents"}},
			"workload_reader_scopes":     map[string]any{scopedCaller: map[string][]string{"namespaces": {"agents"}}},
		}, "message.oneof"},
		{map[string]any{"workload_reader_scopes": map[string]any{scopedCaller: map[string][]string{"namespaces": {"other"}}}}, "settings.workload_reader_scope"},
		{map[string]any{"workload_reader_scopes": map[string]any{scopedCaller: map[string][]string{"namespaces": {}}}}, "repeated.min_items"},
		{map[string]any{"workload_reader_scopes": map[string]any{scopedCaller: map[string][]string{"namespaces": {"agents", "agents"}}}}, "repeated.unique"},
	} {
		writeSettings(t, withReaders(tc.readers))
		_, err := loadConfig()
		if got := settingstest.RuleIDs(t, err); !slices.Equal(got, []string{tc.rule}) {
			t.Errorf("%v violated rules %v, want [%s]", tc.readers, got, tc.rule)
		}
	}
	settings := withReaders(map[string]any{"workload_reader_scopes": map[string]any{"spiffe://agentplane/agents/worker/test-id": map[string][]string{"namespaces": {"agents"}}}})
	writeSettings(t, settings)
	if _, err := loadConfig(); err == nil {
		t.Error("accepted a workload SPIFFE ID as a scoped reader")
	}
}

func TestIdentityRecordCallerSettings(t *testing.T) {
	tls := map[string]any{
		"listen": ":8083", "cert_file": "/run/server/tls.crt", "key_file": "/run/server/tls.key",
		"client_ca_file": "/run/client-ca/ca.crt",
	}
	for name, tc := range map[string]struct {
		set func(map[string]any)
		ok  bool
	}{
		"claim owners": {func(s map[string]any) {
			s["claim_owner_kinds"] = map[string]string{"spiffe://agentplane/sessions": "CLAIM_OWNER_KIND_SESSION"}
		}, true},
		"unknown owner kind": {func(s map[string]any) {
			s["claim_owner_kinds"] = map[string]string{"spiffe://agentplane/sessions": "CLAIM_OWNER_KIND_POD"}
		}, false},
		"owners without client CA": {func(s map[string]any) {
			s["grpc_tls"] = map[string]any{"listen": ":8083", "cert_file": "/run/server/tls.crt", "key_file": "/run/server/tls.key"}
			s["claim_owner_kinds"] = map[string]string{"spiffe://agentplane/sessions": "CLAIM_OWNER_KIND_SESSION"}
		}, false},
	} {
		t.Run(name, func(t *testing.T) {
			settings := requiredSettings()
			settings["grpc_tls"] = tls
			tc.set(settings)
			writeSettings(t, settings)
			if _, err := loadConfig(); (err == nil) != tc.ok {
				t.Fatalf("loadConfig error = %v, want ok=%t", err, tc.ok)
			}
		})
	}
}

func TestClaimOwnerKinds(t *testing.T) {
	withOwners := func(owners map[string]string) map[string]any {
		settings := requiredSettings()
		settings["grpc_tls"].(map[string]any)["client_ca_file"] = "/run/client-ca/ca.crt"
		settings["claim_owner_kinds"] = owners
		return settings
	}
	for kind, want := range map[string]policyrpc.ClaimOwnerKind{
		"CLAIM_OWNER_KIND_SANDBOX": policyrpc.ClaimOwnerSandbox, "CLAIM_OWNER_KIND_SESSION": policyrpc.ClaimOwnerSession,
		"CLAIM_OWNER_KIND_CONNECTION": policyrpc.ClaimOwnerConnection,
	} {
		writeSettings(t, withOwners(map[string]string{peertls.SessionsURI: kind}))
		c, err := loadConfig()
		if err != nil {
			t.Fatal(err)
		}
		if got := c.claimOwners(); !maps.Equal(got, map[string]policyrpc.ClaimOwnerKind{peertls.SessionsURI: want}) {
			t.Errorf("%s read as %v, want %s", kind, got, want)
		}
	}
	for kind, rule := range map[string]string{"99": "enum.defined_only", "CLAIM_OWNER_KIND_UNSPECIFIED": "enum.not_in"} {
		writeSettings(t, withOwners(map[string]string{peertls.SessionsURI: kind}))
		_, err := loadConfig()
		if got := settingstest.RuleIDs(t, err); !slices.Equal(got, []string{rule}) {
			t.Errorf("%s violated rules %v, want [%s]", kind, got, rule)
		}
	}
	settings := withOwners(map[string]string{peertls.SessionsURI: "CLAIM_OWNER_KIND_SESSION"})
	delete(settings["grpc_tls"].(map[string]any), "client_ca_file")
	writeSettings(t, settings)
	if got := settingstest.RuleIDs(t, func() error { _, err := loadConfig(); return err }()); !slices.Equal(got, []string{"settings.service_client_trust"}) {
		t.Errorf("claim_owner_kinds without a client CA violated %v, want [settings.service_client_trust]", got)
	}
}

func TestEachRequiredSettingIsRequired(t *testing.T) {
	for omitted := range requiredSettings() {
		if omitted == "kubernetes" {
			continue // Absent kubernetes means API-only: TestAPIOnlySettings.
		}
		t.Run(omitted, func(t *testing.T) {
			settings := requiredSettings()
			delete(settings, omitted)
			writeSettings(t, settings)
			if _, err := loadConfig(); err == nil {
				t.Fatalf("started without %s", omitted)
			}
		})
	}
}

func TestInvalidNamespaceNamesAreRefused(t *testing.T) {
	for _, subjects := range [][]string{{"agents", ""}, {"agents", " tools"}, {"Agents"}} {
		t.Run(strings.Join(subjects, ","), func(t *testing.T) {
			settings := requiredSettings()
			kubernetesSettings(settings)["subject_namespaces"] = subjects
			writeSettings(t, settings)
			if _, err := loadConfig(); err == nil {
				t.Fatal("started with a namespace name that cannot exist")
			}
		})
	}
}

func TestMissingOrUnreadableFileIsRefused(t *testing.T) {
	for _, path := range []string{"", filepath.Join(t.TempDir(), "missing.yaml")} {
		t.Run(path, func(t *testing.T) {
			t.Setenv(configFileEnv, path)
			if _, err := loadConfig(); err == nil {
				t.Fatal("started without a readable settings file")
			}
		})
	}
}

func TestInvalidSettingsFilesAreRefused(t *testing.T) {
	for name, content := range map[string]string{
		"empty":              "",
		"multiple documents": "policy_namespace: policies\n---\npolicy_namespace: other\n",
		"scalar list":        "policy_namespace: policies\nkubernetes:\n  subject_namespaces: agents,tools\n",
	} {
		t.Run(name, func(t *testing.T) {
			t.Setenv(configFileEnv, configtest.WriteSettings(t, content))
			if _, err := loadConfig(); err == nil {
				t.Fatal("started with invalid settings file")
			}
		})
	}
}

func TestSettingsIgnoreAdditions(t *testing.T) {
	settings := requiredSettings()
	settings["unknown"] = "value"
	settings["identity_store"] = "database"
	writeSettings(t, settings)
	if _, err := loadConfig(); err != nil {
		t.Fatal(err)
	}
}

func TestDatabaseSettingsAreValidatedTogether(t *testing.T) {
	for _, connections := range []int{0, -1, 101} {
		settings := requiredSettings()
		settings["database_max_connections"] = connections
		writeSettings(t, settings)
		if _, err := loadConfig(); err == nil {
			t.Fatalf("started with database_max_connections %d", connections)
		}
	}
	writeSettings(t, requiredSettings())
	t.Setenv(databaseURLEnv, "")
	if _, err := loadConfig(); err == nil {
		t.Fatal("started without the database URL")
	}
	writeSettings(t, requiredSettings())
	c, err := loadConfig()
	if err != nil || c.databaseURL == "" || c.settings.GetDatabaseMaxConnections() != 8 {
		t.Fatalf("database settings = %v, error %v", c.settings, err)
	}
}

func TestBindingSweepIntervalIsRequiredAndBounded(t *testing.T) {
	for _, seconds := range []int{0, -1, 3601} {
		settings := requiredSettings()
		settings["binding_sweep_interval"] = fmt.Sprintf("%ds", seconds)
		writeSettings(t, settings)
		if _, err := loadConfig(); err == nil {
			t.Fatalf("started with binding_sweep_interval %ds", seconds)
		}
	}
	settings := requiredSettings()
	delete(settings, "binding_sweep_interval")
	writeSettings(t, settings)
	if _, err := loadConfig(); err == nil {
		t.Fatal("started without binding_sweep_interval")
	}
}

func TestKubernetesRefusesIncompleteSettings(t *testing.T) {
	for name, tc := range map[string]struct {
		change func(map[string]any)
		rule   string
	}{
		"no subject namespaces": {func(s map[string]any) { delete(s["kubernetes"].(map[string]any), "subject_namespaces") }, "repeated.min_items"},
		"no accounts namespace": {func(s map[string]any) { delete(s["kubernetes"].(map[string]any), "accounts_namespace") }, "required"},
		"no EnvironmentService": {func(s map[string]any) { delete(s["kubernetes"].(map[string]any), "environment_service") }, "required"},
		"issuance without issuer": {func(s map[string]any) {
			delete(s["kubernetes"].(map[string]any)["workload_issuance"].(map[string]any), "issuer")
		}, "required"},
		"issuance without namespaces": {func(s map[string]any) {
			delete(s["kubernetes"].(map[string]any)["workload_issuance"].(map[string]any), "namespaces")
		}, "repeated.min_items"},
		"invalid issuance namespace": {func(s map[string]any) {
			s["kubernetes"].(map[string]any)["workload_issuance"].(map[string]any)["namespaces"] = []string{"Agents"}
		}, "string.pattern"},
		"readers outside issuance": {func(s map[string]any) {
			s["grpc_tls"].(map[string]any)["client_ca_file"] = "/run/client-ca/ca.crt"
			s["workload_reader_scopes"] = map[string]any{peertls.LLMIngressURI: map[string][]string{"namespaces": {"other"}}}
		}, "settings.workload_reader_scope"},
		"writers outside issuance": {func(s map[string]any) {
			s["grpc_tls"].(map[string]any)["client_ca_file"] = "/run/client-ca/ca.crt"
			s["workload_writer_namespaces"] = map[string]any{"sandbox_controller": []string{"other"}}
		}, "settings.workload_writer_scope"},
	} {
		settings := issuing()
		tc.change(settings)
		writeSettings(t, settings)
		_, err := loadConfig()
		if got := settingstest.RuleIDs(t, err); !slices.Equal(got, []string{tc.rule}) {
			t.Errorf("%s: violated rules %v, want [%s]", name, got, tc.rule)
		}
	}
	settings := issuing()
	settings["grpc_tls"].(map[string]any)["client_ca_file"] = "/run/client-ca/ca.crt"
	settings["workload_writer_namespaces"] = map[string]any{"sandbox_controller": []string{"agents"}}
	settings["workload_reader_scopes"] = map[string]any{peertls.LLMIngressURI: map[string][]string{"namespaces": {"agents"}}}
	writeSettings(t, settings)
	c, err := loadConfig()
	if err != nil || !slices.Equal(c.workloadReaderNamespaces()[peertls.LLMIngressURI], []string{"agents"}) {
		t.Fatalf("writers and readers inside kubernetes.workload_issuance: %v, %v", c.workloadReaderNamespaces(), err)
	}
	if !slices.Equal(c.workloadNamespaces(), []string{"agents", "tools"}) || c.settings.GetKubernetes().GetWorkloadIssuance().GetIssuer() != "test-workload-issuer" {
		t.Errorf("workload issuance = %v", c.settings.GetKubernetes().GetWorkloadIssuance())
	}
}

func TestAPIOnlySettings(t *testing.T) {
	settings := requiredSettings()
	delete(settings, "kubernetes")
	writeSettings(t, settings)
	if c, err := loadConfig(); err != nil || c.settings.GetKubernetes() != nil || c.environmentService() != nil {
		t.Fatalf("API-only settings = %v, error %v", c.settings, err)
	}
	// A file from before the kubernetes message still loads as API-only: the retired flat keys are unknown keys.
	settings["kubernetes_enabled"] = false
	writeSettings(t, settings)
	if c, err := loadConfig(); err != nil || c.settings.GetKubernetes() != nil {
		t.Fatalf("API-only settings with kubernetes_enabled: false = %v, error %v", c.settings, err)
	}
}

func TestWorkloadWriterScopesAreIssuerNamespaces(t *testing.T) {
	for name, test := range map[string]struct {
		writers map[string]any
		ok      bool
	}{
		"inside":             {map[string]any{"sandbox_controller": []string{"agents"}, "standing": []string{"tools"}}, true},
		"actions outside":    {map[string]any{"sandbox_controller": []string{"agents"}, "actions": []string{"other"}}, false},
		"standing outside":   {map[string]any{"sandbox_controller": []string{"agents"}, "standing": []string{"other"}}, false},
		"no Sandbox writers": {map[string]any{"actions": []string{"agents"}}, false},
	} {
		t.Run(name, func(t *testing.T) {
			settings := issuing()
			settings["workload_writer_namespaces"] = test.writers
			settings["grpc_tls"].(map[string]any)["client_ca_file"] = "/run/client-ca/ca.crt"
			writeSettings(t, settings)
			c, err := loadConfig()
			if (err == nil) != test.ok {
				t.Fatalf("loadConfig() error = %v, want accepted %t", err, test.ok)
			}
			if test.ok && !slices.Equal(c.workloadWriterNamespaces().Standing, []string{"tools"}) {
				t.Fatalf("workload writers = %+v", c.workloadWriterNamespaces())
			}
		})
	}
}
