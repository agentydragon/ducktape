package controlplane

import (
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/controlplane/environments/environmentsconfig"
	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	"github.com/agentydragon/ducktape/agentplane/net/peertls/peertlsconfig"
	"github.com/agentydragon/ducktape/agentplane/policy/client/identitycache"
	"github.com/agentydragon/ducktape/agentplane/policy/client/identityclaims"
	"github.com/agentydragon/ducktape/agentplane/protosettings/settingstest"
	"github.com/agentydragon/ducktape/agentplane/testing/configtest"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/durationpb"
)

// Harness lists are ListValues, which protovalidate-py cannot inspect, so Go checks them.
func TestRuntimeCatalogHarnessesListConfiguredModels(t *testing.T) {
	for name, harness := range map[string]string{
		"unknown model": "HARNESS_CLAUDE: [model-a, model-b]",
		"non-string":    "HARNESS_CLAUDE: [model-a, 7]",
	} {
		t.Run(name, func(t *testing.T) {
			t.Setenv(configFileEnv, settingsFile(t, baseSettings+strings.Replace(catalogSettings, "HARNESS_CLAUDE: [model-a]", harness, 1)))
			if _, err := LoadControlPlaneConfig(testDatabaseURL); err == nil {
				t.Fatal("accepted a harness listing no configured model")
			}
		})
	}
}

func TestLoadConfigReadsYAMLAndIgnoresPerSettingEnvironment(t *testing.T) {
	t.Setenv(configFileEnv, settingsFile(t, validSettings))
	for _, name := range []string{
		"NAMESPACE",
		"METRICS_BIND_ADDRESS",
		"HEALTH_PROBE_BIND_ADDRESS",
		"RUNNER_GATEWAY_TARGET",
		"RUNNER_SECURITY",
	} {
		t.Setenv("AGENTPLANE_SANDBOX_CONTROLLER_"+name, "from-environment")
	}

	c, err := LoadControlPlaneConfig(testDatabaseURL)
	if err != nil {
		t.Fatal(err)
	}
	want := &environmentsconfig.Settings{
		PolicyService:                c.settings.GetPolicyService(),
		IdentityClaims:               &environmentsconfig.IdentityClaims{State: &environmentsconfig.IdentityClaims_Disabled_{Disabled: &environmentsconfig.IdentityClaims_Disabled{}}},
		Namespace:                    proto.String("agentplane"),
		MetricsBindAddress:           proto.String(":9090"),
		HealthProbeBindAddress:       proto.String(":9091"),
		LifecycleGatewayTarget:       proto.String("runtime-gateway:8443"),
		PodSetupConfigMap:            proto.String("test-pod-setup"),
		EnvironmentService:           c.settings.GetEnvironmentService(),
		RuntimeWatchHeartbeatTimeout: durationpb.New(1500 * time.Millisecond),
		QuiesceTimeout:               durationpb.New(7 * time.Second),
		RunnerGatewayTls: &peertlsconfig.ClientTLS{
			CaFile:    proto.String("/run/agentplane/workload-trust/ca.crt"),
			ServerUri: proto.String(peertls.SessionDispatcherURI),
			CertFile:  proto.String("/run/agentplane/sandbox-controller-client-tls/tls.crt"),
			KeyFile:   proto.String("/run/agentplane/sandbox-controller-client-tls/tls.key"),
			ClientUri: proto.String(peertls.EnvironmentControllerURI),
		},
		RecordStore: &environmentsconfig.RecordStore{DatabaseMaxConnections: proto.Int32(4)},
		RunnerSecurity: &peertlsconfig.Security{Transport: &peertlsconfig.Security_Mtls{Mtls: &peertlsconfig.TLS{
			CertFile: proto.String("/run/agentplane/sandbox-controller-client-tls/tls.crt"),
			KeyFile:  proto.String("/run/agentplane/sandbox-controller-client-tls/tls.key"),
			CaFile:   proto.String("/run/agentplane/workload-trust/ca.crt"),
		}}},
	}
	if !proto.Equal(c.settings, want) || c.databaseURL != testDatabaseURL {
		t.Fatalf("unexpected settings: %v", c.settings)
	}
}

func TestLoadConfigRequiresConfigFilePath(t *testing.T) {
	t.Setenv(configFileEnv, " \t")
	if _, err := LoadControlPlaneConfig(testDatabaseURL); err == nil {
		t.Fatal("started without a settings file path")
	}
}

func TestLoadConfigRejectsMissingFile(t *testing.T) {
	t.Setenv(configFileEnv, filepath.Join(t.TempDir(), "missing.yaml"))
	if _, err := LoadControlPlaneConfig(testDatabaseURL); err == nil {
		t.Fatal("started without the required settings file")
	}
}

func TestBindAddressesDefaultWhenOmittedFromYAML(t *testing.T) {
	settings := strings.Replace(validSettings, "metrics_bind_address: \":9090\"\n", "", 1)
	settings = strings.Replace(settings, "health_probe_bind_address: \":9091\"\n", "", 1)
	t.Setenv(configFileEnv, settingsFile(t, settings))

	c, err := LoadControlPlaneConfig(testDatabaseURL)
	if err != nil {
		t.Fatal(err)
	}
	if c.settings.GetMetricsBindAddress() != ":8080" || c.settings.GetHealthProbeBindAddress() != ":8081" {
		t.Fatalf("bind address defaults were lost: %v", c.settings)
	}
}

func TestLoadConfigRejectsInvalidSettingsFiles(t *testing.T) {
	missing := map[string]string{
		"namespace":                       "namespace: agentplane\n",
		"lifecycle_gateway_target":        "lifecycle_gateway_target: runtime-gateway:8443\n",
		"runner_gateway_tls":              runnerGatewayTLSSettings,
		"identity_claims":                 "identity_claims:\n  disabled: {}\n",
		"runtime_watch_heartbeat_timeout": "runtime_watch_heartbeat_timeout: 1.5s\n",
		"quiesce_timeout":                 "quiesce_timeout: 7s\n",
		"runner_security":                 "runner_security:\n  mtls:\n    cert_file: /run/agentplane/sandbox-controller-client-tls/tls.crt\n    key_file: /run/agentplane/sandbox-controller-client-tls/tls.key\n    ca_file: /run/agentplane/workload-trust/ca.crt\n",
	}
	cases := map[string]string{
		"malformed YAML":     "namespace: [unclosed\n",
		"multiple documents": validSettings + "---\n{}\n",
		"empty metrics bind address": strings.Replace(
			validSettings, "metrics_bind_address: \":9090\"\n", "metrics_bind_address: \"\"\n", 1,
		),
		"empty health probe bind address": strings.Replace(
			validSettings, "health_probe_bind_address: \":9091\"\n", "health_probe_bind_address: \"\"\n", 1,
		),
		"missing runner security transport": strings.Replace(
			validSettings, missing["runner_security"], "runner_security: {}\n", 1,
		),
		"incomplete runner security TLS": strings.Replace(
			validSettings, "    key_file: /run/agentplane/sandbox-controller-client-tls/tls.key\n", "", 1,
		),
	}
	for _, field := range []string{"runtime_watch_heartbeat_timeout", "quiesce_timeout"} {
		for _, value := range []string{"0s", "-1s", "invalid"} {
			cases[field+": "+value] = strings.Replace(validSettings, missing[field], field+": "+value+"\n", 1)
		}
	}
	for name, line := range missing {
		content := strings.Replace(validSettings, line, "", 1)
		if content == validSettings {
			t.Fatalf("test fixture no longer contains %s", name)
		}
		cases["missing "+name] = content
	}

	for name, content := range cases {
		t.Run(name, func(t *testing.T) {
			t.Setenv(configFileEnv, settingsFile(t, content))
			if _, err := LoadControlPlaneConfig(testDatabaseURL); err == nil {
				t.Fatal("started with invalid settings")
			}
		})
	}
}

func TestRunnerGatewayCallerMustBeTheControllerSVID(t *testing.T) {
	for name, invalid := range map[string]string{
		"missing roots":  strings.Replace(validSettings, "  ca_file: /run/agentplane/workload-trust/ca.crt\n  server_uri:", "  server_uri:", 1),
		"missing server": strings.Replace(validSettings, "  server_uri: spiffe://agentplane/session-dispatcher\n", "", 1),
		"missing SVID":   strings.Replace(validSettings, "  client_uri: spiffe://agentplane/sandbox-controller\n", "", 1),
		"other role":     strings.Replace(validSettings, "client_uri: spiffe://agentplane/sandbox-controller", "client_uri: spiffe://agentplane/app", 1),
		"partial":        strings.Replace(validSettings, "  key_file: /run/agentplane/sandbox-controller-client-tls/tls.key\n  client_uri:", "  client_uri:", 1),
	} {
		t.Run(name, func(t *testing.T) {
			if invalid == validSettings {
				t.Fatal("test fixture no longer contains the replaced setting")
			}
			t.Setenv(configFileEnv, settingsFile(t, invalid))
			if _, err := LoadControlPlaneConfig(testDatabaseURL); err == nil {
				t.Fatal("accepted an invalid runner Gateway caller")
			}
		})
	}
}

const environmentServiceSettings = `environment_service:
  environment_ownership_duration: 120s
  environment_writer_timeout: 45s
  minimum_idle_suspend_after: 60s
  policy_namespace: test-policy
  service_readers: [spiffe://agentplane/app]
  service_managers: [spiffe://agentplane/app]
  service_operators: [spiffe://agentplane/app]
  service_delegation:
    actors:
      - spiffe_id: spiffe://agentplane/actions
    methods: [/agentplane.environments.v1.EnvironmentService/ResumeEnvironment]
`

func TestLoadServiceCallerMethods(t *testing.T) {
	const (
		caller = peertls.SystemTestRuntimeProxyReaderURI
		method = "/agentplane.environments.v1.EnvironmentService/GetEnvironment"
		legacy = "  service_readers: [spiffe://agentplane/app]\n  service_managers: [spiffe://agentplane/app]\n"
	)
	settings := strings.Replace(environmentServiceSettings, legacy, "", 1) +
		"  wake_service_callers: [" + caller + "]\n"
	mapSettings := "  service_caller_methods:\n    callers:\n      " + caller + ":\n        methods: [" + method + "]\n"
	for _, test := range []struct {
		name, data, wantError string
	}{
		{name: "named method with lifecycle settings", data: mapSettings},
		{name: "empty map", data: "  service_caller_methods: {}\n"},
		{name: "unknown RPC", data: strings.Replace(mapSettings, method, method+"Typo", 1), wantError: "unknown EnvironmentService RPC"},
		{name: "mixed formats", data: mapSettings + legacy, wantError: "cannot be combined with legacy RPC caller lists"},
	} {
		t.Run(test.name, func(t *testing.T) {
			t.Setenv(configFileEnv, settingsFile(t, baseSettings+settings+test.data))
			config, err := LoadControlPlaneConfig(testDatabaseURL)
			if test.wantError != "" {
				if err == nil || !strings.Contains(err.Error(), test.wantError) {
					t.Fatalf("LoadControlPlaneConfig() = %v, want %q", err, test.wantError)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			service := config.settings.GetEnvironmentService()
			if service.GetServiceCallerMethods() == nil || len(service.GetServiceOperators()) != 1 ||
				len(service.GetWakeServiceCallers()) != 1 || service.GetWakeServiceCallers()[0] != caller {
				t.Fatal("direct grants and lifecycle settings must be independently present")
			}
			got := service.GetServiceCallerMethods().GetCallers()[caller].GetMethods()
			if test.data == mapSettings && (len(got) != 1 || got[0] != method) {
				t.Fatalf("parsed methods = %v, want [%s]", got, method)
			}
			if test.data != mapSettings && len(service.GetServiceCallerMethods().GetCallers()) != 0 {
				t.Fatal("an explicit empty mapping must not acquire legacy grants")
			}
		})
	}
}

// A pass renews the claim when it starts; the claim must outlast that pass and the next one.
func TestEnvironmentOwnershipOutlastsTwoWriterPasses(t *testing.T) {
	for _, tc := range []struct {
		ownership, writer string
		valid             bool
	}{
		{ownership: "30s", writer: "10s", valid: true},
		{ownership: "20s", writer: "10s", valid: false},
		{ownership: "90s", writer: "45s", valid: false},
	} {
		t.Run(tc.ownership+"/"+tc.writer, func(t *testing.T) {
			settings := strings.Replace(environmentServiceSettings, "environment_ownership_duration: 120s", "environment_ownership_duration: "+tc.ownership, 1)
			settings = strings.Replace(settings, "environment_writer_timeout: 45s", "environment_writer_timeout: "+tc.writer, 1)
			t.Setenv(configFileEnv, settingsFile(t, baseSettings+settings))
			if _, err := LoadControlPlaneConfig(testDatabaseURL); (err == nil) != tc.valid {
				t.Fatalf("LoadControlPlaneConfig() error = %v, want valid %v", err, tc.valid)
			}
		})
	}
}

const environmentRuntimeProxySettings = `  runtime_proxy:
    runner_security:
      insecure: {}
`

func TestEnvironmentServiceIsRequiredAndStrict(t *testing.T) {
	t.Setenv(configFileEnv, settingsFile(t, baseSettings+environmentServiceSettings))
	c, err := LoadControlPlaneConfig(testDatabaseURL)
	if err != nil {
		t.Fatal(err)
	}
	service := c.settings.GetEnvironmentService()
	if service.RuntimeProxy != nil ||
		len(service.GetServiceReaders()) != 1 || service.GetServiceReaders()[0] != peertls.AppURI {
		t.Fatalf("lost EnvironmentService peer roles: %v", service)
	}
	for name, invalid := range map[string]string{
		"absent":                  "",
		"no duration":             strings.Replace(environmentServiceSettings, "  environment_ownership_duration: 120s\n", "", 1),
		"no writer timeout":       strings.Replace(environmentServiceSettings, "  environment_writer_timeout: 45s\n", "", 1),
		"no idle suspend minimum": strings.Replace(environmentServiceSettings, "  minimum_idle_suspend_after: 60s\n", "", 1),
		"incomplete":              "environment_service: {}\n",
		"wrong service role":      strings.Replace(environmentServiceSettings, "[spiffe://agentplane/app]", "[spiffe://agentplane/test-unknown]", 1),
		"foreign method":          strings.Replace(environmentServiceSettings, "/agentplane.environments.v1.EnvironmentService/ResumeEnvironment", "/other.Service/Method", 1),
	} {
		t.Run(name, func(t *testing.T) {
			t.Setenv(configFileEnv, settingsFile(t, baseSettings+invalid))
			if _, err := LoadControlPlaneConfig(testDatabaseURL); err == nil {
				t.Fatal("accepted invalid EnvironmentService settings")
			}
		})
	}
}

func TestEnvironmentRuntimeProxyIsOptionalAndStrict(t *testing.T) {
	t.Setenv(configFileEnv, settingsFile(t, baseSettings+environmentServiceSettings))
	c, err := LoadControlPlaneConfig(testDatabaseURL)
	if err != nil {
		t.Fatal(err)
	}
	if c.settings.GetEnvironmentService().RuntimeProxy != nil {
		t.Fatalf("omitted runtime_proxy was populated: %v", c.settings.GetEnvironmentService().GetRuntimeProxy())
	}

	t.Setenv(configFileEnv, settingsFile(t, baseSettings+environmentServiceSettings+environmentRuntimeProxySettings))
	c, err = LoadControlPlaneConfig(testDatabaseURL)
	if err != nil {
		t.Fatal(err)
	}
	runtimeProxy := c.settings.GetEnvironmentService().GetRuntimeProxy()
	if runtimeProxy == nil ||
		runtimeProxy.GetRunnerSecurity().GetInsecure() == nil || len(runtimeProxy.GetReaders()) != 0 ||
		len(runtimeProxy.GetControllerCallers()) != 0 {
		t.Fatalf("runtime_proxy defaults or settings were lost: %v", runtimeProxy)
	}

	invalid := map[string]string{
		"missing runner security": "  runtime_proxy:\n    readers: [spiffe://agentplane/app]\n",
		"empty runner security":   strings.Replace(environmentRuntimeProxySettings, "      insecure: {}", "      {}", 1),
	}
	for _, field := range []string{"readers", "controller_callers"} {
		invalid[field+" service ID"] = environmentRuntimeProxySettings + "    " + field + ": [spiffe://agentplane/unknown]\n"
	}
	for name, runtimeProxySettings := range invalid {
		t.Run(name, func(t *testing.T) {
			t.Setenv(configFileEnv, settingsFile(t, baseSettings+environmentServiceSettings+runtimeProxySettings))
			if _, err := LoadControlPlaneConfig(testDatabaseURL); err == nil {
				t.Fatal("accepted invalid runtime_proxy settings")
			}
		})
	}
}

func TestPolicyServiceMustBeACompleteMutualTLSCallerAsTheController(t *testing.T) {
	load := func(t *testing.T, block string) (string, error) {
		t.Setenv(configFileEnv, settingsFile(t, settingsWithoutPolicyService+block+recordStoreSettings))
		c, err := LoadControlPlaneConfig(testDatabaseURL)
		return c.settings.GetPolicyService().GetTarget(), err
	}
	configtest.CheckPolicyService(t, peertls.EnvironmentControllerURI, peertls.AppURI, func(t *testing.T, block string) (string, error) {
		return load(t, environmentServiceSettings+block)
	})
	if target, err := load(t, environmentServiceSettings+policyServiceSettings+"  future: true\n"); err != nil || target != "policy-controller:8443" {
		t.Fatalf("future policy_service setting: target=%q error=%v", target, err)
	}
}

func TestEnabledIdentityClaimsLimits(t *testing.T) {
	t.Setenv(configFileEnv, settingsFile(t, strings.Replace(validSettings, "  disabled: {}\n", "  enabled:\n    request_timeout: 5s\n    sync_interval: 60s\n", 1)))
	c, err := LoadControlPlaneConfig(testDatabaseURL)
	if err != nil {
		t.Fatal(err)
	}
	limits := c.settings.GetIdentityClaims().GetEnabled()
	if limits.GetRequestTimeout().AsDuration() != 5*time.Second || limits.GetSyncInterval().AsDuration() != time.Minute {
		t.Fatalf("unexpected limits: %v", limits)
	}
}

func TestIdentityClaimsRequireStateAndPositiveLimits(t *testing.T) {
	for claims, rule := range map[string]string{
		"  {}\n":                                "required",
		"  enabled:\n    request_timeout: 5s\n": "required",
		"  enabled:\n    request_timeout: 0s\n    sync_interval: 60s\n": "duration.gt",
	} {
		t.Run(strings.TrimSpace(claims), func(t *testing.T) {
			t.Setenv(configFileEnv, settingsFile(t, strings.Replace(validSettings, "  disabled: {}\n", claims, 1)))
			_, err := LoadControlPlaneConfig(testDatabaseURL)
			if rules := settingstest.RuleIDs(t, err); !slices.Contains(rules, rule) {
				t.Fatalf("rule IDs %v, want %s", rules, rule)
			}
		})
	}
}

func TestDisabledIdentityClaimsNeverDialPolicyService(t *testing.T) {
	disabled := &environmentsconfig.IdentityClaims{State: &environmentsconfig.IdentityClaims_Disabled_{Disabled: &environmentsconfig.IdentityClaims_Disabled{}}}
	owner, err := identityClaimsOwner(disabled, func() (identityclaims.Claims, error) {
		t.Fatal("a disabled identity_claims dialed PolicyService")
		return nil, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if owner.Enabled() {
		t.Fatal("disabled identity_claims built an enabled owner")
	}
}

func TestRecordStoreTakesItsDatabaseURLAndConnectionLimit(t *testing.T) {
	const url = "postgres://test-user:never-print-this@test-postgres/other-environments"
	block := recordStoreSettings
	t.Setenv(configFileEnv, settingsFile(t, settingsWithoutRecordStore+catalogSettings+block))
	c, err := LoadControlPlaneConfig(url)
	if err != nil {
		t.Fatal(err)
	}
	if c.settings.GetRecordStore().GetDatabaseMaxConnections() != 4 || c.databaseURL != url {
		t.Fatalf("record store = %v with URL %q", c.settings.GetRecordStore(), c.databaseURL)
	}

	for name, settings := range map[string]struct {
		content, url string
	}{
		"no block":              {settingsWithoutRecordStore + catalogSettings, url},
		"block without the URL": {settingsWithoutRecordStore + catalogSettings + block, ""},
		"no connections":        {settingsWithoutRecordStore + catalogSettings + strings.Replace(block, ": 4\n", ": 0\n", 1), url},
		"too many connections":  {settingsWithoutRecordStore + catalogSettings + strings.Replace(block, ": 4\n", ": 101\n", 1), url},
	} {
		t.Run(name, func(t *testing.T) {
			t.Setenv(configFileEnv, settingsFile(t, settings.content))
			if _, err := LoadControlPlaneConfig(settings.url); err == nil {
				t.Fatal("started with an inconsistent record_store")
			}
		})
	}
}

func TestSettingsIgnoreAdditions(t *testing.T) {
	t.Setenv(configFileEnv, settingsFile(t, validSettings+"future_setting: {mode: future}\n"))
	if _, err := LoadControlPlaneConfig(testDatabaseURL); err != nil {
		t.Fatal(err)
	}
}

func TestControlPlaneWithEnvironmentService(t *testing.T) {
	t.Setenv(configFileEnv, settingsFile(t, baseSettings+environmentServiceSettings+environmentRuntimeProxySettings))
	c, err := LoadControlPlaneConfig(testDatabaseURL)
	if err != nil {
		t.Fatal(err)
	}
	if err := c.ValidateControlPlane(); err != nil {
		t.Fatal(err)
	}
}

func TestSharedPolicyScope(t *testing.T) {
	t.Setenv(configFileEnv, settingsFile(t, baseSettings+catalogSettings))
	cfg, err := LoadControlPlaneConfig(testDatabaseURL)
	if err != nil {
		t.Fatal(err)
	}
	peer := identitycache.PeerFromConfig(cfg.settings.GetPolicyService())
	peer.TLS.ClientURI = peertls.SessionsURI
	ns := cfg.settings.GetEnvironmentService().GetPolicyNamespace()
	for _, field := range []string{"same", "namespace", "target", "authority", "trust"} {
		c, other, namespace := cfg, peer, ns
		switch field {
		case "namespace":
			namespace += "2"
		case "target":
			other.Target += "2"
		case "authority":
			other.TLS.ServerURI = peertls.AppURI
		case "trust":
			other.TLS.CAFile += "2"
		}
		view := &PolicyView{}
		c.SharePolicy(other, namespace, view)
		if (c.shared == view) != (field == "same") {
			t.Errorf("incorrect sharing for %s", field)
		}
	}
}
