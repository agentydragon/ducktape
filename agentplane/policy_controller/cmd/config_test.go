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
	"google.golang.org/protobuf/proto"
	"gopkg.in/yaml.v3"
)

func requiredSettings() map[string]any {
	return map[string]any{
		"policy_namespace": "policies", "subject_namespaces": []string{"agents", "tools"},
		"accounts_namespace": "accounts", "database_max_connections": 8, "binding_sweep_interval": "60s",
		"grpc_tls": map[string]any{
			"listen": ":8083", "cert_file": "/run/server/tls.crt", "key_file": "/run/server/tls.key",
		},
		"environment_service": environmentServicePeer(peertls.SandboxControllerURI, peertls.PolicyControllerURI, 5),
	}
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
	if s := c.settings; !s.GetKubernetesEnabled() || s.GetPolicyNamespace() != "policies" || !slices.Equal(s.GetSubjectNamespaces(), []string{"agents", "tools"}) || s.GetAccountsNamespace() != "accounts" ||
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
			settings["environment_service"] = test.peer
			if test.peer == nil {
				delete(settings, "environment_service")
			}
			writeSettings(t, settings)
			c, err := loadConfig()
			if (err == nil) != test.ok {
				t.Fatalf("loadConfig() error = %v, want accepted %t", err, test.ok)
			}
			if test.ok && c.settings.GetEnvironmentService().GetTarget() != "environments.test.invalid:8082" {
				t.Fatalf("environment_service = %v", c.settings.GetEnvironmentService())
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
			settings := requiredSettings()
			settings["workload_issuer"] = "test-issuer"
			settings["workload_namespaces"] = []string{"agents", "tools"}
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
	issuing := func(readers map[string]any) map[string]any {
		settings := requiredSettings()
		settings["grpc_tls"].(map[string]any)["client_ca_file"] = "/run/client-ca/ca.crt"
		settings["workload_issuer"] = "test-issuer"
		settings["workload_namespaces"] = []string{"agents", "tools"}
		maps.Copy(settings, readers)
		return settings
	}
	for _, readers := range []map[string]any{
		{"workload_reader_namespaces": map[string][]string{scopedCaller: {"agents", "tools"}}},
		{"workload_reader_scopes": map[string]any{scopedCaller: map[string][]string{"namespaces": {"agents", "tools"}}}},
	} {
		writeSettings(t, issuing(readers))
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
		writeSettings(t, issuing(tc.readers))
		_, err := loadConfig()
		if got := settingstest.RuleIDs(t, err); !slices.Equal(got, []string{tc.rule}) {
			t.Errorf("%v violated rules %v, want [%s]", tc.readers, got, tc.rule)
		}
	}
	settings := issuing(map[string]any{"workload_reader_scopes": map[string]any{"spiffe://agentplane/agents/worker/test-id": map[string][]string{"namespaces": {"agents"}}}})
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
			s["claim_owners"] = map[string]string{"spiffe://agentplane/sessions": "session"}
		}, true},
		"unknown owner kind": {func(s map[string]any) {
			s["claim_owners"] = map[string]string{"spiffe://agentplane/sessions": "pod"}
		}, false},
		"owners without client CA": {func(s map[string]any) {
			s["grpc_tls"] = map[string]any{"listen": ":8083", "cert_file": "/run/server/tls.crt", "key_file": "/run/server/tls.key"}
			s["claim_owners"] = map[string]string{"spiffe://agentplane/sessions": "session"}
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

// CLEANUP(added 2026-12-17): drop the claim_owners forms once the field is reserved.
func TestClaimOwnerKindsReadEitherFormButNotBoth(t *testing.T) {
	withOwners := func(owners map[string]map[string]string) map[string]any {
		settings := requiredSettings()
		settings["grpc_tls"].(map[string]any)["client_ca_file"] = "/run/client-ca/ca.crt"
		for key, value := range owners {
			settings[key] = value
		}
		return settings
	}
	for _, tc := range []struct{ legacy, kind string }{
		{"sandbox", "CLAIM_OWNER_KIND_SANDBOX"}, {"session", "CLAIM_OWNER_KIND_SESSION"}, {"connection", "CLAIM_OWNER_KIND_CONNECTION"},
	} {
		for _, owners := range []map[string]map[string]string{
			{"claim_owners": {peertls.SessionsURI: tc.legacy}},
			{"claim_owner_kinds": {peertls.SessionsURI: tc.kind}},
		} {
			writeSettings(t, withOwners(owners))
			c, err := loadConfig()
			if err != nil {
				t.Fatal(err)
			}
			if got := c.claimOwners(); !maps.Equal(got, map[string]policyrpc.ClaimOwnerKind{peertls.SessionsURI: policyrpc.ClaimOwnerKind(tc.legacy)}) {
				t.Errorf("%v read as %v, want %s", owners, got, tc.legacy)
			}
		}
	}
	for _, tc := range []struct {
		owners map[string]map[string]string
		rule   string
	}{
		{map[string]map[string]string{
			"claim_owners":      {peertls.SessionsURI: "session"},
			"claim_owner_kinds": {peertls.SessionsURI: "CLAIM_OWNER_KIND_SESSION"},
		}, "message.oneof"},
		{map[string]map[string]string{"claim_owner_kinds": {peertls.SessionsURI: "99"}}, "enum.defined_only"},
		{map[string]map[string]string{"claim_owner_kinds": {peertls.SessionsURI: "CLAIM_OWNER_KIND_UNSPECIFIED"}}, "enum.not_in"},
	} {
		writeSettings(t, withOwners(tc.owners))
		_, err := loadConfig()
		if got := settingstest.RuleIDs(t, err); !slices.Equal(got, []string{tc.rule}) {
			t.Errorf("%v violated rules %v, want [%s]", tc.owners, got, tc.rule)
		}
	}
	settings := withOwners(map[string]map[string]string{"claim_owner_kinds": {peertls.SessionsURI: "CLAIM_OWNER_KIND_SESSION"}})
	delete(settings["grpc_tls"].(map[string]any), "client_ca_file")
	writeSettings(t, settings)
	if got := settingstest.RuleIDs(t, func() error { _, err := loadConfig(); return err }()); !slices.Equal(got, []string{"settings.service_client_trust"}) {
		t.Errorf("claim_owner_kinds without a client CA violated %v, want [settings.service_client_trust]", got)
	}
}

func TestEachRequiredSettingIsRequired(t *testing.T) {
	for omitted := range requiredSettings() {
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
			settings["subject_namespaces"] = subjects
			writeSettings(t, settings)
			if _, err := loadConfig(); err == nil {
				t.Fatal("started with a namespace name that cannot exist")
			}
		})
	}
}

func TestWorkloadIssuanceIsConfiguredWhole(t *testing.T) {
	for name, extra := range map[string]map[string]any{
		"an issuer without namespaces": {"workload_issuer": "test-workload-issuer"},
		"namespaces without an issuer": {"workload_namespaces": []string{"agents"}},
		"an invalid namespace":         {"workload_issuer": "test-workload-issuer", "workload_namespaces": []string{"Agents"}},
	} {
		t.Run(name, func(t *testing.T) {
			settings := requiredSettings()
			for key, value := range extra {
				settings[key] = value
			}
			writeSettings(t, settings)
			if _, err := loadConfig(); err == nil {
				t.Fatal("started with invalid workload issuance settings")
			}
		})
	}
	settings := requiredSettings()
	settings["workload_issuer"] = "test-workload-issuer"
	settings["workload_namespaces"] = []string{"agents", "tools"}
	writeSettings(t, settings)
	c, err := loadConfig()
	if err != nil {
		t.Fatal(err)
	}
	if c.settings.GetWorkloadIssuer() != "test-workload-issuer" || !slices.Equal(c.settings.GetWorkloadNamespaces(), []string{"agents", "tools"}) {
		t.Fatalf("workload issuance settings were not read: %v", c.settings)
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
		"multiple documents": "policy_namespace: policies\n---\naccounts_namespace: accounts\n",
		"scalar list":        "policy_namespace: policies\nsubject_namespaces: agents,tools\naccounts_namespace: accounts\n",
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

// nestedKubernetes moves requiredSettings' flat Kubernetes fields, plus issuance when issuer is set, under kubernetes.
// CLEANUP(added 2026-12-17): fold into requiredSettings once the flat fields are reserved.
func nestedKubernetes(issuer string, namespaces []string) map[string]any {
	settings := requiredSettings()
	kubernetes := map[string]any{}
	for _, key := range []string{"subject_namespaces", "accounts_namespace", "environment_service"} {
		kubernetes[key] = settings[key]
		delete(settings, key)
	}
	if issuer != "" {
		kubernetes["workload_issuance"] = map[string]any{"issuer": issuer, "namespaces": namespaces}
	}
	settings["kubernetes"] = kubernetes
	return settings
}

func TestKubernetesReadsLikeTheFlatFields(t *testing.T) {
	load := func(settings map[string]any) config {
		t.Helper()
		writeSettings(t, settings)
		c, err := loadConfig()
		if err != nil {
			t.Fatal(err)
		}
		return c
	}
	flat := requiredSettings()
	flat["workload_issuer"] = "test-workload-issuer"
	flat["workload_namespaces"] = []string{"agents", "tools"}
	for name, pair := range map[string][2]config{
		"with issuance":    {load(flat), load(nestedKubernetes("test-workload-issuer", []string{"agents", "tools"}))},
		"without issuance": {load(requiredSettings()), load(nestedKubernetes("", nil))},
	} {
		old, nested := pair[0], pair[1]
		if old.kubernetes == nil || !proto.Equal(old.kubernetes, nested.kubernetes) ||
			!proto.Equal(old.environmentService(), nested.environmentService()) || !slices.Equal(old.workloadNamespaces(), nested.workloadNamespaces()) {
			t.Errorf("%s: flat fields read as %v, kubernetes as %v", name, old.kubernetes, nested.kubernetes)
		}
	}
	if c := load(flat); c.kubernetes.GetWorkloadIssuance().GetIssuer() != "test-workload-issuer" || c.environmentService().GetTarget() != "environments.test.invalid:8082" {
		t.Errorf("flat Kubernetes settings = %v", c.kubernetes)
	}
	apiOnly := requiredSettings()
	apiOnly["kubernetes_enabled"] = false
	delete(apiOnly, "subject_namespaces")
	delete(apiOnly, "accounts_namespace")
	// The flat environment_service may be set without Kubernetes mode.
	if c := load(apiOnly); c.kubernetes != nil || c.environmentService() == nil {
		t.Errorf("API-only settings read Kubernetes %v, EnvironmentService %v", c.kubernetes, c.environmentService())
	}
}

func TestKubernetesRefusesTheFlatFieldsAndIncompleteSettings(t *testing.T) {
	for name, tc := range map[string]struct {
		change func(map[string]any)
		rule   string
	}{
		"and kubernetes_enabled": {func(s map[string]any) { s["kubernetes_enabled"] = true }, "settings.kubernetes_one_form"},
		"and subject_namespaces": {func(s map[string]any) { s["subject_namespaces"] = []string{"agents"} }, "settings.kubernetes_one_form"},
		"and workload_issuer": {func(s map[string]any) {
			s["workload_issuer"], s["workload_namespaces"] = "test-workload-issuer", []string{"agents"}
		}, "settings.kubernetes_one_form"},
		"no subject namespaces": {func(s map[string]any) { delete(s["kubernetes"].(map[string]any), "subject_namespaces") }, "repeated.min_items"},
		"no accounts namespace": {func(s map[string]any) { delete(s["kubernetes"].(map[string]any), "accounts_namespace") }, "required"},
		"no EnvironmentService": {func(s map[string]any) { delete(s["kubernetes"].(map[string]any), "environment_service") }, "required"},
		"issuance without issuer": {func(s map[string]any) {
			delete(s["kubernetes"].(map[string]any)["workload_issuance"].(map[string]any), "issuer")
		}, "required"},
		"issuance without namespaces": {func(s map[string]any) {
			delete(s["kubernetes"].(map[string]any)["workload_issuance"].(map[string]any), "namespaces")
		}, "repeated.min_items"},
		"readers outside issuance": {func(s map[string]any) {
			s["grpc_tls"].(map[string]any)["client_ca_file"] = "/run/client-ca/ca.crt"
			s["workload_reader_scopes"] = map[string]any{peertls.LLMIngressURI: map[string][]string{"namespaces": {"other"}}}
		}, "settings.workload_reader_scope"},
		"writers outside issuance": {func(s map[string]any) {
			s["grpc_tls"].(map[string]any)["client_ca_file"] = "/run/client-ca/ca.crt"
			s["workload_writer_namespaces"] = map[string]any{"sandbox_controller": []string{"other"}}
		}, "settings.workload_writer_scope"},
	} {
		settings := nestedKubernetes("test-workload-issuer", []string{"agents"})
		tc.change(settings)
		writeSettings(t, settings)
		_, err := loadConfig()
		if got := settingstest.RuleIDs(t, err); !slices.Equal(got, []string{tc.rule}) {
			t.Errorf("%s: violated rules %v, want [%s]", name, got, tc.rule)
		}
	}
	settings := nestedKubernetes("test-workload-issuer", []string{"agents"})
	settings["grpc_tls"].(map[string]any)["client_ca_file"] = "/run/client-ca/ca.crt"
	settings["workload_writer_namespaces"] = map[string]any{"sandbox_controller": []string{"agents"}}
	settings["workload_reader_scopes"] = map[string]any{peertls.LLMIngressURI: map[string][]string{"namespaces": {"agents"}}}
	writeSettings(t, settings)
	if c, err := loadConfig(); err != nil || !slices.Equal(c.workloadReaderNamespaces()[peertls.LLMIngressURI], []string{"agents"}) {
		t.Errorf("writers and readers inside kubernetes.workload_issuance: %v, %v", c.workloadReaderNamespaces(), err)
	}
}

func TestAPIOnlySettings(t *testing.T) {
	settings := requiredSettings()
	settings["kubernetes_enabled"] = false
	delete(settings, "subject_namespaces")
	delete(settings, "accounts_namespace")
	// Without EnvironmentService its Sandbox checks fail.
	delete(settings, "environment_service")
	writeSettings(t, settings)
	if c, err := loadConfig(); err != nil || c.settings.GetKubernetesEnabled() {
		t.Fatalf("API-only settings = %v, error %v", c.settings, err)
	}
	for setting, value := range map[string]any{
		"subject_namespaces":  []string{"agents"},
		"accounts_namespace":  "accounts",
		"workload_issuer":     "test-issuer",
		"workload_namespaces": []string{"agents"},
	} {
		t.Run(setting, func(t *testing.T) {
			withKubernetesSetting := requiredSettings()
			delete(withKubernetesSetting, "subject_namespaces")
			delete(withKubernetesSetting, "accounts_namespace")
			withKubernetesSetting["kubernetes_enabled"] = false
			withKubernetesSetting[setting] = value
			writeSettings(t, withKubernetesSetting)
			if _, err := loadConfig(); err == nil {
				t.Fatalf("accepted %s with Kubernetes disabled", setting)
			}
		})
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
			settings := requiredSettings()
			settings["workload_issuer"] = "test-issuer"
			settings["workload_namespaces"] = []string{"agents", "tools"}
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
