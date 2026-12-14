package settings

import (
	"encoding/json"
	"io"
	"os"
	"time"

	"github.com/agentydragon/ducktape/agentplane/configfile"
	"github.com/agentydragon/ducktape/agentplane/eventblock"
	"github.com/agentydragon/ducktape/agentplane/net/peertls"
)

type Actions struct {
	Target string         `json:"target"`
	TLS    peertls.Config `json:"tls"`
}

type Settings struct {
	EnvironmentNamespace                   string                      `json:"environment_namespace"`
	Actions                                *Actions                    `json:"actions,omitempty"`
	ServiceCallers                         []string                    `json:"service_callers,omitempty"`
	AdminServiceCallers                    []string                    `json:"admin_service_callers,omitempty"`
	GatewayTLS                             *peertls.ClientTLS          `json:"gateway_tls,omitempty"`
	HistoryTLS                             *peertls.ClientTLS          `json:"history_tls,omitempty"`
	ListenTLS                              *peertls.ServerTLSListener  `json:"listen_tls,omitempty"`
	HealthListen                           *string                     `json:"health_listen,omitempty"`
	Models                                 map[string]ModelConfig      `json:"models"`
	ContextCompatibilityGroups             map[string][]string         `json:"context_compatibility_groups,omitempty"`
	Connections                            map[string]ConnectionConfig `json:"connections"`
	DatabaseURL                            string                      `json:"database_url"`
	PlatformInstructions                   *string                     `json:"platform_instructions,omitempty"`
	CodeModeHost                           string                      `json:"code_mode_host"`
	ExecutorCodex                          string                      `json:"executor_codex"`
	Logs                                   string                      `json:"logs"`
	KeepHTTPBodiesAfterExport              *bool                       `json:"keep_http_bodies_after_export,omitempty"`
	HTTPBodyGCBatchSize                    *int                        `json:"http_body_gc_batch_size,omitempty"`
	HTTPBodyGCIntervalSeconds              *int                        `json:"http_body_gc_interval_s,omitempty"`
	OmitHTTPBodyCapture                    bool                        `json:"omit_http_body_capture,omitempty"`
	HistoryTarget                          string                      `json:"history_target"`
	HistoryTokenFile                       string                      `json:"history_token_file"`
	GatewayTarget                          string                      `json:"gateway_target"`
	GatewayTokenFile                       string                      `json:"gateway_token_file"`
	DirectExecutorTarget                   string                      `json:"direct_executor_target"`
	DirectExecutorInsecureLocaltest        bool                        `json:"direct_executor_insecure_localtest"`
	MaxLiveSessions                        int                         `json:"max_live_sessions"`
	ContextSourceWrites                    bool                        `json:"context_source_writes,omitempty"`
	EventBlockV2Writes                     bool                        `json:"event_block_v2_writes,omitempty"`
	HistoryExportPageEntries               *int                        `json:"history_export_page_entries,omitempty"`
	HistoryExportPagesPerTurn              *int                        `json:"history_export_pages_per_turn,omitempty"`
	HistoryExportCoalesceWindowMS          *int                        `json:"history_export_coalesce_window_ms,omitempty"`
	HistoryExportCoalesceEntries           *int                        `json:"history_export_coalesce_entries,omitempty"`
	FollowEventsPageEntries                *int                        `json:"follow_events_page_entries,omitempty"`
	EventBlockProfile                      eventblock.Profile          `json:"event_block_profile,omitzero"`
	ProviderResponseHeaderTimeoutSeconds   *int                        `json:"provider_response_header_timeout_seconds,omitempty"`
	ProviderIdleTimeoutSeconds             *int                        `json:"provider_idle_timeout_seconds,omitempty"`
	ProviderBatchEvents                    *int                        `json:"provider_batch_events,omitempty"`
	ProviderReadBufferBytes                *int                        `json:"provider_read_buffer_bytes,omitempty"`
	ProviderProgressLeaseCoalescingSeconds *int                        `json:"provider_progress_lease_coalescing_seconds,omitempty"`
	ProviderRetryInitialBackoffSeconds     *int                        `json:"provider_retry_initial_backoff_seconds,omitempty"`
	ProviderRetryMaxBackoffSeconds         *int                        `json:"provider_retry_max_backoff_seconds,omitempty"`
	ProviderCapacityRetryWindowSeconds     *int                        `json:"provider_capacity_retry_window_seconds,omitempty"`
	ProviderRetryWindowSeconds             *int                        `json:"provider_retry_window_seconds,omitempty"`
	ProviderAttemptBudget                  *int                        `json:"provider_attempt_budget,omitempty"`
	TurnTimeoutSeconds                     *int                        `json:"turn_timeout_seconds,omitempty"`
	RPCTimeoutSeconds                      int                         `json:"rpc_timeout_seconds"`
	EffectJournalTimeoutSeconds            *int                        `json:"effect_journal_timeout_seconds,omitempty"`
	DatabaseOperationTimeoutSeconds        *int                        `json:"database_operation_timeout_seconds,omitempty"`
	ExecutorCleanupTimeoutSeconds          *int                        `json:"executor_cleanup_timeout_seconds,omitempty"`
	InterruptCleanupTimeoutSeconds         *int                        `json:"interrupt_cleanup_timeout_seconds,omitempty"`
	HistoryExportTimeoutSeconds            *int                        `json:"history_export_timeout_seconds,omitempty"`
	CodeModeObservationTimeoutSeconds      *int                        `json:"code_mode_observation_timeout_seconds,omitempty"`
	ExecutorInitializeTimeoutSeconds       *int                        `json:"executor_initialize_timeout_seconds,omitempty"`
	ExecutorReconnectTimeoutSeconds        *int                        `json:"executor_reconnect_timeout_seconds,omitempty"`
	ShutdownDrainSeconds                   *int                        `json:"shutdown_drain_seconds,omitempty"`
	ShutdownBudgetSeconds                  *int                        `json:"shutdown_budget_seconds,omitempty"`
	LeaseSeconds                           int                         `json:"lease_seconds"`
	SetupTimeoutSeconds                    *int                        `json:"setup_timeout_seconds,omitempty"`
}

// MaxJournalPageEntries is the store limit for a single Events call.
const MaxJournalPageEntries = 4096

// valueOr returns a setting's configured value, falling back when the setting is absent.
func valueOr[T any](value *T, fallback T) T {
	if value == nil {
		return fallback
	}
	return *value
}

// HTTPBodyReleaseTarget pins each pending body to the History destination configured at capture.
func (s Settings) HTTPBodyReleaseTarget() string {
	if valueOr(s.KeepHTTPBodiesAfterExport, true) {
		return ""
	}
	return s.HistoryTarget
}

// HTTPBodyDeleteBatchSize keeps acknowledgement deletion bounded. Existing settings use
// history_export_page_entries for this batch when the dedicated override is absent.
func (s Settings) HTTPBodyDeleteBatchSize() int {
	return valueOr(s.HTTPBodyGCBatchSize, s.ExportPageEntries())
}

// HTTPBodyGCInterval is only active while the sampler is configured to release bodies to History.
func (s Settings) HTTPBodyGCInterval() time.Duration {
	if s.HTTPBodyReleaseTarget() == "" || s.HTTPBodyGCIntervalSeconds == nil {
		return 0
	}
	return time.Duration(*s.HTTPBodyGCIntervalSeconds) * time.Second
}

func (s Settings) SkipHTTPBodyCapture() bool {
	return s.OmitHTTPBodyCapture || (s.HistoryTarget == "" && !valueOr(s.KeepHTTPBodiesAfterExport, true))
}

func (s Settings) ExportPageEntries() int {
	return valueOr(s.HistoryExportPageEntries, 16)
}

func (s Settings) ExportPagesPerTurn() int {
	return valueOr(s.HistoryExportPagesPerTurn, 16)
}

func (s Settings) ExportCoalesceWindow() time.Duration {
	return time.Duration(valueOr(s.HistoryExportCoalesceWindowMS, 0)) * time.Millisecond
}

func (s Settings) ExportCoalesceEntries() int {
	return valueOr(s.HistoryExportCoalesceEntries, 64)
}

func (s Settings) FollowPageEntries() int {
	return valueOr(s.FollowEventsPageEntries, 256)
}

const defaultHealthListen = ":8081"

// HealthListenAddress returns the gRPC health-only listener address.
func (s Settings) HealthListenAddress() string {
	return valueOr(s.HealthListen, defaultHealthListen)
}

func LoadSettings(path string) (Settings, error) {
	file, err := os.Open(path)
	if err != nil {
		return Settings{}, err
	}
	defer file.Close()
	settings, err := decodeSettings(file)
	if err != nil {
		return Settings{}, err
	}
	if databaseURL, ok := os.LookupEnv("AGENTPLANE_CENTRAL_SAMPLER_DATABASE_URL"); ok {
		settings.DatabaseURL = databaseURL
	}
	return settings, settings.Validate()
}

func DecodeSettings(reader io.Reader) (Settings, error) {
	settings, err := decodeSettings(reader)
	if err != nil {
		return Settings{}, err
	}
	return settings, settings.Validate()
}

func decodeSettings(reader io.Reader) (Settings, error) {
	contents, err := io.ReadAll(reader)
	if err != nil {
		return Settings{}, err
	}
	object, err := configfile.JSONCompatibleObject(contents)
	if err != nil {
		return Settings{}, err
	}
	var settings Settings
	if err := json.Unmarshal(object, &settings); err != nil {
		return Settings{}, err
	}
	return settings, nil
}
