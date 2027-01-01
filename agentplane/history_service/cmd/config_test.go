package main

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	historypb "github.com/agentydragon/ducktape/agentplane/history_service/api/history_servicepb"
	"github.com/agentydragon/ducktape/agentplane/history_service/historyconfig"
	"github.com/agentydragon/ducktape/agentplane/journal/eventblock"
	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	"github.com/agentydragon/ducktape/agentplane/protosettings"
	"github.com/agentydragon/ducktape/agentplane/protosettings/settingstest"
	"github.com/agentydragon/ducktape/agentplane/testing/configtest"
)

const databaseURLEnv = settingPrefix + "DATABASE_URL=postgres://test-user:never-print-this@test-database/history"

var loadTestConfig = configtest.FileLoader(settingPrefix, loadConfig, databaseURLEnv)

func TestRequiredDatabasePools(t *testing.T) {
	for _, field := range []string{"read_database_pool", "fold_database_pool", "ingress_database_pool"} {
		start := strings.Index(requiredFile, field+":")
		_, rest, _ := strings.Cut(requiredFile[start:], "\n")
		if _, err := loadTestConfig(t, requiredFile[:start]+rest); err == nil {
			t.Errorf("accepted missing %s", field)
		}
	}
}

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
	if s := c.settings; s.GetFoldConcurrency() != 4 || s.GetFoldPageSize() != 1000 || s.GetNativeFrameReadBatchSize() != 200 {
		t.Errorf("omitted settings did not take their defaults: %v", s)
	}
}

func TestServiceReaderAndDelegationTrustRequireExactSPIFFECallers(t *testing.T) {
	const spiffe = databasePools + `rpc:
  listen_address: 0.0.0.0:8080
  tls: {cert_file: /test/tls.crt, key_file: /test/tls.key}
  spiffe:
    ca_file: /test/workload-ca.crt
service_caller_methods:
  callers:
    spiffe://agentplane/app: {methods: [/agentplane.history_service.HistoryService/GetSessionSummary]}
service_delegation:
  actors: [{spiffe_id: spiffe://agentplane/actions}]
  methods: [/agentplane.history_service.HistoryService/ReadSessionEvents]
` + policyServiceFile + backgroundMigrationsFile + followLimitsFile + durationsFile + `ingress:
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
	methods, err := c.historyMethods(nil)
	if err != nil {
		t.Fatal(err)
	}
	if !methods.AllowsService(historypb.HistoryService_GetSessionSummary_FullMethodName, peertls.AppURI) ||
		len(s.GetServiceDelegation().GetActors()) != 1 ||
		s.GetServiceDelegation().GetActors()[0].GetSpiffeId() != "spiffe://agentplane/actions" ||
		s.GetIngress().GetSamplerServiceActor() != "spiffe://agentplane/central-sampler" || !s.GetIngress().GetAllowSamplerProtection() {
		t.Fatalf("service caller settings were not decoded: %+v", c)
	}
	for name, file := range map[string]string{
		"reader service without SPIFFE": strings.Replace(spiffe, "  spiffe:\n    ca_file: /test/workload-ca.crt\n", "", 1),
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

func TestServiceCallerMethods(t *testing.T) {
	const firstCaller = "spiffe://agentplane/system-test-runtime-proxy-reader"
	const secondCaller = "spiffe://agentplane/controlplane-observer"
	const summary = historypb.HistoryService_GetSessionSummary_FullMethodName
	const events = historypb.HistoryService_ReadSessionEvents_FullMethodName
	const mapFile = "service_caller_methods:\n  callers:\n" +
		"    " + firstCaller + ": {methods: [" + summary + "]}\n" +
		"    " + secondCaller + ": {methods: [" + summary + ", " + events + "]}\n"
	for _, tc := range []struct {
		name, config                               string
		summary, events, otherSummary, otherEvents bool
	}{
		{name: "omitted map grants no direct reads"},
		{name: "each caller has its own methods", config: mapFile, summary: true, otherSummary: true, otherEvents: true},
		{name: "empty map grants no direct reads", config: "service_caller_methods: {}\n"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, err := loadTestConfig(t, requiredFile+tc.config)
			if err != nil {
				t.Fatal(err)
			}
			methods, err := c.historyMethods(nil)
			if err != nil {
				t.Fatal(err)
			}
			for _, want := range []struct {
				caller, method string
				allowed        bool
			}{
				{firstCaller, summary, tc.summary},
				{firstCaller, events, tc.events},
				{secondCaller, summary, tc.otherSummary},
				{secondCaller, events, tc.otherEvents},
				// Actions may delegate ReadSessionEvents; that doesn't make it a direct reader.
				{peertls.ActionsURI, events, false},
			} {
				if got := methods.AllowsService(want.method, want.caller); got != want.allowed {
					t.Errorf("direct %s on %s = %t, want %t", want.caller, want.method, got, want.allowed)
				}
			}
		})
	}
	for _, tc := range []struct{ name, file string }{
		{"unknown method", strings.Replace(mapFile, summary, summary+"Typo", 1)},
		{"outside HistoryService", strings.Replace(mapFile, summary, "/agentplane.history_service.SessionJournalIngress/Push", 1)},
		{"repeated method", strings.Replace(mapFile, summary, summary+", "+summary, 1)},
		{"empty row", strings.Replace(mapFile, summary, "", 1)},
		{"invalid service ID", strings.Replace(mapFile, firstCaller, "spiffe://agentplane/agents/test-worker", 1)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if _, err := loadTestConfig(t, requiredFile+tc.file); err == nil {
				t.Fatal("accepted invalid direct service grants")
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
	file := strings.Replace(withDuration(t, "watch_lease: 1.5s\n"), "0.0.0.0:8080", "127.0.0.1:9000", 1) + "fold_concurrency: 7\n"
	c, err := loadTestConfig(t, file, settingPrefix+"FOLD_CONCURRENCY=9", settingPrefix+"RPC__LISTEN_ADDRESS=127.0.0.1:9999")
	if err != nil {
		t.Fatal(err)
	}
	if s := c.settings; s.GetRpc().GetListenAddress() != "127.0.0.1:9000" || c.watchLease() != 1500*time.Millisecond || s.GetFoldConcurrency() != 7 {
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

func TestFollowLimits(t *testing.T) {
	c, err := loadTestConfig(t, requiredFile)
	if err != nil {
		t.Fatal(err)
	}
	if limits := c.settings.GetFollowLimits(); limits.GetEntries() != 7 || limits.GetSettlements() != 2 || limits.GetMaxBytes() != 64 {
		t.Fatalf("follow limits: %v", limits)
	}
	for _, invalid := range []string{
		"",
		"{entries: 1, settlements: 1}",
		"{entries: 0, settlements: 1, max_bytes: 1}",
		"{entries: 1, settlements: -1, max_bytes: 1}",
		"{entries: 1, settlements: 1, max_bytes: 0}",
		"{entries: 2147483647, settlements: 1, max_bytes: 1}",
		"{entries: 1, settlements: 2147483647, max_bytes: 1}",
	} {
		contents := strings.Replace(requiredFile, followLimitsFile, "", 1)
		if invalid != "" {
			contents += "follow_limits: " + invalid + "\n"
		}
		if _, err := loadTestConfig(t, contents); err == nil {
			t.Errorf("accepted follow_limits: %s", invalid)
		}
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

func TestMigrationTimeoutIsReadFromTheSettingsFile(t *testing.T) {
	c, err := loadTestConfig(t, withDuration(t, "migration_timeout: 45s\n"), settingPrefix+"MIGRATION_TIMEOUT=90s")
	if err != nil || c.migrationTimeout() != 45*time.Second {
		t.Fatalf("settings file timeout %v, error %v", c.migrationTimeout(), err)
	}
	for _, value := range []string{"0s", "86401s", "invalid"} {
		if _, err := loadTestConfig(t, withDuration(t, "migration_timeout: "+value+"\n")); err == nil {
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
		"request timeout too long":         withDuration(t, "request_timeout: 61s\n"),
		"fold page larger than served":     requiredFile + "fold_page_size: 1001\n",
		"fold without concurrency":         requiredFile + "fold_concurrency: 0\n",
		"zero native frame read batch":     requiredFile + "native_frame_read_batch_size: 0\n",
		"negative native frame read batch": requiredFile + "native_frame_read_batch_size: -1\n",
		"no background migration limits":   strings.Replace(requiredFile, backgroundMigrationsFile, "", 1),
		"lock timeout outlasting lease":    strings.Replace(requiredFile, "lock_timeout: 1s", "lock_timeout: 60s", 1),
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
	if _, err := loadTestConfig(t, strings.Replace(requiredFile, "  spiffe:\n    ca_file: /test/workload-ca.crt\n", "", 1)); err == nil {
		t.Fatal("accepted a listener without SPIFFE client trust")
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

func TestDurationSettings(t *testing.T) {
	for _, tc := range []struct {
		duration, outOfRange, rule string
		read                       func(config) time.Duration
	}{
		{"request_timeout: 1.5s\n", "request_timeout: 61s\n", "duration.gt_lte", config.requestTimeout},
		{"migration_timeout: 1.5s\n", "migration_timeout: 0.0005s\n", "duration.gte_lte", config.migrationTimeout},
		{"fold_interval: 1.5s\n", "fold_interval: 0s\n", "duration.gte_lte", config.foldInterval},
		{"watch_lease: 1.5s\n", "watch_lease: -1s\n", "duration.gt", config.watchLease},
	} {
		t.Run(strings.TrimSpace(tc.duration), func(t *testing.T) {
			c, err := loadTestConfig(t, withDuration(t, tc.duration))
			if err != nil {
				t.Fatal(err)
			}
			if got := tc.read(c); got != 1500*time.Millisecond {
				t.Errorf("read as %s, want 1.5s", got)
			}
			if got := violatedRules(t, withDuration(t, tc.outOfRange)); !slices.Equal(got, []string{tc.rule}) {
				t.Errorf("violated rules %v, want [%s]", got, tc.rule)
			}
			key, _, _ := strings.Cut(tc.duration, ":")
			if got := violatedRules(t, withDuration(t, key+":")); !slices.Equal(got, []string{"required"}) {
				t.Errorf("without %s: violated rules %v, want [required]", key, got)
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
  event_block_profile: {target_bytes: 256, target_entries: 4, compression: EVENT_BLOCK_COMPRESSION_ZSTD, level: 2}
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
	want := eventblock.Profile{TargetBytes: 256, TargetEntries: 4, Codec: "zstd", Level: 2}
	if ordinary != nil && ordinary.Profile() != want {
		t.Errorf("profile = %+v, want %+v", ordinary.Profile(), want)
	}
	if !c.settings.GetIngress().GetEventBlockWrites() || boundary == nil || ordinary == nil || boundary.NextSizes([]int{300}, false).N != 0 || ordinary.NextSizes([]int{300}, false).N != 1 {
		t.Fatal("incorrect configured packing profiles")
	}
	c.settings.GetIngress().GetEventBlockTargetBytesByKind()["TYPO"] = 100
	if _, err := eventPackers(c.settings.GetIngress()); err == nil {
		t.Fatal("accepted unknown event kind")
	}
}

func TestEventBlockCompression(t *testing.T) {
	profile := func(fields string) string {
		return requiredFile + "  event_block_profile: {" + fields + "}\n"
	}
	for _, fields := range []string{"compression: EVENT_BLOCK_COMPRESSION_ZSTD", "level: 2"} {
		c, err := loadTestConfig(t, profile(fields))
		if err != nil {
			t.Fatal(err)
		}
		packers, err := eventPackers(c.settings.GetIngress())
		if err != nil {
			t.Fatal(err)
		}
		if got := packers[historypb.EventKind_EVENT_KIND_HARNESS_STARTED].Profile().Codec; got != "zstd" {
			t.Errorf("%q read codec %q, want zstd", fields, got)
		}
	}
	for fields, rule := range map[string]string{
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
	for _, tc := range []struct {
		name, config string
		level        int
	}{
		{"omitted", "", 3},
		{"partial", "  event_block_profile: {level: 2}\n", 2},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, err := loadTestConfig(t, requiredFile+tc.config)
			if err != nil {
				t.Fatal(err)
			}
			packers, err := eventPackers(c.settings.GetIngress())
			if err != nil {
				t.Fatal(err)
			}
			want := eventblock.Profile{TargetBytes: 64 << 10, TargetEntries: 32, Codec: "zstd", Level: tc.level}
			if got := packers[historypb.EventKind_EVENT_KIND_HARNESS_STARTED].Profile(); got != want {
				t.Errorf("profile = %+v, want %+v", got, want)
			}
			if got := packers[historypb.EventKind_EVENT_KIND_BOUNDARY_RECORD].Profile().TargetBytes; got != 2<<20 {
				t.Errorf("boundary record target = %d, want 2 MiB", got)
			}
		})
	}
}

func TestBlockLimitsFromYAML(t *testing.T) {
	c, err := loadTestConfig(t, requiredFile+"  event_block_profile: {read_limits: {max_entries: 4}, write_limits: {max_entries: 2, max_bytes: 32}}\n")
	if err != nil {
		t.Fatal(err)
	}
	packers, err := eventPackers(c.settings.GetIngress())
	if err != nil {
		t.Fatal(err)
	}
	for kind, p := range packers {
		if p.Profile().ReadLimits.MaxEntries != 4 || p.NextSizes([]int{1, 1, 1}, false).N != 2 || p.NextSizes([]int{29}, false).Decision != eventblock.Standalone {
			t.Fatalf("missing limits for %v", kind)
		}
	}
}
