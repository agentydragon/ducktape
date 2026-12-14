package settings

import (
	"errors"
	"fmt"
	"net/netip"
	"regexp"
	"strings"
	"time"

	"github.com/agentydragon/ducktape/agentplane/identity/auth"
	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	"github.com/agentydragon/ducktape/agentplane/sampler/protocol"
)

const (
	defaultSetupTimeoutSeconds                    = 3600
	defaultEffectJournalTimeoutSeconds            = 5
	defaultCodeModeObservationTimeoutSeconds      = 300
	defaultExecutorInitializeTimeoutSeconds       = 30
	defaultExecutorReconnectTimeoutSeconds        = 120
	defaultProviderResponseHeaderTimeoutSeconds   = 120
	defaultProviderIdleTimeoutSeconds             = 600
	defaultProviderProgressLeaseCoalescingSeconds = 30
	defaultProviderRetryInitialBackoffSeconds     = 1
	defaultProviderRetryMaxBackoffSeconds         = 30
	defaultProviderAttemptBudget                  = 3
	defaultShutdownDrainSeconds                   = 40
	defaultShutdownBudgetSeconds                  = 55
	maxExecutorInitializeTimeoutSeconds           = int64((1<<63 - 1) / int64(time.Second))
	maxHTTPBodyGCIntervalSeconds                  = 86400
)

// MaxProviderAttemptBudget is the maximum durable budget for one provider step.
const MaxProviderAttemptBudget = 16

// ValidationError identifies a setting and a static validation rule through Field and Rule. Its
// wrapped cause may retain configured values for callers and must not be logged.
type ValidationError struct {
	field string
	cause string
	err   error
}

func (e *ValidationError) Error() string {
	message := e.field + ": " + e.cause
	if e.err != nil {
		message += ": " + e.err.Error()
	}
	return message
}

func (e *ValidationError) Unwrap() error { return e.err }

func (e *ValidationError) Field() string { return e.field }
func (e *ValidationError) Rule() string  { return e.cause }

func invalidSetting(field, cause string) error {
	return &ValidationError{field: field, cause: cause}
}

func invalidSettingWithCause(field, cause string, err error) error {
	return &ValidationError{field: field, cause: cause, err: err}
}

func prefixValidationError(prefix string, err error) error {
	var validation *ValidationError
	if errors.As(err, &validation) {
		return &ValidationError{field: prefix + "." + validation.Field(), cause: validation.Rule(), err: err}
	}
	return &ValidationError{field: prefix, cause: "is invalid", err: err}
}

func (s Settings) validateContextCompatibilityGroups() error {
	const field = "context_compatibility_groups"
	membership := make(map[string]string)
	for group, routes := range s.ContextCompatibilityGroups {
		if group == "" || strings.TrimSpace(group) != group {
			return invalidSetting(field, "group name must be nonblank and trimmed")
		}
		var shape string
		for _, route := range routes {
			model, ok := s.Models[route]
			if !ok {
				return invalidSettingWithCause(field, "unknown route", fmt.Errorf("group %q references unknown route %q", group, route))
			}
			if previous, exists := membership[route]; exists {
				return invalidSettingWithCause(field, "duplicate route", fmt.Errorf("route %q listed twice across groups %q and %q", route, previous, group))
			}
			membership[route] = group
			api := string(model.API)
			if model.API == protocol.APIStyleResponses {
				api += "/" + string(model.Responses.Dialect)
			}
			if shape != "" && shape != api {
				return invalidSettingWithCause(field, "members must share one API shape", fmt.Errorf("group %q mixes API shapes %s and %s", group, shape, api))
			}
			shape = api
		}
	}
	return nil
}

// namedSeconds pairs a setting name with its optional seconds override.
type namedSeconds struct {
	field   string
	seconds *int
}

// boundedTimeouts rejects an override whose seconds cannot become a time.Duration, which is the
// check every lease and timeout arithmetic setting shares.
func boundedTimeouts(settings []namedSeconds) error {
	for _, setting := range settings {
		if seconds := setting.seconds; seconds != nil && (*seconds <= 0 || int64(*seconds) > maxExecutorInitializeTimeoutSeconds) {
			return invalidSetting(setting.field, "must be positive and fit in time.Duration")
		}
	}
	return nil
}

// secondsTimeout returns the duration a setting configures, or fallback's when it configures none.
func secondsTimeout(seconds *int, fallback int) time.Duration {
	return time.Duration(valueOr(seconds, fallback)) * time.Second
}

func (s Settings) Validate() error {
	if n := s.HTTPBodyGCBatchSize; n != nil && (*n < 1 || *n > MaxJournalPageEntries) {
		return invalidSetting("http_body_gc_batch_size", fmt.Sprintf("must be between 1 and %d", MaxJournalPageEntries))
	}
	if seconds := s.HTTPBodyGCIntervalSeconds; seconds != nil && (*seconds < 1 || *seconds > maxHTTPBodyGCIntervalSeconds) {
		return invalidSetting("http_body_gc_interval_s", "must be between 1 and 86400 seconds")
	}
	if n := s.ProviderBatchEvents; n != nil && (*n < 1 || *n > 4096) {
		return invalidSetting("provider_batch_events", "must be between 1 and 4096")
	}
	if n := s.ProviderReadBufferBytes; n != nil && (*n < 16 || *n > 1<<20) {
		return invalidSetting("provider_read_buffer_bytes", "must be between 16 and 1048576")
	}
	for name, entries := range map[string]int{
		"history_export_page_entries": s.ExportPageEntries(),
		"follow_events_page_entries":  s.FollowPageEntries(),
	} {
		if entries < 1 || entries > MaxJournalPageEntries {
			return invalidSetting(name, fmt.Sprintf("must be between 1 and %d", MaxJournalPageEntries))
		}
	}
	if s.ExportPagesPerTurn() < 1 {
		return invalidSetting("history_export_pages_per_turn", "must be positive")
	}
	if ms := valueOr(s.HistoryExportCoalesceWindowMS, 0); ms < 0 || ms > 1000 {
		return invalidSetting("history_export_coalesce_window_ms", "must be between 0 and 1000")
	}
	if n := s.ExportCoalesceEntries(); n < 1 || n > MaxJournalPageEntries {
		return invalidSetting("history_export_coalesce_entries", fmt.Sprintf("must be between 1 and %d", MaxJournalPageEntries))
	}
	if err := s.PackingProfile().Validate(); err != nil {
		return invalidSetting("event_block_profile", err.Error())
	}
	if len(s.EnvironmentNamespace) > 63 || !executorDNSLabel.MatchString(s.EnvironmentNamespace) {
		return invalidSetting("environment_namespace", "must be a nonempty Kubernetes namespace DNS label")
	}
	if s.Actions != nil {
		if strings.TrimSpace(s.Actions.Target) == "" {
			return invalidSetting("actions.target", "is required when actions is configured")
		}
		if err := s.Actions.TLS.Validate(); err != nil {
			return prefixValidationError("actions.tls", err)
		}
	}
	if err := auth.ValidateServiceCallers(s.ServiceCallers); err != nil {
		return prefixValidationError("service_callers", err)
	}
	if len(s.ServiceCallers) > 0 && (s.ListenTLS == nil || s.ListenTLS.ClientCAFile == "") {
		return invalidSetting("service_callers", "requires listen_tls.client_ca_file")
	}
	if err := auth.ValidateServiceCallers(s.AdminServiceCallers); err != nil {
		return prefixValidationError("admin_service_callers", err)
	}
	if len(s.AdminServiceCallers) > 0 && (s.ListenTLS == nil || s.ListenTLS.ClientCAFile == "") {
		return invalidSetting("admin_service_callers", "requires listen_tls.client_ca_file")
	}
	if s.ListenTLS == nil {
		return invalidSetting("listen_tls", "is required")
	}
	if err := s.ListenTLS.Validate(); err != nil {
		return prefixValidationError("listen_tls", err)
	}
	if s.ListenTLS.Listen == s.HealthListenAddress() {
		return invalidSetting("listen_tls.listen", "must differ from health_listen")
	}
	if s.HealthListen != nil {
		if strings.TrimSpace(*s.HealthListen) == "" {
			return invalidSetting("health_listen", "must not be empty when configured")
		}
	}
	if s.PlatformInstructions != nil && strings.TrimSpace(*s.PlatformInstructions) == "" {
		return invalidSetting("platform_instructions", "must not be empty when configured")
	}
	for name, value := range map[string]string{
		"database_url":   s.DatabaseURL,
		"code_mode_host": s.CodeModeHost,
		"executor_codex": s.ExecutorCodex,
		"logs":           s.Logs,
	} {
		if value == "" {
			return invalidSetting(name, "is required")
		}
	}
	if len(s.Models) == 0 {
		return invalidSetting("models", "must not be empty")
	}
	if len(s.Connections) == 0 {
		return invalidSetting("connections", "must not be empty")
	}
	for name, connection := range s.Connections {
		if name == "" {
			return invalidSetting("connections", "connection name must not be empty")
		}
		if err := connection.Validate(); err != nil {
			return fmt.Errorf("connection %s: %w", name, prefixValidationError("connections.*", err))
		}
	}
	for model, config := range s.Models {
		if model == "" {
			return invalidSetting("models", "model route must not be empty")
		}
		if err := config.Validate(); err != nil {
			return fmt.Errorf("model %s: %w", model, prefixValidationError("models.*", err))
		}
		connection, ok := s.Connections[config.Connection]
		if !ok {
			return invalidSettingWithCause("models.*.connection", "references an unknown connection", fmt.Errorf("model %s references unknown connection %s", model, config.Connection))
		}
		if (config.API == protocol.APIStyleResponses || config.API == protocol.APIStyleChatCompletions) && connection.Auth.Type != AuthTypeBearer && connection.Auth.Type != AuthTypeAgentplaneIngress {
			return invalidSettingWithCause("models.*.api", "OpenAI-compatible API requires bearer or agentplane_ingress connection auth", fmt.Errorf("model %s responses API requires bearer or agentplane_ingress connection auth", model))
		}
		if config.API == protocol.APIStyleAnthropicMessages && connection.Auth.Type != AuthTypeAnthropicAPIKey {
			return invalidSettingWithCause("models.*.api", "anthropic_messages API requires anthropic_api_key connection auth", fmt.Errorf("model %s anthropic_messages API requires anthropic_api_key connection auth", model))
		}
	}

	if err := s.validateContextCompatibilityGroups(); err != nil {
		return err
	}

	if s.OmitHTTPBodyCapture && valueOr(s.KeepHTTPBodiesAfterExport, true) {
		return invalidSetting("omit_http_body_capture", "requires keep_http_bodies_after_export=false")
	}
	history := s.HistoryTarget != ""
	if !history && (s.HistoryTokenFile != "" || s.HistoryTLS != nil) {
		return invalidSetting("history_target,history_token_file,history_tls", "History transport settings require history_target")
	}
	if history {
		if s.HistoryTLS != nil && s.HistoryTLS.ServerURI != peertls.HistoryIngressURI {
			return invalidSetting("history_tls.server_uri", "must name the History ingress service")
		}
		if err := s.HistoryTLS.ValidateCaller(s.HistoryTokenFile, peertls.CentralSamplerURI); err != nil {
			return invalidSettingWithCause("history_target,history_token_file,history_tls", "must configure exactly one bearer token or central sampler service SVID, with verified History TLS", err)
		}
	}
	gateway := s.GatewayTarget != ""
	if !gateway && (s.GatewayTokenFile != "" || s.GatewayTLS != nil) {
		return invalidSetting("gateway_target,gateway_token_file,gateway_tls", "Gateway transport settings require gateway_target")
	}
	if gateway {
		if s.GatewayTLS != nil && s.GatewayTLS.ServerURI != peertls.SessionDispatcherURI && s.GatewayTLS.ServerURI != peertls.SandboxControllerURI {
			return invalidSetting("gateway_tls.server_uri", "must name the Gateway or Environments Runtime proxy listener")
		}
		if err := s.GatewayTLS.ValidateCaller(s.GatewayTokenFile, peertls.CentralSamplerURI); err != nil {
			return invalidSettingWithCause("gateway_target,gateway_token_file,gateway_tls", "must configure exactly one bearer token or central sampler service SVID, with verified Gateway TLS", err)
		}
	}
	direct := s.DirectExecutorTarget != ""
	if gateway == direct {
		return invalidSetting("gateway_target,direct_executor_target", "configure exactly one gateway or direct executor target")
	}
	if direct != s.DirectExecutorInsecureLocaltest {
		return invalidSetting("direct_executor_target,direct_executor_insecure_localtest", "must be configured together")
	}
	if direct {
		address, err := netip.ParseAddrPort(s.DirectExecutorTarget)
		if err != nil || !address.Addr().IsLoopback() {
			return invalidSetting("direct_executor_target", "must use a loopback IP address")
		}
	}
	remaining := strings.ReplaceAll(strings.ReplaceAll(s.GatewayTarget, "{namespace}", ""), "{sandbox}", "")
	if strings.ContainsAny(remaining, "{}") {
		return invalidSetting("gateway_target", "supports only namespace and sandbox placeholders")
	}
	if s.MaxLiveSessions <= 0 || s.RPCTimeoutSeconds <= 0 || s.LeaseSeconds <= 30 {
		return invalidSetting("max_live_sessions,rpc_timeout_seconds,lease_seconds", "must be positive; lease_seconds must exceed 30")
	}
	for name, seconds := range map[string]int{
		"rpc_timeout_seconds": s.RPCTimeoutSeconds,
		"lease_seconds":       s.LeaseSeconds,
	} {
		if int64(seconds) > maxExecutorInitializeTimeoutSeconds {
			return invalidSetting(name, "must fit in time.Duration")
		}
	}
	observationSeconds := int64(s.CodeModeObservationTimeout() / time.Second)
	if observationSeconds <= 0 || int64(observationSeconds) > maxExecutorInitializeTimeoutSeconds-int64(s.RPCTimeoutSeconds) {
		return invalidSetting("code_mode_observation_timeout_seconds", "must be positive and fit with rpc_timeout_seconds in time.Duration")
	}
	if err := boundedTimeouts([]namedSeconds{
		{"setup_timeout_seconds", s.SetupTimeoutSeconds},
		{"effect_journal_timeout_seconds", s.EffectJournalTimeoutSeconds},
		{"database_operation_timeout_seconds", s.DatabaseOperationTimeoutSeconds},
		{"executor_cleanup_timeout_seconds", s.ExecutorCleanupTimeoutSeconds},
		{"interrupt_cleanup_timeout_seconds", s.InterruptCleanupTimeoutSeconds},
		{"history_export_timeout_seconds", s.HistoryExportTimeoutSeconds},
		{"turn_timeout_seconds", s.TurnTimeoutSeconds},
		{"executor_initialize_timeout_seconds", s.ExecutorInitializeTimeoutSeconds},
		{"executor_reconnect_timeout_seconds", s.ExecutorReconnectTimeoutSeconds},
		{"provider_response_header_timeout_seconds", s.ProviderResponseHeaderTimeoutSeconds},
		{"provider_idle_timeout_seconds", s.ProviderIdleTimeoutSeconds},
		{"provider_progress_lease_coalescing_seconds", s.ProviderProgressLeaseCoalescingSeconds},
		{"provider_retry_initial_backoff_seconds", s.ProviderRetryInitialBackoffSeconds},
		{"provider_retry_max_backoff_seconds", s.ProviderRetryMaxBackoffSeconds},
	}); err != nil {
		return err
	}
	headerSeconds := int64(s.ProviderResponseHeaderTimeout(ModelConfig{}) / time.Second)
	for _, model := range s.Models {
		headerSeconds = max(headerSeconds, int64(s.ProviderResponseHeaderTimeout(model)/time.Second))
	}
	idleSeconds := int64(s.ProviderIdleTimeout() / time.Second)
	rpcSlack := max(int64(s.RPCTimeoutSeconds), int64(s.DatabaseOperationTimeout()/time.Second))
	if rpcSlack > maxExecutorInitializeTimeoutSeconds/3 ||
		headerSeconds > maxExecutorInitializeTimeoutSeconds-idleSeconds ||
		headerSeconds+idleSeconds > maxExecutorInitializeTimeoutSeconds-3*rpcSlack {
		return invalidSetting("provider_response_header_timeout_seconds,provider_idle_timeout_seconds,rpc_timeout_seconds,database_operation_timeout_seconds", "provider response-header timeout, idle timeout, and three RPC or database slack intervals must fit together in time.Duration")
	}
	coalescingSeconds := int64(s.ProviderProgressLeaseCoalescing() / time.Second)
	if idleSeconds+2*rpcSlack > maxExecutorInitializeTimeoutSeconds-coalescingSeconds {
		return invalidSetting("provider_progress_lease_coalescing_seconds,provider_idle_timeout_seconds,rpc_timeout_seconds,database_operation_timeout_seconds", "coalescing, idle timeout, and two RPC or database slack intervals must fit together in time.Duration")
	}
	if s.ProviderRetryInitialBackoff() > s.ProviderRetryMaxBackoff() {
		return invalidSetting("provider_retry_initial_backoff_seconds", "must not exceed provider_retry_max_backoff_seconds")
	}
	if seconds := s.ProviderCapacityRetryWindowSeconds; seconds != nil && (*seconds < 0 || int64(*seconds) > maxExecutorInitializeTimeoutSeconds) {
		return invalidSetting("provider_capacity_retry_window_seconds", "must be nonnegative and fit in time.Duration")
	}
	if seconds := s.ProviderRetryWindowSeconds; seconds != nil && (*seconds < 0 || int64(*seconds) > maxExecutorInitializeTimeoutSeconds) {
		return invalidSetting("provider_retry_window_seconds", "must be nonnegative and fit in time.Duration")
	}
	if budget := s.ProviderAttemptLimit(); budget < 1 || budget > MaxProviderAttemptBudget {
		return invalidSetting("provider_attempt_budget", fmt.Sprintf("must be between 1 and %d", MaxProviderAttemptBudget))
	}
	if err := boundedTimeouts([]namedSeconds{
		{"shutdown_drain_seconds", s.ShutdownDrainSeconds},
		{"shutdown_budget_seconds", s.ShutdownBudgetSeconds},
	}); err != nil {
		return err
	}

	if s.ShutdownBudgetTimeout()-s.ShutdownDrainTimeout() < 15*time.Second {
		return invalidSetting("shutdown_budget_seconds,shutdown_drain_seconds", "must leave at least 15 seconds after shutdown_drain_seconds for cleanup")
	}
	return nil
}

func (s Settings) Connection(model string) (ConnectionConfig, error) {
	config, ok := s.Models[model]
	if !ok {
		return ConnectionConfig{}, fmt.Errorf("unknown model %s", model)
	}
	connection, ok := s.Connections[config.Connection]
	if !ok {
		return ConnectionConfig{}, fmt.Errorf("model %s references unknown connection %s", model, config.Connection)
	}
	return connection, nil
}

func (s Settings) SetupTimeout() time.Duration {
	return secondsTimeout(s.SetupTimeoutSeconds, defaultSetupTimeoutSeconds)
}

func (s Settings) EffectJournalTimeout() time.Duration {
	return secondsTimeout(s.EffectJournalTimeoutSeconds, defaultEffectJournalTimeoutSeconds)
}

// DatabaseOperationTimeout retains the existing RPC budget when unset.
func (s Settings) DatabaseOperationTimeout() time.Duration {
	return secondsTimeout(s.DatabaseOperationTimeoutSeconds, s.RPCTimeoutSeconds)
}

func (s Settings) ExecutorCleanupTimeout() time.Duration {
	return secondsTimeout(s.ExecutorCleanupTimeoutSeconds, 5)
}

func (s Settings) InterruptCleanupTimeout() time.Duration {
	return secondsTimeout(s.InterruptCleanupTimeoutSeconds, 15)
}

func (s Settings) HistoryExportTimeout() time.Duration {
	return secondsTimeout(s.HistoryExportTimeoutSeconds, 30)
}

func (s Settings) CodeModeObservationTimeout() time.Duration {
	return secondsTimeout(s.CodeModeObservationTimeoutSeconds, defaultCodeModeObservationTimeoutSeconds)
}

func (s Settings) ExecutorInitializeTimeout() time.Duration {
	return secondsTimeout(s.ExecutorInitializeTimeoutSeconds, defaultExecutorInitializeTimeoutSeconds)
}

func (s Settings) ExecutorReconnectTimeout() time.Duration {
	return secondsTimeout(s.ExecutorReconnectTimeoutSeconds, defaultExecutorReconnectTimeoutSeconds)
}

func (s Settings) ProviderResponseHeaderTimeout(model ModelConfig) time.Duration {
	if model.ResponseHeaderTimeoutSeconds != nil {
		return secondsTimeout(model.ResponseHeaderTimeoutSeconds, defaultProviderResponseHeaderTimeoutSeconds)
	}
	return secondsTimeout(s.ProviderResponseHeaderTimeoutSeconds, defaultProviderResponseHeaderTimeoutSeconds)
}

func (s Settings) ProviderIdleTimeout() time.Duration {
	return secondsTimeout(s.ProviderIdleTimeoutSeconds, defaultProviderIdleTimeoutSeconds)
}

// ProviderAttemptLease covers response-header setup, one full semantic-idle interval, and three
// RPC or database timeout intervals of headroom for durable writes.
func (s Settings) ProviderAttemptLease(model ModelConfig) time.Duration {
	phaseSeconds := int64(s.ProviderResponseHeaderTimeout(model)/time.Second) + int64(s.ProviderIdleTimeout()/time.Second) + 3*max(int64(s.RPCTimeoutSeconds), int64(s.DatabaseOperationTimeout()/time.Second))
	return time.Duration(phaseSeconds) * time.Second
}

// ProviderProgressLease preserves two RPC or database timeout intervals of headroom after semantic idle.
func (s Settings) ProviderProgressLease() time.Duration {
	return s.ProviderIdleTimeout() + 2*max(time.Duration(s.RPCTimeoutSeconds)*time.Second, s.DatabaseOperationTimeout())
}

func (s Settings) ProviderProgressLeaseCoalescing() time.Duration {
	return secondsTimeout(s.ProviderProgressLeaseCoalescingSeconds, defaultProviderProgressLeaseCoalescingSeconds)
}

func (s Settings) ProviderRetryInitialBackoff() time.Duration {
	return secondsTimeout(s.ProviderRetryInitialBackoffSeconds, defaultProviderRetryInitialBackoffSeconds)
}

func (s Settings) ProviderRetryMaxBackoff() time.Duration {
	return secondsTimeout(s.ProviderRetryMaxBackoffSeconds, defaultProviderRetryMaxBackoffSeconds)
}

// ProviderRetryBackoff doubles the configured delay for each failed attempt, subject to
// the provider's retry hint and the configured cap.
func (s Settings) ProviderRetryBackoff(attempt int, hint time.Duration) time.Duration {
	delay := s.ProviderRetryInitialBackoff()
	limit := s.ProviderRetryMaxBackoff()
	for i := 1; i < attempt && delay < limit; i++ {
		delay += min(delay, limit-delay)
	}
	return min(max(delay, hint), limit)
}

func (s Settings) ProviderRetryWindow() time.Duration {
	if s.ProviderRetryWindowSeconds != nil {
		return time.Duration(*s.ProviderRetryWindowSeconds) * time.Second
	}
	// Older deployed configurations use this key until their accepting images roll out.
	if s.ProviderCapacityRetryWindowSeconds != nil {
		return time.Duration(*s.ProviderCapacityRetryWindowSeconds) * time.Second
	}
	return 10 * time.Minute
}

func (s Settings) ProviderAttemptLimit() int {
	if s.ProviderAttemptBudget == nil {
		return defaultProviderAttemptBudget
	}
	return *s.ProviderAttemptBudget
}

func (s Settings) ShutdownDrainTimeout() time.Duration {
	return secondsTimeout(s.ShutdownDrainSeconds, defaultShutdownDrainSeconds)
}

func (s Settings) ShutdownBudgetTimeout() time.Duration {
	return secondsTimeout(s.ShutdownBudgetSeconds, defaultShutdownBudgetSeconds)
}

var executorDNSLabel = regexp.MustCompile(`^[a-z0-9](?:[-a-z0-9]*[a-z0-9])?$`)

func (s Settings) GatewayAddress(namespace, sandbox string) (string, error) {
	if s.GatewayTarget == "" {
		return "", errors.New("gateway transport is not configured")
	}
	if strings.Contains(s.GatewayTarget, "{") {
		for _, name := range []string{namespace, sandbox} {
			if len(name) > 63 || !executorDNSLabel.MatchString(name) {
				return "", errors.New("gateway template requires DNS-label executor names")
			}
		}
	}
	return strings.ReplaceAll(strings.ReplaceAll(s.GatewayTarget, "{namespace}", namespace), "{sandbox}", sandbox), nil
}
