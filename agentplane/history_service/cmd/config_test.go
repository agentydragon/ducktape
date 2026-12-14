package main

import (
	"slices"
	"strings"
	"testing"
	"time"

	historypb "github.com/agentydragon/ducktape/agentplane/history_service/api/history/history_servicepb"
	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	"github.com/agentydragon/ducktape/agentplane/testing/configtest"
)

const databaseURLEnv = settingPrefix + "DATABASE_URL=postgres://test-user:never-print-this@test-database/history"

var loadTestConfig = configtest.FileLoader(settingPrefix, loadConfig, databaseURLEnv)

func TestSettingsLoadFromTheFileAndRuntimeSecretWithTheirDefaults(t *testing.T) {
	c, err := loadTestConfig(t, requiredFile)
	if err != nil {
		t.Fatal(err)
	}
	if c.DatabaseURL != "postgres://test-user:never-print-this@test-database/history" ||
		c.Ingress.WriterNamespaces[0] != "test-agentplane" {
		t.Errorf("settings were not read: %+v", c)
	}
	if c.Ingress.CommitEntryLimit != 512 || c.Ingress.CommitByteLimit != 2<<20 || c.Ingress.FrameQueueLimit != 8 {
		t.Error("ingress limits were not decoded")
	}
	if c.Ingress.AllowSamplerProtection {
		t.Error("default ingress can issue prefix protections")
	}
	if _, err := loadTestConfig(t, strings.Replace(requiredFile, "  writer_namespaces", "  allow_sampler_protection: true\n  writer_namespaces", 1)); err == nil {
		t.Error("accepted protection without a Sampler actor")
	}
	if !c.Ingress.SettleDeltas {
		t.Error("default ingress does not settle deltas")
	}
}

func TestServiceReaderAndDelegationTrustRequireExactSPIFFECallers(t *testing.T) {
	const spiffe = `rpc:
  listen_address: 0.0.0.0:8080
  tls: {cert_file: /test/tls.crt, key_file: /test/tls.key}
  auth:
    - mode: spiffe
      ca_file: /test/workload-ca.crt
reader_service_callers: [spiffe://agentplane/app, spiffe://agentplane/actions]
service_delegation:
  actors: [{spiffe_id: spiffe://agentplane/actions}]
  methods: [/agentplane.history_service.HistoryService/ReadSessionEvents]
` + policyServiceFile + `ingress:
  writer_namespaces: [test-agentplane]
  commit_entry_limit: 512
  commit_byte_limit: 2097152
  frame_queue_limit: 8
  sampler_service_actor: spiffe://agentplane/central-sampler
  allow_sampler_protection: true
`
	c, err := loadTestConfig(t, spiffe)
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(c.ReaderServiceCallers, []string{"spiffe://agentplane/app", "spiffe://agentplane/actions"}) ||
		c.ServiceDelegation == nil || len(c.ServiceDelegation.Actors) != 1 ||
		c.ServiceDelegation.Actors[0].SPIFFEID != "spiffe://agentplane/actions" ||
		c.Ingress.SamplerServiceActor != "spiffe://agentplane/central-sampler" || !c.Ingress.AllowSamplerProtection {
		t.Fatalf("service caller settings were not decoded: %+v", c)
	}
	for name, file := range map[string]string{
		"reader service without SPIFFE": strings.Replace(spiffe, "    - mode: spiffe\n      ca_file: /test/workload-ca.crt\n", "", 1),
		"invalid reader service":        strings.Replace(spiffe, "spiffe://agentplane/app", "spiffe://agentplane/agents/worker", 1),
		"invalid delegation actor":      strings.Replace(spiffe, "spiffe://agentplane/actions", "spiffe://agentplane/agents/worker", 1),
		"invalid sampler actor":         strings.Replace(spiffe, "spiffe://agentplane/central-sampler", "spiffe://agentplane/agents/worker", 1),
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := loadTestConfig(t, file); err == nil {
				t.Fatal("accepted invalid service trust")
			}
		})
	}
}

func TestPolicyServiceIsRequiredAndMustBeACompleteMutualTLSCallerAsHistory(t *testing.T) {
	configtest.CheckPolicyService(t, peertls.HistoryIngressURI, peertls.AppURI, func(t *testing.T, block string) (string, error) {
		c, err := loadTestConfig(t, requiredHead+block+requiredTail)
		return c.PolicyService.Target, err
	})
}

func TestSettingsFileValuesIgnoreGenericEnvironmentOverrides(t *testing.T) {
	file := strings.Replace(requiredFile, "0.0.0.0:8080", "127.0.0.1:9000", 1) + "watch_lease_s: 1.5\nfold_concurrency: 7\n"
	c, err := loadTestConfig(t, file, settingPrefix+"FOLD_CONCURRENCY=9", settingPrefix+"RPC__LISTEN_ADDRESS=127.0.0.1:9999")
	if err != nil {
		t.Fatal(err)
	}
	if c.RPC.ListenAddress != "127.0.0.1:9000" || c.WatchLeaseSeconds != 1.5 || c.FoldConcurrency != 7 {
		t.Errorf("settings file values changed under environment overrides: %+v", c)
	}
	c, err = loadTestConfig(t, strings.Replace(requiredFile, "  writer_namespaces", "  settle_deltas: false\n  writer_namespaces", 1))
	if err != nil {
		t.Fatal(err)
	}
	if c.Ingress.SettleDeltas {
		t.Error("settle_deltas: false was not applied")
	}
}

func TestNativeFrameReadBatchSizeLoadsFromFileAndIgnoresEnvironment(t *testing.T) {
	fileSetting := requiredFile + "native_frame_read_batch_size: 17\n"
	c, err := loadTestConfig(t, fileSetting)
	if err != nil {
		t.Fatal(err)
	}
	if c.NativeFrameReadBatchSize != 17 {
		t.Fatalf("file setting = %d, want 17", c.NativeFrameReadBatchSize)
	}

	c, err = loadTestConfig(t, fileSetting, settingPrefix+"NATIVE_FRAME_READ_BATCH_SIZE=3")
	if err != nil {
		t.Fatal(err)
	}
	if c.NativeFrameReadBatchSize != 17 {
		t.Fatalf("environment changed file setting to %d, want 17", c.NativeFrameReadBatchSize)
	}
}

func TestHTTPBodyRetentionAcceptsItsSupportedValuesAndRejectsInvalidDurations(t *testing.T) {
	for _, value := range []string{"none", "indefinite", "24h", "7d", "30m", "60s"} {
		c, err := loadTestConfig(t, requiredFile+"  http_body_retention: "+value+"\n")
		if err != nil || c.Ingress.HTTPBodyRetention == nil || *c.Ingress.HTTPBodyRetention != value {
			t.Errorf("http_body_retention %q: config=%+v, err=%v", value, c.Ingress.HTTPBodyRetention, err)
		}
	}
	for _, value := range []string{"", "0s", "-1h", "1.5h", "1d2h", "1w", "9223372036854775807d"} {
		if _, err := loadTestConfig(t, requiredFile+"  http_body_retention: \""+value+"\"\n"); err == nil {
			t.Errorf("accepted invalid http_body_retention %q", value)
		}
	}
	c, err := loadTestConfig(t, requiredFile)
	if err != nil || c.Ingress.HTTPBodyRetention != nil {
		t.Fatalf("omitted http_body_retention = %v, error = %v", c.Ingress.HTTPBodyRetention, err)
	}
}

func TestHTTPBodyGCSettingsOverrideFoldFallbacks(t *testing.T) {
	c, err := loadTestConfig(t, requiredFile)
	if err != nil {
		t.Fatal(err)
	}
	if c.Ingress.HTTPBodyGCBatchSize != nil || c.Ingress.HTTPBodyGCIntervalSeconds != nil {
		t.Fatalf("omitted HTTP body GC settings were populated: %+v", c.Ingress)
	}
	if got := c.Ingress.httpBodyGCBatchSize(c.FoldPageSize); got != c.FoldPageSize {
		t.Fatalf("default HTTP body GC batch=%d, want fold page size %d", got, c.FoldPageSize)
	}
	if got := c.Ingress.httpBodyGCInterval(c.FoldIntervalSeconds); got != 2*time.Second {
		t.Fatalf("default HTTP body GC interval=%s, want fold interval 2s", got)
	}

	configured, err := loadTestConfig(t, requiredFile+"  http_body_gc_batch_size: 64\n  http_body_gc_interval_s: 1.5\n")
	if err != nil {
		t.Fatal(err)
	}
	if configured.Ingress.httpBodyGCBatchSize(configured.FoldPageSize) != 64 ||
		configured.Ingress.httpBodyGCInterval(configured.FoldIntervalSeconds) != 1500*time.Millisecond {
		t.Fatalf("HTTP body GC overrides were not applied: %+v", configured.Ingress)
	}

	for name, value := range map[string]string{
		"zero batch":        "  http_body_gc_batch_size: 0\n",
		"oversize batch":    "  http_body_gc_batch_size: 1001\n",
		"zero interval":     "  http_body_gc_interval_s: 0\n",
		"sub-millisecond":   "  http_body_gc_interval_s: 0.0005\n",
		"NaN interval":      "  http_body_gc_interval_s: NaN\n",
		"infinite interval": "  http_body_gc_interval_s: .Inf\n",
		"long interval":     "  http_body_gc_interval_s: 86401\n",
		"overflow interval": "  http_body_gc_interval_s: 1e100\n",
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := loadTestConfig(t, requiredFile+value); err == nil {
				t.Fatalf("accepted HTTP body GC setting %q", strings.TrimSpace(value))
			}
		})
	}
	for _, value := range []string{"NaN", "1e100", "1e-10"} {
		if _, err := loadTestConfig(t, requiredFile+"fold_interval_s: "+value+"\n"); err == nil {
			t.Errorf("accepted unsafe fold_interval_s %q used as the HTTP body GC fallback", value)
		}
	}
}

func TestMigrationTimeoutIsReadFromTheSettingsFile(t *testing.T) {
	c, err := loadTestConfig(t, requiredFile+"migration_timeout_s: 45\n", settingPrefix+"MIGRATION_TIMEOUT_S=90")
	if err != nil || c.MigrationTimeoutSeconds != 45 {
		t.Fatalf("settings file timeout %v, error %v", c.MigrationTimeoutSeconds, err)
	}
	for _, value := range []string{"0", "NaN", "86401", "invalid"} {
		if _, err := loadTestConfig(t, requiredFile+"migration_timeout_s: "+value+"\n"); err == nil {
			t.Errorf("settings file accepted migration timeout %q", value)
		}
	}
}

func TestSettingsAreRefusedWithoutEchoingTheirValues(t *testing.T) {
	for name, file := range map[string]string{
		"missing entry limit":              strings.Replace(requiredFile, "  commit_entry_limit: 512\n", "", 1),
		"zero queue":                       strings.Replace(requiredFile, "frame_queue_limit: 8", "frame_queue_limit: 0", 1),
		"oversized commit":                 strings.Replace(requiredFile, "commit_byte_limit: 2097152", "commit_byte_limit: 4194305", 1),
		"retired kubeconfig":               requiredFile + "kubeconfig: /run/legacy/kubeconfig\n",
		"retired reader selector":          requiredFile + "resolve_workloads_via_policy_service: false\n",
		"runtime secret in file":           requiredFile + "database_url: postgres://file.invalid/history\n",
		"no writer namespaces":             strings.Replace(requiredFile, "  writer_namespaces: [test-agentplane]\n", "", 1),
		"request timeout too long":         requiredFile + "request_timeout_s: 61\n",
		"fold page larger than served":     requiredFile + "fold_page_size: 1001\n",
		"fold without concurrency":         requiredFile + "fold_concurrency: 0\n",
		"zero native frame read batch":     requiredFile + "native_frame_read_batch_size: 0\n",
		"negative native frame read batch": requiredFile + "native_frame_read_batch_size: -1\n",
	} {
		t.Run(name, func(t *testing.T) {
			_, err := loadTestConfig(t, file)
			if err == nil {
				t.Fatal("accepted")
			}
			if strings.Contains(err.Error(), "never-print-this") {
				t.Errorf("the error carries the database URL: %v", err)
			}
		})
	}
	if _, err := loadTestConfig(t, requiredFile, databaseURLEnv[:len(settingPrefix)]+"DATABASE_URL="); err == nil {
		t.Error("accepted without a database URL")
	}
}

func TestSettingsRequireSPIFFEClientTrust(t *testing.T) {
	bearerOnly := strings.Replace(requiredFile, "    - mode: spiffe\n      ca_file: /test/workload-ca.crt\n",
		"    - mode: kubernetes_bearer\n      audiences: [legacy-reader]\n", 1)
	if _, err := loadTestConfig(t, bearerOnly); err == nil {
		t.Fatalf("bearer-only listener error = %v", err)
	}
}

func TestSettingsFilePathIsRequiredAndMustBeReadable(t *testing.T) {
	if _, err := configtest.Load(t, settingPrefix, loadConfig, []string{databaseURLEnv}); err == nil {
		t.Fatal("started without a settings file path")
	}
	if _, err := configtest.Load(t, settingPrefix, loadConfig, []string{
		settingPrefix + "CONFIG_FILE=/settings/file/does/not/exist", databaseURLEnv,
	}); err == nil {
		t.Fatal("started without the required settings file")
	}
	if _, err := loadTestConfig(t, requiredFile+"---\n"); err == nil {
		t.Fatal("accepted more than one YAML document")
	}
}

func TestSecondsConvertToADuration(t *testing.T) {
	if got := seconds(0.2); got != 200*time.Millisecond {
		t.Errorf("seconds(0.2) = %v, want 200ms", got)
	}
}

func TestEventBlockProfileFromYAML(t *testing.T) {
	c, err := loadTestConfig(t, requiredFile+`  event_block_writes: true
  event_block_profile: {target_bytes: 256, target_entries: 4, codec: zstd, level: 2}
  event_block_target_bytes_by_kind: {BOUNDARY_RECORD: 8192}
`)
	if err != nil {
		t.Fatal(err)
	}
	packers, err := c.Ingress.packers()
	if err != nil {
		t.Fatal(err)
	}
	boundary := packers[historypb.EventKind_EVENT_KIND_BOUNDARY_RECORD]
	ordinary := packers[historypb.EventKind_EVENT_KIND_HARNESS_STARTED]
	if !c.Ingress.EventBlockWrites || boundary == nil || ordinary == nil || boundary.NextSizes([]int{300}, false).N != 0 || ordinary.NextSizes([]int{300}, false).N != 1 {
		t.Fatal("incorrect configured packing profiles")
	}
	c.Ingress.EventBlockTargetBytesByKind["TYPO"] = 100
	if _, err := c.Ingress.packers(); err == nil {
		t.Fatal("accepted unknown event kind")
	}
}

func TestSettingsIgnoreAdditions(t *testing.T) {
	if _, err := loadTestConfig(t, requiredFile+"future_setting: {mode: future}\n"); err != nil {
		t.Fatal(err)
	}
}
