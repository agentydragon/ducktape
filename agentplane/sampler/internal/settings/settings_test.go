package settings

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	"github.com/agentydragon/ducktape/agentplane/sampler/protocol"
	"github.com/agentydragon/ducktape/agentplane/sampler/providers/anthropic"
	"github.com/agentydragon/ducktape/agentplane/sampler/providers/chatcompletions"
	"github.com/agentydragon/ducktape/agentplane/sampler/providers/responses"
)

func TestJournalPagingSettings(t *testing.T) {
	for _, tc := range []struct {
		overrides string
		want      [2]int
	}{
		{`{}`, [2]int{16, 16}},
		{`{"history_export_page_entries":64,"history_export_pages_per_turn":4}`, [2]int{64, 4}},
	} {
		s := fixtureSettings()
		if err := json.Unmarshal([]byte(tc.overrides), &s); err != nil {
			t.Fatal(err)
		}
		if err := s.Validate(); err != nil {
			t.Fatal(err)
		}
		if got := [2]int{s.ExportPageEntries(), s.ExportPagesPerTurn()}; got != tc.want {
			t.Errorf("%s: paging=%v, want %v", tc.overrides, got, tc.want)
		}
	}
	for _, overrides := range []string{
		`{"history_export_page_entries":0}`, `{"history_export_page_entries":4097}`,
		`{"history_export_pages_per_turn":0}`,
	} {
		s := fixtureSettings()
		if err := json.Unmarshal([]byte(overrides), &s); err != nil {
			t.Fatal(err)
		}
		if err := s.Validate(); err == nil {
			t.Errorf("accepted %s", overrides)
		}
	}
}

func TestExportCoalescingSettings(t *testing.T) {
	for _, tc := range []struct {
		overrides string
		window    time.Duration
		entries   int
		valid     bool
	}{
		{`{}`, 0, 64, true},
		{`{"history_export_coalesce_window_ms":50,"history_export_coalesce_entries":96}`, 50 * time.Millisecond, 96, true},
		{`{"history_export_coalesce_window_ms":-1}`, 0, 0, false},
		{`{"history_export_coalesce_window_ms":1001}`, 0, 0, false},
		{`{"history_export_coalesce_entries":0}`, 0, 0, false},
		{`{"history_export_coalesce_entries":4097}`, 0, 0, false},
	} {
		settings := fixtureSettings()
		if err := json.Unmarshal([]byte(tc.overrides), &settings); err != nil {
			t.Fatal(err)
		}
		if err := settings.Validate(); (err == nil) != tc.valid {
			t.Fatalf("%s: validation error=%v, want valid=%v", tc.overrides, err, tc.valid)
		}
		if tc.valid && (settings.ExportCoalesceWindow() != tc.window || settings.ExportCoalesceEntries() != tc.entries) {
			t.Fatalf("%s: collection window=%v entries=%d, want %v and %d", tc.overrides,
				settings.ExportCoalesceWindow(), settings.ExportCoalesceEntries(), tc.window, tc.entries)
		}
	}
}

func TestHTTPBodyGCSettingsKeepAcknowledgementFallbackAndGateRescansOnRelease(t *testing.T) {
	settings := fixtureSettings()
	if got := settings.HTTPBodyDeleteBatchSize(); got != settings.ExportPageEntries() {
		t.Fatalf("default HTTP body batch=%d, want existing export page size %d", got, settings.ExportPageEntries())
	}
	if got := settings.HTTPBodyGCInterval(); got != 0 {
		t.Fatalf("HTTP body scan interval without release=%s, want disabled", got)
	}

	if err := json.Unmarshal([]byte(`{"http_body_gc_batch_size":64,"http_body_gc_interval_s":60}`), &settings); err != nil {
		t.Fatal(err)
	}
	if err := settings.Validate(); err != nil {
		t.Fatal(err)
	}
	if got := settings.HTTPBodyDeleteBatchSize(); got != 64 {
		t.Fatalf("configured HTTP body batch=%d, want 64", got)
	}
	if got := settings.HTTPBodyGCInterval(); got != 0 {
		t.Fatalf("HTTP body scan interval without release=%s, want disabled", got)
	}
	settings.HistoryTarget = "history"
	keepBodies := false
	settings.KeepHTTPBodiesAfterExport = &keepBodies
	if got := settings.HTTPBodyGCInterval(); got != 60*time.Second {
		t.Fatalf("HTTP body scan interval with release=%s, want 1m", got)
	}
	keepBodies = true
	if got := settings.HTTPBodyGCInterval(); got != 0 {
		t.Fatalf("HTTP body scan interval while keeping bodies=%s, want disabled", got)
	}

	encoded, err := json.Marshal(fixtureSettings())
	if err != nil {
		t.Fatal(err)
	}
	var serialized map[string]any
	if err := json.Unmarshal(encoded, &serialized); err != nil {
		t.Fatal(err)
	}
	if _, ok := serialized["http_body_gc_batch_size"]; ok {
		t.Fatal("unset http_body_gc_batch_size was serialized")
	}
	if _, ok := serialized["http_body_gc_interval_s"]; ok {
		t.Fatal("unset http_body_gc_interval_s was serialized")
	}
}

func TestHTTPBodyGCSettingsRejectUnboundedValues(t *testing.T) {
	for _, raw := range []string{
		`{"http_body_gc_batch_size":0}`,
		`{"http_body_gc_batch_size":4097}`,
		`{"http_body_gc_interval_s":0}`,
		`{"http_body_gc_interval_s":86401}`,
		`{"http_body_gc_interval_s":1.5}`,
		`{"http_body_gc_interval_s":9223372036854775807}`,
	} {
		settings := fixtureSettings()
		if err := json.Unmarshal([]byte(raw), &settings); err != nil {
			continue
		}
		if err := settings.Validate(); err == nil {
			t.Errorf("accepted %s", raw)
		}
	}
}

func TestEventBlockProfileDefaultsAndBounds(t *testing.T) {
	settings := fixtureSettings()
	profile := settings.PackingProfile()
	if profile.TargetBytes != 64<<10 || profile.TargetEntries != 128 || profile.Level != 3 {
		t.Fatalf("stock event block profile=%+v", profile)
	}
	if err := json.Unmarshal([]byte(`{"event_block_profile":{"target_bytes":32768,"level":2}}`), &settings); err != nil {
		t.Fatal(err)
	}
	if p := settings.PackingProfile(); p.TargetBytes != 32768 || p.TargetEntries != 128 || p.Codec != "zstd" || p.Level != 2 {
		t.Fatalf("partial JSON profile: %+v", p)
	}
	settings.EventBlockProfile.TargetBytes = 32 << 10
	settings.EventBlockProfile.TargetEntries = 96
	settings.EventBlockProfile.Level = 2
	profile = settings.PackingProfile()
	if profile.TargetBytes != 32<<10 || profile.TargetEntries != 96 || profile.Level != 2 {
		t.Fatalf("configured event block profile=%+v", profile)
	}
	for _, tc := range []struct {
		name string
		set  func(*Settings)
	}{
		{"bytes", func(s *Settings) { s.EventBlockProfile.TargetBytes = (8 << 20) + 1 }},
		{"entries", func(s *Settings) { s.EventBlockProfile.TargetEntries = 257 }},
		{"codec", func(s *Settings) { s.EventBlockProfile.Codec = "gzip" }},
		{"level", func(s *Settings) { s.EventBlockProfile.Level = 5 }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			invalid := fixtureSettings()
			tc.set(&invalid)
			if err := invalid.Validate(); err == nil {
				t.Fatalf("accepted invalid event block %s", tc.name)
			}
		})
	}
}

func TestSettingsPlatformGuidanceAcceptsOldConfigurationAndRejectsEmptyGuide(t *testing.T) {
	encoded, err := json.Marshal(fixtureSettings())
	if err != nil {
		t.Fatal(err)
	}
	configured, empty, whitespace := "Fixture configured guide.", "", " \n\t"
	for _, tc := range []struct {
		name    string
		guide   *string
		invalid bool
	}{
		{name: "omitted"},
		{name: "configured", guide: &configured},
		{name: "empty", guide: &empty, invalid: true},
		{name: "whitespace", guide: &whitespace, invalid: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var fields map[string]json.RawMessage
			if err := json.Unmarshal(encoded, &fields); err != nil {
				t.Fatal(err)
			}
			delete(fields, "platform_instructions")
			if tc.guide != nil {
				encodedGuide, err := json.Marshal(*tc.guide)
				if err != nil {
					t.Fatal(err)
				}
				fields["platform_instructions"] = encodedGuide
			}
			wire, err := json.Marshal(fields)
			if err != nil {
				t.Fatal(err)
			}
			settings, err := DecodeSettings(strings.NewReader(string(wire)))
			if tc.invalid {
				if err == nil {
					t.Fatal("accepted an explicitly empty platform guide")
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if tc.guide == nil {
				if settings.PlatformInstructions != nil {
					t.Fatal("old configuration unexpectedly enabled platform guidance")
				}
			} else if settings.PlatformInstructions == nil || *settings.PlatformInstructions != *tc.guide {
				t.Fatal("configuration did not retain the supplied platform guide")
			}
		})
	}
}

func TestRequiredTLSListenerUsesASeparateAddressAndAbsoluteFiles(t *testing.T) {
	settings := fixtureSettings()
	if err := settings.Validate(); err != nil {
		t.Fatalf("valid TLS listener rejected: %v", err)
	}
	settings.ListenTLS.Listen = settings.HealthListenAddress()
	if err := settings.Validate(); err == nil {
		t.Fatal("accepted TLS and health listeners on the same address")
	}
	settings.ListenTLS.Listen = ":8083"
	settings.ListenTLS.CertFile = "relative.pem"
	if err := settings.Validate(); err == nil {
		t.Fatal("accepted a relative TLS certificate path")
	}
}

func TestAdminServiceCallersAreValidatedAndSeparate(t *testing.T) {
	settings := fixtureSettings()
	settings.ListenTLS.ClientCAFile = "/fixture/ca.crt"
	settings.AdminServiceCallers = []string{peertls.ActionsURI}
	if err := settings.Validate(); err != nil {
		t.Fatalf("valid admin_service_callers rejected: %v", err)
	}
	settings.AdminServiceCallers = []string{"not-a-service"}
	if err := settings.Validate(); err == nil {
		t.Fatal("accepted an invalid admin service caller")
	}
	settings = fixtureSettings()
	settings.AdminServiceCallers = []string{peertls.ActionsURI}
	settings.ListenTLS.ClientCAFile = ""
	if err := settings.Validate(); err == nil {
		t.Fatal("accepted admin service callers without TLS client authentication")
	}
}

func TestHealthListenerDefaultsSeparatelyAndPlaintextListenerIsUnknown(t *testing.T) {
	settings := fixtureSettings()
	if err := settings.Validate(); err != nil {
		t.Fatalf("required TLS listener rejected: %v", err)
	}
	if got := settings.HealthListenAddress(); got != ":8081" {
		t.Fatalf("health listener address=%q, want :8081", got)
	}

	encoded, err := json.Marshal(settings)
	if err != nil {
		t.Fatal(err)
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(encoded, &fields); err != nil {
		t.Fatal(err)
	}
	if _, ok := fields["listen"]; ok {
		t.Fatal("removed plaintext listener was serialized")
	}
	decoded, err := DecodeSettings(strings.NewReader(string(encoded)))
	if err != nil {
		t.Fatalf("decode settings without a plaintext listener: %v", err)
	}
	if decoded.ListenTLS == nil || decoded.HealthListenAddress() != ":8081" {
		t.Fatalf("decoded listeners = (%+v, %q), want TLS RPC and :8081 health listener", decoded.ListenTLS, decoded.HealthListenAddress())
	}
	if _, err := DecodeSettings(strings.NewReader(`{"listen":"127.0.0.1:8080"}`)); err == nil {
		t.Fatal("accepted the removed plaintext listener setting")
	}

	healthListen := settings.ListenTLS.Listen
	settings.HealthListen = &healthListen
	if err := settings.Validate(); err == nil {
		t.Fatal("accepted TLS and health listeners on the same address")
	}
	healthListen = ""
	settings.HealthListen = &healthListen
	if err := settings.Validate(); err == nil {
		t.Fatal("accepted an empty explicit health listener address")
	}
	settings.HealthListen = nil
	settings.ListenTLS = nil
	if err := settings.Validate(); err == nil {
		t.Fatal("accepted settings without the required TLS listener")
	}
}

func TestShutdownDrainTimeoutIsBoundedAndConfigurable(t *testing.T) {
	settings := fixtureSettings()
	if got := settings.ShutdownDrainTimeout(); got != 40*time.Second {
		t.Fatalf("default shutdown drain timeout=%s, want 40s", got)
	}
	configured := 12
	settings.ShutdownDrainSeconds = &configured
	if got := settings.ShutdownDrainTimeout(); got != 12*time.Second {
		t.Fatalf("configured shutdown drain timeout=%s, want 12s", got)
	}
	if err := settings.Validate(); err != nil {
		t.Fatal(err)
	}
	for _, invalid := range []int{0, -1, 41} {
		settings.ShutdownDrainSeconds = &invalid
		if err := settings.Validate(); err == nil {
			t.Fatalf("accepted invalid shutdown_drain_seconds=%d", invalid)
		}
	}
	settings.ShutdownDrainSeconds = nil
	if got := settings.ShutdownBudgetTimeout(); got != 55*time.Second {
		t.Fatalf("default shutdown budget=%s, want 55s", got)
	}
}

func TestEffectJournalTimeoutDefaultAndValidation(t *testing.T) {
	settings := fixtureSettings()
	if got := settings.EffectJournalTimeout(); got != 5*time.Second {
		t.Fatalf("default effect journal timeout = %s, want 5s", got)
	}
	configured := 30
	settings.EffectJournalTimeoutSeconds = &configured
	if err := settings.Validate(); err != nil {
		t.Fatal(err)
	}
	if got := settings.EffectJournalTimeout(); got != 30*time.Second {
		t.Fatalf("configured effect journal timeout = %s, want 30s", got)
	}
	for _, invalid := range []int{0, -1} {
		settings.EffectJournalTimeoutSeconds = &invalid
		if err := settings.Validate(); err == nil {
			t.Fatalf("accepted effect_journal_timeout_seconds = %d", invalid)
		}
	}
}

func TestOperationTimeoutsDefaultAndValidation(t *testing.T) {
	s := fixtureSettings()
	if got := []time.Duration{s.DatabaseOperationTimeout(), s.ExecutorCleanupTimeout(), s.InterruptCleanupTimeout(), s.HistoryExportTimeout()}; !slices.Equal(got, []time.Duration{10 * time.Second, 5 * time.Second, 15 * time.Second, 30 * time.Second}) {
		t.Fatalf("default timeouts = %v", got)
	}
	if err := json.Unmarshal([]byte(`{"database_operation_timeout_seconds":40,"executor_cleanup_timeout_seconds":6,"interrupt_cleanup_timeout_seconds":20,"history_export_timeout_seconds":25}`), &s); err != nil {
		t.Fatal(err)
	}
	if err := s.Validate(); err != nil {
		t.Fatal(err)
	}
	if got := []time.Duration{s.DatabaseOperationTimeout(), s.ExecutorCleanupTimeout(), s.InterruptCleanupTimeout(), s.HistoryExportTimeout()}; !slices.Equal(got, []time.Duration{40 * time.Second, 6 * time.Second, 20 * time.Second, 25 * time.Second}) {
		t.Fatalf("configured timeouts = %v", got)
	}
	if got, want := s.ProviderAttemptLease(ModelConfig{}), 840*time.Second; got != want {
		t.Fatalf("provider attempt lease = %s, want database headroom %s", got, want)
	}
	for _, field := range []string{"database_operation_timeout_seconds", "executor_cleanup_timeout_seconds", "interrupt_cleanup_timeout_seconds", "history_export_timeout_seconds"} {
		invalid := fixtureSettings()
		if err := json.Unmarshal([]byte(`{"`+field+`":0}`), &invalid); err != nil {
			t.Fatal(err)
		}
		if err := invalid.Validate(); err == nil {
			t.Errorf("accepted zero %s", field)
		}
	}
}

func TestProviderLeasesCoverConfiguredPhasesAndDatabaseSlack(t *testing.T) {
	settings := fixtureSettings()
	if got, want := settings.ProviderAttemptLease(ModelConfig{}), 750*time.Second; got != want {
		t.Fatalf("initial provider attempt lease=%s, want header + idle + three RPC intervals %s", got, want)
	}
	if got, want := settings.ProviderProgressLease(), 620*time.Second; got != want {
		t.Fatalf("provider progress lease=%s, want idle + two RPC intervals %s", got, want)
	}
}

func TestSettingsRejectProviderPhaseLeaseOverflow(t *testing.T) {
	settings := fixtureSettings()
	halfMax := int(maxExecutorInitializeTimeoutSeconds / 2)
	settings.ProviderResponseHeaderTimeoutSeconds = &halfMax
	settings.ProviderIdleTimeoutSeconds = &halfMax
	if err := settings.Validate(); err == nil || !strings.Contains(err.Error(), "three RPC or database slack intervals") {
		t.Fatalf("provider lease overflow validation error=%v", err)
	}
}

func TestProviderTimingDefaultsAndConfiguredValues(t *testing.T) {
	settings := fixtureSettings()
	if settings.ProviderProgressLeaseCoalescing() != 30*time.Second ||
		settings.ProviderRetryWindow() != 10*time.Minute || settings.ProviderRetryInitialBackoff() != time.Second ||
		settings.ProviderRetryMaxBackoff() != 30*time.Second || settings.ProviderAttemptLimit() != 3 {
		t.Fatal("provider timing defaults changed")
	}
	settings.ProviderProgressLeaseCoalescingSeconds = new(19)
	settings.ProviderRetryInitialBackoffSeconds = new(2)
	settings.ProviderRetryMaxBackoffSeconds = new(7)
	settings.ProviderAttemptBudget = new(5)
	settings.ProviderCapacityRetryWindowSeconds = new(90)
	encoded, err := json.Marshal(settings)
	if err != nil {
		t.Fatal(err)
	}
	configured, err := DecodeSettings(strings.NewReader(string(encoded)))
	if err != nil {
		t.Fatal(err)
	}
	if configured.ProviderProgressLeaseCoalescing() != 19*time.Second ||
		configured.ProviderRetryWindow() != 90*time.Second || configured.ProviderRetryInitialBackoff() != 2*time.Second ||
		configured.ProviderRetryMaxBackoff() != 7*time.Second || configured.ProviderAttemptLimit() != 5 {
		t.Fatal("configured provider timing did not round-trip")
	}
	if configured.ProviderRetryWindow() != 90*time.Second {
		t.Fatal("legacy retry window was not used as a rollout fallback")
	}
	configured.ProviderRetryWindowSeconds = new(75)
	if configured.ProviderRetryWindow() != 75*time.Second {
		t.Fatal("unified retry window did not override legacy setting")
	}
	for _, tc := range []struct {
		attempt int
		hint    time.Duration
		want    time.Duration
	}{
		{1, 0, 2 * time.Second},
		{2, 0, 4 * time.Second},
		{2, 6 * time.Second, 6 * time.Second},
		{1, 24 * time.Second, 7 * time.Second},
		{3, 0, 7 * time.Second},
	} {
		if got := configured.ProviderRetryBackoff(tc.attempt, tc.hint); got != tc.want {
			t.Fatalf("retry delay after attempt %d and hint %s=%s, want %s", tc.attempt, tc.hint, got, tc.want)
		}
	}
}

func TestProviderTimingValidationAndOverflow(t *testing.T) {
	maxSeconds := int(maxExecutorInitializeTimeoutSeconds)
	for _, tc := range []struct {
		field  string
		mutate func(*Settings)
	}{
		{"provider_progress_lease_coalescing_seconds", func(s *Settings) { s.ProviderProgressLeaseCoalescingSeconds = new(0) }},
		{"provider_progress_lease_coalescing_seconds", func(s *Settings) { s.ProviderProgressLeaseCoalescingSeconds = &maxSeconds }},
		{"provider_retry_initial_backoff_seconds", func(s *Settings) { s.ProviderRetryInitialBackoffSeconds = new(-1) }},
		{"provider_retry_max_backoff_seconds", func(s *Settings) { s.ProviderRetryMaxBackoffSeconds = new(maxSeconds + 1) }},
		{"provider_retry_initial_backoff_seconds", func(s *Settings) { s.ProviderRetryInitialBackoffSeconds = new(31) }},
		{"provider_capacity_retry_window_seconds", func(s *Settings) { s.ProviderCapacityRetryWindowSeconds = new(-1) }},
		{"provider_retry_window_seconds", func(s *Settings) { s.ProviderRetryWindowSeconds = new(-1) }},
		{"provider_attempt_budget", func(s *Settings) { s.ProviderAttemptBudget = new(0) }},
		{"provider_attempt_budget", func(s *Settings) { s.ProviderAttemptBudget = new(MaxProviderAttemptBudget + 1) }},
	} {
		settings := fixtureSettings()
		tc.mutate(&settings)
		var invalid *ValidationError
		if err := settings.Validate(); !errors.As(err, &invalid) || !strings.Contains(invalid.Field(), tc.field) {
			t.Fatalf("provider timing validation error for %s=%v", tc.field, err)
		}
	}
	settings := fixtureSettings()
	settings.ProviderRetryInitialBackoffSeconds = new(maxSeconds/2 + 1)
	settings.ProviderRetryMaxBackoffSeconds = &maxSeconds
	settings.ProviderAttemptBudget = new(MaxProviderAttemptBudget)
	if err := settings.Validate(); err != nil {
		t.Fatal(err)
	}
	if got, want := settings.ProviderRetryBackoff(MaxProviderAttemptBudget, 0), time.Duration(maxSeconds)*time.Second; got != want {
		t.Fatalf("retry cap with large delay=%s, want %s", got, want)
	}
}

func TestExecutorInitializeTimeoutDefaultsIndependentlyAndCanBeConfigured(t *testing.T) {
	settings := fixtureSettings()
	if got := settings.ExecutorInitializeTimeout(); got != 30*time.Second {
		t.Fatalf("default executor initialization timeout=%s, want 30s", got)
	}
	if err := settings.Validate(); err != nil {
		t.Fatal(err)
	}
	encoded, err := json.Marshal(settings)
	if err != nil {
		t.Fatal(err)
	}
	decoded, err := DecodeSettings(strings.NewReader(string(encoded)))
	if err != nil {
		t.Fatal(err)
	}
	if got := decoded.ExecutorInitializeTimeout(); got != 30*time.Second {
		t.Fatalf("omitted executor initialization timeout=%s, want 30s", got)
	}

	configured := 120
	settings.ExecutorInitializeTimeoutSeconds = &configured
	if got := settings.ExecutorInitializeTimeout(); got != 120*time.Second {
		t.Fatalf("configured executor initialization timeout=%s, want 120s", got)
	}
	if err := settings.Validate(); err != nil {
		t.Fatal(err)
	}

	maximum := int(maxExecutorInitializeTimeoutSeconds)
	settings.ExecutorInitializeTimeoutSeconds = &maximum
	if err := settings.Validate(); err != nil {
		t.Fatalf("rejected maximum representable timeout: %v", err)
	}
	if got := settings.ExecutorInitializeTimeout(); got <= 0 {
		t.Fatalf("maximum representable timeout overflowed: %s", got)
	}

	for _, invalid := range []int{0, -1, maximum + 1} {
		settings.ExecutorInitializeTimeoutSeconds = &invalid
		if err := settings.Validate(); err == nil {
			t.Fatalf("accepted invalid executor_initialize_timeout_seconds=%d", invalid)
		}
	}
}

func TestExecutorReconnectTimeoutDefaultsIndependentlyAndCanBeConfigured(t *testing.T) {
	settings := fixtureSettings()
	if got := settings.ExecutorReconnectTimeout(); got != 120*time.Second {
		t.Fatalf("default executor reconnect timeout=%s, want 120s", got)
	}
	configured := 180
	settings.ExecutorReconnectTimeoutSeconds = &configured
	if err := settings.Validate(); err != nil {
		t.Fatal(err)
	}
	if got := settings.ExecutorReconnectTimeout(); got != 180*time.Second {
		t.Fatalf("configured executor reconnect timeout=%s, want 180s", got)
	}
	configured = 0
	if err := settings.Validate(); err == nil {
		t.Fatal("accepted a zero executor reconnect timeout")
	}
}

func TestProviderTimeoutsDefaultIndependentlyAndValidateConfiguredValues(t *testing.T) {
	settings := fixtureSettings()
	if got := settings.ProviderResponseHeaderTimeout(ModelConfig{}); got != 120*time.Second {
		t.Fatalf("default provider response-header timeout=%s, want 120s", got)
	}
	if got := settings.ProviderIdleTimeout(); got != 600*time.Second {
		t.Fatalf("default provider semantic-idle timeout=%s, want 600s", got)
	}
	if err := settings.Validate(); err != nil {
		t.Fatal(err)
	}

	header, idle := 45, 180
	settings.ProviderResponseHeaderTimeoutSeconds = &header
	settings.ProviderIdleTimeoutSeconds = &idle
	if err := settings.Validate(); err != nil {
		t.Fatal(err)
	}
	if settings.ProviderResponseHeaderTimeout(ModelConfig{}) != 45*time.Second || settings.ProviderIdleTimeout() != 180*time.Second {
		t.Fatal("configured provider phase budgets were not applied independently")
	}

	for name, configure := range map[string]func(*Settings, *int){
		"provider_response_header_timeout_seconds": func(s *Settings, seconds *int) { s.ProviderResponseHeaderTimeoutSeconds = seconds },
		"provider_idle_timeout_seconds":            func(s *Settings, seconds *int) { s.ProviderIdleTimeoutSeconds = seconds },
	} {
		t.Run(name, func(t *testing.T) {
			for _, invalid := range []int{0, -1, int(maxExecutorInitializeTimeoutSeconds) + 1} {
				copy := fixtureSettings()
				value := invalid
				configure(&copy, &value)
				if err := copy.Validate(); err == nil {
					t.Fatalf("accepted %s=%d", name, invalid)
				}
			}
		})
	}
}

func TestModelResponseHeaderBudgetControlsAttemptLease(t *testing.T) {
	settings := fixtureSettings()
	global := 45
	settings.ProviderResponseHeaderTimeoutSeconds = &global
	extended := 360
	selected := settings.Models["test-model"]
	selected.ResponseHeaderTimeoutSeconds = &extended
	settings.Models["test-model"] = selected
	if err := settings.Validate(); err != nil {
		t.Fatal(err)
	}
	if got := settings.ProviderResponseHeaderTimeout(selected); got != 360*time.Second {
		t.Fatalf("model header budget=%s", got)
	}
	if got := settings.ProviderAttemptLease(selected); got != 990*time.Second {
		t.Fatalf("model attempt lease=%s", got)
	}
	if got := settings.ProviderResponseHeaderTimeout(ModelConfig{}); got != 45*time.Second {
		t.Fatalf("other route header budget=%s", got)
	}
	if got := settings.ProviderAttemptLease(ModelConfig{}); got != 675*time.Second {
		t.Fatalf("other route attempt lease=%s", got)
	}
	zero := 0
	selected.ResponseHeaderTimeoutSeconds = &zero
	settings.Models["test-model"] = selected
	if err := settings.Validate(); err == nil {
		t.Fatal("accepted zero model header budget")
	}
	nearMax := int(maxExecutorInitializeTimeoutSeconds)
	selected.ResponseHeaderTimeoutSeconds = &nearMax
	settings.Models["test-model"] = selected
	if err := settings.Validate(); err == nil {
		t.Fatal("accepted model budget that overflows attempt lease")
	}
}

func TestTurnTimeoutIsOptionalAndValidatesConfiguredValues(t *testing.T) {
	settings := fixtureSettings()
	if settings.TurnTimeoutSeconds != nil {
		t.Fatal("turn timeout should be absent by default")
	}
	if err := settings.Validate(); err != nil {
		t.Fatal(err)
	}
	encoded, err := json.Marshal(settings)
	if err != nil {
		t.Fatal(err)
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(encoded, &fields); err != nil {
		t.Fatal(err)
	}
	if _, ok := fields["turn_timeout_seconds"]; ok {
		t.Fatal("omitted turn timeout was serialized")
	}

	configured := 120
	settings.TurnTimeoutSeconds = &configured
	if err := settings.Validate(); err != nil {
		t.Fatal(err)
	}
	encoded, err = json.Marshal(settings)
	if err != nil {
		t.Fatal(err)
	}
	decoded, err := DecodeSettings(strings.NewReader(string(encoded)))
	if err != nil {
		t.Fatal(err)
	}
	if decoded.TurnTimeoutSeconds == nil || *decoded.TurnTimeoutSeconds != configured {
		t.Fatalf("configured turn timeout did not round-trip: %#v", decoded.TurnTimeoutSeconds)
	}

	maximum := int(maxExecutorInitializeTimeoutSeconds)
	settings.TurnTimeoutSeconds = &maximum
	if err := settings.Validate(); err != nil {
		t.Fatalf("rejected maximum duration-safe turn timeout: %v", err)
	}
	for _, invalid := range []int{0, -1, maximum + 1} {
		settings.TurnTimeoutSeconds = &invalid
		if err := settings.Validate(); err == nil {
			t.Fatalf("accepted turn_timeout_seconds=%d", invalid)
		}
	}
}

func TestInvalidTurnTimeoutHasSafeFieldDiagnostic(t *testing.T) {
	settings := fixtureSettings()
	invalid := 0
	settings.TurnTimeoutSeconds = &invalid
	err := settings.Validate()
	if err == nil {
		t.Fatal("accepted invalid turn_timeout_seconds")
	}
	var diagnostic *ValidationError
	if !errors.As(err, &diagnostic) {
		t.Fatalf("validation error type=%T, want *ValidationError", err)
	}
	if diagnostic.Field() != "turn_timeout_seconds" || diagnostic.Rule() != "must be positive and fit in time.Duration" {
		t.Fatalf("diagnostic=%+v", diagnostic)
	}
	if !strings.Contains(err.Error(), "turn_timeout_seconds") {
		t.Fatalf("caller-facing error lost setting context: %v", err)
	}
}

func TestValidationDiagnosticRetainsCallerErrorContext(t *testing.T) {
	settings := fixtureSettings()
	model := settings.Models["test-model"]
	model.Connection = "missing-connection"
	settings.Models["test-model"] = model
	err := settings.Validate()
	if err == nil {
		t.Fatal("accepted a model with an unknown connection")
	}
	if !strings.Contains(err.Error(), "model test-model references unknown connection missing-connection") {
		t.Fatalf("caller-facing error lost model/connection context: %v", err)
	}
	var diagnostic *ValidationError
	if !errors.As(err, &diagnostic) || diagnostic.Field() != "models.*.connection" {
		t.Fatalf("safe field diagnostic=%v", diagnostic)
	}
}

func TestSettingsRequireExplicitSupportedModelConfiguration(t *testing.T) {
	for name, config := range map[string]ModelConfig{
		"missing connection":           {ProviderModel: "test-model", API: protocol.APIStyleResponses, Responses: responses.Config{Dialect: responses.DialectLite}, ExecEncoding: protocol.ExecEncodingFreeform, ReasoningEfforts: []string{"high"}},
		"missing provider model":       {Connection: "provider", API: protocol.APIStyleResponses, Responses: responses.Config{Dialect: responses.DialectLite}, ExecEncoding: protocol.ExecEncodingFreeform, ReasoningEfforts: []string{"high"}},
		"missing api":                  {Connection: "provider", ProviderModel: "test-model", Responses: responses.Config{Dialect: responses.DialectLite}, ExecEncoding: protocol.ExecEncodingFreeform, ReasoningEfforts: []string{"high"}},
		"unsupported api":              {Connection: "provider", ProviderModel: "test-model", API: "unknown", ExecEncoding: protocol.ExecEncodingJSON, ReasoningEfforts: []string{"high"}},
		"missing responses config":     {Connection: "provider", ProviderModel: "test-model", API: protocol.APIStyleResponses, ExecEncoding: protocol.ExecEncodingFreeform, ReasoningEfforts: []string{"high"}},
		"unsupported responses mode":   {Connection: "provider", ProviderModel: "test-model", API: protocol.APIStyleResponses, Responses: responses.Config{Dialect: "unknown"}, ExecEncoding: protocol.ExecEncodingFreeform, ReasoningEfforts: []string{"high"}},
		"missing exec encoding":        {Connection: "provider", ProviderModel: "test-model", API: protocol.APIStyleResponses, Responses: responses.Config{Dialect: responses.DialectLite}, ReasoningEfforts: []string{"high"}},
		"unsupported exec encoding":    {Connection: "provider", ProviderModel: "test-model", API: protocol.APIStyleResponses, Responses: responses.Config{Dialect: responses.DialectLite}, ExecEncoding: "yaml", ReasoningEfforts: []string{"high"}},
		"anthropic needs config":       {Connection: "provider", ProviderModel: "test-model", API: protocol.APIStyleAnthropicMessages, ExecEncoding: protocol.ExecEncodingJSON, ReasoningEfforts: []string{"high"}},
		"anthropic requires json exec": {Connection: "provider", ProviderModel: "test-model", API: protocol.APIStyleAnthropicMessages, AnthropicMessages: &anthropic.Config{MaxTokens: 4096}, ExecEncoding: protocol.ExecEncodingFreeform, ReasoningEfforts: []string{"high"}},
	} {
		t.Run(name, func(t *testing.T) {
			s := fixtureSettings()
			s.Models["test-model"] = config
			if err := s.Validate(); err == nil {
				t.Fatalf("accepted model configuration %+v", config)
			}
		})
	}
}

func TestAutomaticCompactionThresholdBelongsToTheModel(t *testing.T) {
	s := fixtureSettings()
	model := s.Models["test-model"]
	model.Responses.Dialect = responses.DialectLite
	model.AutoCompactTokens = new(100)
	s.Models["alias"] = model
	model.AutoCompactTokens = new(250)
	s.Models["test-model"] = model
	wire, err := json.Marshal(s)
	if err != nil {
		t.Fatal(err)
	}
	decoded, err := DecodeSettings(strings.NewReader(string(wire)))
	if err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string]int{"test-model": 250, "alias": 100} {
		if got := decoded.Models[name].AutoCompactTokens; got == nil || *got != want {
			t.Fatalf("model %s compaction threshold = %v, want %d", name, got, want)
		}
	}
	if !model.Compatible(s.Models["alias"], false) {
		t.Fatal("compaction threshold should not affect provider continuation compatibility")
	}
	model.Responses.Dialect = responses.DialectStandard
	if err := model.Validate(); err == nil {
		t.Fatal("accepted an automatic threshold for standard Responses")
	}
}

func TestAnthropicSettingsResolveNamedConnectionAndEnforceControls(t *testing.T) {
	s := fixtureSettings()
	connection := s.Connections["provider"]
	connection.Auth.Type = AuthTypeAnthropicAPIKey
	s.Connections["provider"] = connection
	s.Models["test-model"] = ModelConfig{
		Connection:       "provider",
		ProviderModel:    "claude-test",
		API:              protocol.APIStyleAnthropicMessages,
		ExecEncoding:     protocol.ExecEncodingJSON,
		ReasoningEfforts: []string{"high"},
		AnthropicMessages: &anthropic.Config{
			MaxTokens: 4096,
			Thinking: &anthropic.ThinkingConfig{
				Type:         "adaptive",
				BlockBinding: &anthropic.BlockBindingConfig{PrefixMismatchBehavior: "drop_block"},
			},
			PromptCache: &anthropic.PromptCacheConfig{TTL: "1h"},
			Compaction:  &anthropic.CompactionConfig{MaxTokens: 12000, KeepRecentTurns: 1},
		},
	}
	if err := s.Validate(); err != nil {
		t.Fatal(err)
	}
	resolved, err := s.Connection("test-model")
	if err != nil {
		t.Fatal(err)
	}
	if resolved.BaseURL != "https://model.invalid" || resolved.Auth.Type != AuthTypeAnthropicAPIKey {
		t.Fatalf("resolved connection=%+v", resolved)
	}
	encoded, err := json.Marshal(s.Models["test-model"])
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(encoded), `"responses"`) || !strings.Contains(string(encoded), `"block_binding":{"prefix_mismatch_behavior":"drop_block"}`) {
		t.Fatalf("unexpected Anthropic model JSON: %s", encoded)
	}

	for name, edit := range map[string]func(*ModelConfig){
		"responses dialect is API-specific": func(config *ModelConfig) {
			config.Responses = responses.Config{Dialect: responses.DialectLite}
		},
		"positive token limit": func(config *ModelConfig) { config.AnthropicMessages.MaxTokens = 0 },
		"enabled thinking requires a budget": func(config *ModelConfig) {
			config.AnthropicMessages.Thinking = &anthropic.ThinkingConfig{Type: "enabled"}
		},
		"enabled thinking budget is below the output limit": func(config *ModelConfig) {
			budget := config.AnthropicMessages.MaxTokens
			config.AnthropicMessages.Thinking = &anthropic.ThinkingConfig{Type: "enabled", BudgetTokens: &budget}
		},
		"block binding mode is closed": func(config *ModelConfig) {
			config.AnthropicMessages.Thinking.BlockBinding.PrefixMismatchBehavior = "ignore"
		},
		"block binding requires adaptive thinking": func(config *ModelConfig) {
			config.AnthropicMessages.Thinking.Type = "disabled"
		},
		"prompt cache TTL is closed": func(config *ModelConfig) {
			config.AnthropicMessages.PromptCache = &anthropic.PromptCacheConfig{TTL: "30m"}
		},
		"recent turns cannot be negative": func(config *ModelConfig) {
			config.AnthropicMessages.Compaction.KeepRecentTurns = -1
		},
		"per-message effort needs adaptive thinking": func(config *ModelConfig) {
			config.AnthropicMessages.PerMessageEffort = true
			config.AnthropicMessages.Thinking.Type = "disabled"
			config.AnthropicMessages.Thinking.BlockBinding = nil
		},
		"Anthropic efforts are explicit levels": func(config *ModelConfig) {
			config.ReasoningEfforts = []string{""}
		},
	} {
		t.Run(name, func(t *testing.T) {
			invalid := s.Models["test-model"]
			invalid.AnthropicMessages = copyAnthropicMessages(s.Models["test-model"].AnthropicMessages)
			edit(&invalid)
			if err := invalid.Validate(); err == nil {
				t.Fatal("accepted invalid Anthropic model configuration")
			}
		})
	}
}

func copyAnthropicMessages(config *anthropic.Config) *anthropic.Config {
	copy := *config
	if config.Thinking != nil {
		thinking := *config.Thinking
		if thinking.BlockBinding != nil {
			blockBinding := *thinking.BlockBinding
			thinking.BlockBinding = &blockBinding
		}
		copy.Thinking = &thinking
	}
	if config.PromptCache != nil {
		promptCache := *config.PromptCache
		copy.PromptCache = &promptCache
	}
	if config.Compaction != nil {
		compaction := *config.Compaction
		copy.Compaction = &compaction
	}
	return &copy
}

func TestModelConfigCompatibilityTracksContinuationSemantics(t *testing.T) {
	responsesModel := fixtureSettings().Models["test-model"]
	if !responsesModel.Compatible(responsesModel, false) {
		t.Fatal("identical Responses routes should be compatible")
	}
	incompatibleResponses := responsesModel
	incompatibleResponses.Responses.Dialect = responses.DialectStandard
	if responsesModel.Compatible(incompatibleResponses, false) {
		t.Fatal("different Responses dialects should not be compatible")
	}
	incompatibleResponses = responsesModel
	incompatibleResponses.Connection = "other-provider"
	if responsesModel.Compatible(incompatibleResponses, false) {
		t.Fatal("different provider connections should not be compatible")
	}
	changedProviderModel := responsesModel
	changedProviderModel.ProviderModel = "other-model"
	if responsesModel.Compatible(changedProviderModel, false) {
		t.Fatal("matching Responses wire semantics do not establish cross-model continuation compatibility")
	}

	anthropic := ModelConfig{
		Connection: "anthropic", ProviderModel: "claude-test", API: protocol.APIStyleAnthropicMessages, ExecEncoding: protocol.ExecEncodingJSON,
		AnthropicMessages: &anthropic.Config{MaxTokens: 4096, Thinking: &anthropic.ThinkingConfig{Type: "adaptive"}},
	}
	if !anthropic.Compatible(anthropic, false) {
		t.Fatal("identical Anthropic configurations should be compatible")
	}
	incompatibleAnthropic := anthropic
	incompatibleAnthropic.AnthropicMessages = copyAnthropicMessages(anthropic.AnthropicMessages)
	incompatibleAnthropic.AnthropicMessages.Thinking.Type = "disabled"
	if anthropic.Compatible(incompatibleAnthropic, true) {
		t.Fatal("different Anthropic thinking modes should not be compatible")
	}
	incompatibleAnthropic = anthropic
	incompatibleAnthropic.ProviderModel = "claude-other"
	if anthropic.Compatible(incompatibleAnthropic, false) {
		t.Fatal("Anthropic routes bound to different provider models should not be compatible")
	}
	incompatibleAnthropic = anthropic
	incompatibleAnthropic.Connection = "other-anthropic"
	if anthropic.Compatible(incompatibleAnthropic, false) {
		t.Fatal("Anthropic routes on different connections should not be compatible")
	}
}

func TestContextCompatibilityGroupRequiresOneAPIShape(t *testing.T) {
	s := fixtureSettings()
	source := s.Models["test-model"]
	s.ContextCompatibilityGroups = map[string][]string{"fixture": {"test-model", "target"}}
	target := source
	target.ProviderModel = "other"
	s.Models["test-model"], s.Models["target"] = source, target
	if err := s.Validate(); err != nil {
		t.Fatal(err)
	}
	if !source.Compatible(target, true) {
		t.Fatal("same-shape Responses routes should support group replay")
	}
	for _, api := range []protocol.APIStyle{protocol.APIStyleResponses, protocol.APIStyleChatCompletions} {
		target.API = api
		target.Responses = responses.Config{Dialect: responses.DialectStandard}
		if api == protocol.APIStyleChatCompletions {
			target.Responses = responses.Config{}
			target.ExecEncoding = protocol.ExecEncodingJSON
		}
		s.Models["target"] = target
		if err := s.Validate(); err == nil || !strings.Contains(err.Error(), "mixes API shapes") {
			t.Fatalf("mixed group with %s: got %v", api, err)
		}
	}
}

func TestContextGroupMembership(t *testing.T) {
	s := fixtureSettings()
	s.ContextCompatibilityGroups = map[string][]string{"a": {"left", "right"}, "b": {"other"}}
	if !slices.Equal(s.ContextCompatibleRoutes("right"), []string{"left", "right"}) || len(s.ContextCompatibleRoutes("absent")) != 0 {
		t.Fatal("expected only routes listed together to share a group")
	}
	for _, groups := range []map[string][]string{
		{"a": {"unknown"}},
		{"a": {"test-model", "test-model"}},
		{"a": {"test-model"}, "b": {"test-model"}},
	} {
		s.ContextCompatibilityGroups = groups
		if err := s.Validate(); err == nil {
			t.Errorf("accepted invalid membership %v", groups)
		}
	}
}

func TestChatSamplingValidation(t *testing.T) {
	topP, topK := 0.95, 20
	config := ModelConfig{
		Connection: "tabby", ProviderModel: "qwen", API: protocol.APIStyleChatCompletions,
		ExecEncoding: protocol.ExecEncodingJSON, ReasoningEfforts: []string{"medium"},
		ChatSampling: &chatcompletions.SamplingConfig{TopP: &topP, TopK: &topK},
	}
	if err := config.Validate(); err != nil {
		t.Fatalf("valid chat sampling config: %v", err)
	}

	invalid := config
	invalid.ChatSampling = &chatcompletions.SamplingConfig{}
	if err := invalid.Validate(); err == nil || !strings.Contains(err.Error(), "at least one sampling parameter") {
		t.Fatalf("empty sampling config error = %v", err)
	}
	invalid = config
	invalid.API = protocol.APIStyleResponses
	invalid.Responses = responses.Config{Dialect: responses.DialectStandard}
	if err := invalid.Validate(); err == nil || !strings.Contains(err.Error(), "requires the chat_completions API") {
		t.Fatalf("sampling API mismatch error = %v", err)
	}
}

func TestContextCompatibilityGroup(t *testing.T) {
	old := ModelConfig{API: protocol.APIStyleChatCompletions, Connection: "tabby", ProviderModel: "old", ExecEncoding: protocol.ExecEncodingJSON}
	next := old
	next.ProviderModel = "new"
	if !old.Compatible(next, true) || !next.Compatible(old, true) {
		t.Fatal("group members should be compatible in both directions")
	}
	for name, change := range map[string]func(*ModelConfig){
		"different connection": func(c *ModelConfig) { c.Connection = "other" },
		"different encoding":   func(c *ModelConfig) { c.ExecEncoding = protocol.ExecEncodingFreeform },
		"different API":        func(c *ModelConfig) { c.API = protocol.APIStyleResponses },
	} {
		target := next
		change(&target)
		if old.Compatible(target, true) {
			t.Errorf("allowed switch: %s", name)
		}
	}
	if old.Compatible(next, false) {
		t.Error("ungrouped routes must still require the same provider model")
	}
}

func TestHTTPBodyRetention(t *testing.T) {
	s := fixtureSettings()
	if s.SkipHTTPBodyCapture() || s.HTTPBodyReleaseTarget() != "" {
		t.Fatal("default must keep local HTTP bodies")
	}
	s.OmitHTTPBodyCapture = true
	if err := s.Validate(); err == nil {
		t.Fatal("accepted omission while keeping a local copy")
	}
	s.OmitHTTPBodyCapture = false
	keep := false
	s.KeepHTTPBodiesAfterExport = &keep
	if !s.SkipHTTPBodyCapture() || s.HTTPBodyReleaseTarget() != "" {
		t.Fatal("no export and no local copy must disable capture")
	}
	s.HistoryTarget = "history"
	if s.SkipHTTPBodyCapture() || s.HTTPBodyReleaseTarget() != "history" {
		t.Fatal("release requires capture until acknowledgement")
	}
	s.OmitHTTPBodyCapture = true
	if !s.SkipHTTPBodyCapture() {
		t.Fatal("both services opted out")
	}
}

func TestSettingsRejectPartialAndUnknownConfiguration(t *testing.T) {
	for name, edit := range map[string]func(*Settings){
		"history token missing": func(s *Settings) { s.HistoryTarget = "history.invalid:8080" },
		"gateway token missing": func(s *Settings) {
			s.DirectExecutorTarget = ""
			s.DirectExecutorInsecureLocaltest = false
			s.GatewayTarget = "gateway.invalid:8080"
		},
		"two executor transports":              func(s *Settings) { s.GatewayTarget = "gateway.invalid:8080"; s.GatewayTokenFile = "/fixture/token" },
		"no executor transport":                func(s *Settings) { s.DirectExecutorTarget = ""; s.DirectExecutorInsecureLocaltest = false },
		"insecure non-loopback direct target":  func(s *Settings) { s.DirectExecutorTarget = "executor.invalid:4501" },
		"insecure direct target with hostname": func(s *Settings) { s.DirectExecutorTarget = "localhost:4501" },
		"insecure direct target with bad port": func(s *Settings) { s.DirectExecutorTarget = "127.0.0.1:grpc" },
		"direct target without localtest mode": func(s *Settings) { s.DirectExecutorInsecureLocaltest = false },
		"unknown template": func(s *Settings) {
			s.DirectExecutorTarget = ""
			s.DirectExecutorInsecureLocaltest = false
			s.GatewayTarget = "{host}:8080"
			s.GatewayTokenFile = "/fixture/token"
		},
		"missing connection URL": func(s *Settings) {
			connection := s.Connections["provider"]
			connection.BaseURL = ""
			s.Connections["provider"] = connection
		},
		"invalid URL with credentials": func(s *Settings) {
			connection := s.Connections["provider"]
			connection.BaseURL = "https://user:password@model.invalid"
			s.Connections["provider"] = connection
		},
		"invalid URL with query": func(s *Settings) {
			connection := s.Connections["provider"]
			connection.BaseURL = "https://model.invalid/?token=secret"
			s.Connections["provider"] = connection
		},
		"invalid URL with fragment": func(s *Settings) {
			connection := s.Connections["provider"]
			connection.BaseURL = "https://model.invalid/#fragment"
			s.Connections["provider"] = connection
		},
		"unknown model connection": func(s *Settings) {
			config := s.Models["test-model"]
			config.Connection = "missing"
			s.Models["test-model"] = config
		},
		"incompatible connection auth": func(s *Settings) {
			connection := s.Connections["provider"]
			connection.Auth.Type = AuthTypeAnthropicAPIKey
			s.Connections["provider"] = connection
		},
		"no model efforts": func(s *Settings) {
			config := s.Models["test-model"]
			config.ReasoningEfforts = nil
			s.Models["test-model"] = config
		},
		"no models":     func(s *Settings) { s.Models = nil },
		"zero capacity": func(s *Settings) { s.MaxLiveSessions = 0 },
		"credential missing": func(s *Settings) {
			connection := s.Connections["provider"]
			connection.Auth.Credential = ""
			s.Connections["provider"] = connection
		},
		"credentials duplicated": func(s *Settings) {
			connection := s.Connections["provider"]
			connection.Auth.CredentialFile = "/fixture/token"
			s.Connections["provider"] = connection
		},
		"unsupported auth type": func(s *Settings) {
			connection := s.Connections["provider"]
			connection.Auth.Type = "basic"
			s.Connections["provider"] = connection
		},
		"empty connections": func(s *Settings) { s.Connections = nil },
	} {
		t.Run(name, func(t *testing.T) {
			s := fixtureSettings()
			edit(&s)
			if s.Validate() == nil {
				t.Fatal("accepted invalid settings")
			}
		})
	}
	s := fixtureSettings()
	encoded, err := json.Marshal(s)
	if err != nil {
		t.Fatal(err)
	}
	// A YAML mapping can carry the same settings as the JSON fixture, plus an
	// additive field unknown to this reader.
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(encoded, &fields); err != nil {
		t.Fatal(err)
	}
	var yamlDoc strings.Builder
	for key, value := range fields {
		fmt.Fprintf(&yamlDoc, "%s: %s\n", key, value)
	}
	yamlDoc.WriteString("future_setting: {mode: newer}\n")
	if _, err := DecodeSettings(strings.NewReader(yamlDoc.String())); err != nil {
		t.Fatalf("could not decode additive YAML settings: %v", err)
	}
	invalid := strings.Replace(string(encoded), `"test-credential"`, `{"secret":"test-credential"}`, 1)
	if _, err := DecodeSettings(strings.NewReader(invalid)); err == nil {
		t.Fatal("accepted invalid credential type")
	}
	if _, err := DecodeSettings(strings.NewReader(string(encoded) + ` {}`)); err == nil {
		t.Fatal("accepted a second configuration object")
	}
}

func TestSettingsAcceptCentralSamplerSVIDForHistoryAndGateway(t *testing.T) {
	settings := fixtureSettings()
	settings.HistoryTarget = "history.invalid:8080"
	settings.HistoryTLS = &peertls.ClientTLS{
		CAFile: "/run/agentplane/ca.pem", ServerURI: peertls.HistoryIngressURI,
		CertFile: "/run/agentplane/svid/tls.crt", KeyFile: "/run/agentplane/svid/tls.key", ClientURI: peertls.CentralSamplerURI,
	}
	settings.GatewayTarget = "gateway.invalid:8080"
	settings.GatewayTLS = &peertls.ClientTLS{
		CAFile: "/run/agentplane/ca.pem", ServerURI: peertls.SessionDispatcherURI,
		CertFile: "/run/agentplane/svid/tls.crt", KeyFile: "/run/agentplane/svid/tls.key", ClientURI: peertls.CentralSamplerURI,
	}
	settings.DirectExecutorTarget = ""
	settings.DirectExecutorInsecureLocaltest = false
	if err := settings.Validate(); err != nil {
		t.Fatalf("valid SVID transports rejected: %v", err)
	}

	t.Run("Runtime proxy accepts Environments", func(t *testing.T) {
		migrated := settings
		migrated.GatewayTLS = cloneClientTLS(settings.GatewayTLS)
		migrated.GatewayTLS.ServerURI = peertls.SandboxControllerURI
		if err := migrated.Validate(); err != nil {
			t.Fatal(err)
		}
	})

	for name, edit := range map[string]func(*Settings){
		"history mixed credentials": func(s *Settings) { s.HistoryTokenFile = "/run/agentplane/history-token" },
		"history wrong caller":      func(s *Settings) { s.HistoryTLS.ClientURI = peertls.AppURI },
		"history wrong server":      func(s *Settings) { s.HistoryTLS.ServerURI = peertls.GatewayURI },
		"gateway mixed credentials": func(s *Settings) { s.GatewayTokenFile = "/run/agentplane/gateway-token" },
		"gateway wrong caller":      func(s *Settings) { s.GatewayTLS.ClientURI = peertls.AppURI },
		"gateway wrong server":      func(s *Settings) { s.GatewayTLS.ServerURI = peertls.GatewayURI },
	} {
		t.Run(name, func(t *testing.T) {
			invalid := settings
			invalid.HistoryTLS = cloneClientTLS(settings.HistoryTLS)
			invalid.GatewayTLS = cloneClientTLS(settings.GatewayTLS)
			edit(&invalid)
			if err := invalid.Validate(); err == nil {
				t.Fatal("accepted invalid service SVID settings")
			}
		})
	}
}

func TestSettingsAcceptsRenderedRunnerGatewayBearerTLSConfiguration(t *testing.T) {
	settings := fixtureSettings()
	settings.GatewayTarget = "runner-gateway.agentplane-staging.svc.cluster.local:8080"
	settings.GatewayTokenFile = "/var/run/secrets/central-sampler/gateway"
	settings.GatewayTLS = &peertls.ClientTLS{
		CAFile:    "/var/run/agentplane/workload-trust/ca-certificates.crt",
		ServerURI: peertls.SessionDispatcherURI,
	}
	settings.DirectExecutorTarget = ""
	settings.DirectExecutorInsecureLocaltest = false
	if err := settings.Validate(); err != nil {
		t.Fatalf("rendered bearer plus server-only TLS settings rejected: %v", err)
	}
}

func TestAgentplaneIngressAcceptsOnlyCredentialOrCentralSamplerSVID(t *testing.T) {
	connection := fixtureSettings().Connections["provider"]
	connection.Auth = AuthConfig{Type: AuthTypeAgentplaneIngress}
	connection.TLS = &peertls.ClientTLS{
		CAFile: "/run/agentplane/ca.pem", ServerURI: peertls.LLMIngressURI,
		CertFile: "/run/agentplane/svid/tls.crt", KeyFile: "/run/agentplane/svid/tls.key", ClientURI: peertls.CentralSamplerURI,
	}
	if err := connection.Validate(); err != nil {
		t.Fatalf("valid central sampler ingress SVID rejected: %v", err)
	}

	for name, edit := range map[string]func(*ConnectionConfig){
		"missing credential and SVID": func(c *ConnectionConfig) { c.TLS = nil },
		"mixed bearer and SVID":       func(c *ConnectionConfig) { c.Auth.Credential = "fixture-token" },
		"wrong SVID caller":           func(c *ConnectionConfig) { c.TLS.ClientURI = peertls.AppURI },
		"wrong service endpoint":      func(c *ConnectionConfig) { c.TLS.ServerURI = peertls.HistoryIngressURI },
		"SVID on bearer auth": func(c *ConnectionConfig) {
			c.Auth.Type = AuthTypeBearer
			c.Auth.Credential = "fixture-token"
		},
	} {
		t.Run(name, func(t *testing.T) {
			invalid := connection
			if connection.TLS != nil {
				copied := *connection.TLS
				invalid.TLS = &copied
			}
			edit(&invalid)
			if err := invalid.Validate(); err == nil {
				t.Fatal("accepted invalid ingress credential settings")
			}
		})
	}

	tokenConnection := fixtureSettings().Connections["provider"]
	tokenConnection.Auth.Type = AuthTypeAgentplaneIngress
	if err := tokenConnection.Validate(); err != nil {
		t.Fatalf("existing ingress bearer mode rejected: %v", err)
	}
}

func cloneClientTLS(config *peertls.ClientTLS) *peertls.ClientTLS {
	if config == nil {
		return nil
	}
	copy := *config
	return &copy
}

func TestLoadSettingsUsesDatabaseURLEnvironmentOverride(t *testing.T) {
	settings := fixtureSettings()
	encoded, err := json.Marshal(settings)
	if err != nil {
		t.Fatal(err)
	}
	var values map[string]any
	if err := json.Unmarshal(encoded, &values); err != nil {
		t.Fatal(err)
	}
	delete(values, "database_url")
	encoded, err = json.Marshal(values)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "settings.json")
	if err := os.WriteFile(path, encoded, 0o600); err != nil {
		t.Fatal(err)
	}
	want := "postgresql://rotated-user:rotated-password@database.invalid/sampler"
	t.Setenv("AGENTPLANE_CENTRAL_SAMPLER_DATABASE_URL", want)
	got, err := LoadSettings(path)
	if err != nil {
		t.Fatal(err)
	}
	if got.DatabaseURL != want {
		t.Fatalf("database URL=%q, want environment override %q", got.DatabaseURL, want)
	}
}

func TestSettingsReadRotatingCredentialFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "token")
	if err := os.WriteFile(path, []byte("first-token\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	auth := AuthConfig{Type: AuthTypeBearer, CredentialFile: path}
	first, err := auth.ReadCredential()
	if err != nil {
		t.Fatal(err)
	}
	if first != "first-token" {
		t.Fatalf("first credential=%q", first)
	}
	if err := os.WriteFile(path, []byte("second-token\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	second, err := auth.ReadCredential()
	if err != nil {
		t.Fatal(err)
	}
	if second != "second-token" {
		t.Fatalf("second credential=%q after projected file rotation", second)
	}
}

func TestGatewayTemplateCannotInjectAddress(t *testing.T) {
	s := fixtureSettings()
	s.DirectExecutorTarget = ""
	s.DirectExecutorInsecureLocaltest = false
	s.GatewayTarget = "runner-gateway.{namespace}.svc.cluster.local:8080"
	s.GatewayTokenFile = "/fixture/token"
	address, err := s.GatewayAddress("test", "executor")
	if err != nil || address != "runner-gateway.test.svc.cluster.local:8080" {
		t.Fatalf("address=%q err=%v", address, err)
	}
	for _, name := range []string{"bad.example", "UPPER", "", strings.Repeat("a", 64), "../other", "elsewhere:1234/"} {
		if _, err := s.GatewayAddress("test", name); err == nil {
			t.Fatalf("accepted executor name %q", name)
		}
	}
}

func TestCodeModeObservationBudgetMustFitWithRPCSlack(t *testing.T) {
	s := fixtureSettings()
	maximum := int(maxExecutorInitializeTimeoutSeconds) - s.RPCTimeoutSeconds
	for _, seconds := range []int{1, maximum} {
		s.CodeModeObservationTimeoutSeconds = &seconds
		if err := s.Validate(); err != nil {
			t.Fatalf("rejected observation budget %d: %v", seconds, err)
		}
	}
	for _, seconds := range []int{0, -1, maximum + 1} {
		s.CodeModeObservationTimeoutSeconds = &seconds
		if err := s.Validate(); err == nil {
			t.Fatalf("accepted invalid observation budget %d", seconds)
		}
	}
}

func TestActionsAreOptionalAndRequireServiceMTLSWhenEnabled(t *testing.T) {
	settings := fixtureSettings()
	if err := settings.Validate(); err != nil {
		t.Fatal(err)
	}
	settings.Actions = &Actions{Target: "actions:8081", TLS: peertls.Config{
		CertFile: "/run/svid/cert.pem", KeyFile: "/run/svid/key.pem", CAFile: "/run/svid/bundle.pem",
	}}
	if err := settings.Validate(); err != nil {
		t.Fatalf("complete service mTLS config rejected: %v", err)
	}
	settings.Actions.TLS = peertls.Config{}
	if err := settings.Validate(); err == nil {
		t.Fatal("accepted Actions without service mTLS")
	}
	settings.Actions.TLS = peertls.Config{WorkloadAPISocket: "unix:///run/spire/api.sock"}
	if err := settings.Validate(); err != nil {
		t.Fatalf("Workload API config rejected: %v", err)
	}
	settings.Actions.Target = ""
	if err := settings.Validate(); err == nil {
		t.Fatal("accepted Actions without target")
	}
}

func TestEnvironmentNamespaceIsRequired(t *testing.T) {
	for _, value := range []string{"", "test", "test-ns", "a", "bad.namespace", "Upper", "-bad", strings.Repeat("a", 64)} {
		t.Run(value, func(t *testing.T) {
			settings := fixtureSettings()
			settings.EnvironmentNamespace = value
			err := settings.Validate()
			valid := value == "test" || value == "test-ns" || value == "a"
			if (err == nil) != valid {
				t.Fatalf("namespace=%q err=%v", value, err)
			}
		})
	}
	settings := fixtureSettings()
	settings.EnvironmentNamespace = ""
	if err := settings.Validate(); err == nil {
		t.Fatal("missing environment namespace accepted")
	}
}

func TestProviderClientsReuseConnectionsAcrossRequests(t *testing.T) {
	var opened atomic.Int32
	server := httptest.NewUnstartedServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))
	server.Config.ConnState = func(_ net.Conn, state http.ConnState) {
		if state == http.StateNew {
			opened.Add(1)
		}
	}
	server.Start()
	defer server.Close()
	clients := NewProviderClients(map[string]ConnectionConfig{"provider": {BaseURL: server.URL}})
	for range 3 {
		client, err := clients.Client("provider")
		if err != nil {
			t.Fatal(err)
		}
		response, err := client.Get(server.URL)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := io.Copy(io.Discard, response.Body); err != nil {
			t.Fatal(err)
		}
		response.Body.Close()
	}
	if opened.Load() != 1 {
		t.Fatalf("opened %d connections for three sequential requests, want 1", opened.Load())
	}
	if _, err := clients.Client("unconfigured"); err == nil {
		t.Fatal("returned a client for an unconfigured connection")
	}
}

func TestProviderBatchSettings(t *testing.T) {
	for _, tc := range []struct {
		config string
		valid  bool
	}{
		{`{"provider_batch_events":1,"provider_read_buffer_bytes":16}`, true},
		{`{"provider_batch_events":4096,"provider_read_buffer_bytes":1048576}`, true},
		{`{"provider_batch_events":0}`, false},
		{`{"provider_batch_events":4097}`, false},
		{`{"provider_read_buffer_bytes":15}`, false},
		{`{"provider_read_buffer_bytes":1048577}`, false},
	} {
		s := fixtureSettings()
		if err := json.Unmarshal([]byte(tc.config), &s); err != nil {
			t.Fatal(err)
		}
		if err := s.Validate(); (err == nil) != tc.valid {
			t.Fatalf("%s: %v", tc.config, err)
		}
	}
}

func TestExtraHeaders(t *testing.T) {
	model := fixtureSettings().Models["test-model"]
	model.ExtraHeaders = map[string]string{"x-codex-exclude": "tools,usage.attribution", "provider-option": "a b"}
	if err := model.Validate(); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"Authorization", "authorization", "x-api-key", "cookie", "agentplane-delegation-bin", "x-agentplane-session-id", "x-litellm-spend-logs-metadata", "baggage", "connection", "content-length", "anthropic-beta", "x-codex-beta-features", "x-openai-internal-codex-responses-lite", "X-Codex-Exclude", "bad name"} {
		model.ExtraHeaders = map[string]string{name: "sensitive"}
		if err := model.Validate(); err == nil || strings.Contains(err.Error(), "sensitive") {
			t.Errorf("invalid header %q: %v", name, err)
		}
	}
	for _, value := range []string{"", " padded", "trailing ", "a\r\nb: c", "a\x00b"} {
		model.ExtraHeaders = map[string]string{"option": value}
		if err := model.Validate(); err == nil {
			t.Errorf("accepted value %q", value)
		}
	}
}
