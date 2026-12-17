package main

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/eventblock"
	historypb "github.com/agentydragon/ducktape/agentplane/history_service/api/history/history_servicepb"
	"github.com/agentydragon/ducktape/agentplane/history_service/historyconfig"
	"github.com/agentydragon/ducktape/agentplane/history_service/internal/storage"
	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	"github.com/agentydragon/ducktape/agentplane/protosettings"
	"github.com/agentydragon/ducktape/agentplane/protosettings/settingstest"
	"github.com/agentydragon/ducktape/agentplane/testing/configtest"
)

const databaseURLEnv = settingPrefix + "DATABASE_URL=postgres://test-user:never-print-this@test-database/history"

var loadTestConfig = configtest.FileLoader(settingPrefix, loadConfig, databaseURLEnv)

func TestSettingsLoadFromTheFileAndRuntimeSecretWithTheirDefaults(t *testing.T) {
	c, err := loadTestConfig(t, requiredFile)
	if err != nil {
		t.Fatal(err)
	}
	if c.databaseURL != "postgres://test-user:never-print-this@test-database/history" ||
		c.settings.GetIngress().GetWriterNamespaces()[0] != "test-agentplane" {
		t.Errorf("settings were not read: %+v", c)
	}
	ingress := c.settings.GetIngress()
	if ingress.GetCommitEntryLimit() != 512 || ingress.GetCommitByteLimit() != 2<<20 || ingress.GetFrameQueueLimit() != 8 {
		t.Error("ingress limits were not decoded")
	}
	if ingress.GetAllowSamplerProtection() {
		t.Error("default ingress can issue prefix protections")
	}
	if _, err := loadTestConfig(t, strings.Replace(requiredFile, "  writer_namespaces", "  allow_sampler_protection: true\n  writer_namespaces", 1)); err == nil {
		t.Error("accepted protection without a Sampler actor")
	}
	if !ingress.GetSettleDeltas() {
		t.Error("default ingress does not settle deltas")
	}
	if s := c.settings; s.GetRequestTimeoutS() != 15 || s.GetMigrationTimeoutS() != 600 || s.GetFoldConcurrency() != 4 ||
		s.GetFoldPageSize() != 1000 || s.GetFoldIntervalS() != 2 || s.GetNativeFrameReadBatchSize() != 200 || s.GetWatchLeaseS() != 300 {
		t.Errorf("omitted settings did not take their defaults: %v", s)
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
	s := c.settings
	if !slices.Equal(s.GetReaderServiceCallers(), []string{"spiffe://agentplane/app", "spiffe://agentplane/actions"}) ||
		len(s.GetServiceDelegation().GetActors()) != 1 ||
		s.GetServiceDelegation().GetActors()[0].GetSpiffeId() != "spiffe://agentplane/actions" ||
		s.GetIngress().GetSamplerServiceActor() != "spiffe://agentplane/central-sampler" || !s.GetIngress().GetAllowSamplerProtection() {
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
		return c.settings.GetPolicyService().GetTarget(), err
	})
}

func TestSettingsFileValuesIgnoreGenericEnvironmentOverrides(t *testing.T) {
	file := strings.Replace(requiredFile, "0.0.0.0:8080", "127.0.0.1:9000", 1) + "watch_lease_s: 1.5\nfold_concurrency: 7\n"
	c, err := loadTestConfig(t, file, settingPrefix+"FOLD_CONCURRENCY=9", settingPrefix+"RPC__LISTEN_ADDRESS=127.0.0.1:9999")
	if err != nil {
		t.Fatal(err)
	}
	if s := c.settings; s.GetRpc().GetListenAddress() != "127.0.0.1:9000" || s.GetWatchLeaseS() != 1.5 || s.GetFoldConcurrency() != 7 {
		t.Errorf("settings file values changed under environment overrides: %+v", c)
	}
	c, err = loadTestConfig(t, strings.Replace(requiredFile, "  writer_namespaces", "  settle_deltas: false\n  writer_namespaces", 1))
	if err != nil {
		t.Fatal(err)
	}
	if c.settings.GetIngress().GetSettleDeltas() {
		t.Error("settle_deltas: false was not applied")
	}
}

func TestNativeFrameReadBatchSizeLoadsFromFileAndIgnoresEnvironment(t *testing.T) {
	fileSetting := requiredFile + "native_frame_read_batch_size: 17\n"
	c, err := loadTestConfig(t, fileSetting)
	if err != nil {
		t.Fatal(err)
	}
	if c.settings.GetNativeFrameReadBatchSize() != 17 {
		t.Fatalf("file setting = %d, want 17", c.settings.GetNativeFrameReadBatchSize())
	}

	c, err = loadTestConfig(t, fileSetting, settingPrefix+"NATIVE_FRAME_READ_BATCH_SIZE=3")
	if err != nil {
		t.Fatal(err)
	}
	if c.settings.GetNativeFrameReadBatchSize() != 17 {
		t.Fatalf("environment changed file setting to %d, want 17", c.settings.GetNativeFrameReadBatchSize())
	}
}

func TestHTTPBodyRetentionAcceptsItsSupportedValuesAndRejectsInvalidDurations(t *testing.T) {
	for _, value := range []string{"none", "indefinite", "24h", "7d", "30m", "60s"} {
		c, err := loadTestConfig(t, requiredFile+"  http_body_retention: "+value+"\n")
		if err != nil || c.httpBodyRetention == nil || c.settings.GetIngress().GetHttpBodyRetention() != value {
			t.Errorf("http_body_retention %q: config=%v, err=%v", value, c.settings.GetIngress(), err)
		}
	}
	for _, value := range []string{"", "0s", "-1h", "1.5h", "1d2h", "1w", "9223372036854775807d"} {
		if _, err := loadTestConfig(t, requiredFile+"  http_body_retention: \""+value+"\"\n"); err == nil {
			t.Errorf("accepted invalid http_body_retention %q", value)
		}
	}
	c, err := loadTestConfig(t, requiredFile)
	if err != nil || c.httpBodyRetention != nil {
		t.Fatalf("omitted http_body_retention = %v, error = %v", c.httpBodyRetention, err)
	}
}

// CLEANUP(added 2026-12-17): drop the legacy column once http_body_retention is reserved.
func TestHTTPBodyRetentionReadsEitherFormButNotBoth(t *testing.T) {
	for _, tc := range []struct {
		legacy, current string
		want            storage.HTTPBodyRetentionPolicy
	}{
		{"none", "{duration: 0s}", storage.HTTPBodyRetentionPolicy{}},
		{"indefinite", "{indefinite: {}}", storage.HTTPBodyRetentionPolicy{Retain: true}},
		{"30m", "{duration: 1800s}", storage.HTTPBodyRetentionPolicy{Retain: true, ExpiresAfter: 30 * time.Minute}},
		{"7d", "{duration: 604800s}", storage.HTTPBodyRetentionPolicy{Retain: true, ExpiresAfter: 7 * 24 * time.Hour}},
	} {
		for _, form := range []string{"  http_body_retention: " + tc.legacy + "\n", "  retain_http_bodies: " + tc.current + "\n"} {
			c, err := loadTestConfig(t, requiredFile+form)
			if err != nil || c.httpBodyRetention == nil || *c.httpBodyRetention != tc.want {
				t.Errorf("%q read as %v, %v; want %+v", form, c.httpBodyRetention, err, tc.want)
			}
		}
	}
	for form, rule := range map[string]string{
		"  http_body_retention: none\n  retain_http_bodies: {duration: 0s}\n": "message.oneof",
		"  retain_http_bodies: {}\n":                                          "required",
		"  retain_http_bodies: {duration: -1s}\n":                             "duration.gte",
	} {
		if got := violatedRules(t, requiredFile+form); !slices.Equal(got, []string{rule}) {
			t.Errorf("%q violated rules %v, want [%s]", form, got, rule)
		}
	}
}

func TestHTTPBodyGCSettingsOverrideFoldFallbacks(t *testing.T) {
	c, err := loadTestConfig(t, requiredFile)
	if err != nil {
		t.Fatal(err)
	}
	if got := c.httpBodyGCBatchSize(); got != 1000 {
		t.Fatalf("default HTTP body GC batch=%d, want the fold page size 1000", got)
	}
	if got := c.httpBodyGCInterval(); got != 2*time.Second {
		t.Fatalf("default HTTP body GC interval=%s, want fold interval 2s", got)
	}

	configured, err := loadTestConfig(t, requiredFile+"  http_body_gc_batch_size: 64\n  http_body_gc_interval_s: 1.5\n")
	if err != nil {
		t.Fatal(err)
	}
	if configured.httpBodyGCBatchSize() != 64 || configured.httpBodyGCInterval() != 1500*time.Millisecond {
		t.Fatalf("HTTP body GC overrides were not applied: %v", configured.settings.GetIngress())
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
	if err != nil || c.settings.GetMigrationTimeoutS() != 45 {
		t.Fatalf("settings file timeout %v, error %v", c.settings.GetMigrationTimeoutS(), err)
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

// CLEANUP(added 2026-12-16): drop the legacy column once the *_s fields are removed.
func TestDurationSettingsReadEitherFormButNotBoth(t *testing.T) {
	for _, tc := range []struct {
		legacy, duration, outOfRange, rule string
		read                               func(config) time.Duration
	}{
		{"request_timeout_s: 1.5\n", "request_timeout: 1.5s\n", "request_timeout: 61s\n", "duration.gt_lte", config.requestTimeout},
		{"migration_timeout_s: 1.5\n", "migration_timeout: 1.5s\n", "migration_timeout: 0.0005s\n", "duration.gte_lte", config.migrationTimeout},
		{"fold_interval_s: 1.5\n", "fold_interval: 1.5s\n", "fold_interval: 0s\n", "duration.gte_lte", config.foldInterval},
		{"watch_lease_s: 1.5\n", "watch_lease: 1.5s\n", "watch_lease: -1s\n", "duration.gt", config.watchLease},
		{"  http_body_gc_interval_s: 1.5\n", "  http_body_gc_interval: 1.5s\n", "  http_body_gc_interval: 86401s\n", "duration.gte_lte", config.httpBodyGCInterval},
	} {
		t.Run(strings.TrimSpace(tc.duration), func(t *testing.T) {
			for _, form := range []string{tc.legacy, tc.duration} {
				c, err := loadTestConfig(t, requiredFile+form)
				if err != nil {
					t.Fatal(err)
				}
				if got := tc.read(c); got != 1500*time.Millisecond {
					t.Errorf("%q read as %s, want 1.5s", strings.TrimSpace(form), got)
				}
			}
			for file, rule := range map[string]string{
				requiredFile + tc.legacy + tc.duration: "message.oneof",
				requiredFile + tc.outOfRange:           tc.rule,
			} {
				if got := violatedRules(t, file); !slices.Equal(got, []string{rule}) {
					t.Errorf("violated rules %v, want [%s]", got, rule)
				}
			}
		})
	}
}

func violatedRules(t *testing.T, file string) []string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "settings.yaml")
	if err := os.WriteFile(path, []byte(file), 0o600); err != nil {
		t.Fatal(err)
	}
	return settingstest.RuleIDs(t, protosettings.Load(path, &historyconfig.Settings{}))
}

func TestEventBlockProfileFromYAML(t *testing.T) {
	c, err := loadTestConfig(t, requiredFile+`  event_block_writes: true
  event_block_profile: {target_bytes: 256, target_entries: 4, codec: zstd, level: 2}
  event_block_target_bytes_by_kind: {BOUNDARY_RECORD: 8192}
`)
	if err != nil {
		t.Fatal(err)
	}
	packers, err := eventPackers(c.settings.GetIngress())
	if err != nil {
		t.Fatal(err)
	}
	boundary := packers[historypb.EventKind_EVENT_KIND_BOUNDARY_RECORD]
	ordinary := packers[historypb.EventKind_EVENT_KIND_HARNESS_STARTED]
	if !c.settings.GetIngress().GetEventBlockWrites() || boundary == nil || ordinary == nil || boundary.NextSizes([]int{300}, false).N != 0 || ordinary.NextSizes([]int{300}, false).N != 1 {
		t.Fatal("incorrect configured packing profiles")
	}
	c.settings.GetIngress().GetEventBlockTargetBytesByKind()["TYPO"] = 100
	if _, err := eventPackers(c.settings.GetIngress()); err == nil {
		t.Fatal("accepted unknown event kind")
	}
}

// CLEANUP(added 2026-12-17): drop the codec forms once the field is reserved.
func TestEventBlockCompressionReadsEitherFormButNotBoth(t *testing.T) {
	profile := func(fields string) string {
		return requiredFile + "  event_block_profile: {" + fields + "}\n"
	}
	for _, fields := range []string{"codec: zstd", "compression: EVENT_BLOCK_COMPRESSION_ZSTD", "level: 2"} {
		c, err := loadTestConfig(t, profile(fields))
		if err != nil {
			t.Fatal(err)
		}
		if got := eventBlockCodec(c.settings.GetIngress().GetEventBlockProfile()); got != "zstd" {
			t.Errorf("%q read codec %q, want zstd", fields, got)
		}
	}
	for fields, rule := range map[string]string{
		"codec: zstd, compression: EVENT_BLOCK_COMPRESSION_ZSTD": "message.oneof",
		"compression: 99": "enum.defined_only",
		"compression: EVENT_BLOCK_COMPRESSION_UNSPECIFIED": "enum.not_in",
	} {
		if got := violatedRules(t, profile(fields)); !slices.Equal(got, []string{rule}) {
			t.Errorf("%q violated rules %v, want [%s]", fields, got, rule)
		}
	}
}

func TestSettingsIgnoreAdditionsAndRetiredKeys(t *testing.T) {
	c, err := loadTestConfig(t, requiredFile+`future_setting: {mode: future}
kubeconfig: /run/legacy/kubeconfig
resolve_workloads_via_policy_service: false
database_url: postgres://file.invalid/history
`)
	if err != nil {
		t.Fatal(err)
	}
	if c.databaseURL != "postgres://test-user:never-print-this@test-database/history" {
		t.Error("a database URL in the file replaced the Secret's")
	}
}

func TestEventBlockProfileDefaultsApplyPerField(t *testing.T) {
	c, err := loadTestConfig(t, requiredFile+"  event_block_profile: {level: 2}\n")
	if err != nil {
		t.Fatal(err)
	}
	packers, err := eventPackers(c.settings.GetIngress())
	if err != nil {
		t.Fatal(err)
	}
	want := eventblock.Profile{TargetBytes: 64 << 10, TargetEntries: 32, Codec: "zstd", Level: 2}
	if got := packers[historypb.EventKind_EVENT_KIND_HARNESS_STARTED].Profile(); got != want {
		t.Errorf("profile = %+v, want %+v", got, want)
	}
	if got := packers[historypb.EventKind_EVENT_KIND_BOUNDARY_RECORD].Profile().TargetBytes; got != 2<<20 {
		t.Errorf("boundary record target = %d, want 2 MiB", got)
	}
}
