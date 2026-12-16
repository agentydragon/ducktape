package settings

import (
	"fmt"
	"math"
	"net/netip"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/agentydragon/ducktape/agentplane/identity/auth"
	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	"github.com/agentydragon/ducktape/agentplane/protosettings"
	"github.com/agentydragon/ducktape/agentplane/sampler/providers/chatcompletions"
	"github.com/agentydragon/ducktape/agentplane/sampler/samplerconfig"
	"google.golang.org/protobuf/types/known/structpb"
)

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

// validate checks what config.proto cannot state; New has applied the schema's rules.
func (s Settings) validate() error {
	if err := auth.ValidateServiceCallers(s.GetServiceCallers()); err != nil {
		return invalidSettingWithCause("service_callers", "unsupported or repeated service SPIFFE ID", err)
	}
	if err := auth.ValidateServiceCallers(s.GetAdminServiceCallers()); err != nil {
		return invalidSettingWithCause("admin_service_callers", "unsupported or repeated service SPIFFE ID", err)
	}
	if actions := s.GetActions(); actions != nil {
		if err := ActionsTLS(actions).Validate(); err != nil {
			return invalidSettingWithCause("actions.tls", "is invalid", err)
		}
	}
	for name, connection := range s.GetConnections() {
		if err := validateBaseURL(connection.GetBaseUrl()); err != nil {
			return fmt.Errorf("connection %s: %w", name, err)
		}
	}
	for route, model := range s.GetModels() {
		if err := ValidateExtraHeaders(model.GetExtraHeaders()); err != nil {
			return fmt.Errorf("model %s: %w", route, err)
		}
		if compaction := model.GetChatCompaction(); compaction != nil {
			if err := chatcompletions.ValidateCompaction(compaction); err != nil {
				return invalidSettingWithCause("models.*.chat_compaction", "templates are invalid", fmt.Errorf("model %s: %w", route, err))
			}
		}
	}
	if err := s.validateContextCompatibilityGroups(); err != nil {
		return err
	}
	if target := s.DirectExecutorTarget; target != nil {
		address, err := netip.ParseAddrPort(*target)
		if err != nil || !address.Addr().IsLoopback() {
			return invalidSetting("direct_executor_target", "must use a loopback IP address")
		}
	}
	// The provider attempt lease sums five positive timeouts; each alone fits a time.Duration (a larger Duration
	// saturates), the sum need not.
	lease := s.ProviderResponseHeaderTimeout(nil)
	for _, model := range s.GetModels() {
		lease = max(lease, s.ProviderResponseHeaderTimeout(model))
	}
	for _, term := range []time.Duration{s.ProviderIdleTimeout(), s.rpcSlack(), s.rpcSlack(), s.rpcSlack()} {
		if term > math.MaxInt64-lease {
			return invalidSetting("provider_response_header_timeout_seconds,provider_idle_timeout_seconds,rpc_timeout_seconds,database_operation_timeout_seconds", "provider response-header timeout, idle timeout, and three RPC or database slack intervals must fit together in time.Duration")
		}
		lease += term
	}
	return nil
}

// validateBaseURL refuses provider URLs that would carry credentials, a query or a fragment.
func validateBaseURL(baseURL string) error {
	parsed, err := url.Parse(baseURL)
	if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Hostname() == "" || strings.HasSuffix(parsed.Host, ":") || parsed.User != nil || parsed.RawQuery != "" || parsed.ForceQuery || parsed.Fragment != "" || strings.ContainsAny(baseURL, "?#") {
		return invalidSetting("connections.*.base_url", "connection base_url must be a safe http(s) URL without credentials, query, or fragment")
	}
	if rawPort := parsed.Port(); rawPort != "" {
		port, err := strconv.Atoi(rawPort)
		if err != nil || port < 1 || port > 65535 {
			return invalidSetting("connections.*.base_url", "connection base_url must use a valid TCP port")
		}
	}
	return nil
}

func (s Settings) validateContextCompatibilityGroups() error {
	const field = "context_compatibility_groups"
	membership := make(map[string]string)
	for group, list := range s.GetContextCompatibilityGroups() {
		if group == "" || strings.TrimSpace(group) != group {
			return invalidSetting(field, "group name must be nonblank and trimmed")
		}
		var shape string
		for _, value := range list.GetValues() {
			route, ok := value.GetKind().(*structpb.Value_StringValue)
			if !ok {
				return invalidSettingWithCause(field, "routes must be strings", fmt.Errorf("group %q lists a non-string route", group))
			}
			model, ok := s.GetModels()[route.StringValue]
			if !ok {
				return invalidSettingWithCause(field, "unknown route", fmt.Errorf("group %q references unknown route %q", group, route.StringValue))
			}
			if previous, exists := membership[route.StringValue]; exists {
				return invalidSettingWithCause(field, "duplicate route", fmt.Errorf("route %q listed twice across groups %q and %q", route.StringValue, previous, group))
			}
			membership[route.StringValue] = group
			api := model.GetApi()
			if model.GetResponses() != nil {
				api += "/" + model.GetResponses().GetDialect()
			}
			if shape != "" && shape != api {
				return invalidSettingWithCause(field, "members must share one API shape", fmt.Errorf("group %q mixes API shapes %s and %s", group, shape, api))
			}
			shape = api
		}
	}
	return nil
}

// routeNames lists a validated group's routes.
func routeNames(values []*structpb.Value) []string {
	names := make([]string, len(values))
	for index, value := range values {
		names[index] = value.GetStringValue()
	}
	return names
}

// ActionsTLS is the runtime form of the actions block's certificate source.
func ActionsTLS(actions *samplerconfig.Actions) peertls.Config {
	tls := actions.GetTls()
	return peertls.Config{
		CertFile: tls.GetCertFile(), KeyFile: tls.GetKeyFile(), CAFile: tls.GetCaFile(),
		ClientCAFile: tls.GetClientCaFile(), WorkloadAPISocket: tls.GetWorkloadApiSocket(),
	}
}

// Connection is the connection a model route names.
func (s Settings) Connection(model string) (*samplerconfig.Connection, error) {
	config, ok := s.GetModels()[model]
	if !ok {
		return nil, fmt.Errorf("unknown model %s", model)
	}
	connection, ok := s.GetConnections()[config.GetConnection()]
	if !ok {
		return nil, fmt.Errorf("model %s references unknown connection %s", model, config.GetConnection())
	}
	return connection, nil
}

func (s Settings) RPCTimeout() time.Duration {
	return protosettings.Duration(s.GetRpcTimeout(), s.GetRpcTimeoutSeconds(), time.Second)
}

func (s Settings) Lease() time.Duration {
	return protosettings.Duration(s.GetLease(), s.GetLeaseSeconds(), time.Second)
}

func (s Settings) SetupTimeout() time.Duration {
	return protosettings.Duration(s.GetSetupTimeout(), s.GetSetupTimeoutSeconds(), time.Second)
}

func (s Settings) EffectJournalTimeout() time.Duration {
	return protosettings.Duration(s.GetEffectJournalTimeout(), s.GetEffectJournalTimeoutSeconds(), time.Second)
}

// DatabaseOperationTimeout retains the existing RPC budget when unset.
func (s Settings) DatabaseOperationTimeout() time.Duration {
	if timeout, ok := protosettings.OptionalDuration(s.GetDatabaseOperationTimeout(), s.DatabaseOperationTimeoutSeconds, time.Second); ok {
		return timeout
	}
	return s.RPCTimeout()
}

// rpcSlack is the longer of the RPC and database deadlines, the headroom a provider lease keeps for durable writes.
func (s Settings) rpcSlack() time.Duration {
	return max(s.RPCTimeout(), s.DatabaseOperationTimeout())
}

func (s Settings) ExecutorCleanupTimeout() time.Duration {
	return protosettings.Duration(s.GetExecutorCleanupTimeout(), s.GetExecutorCleanupTimeoutSeconds(), time.Second)
}

func (s Settings) InterruptCleanupTimeout() time.Duration {
	return protosettings.Duration(s.GetInterruptCleanupTimeout(), s.GetInterruptCleanupTimeoutSeconds(), time.Second)
}

func (s Settings) HistoryExportTimeout() time.Duration {
	return protosettings.Duration(s.GetHistoryExportTimeout(), s.GetHistoryExportTimeoutSeconds(), time.Second)
}

func (s Settings) CodeModeObservationTimeout() time.Duration {
	return protosettings.Duration(s.GetCodeModeObservationTimeout(), s.GetCodeModeObservationTimeoutSeconds(), time.Second)
}

func (s Settings) ExecutorInitializeTimeout() time.Duration {
	return protosettings.Duration(s.GetExecutorInitializeTimeout(), s.GetExecutorInitializeTimeoutSeconds(), time.Second)
}

func (s Settings) ExecutorReconnectTimeout() time.Duration {
	return protosettings.Duration(s.GetExecutorReconnectTimeout(), s.GetExecutorReconnectTimeoutSeconds(), time.Second)
}

// ProviderResponseHeaderTimeout is the route's override, or the service-wide value; a nil model takes the latter.
func (s Settings) ProviderResponseHeaderTimeout(model *samplerconfig.Model) time.Duration {
	if model != nil {
		if timeout, ok := protosettings.OptionalDuration(model.GetResponseHeaderTimeout(), model.ResponseHeaderTimeoutSeconds, time.Second); ok {
			return timeout
		}
	}
	return protosettings.Duration(s.GetProviderResponseHeaderTimeout(), s.GetProviderResponseHeaderTimeoutSeconds(), time.Second)
}

func (s Settings) ProviderIdleTimeout() time.Duration {
	return protosettings.Duration(s.GetProviderIdleTimeout(), s.GetProviderIdleTimeoutSeconds(), time.Second)
}

// ProviderAttemptLease covers response-header setup, one full semantic-idle interval, and three
// RPC or database timeout intervals of headroom for durable writes.
func (s Settings) ProviderAttemptLease(model *samplerconfig.Model) time.Duration {
	return s.ProviderResponseHeaderTimeout(model) + s.ProviderIdleTimeout() + 3*s.rpcSlack()
}

// ProviderProgressLease preserves two RPC or database timeout intervals of headroom after semantic idle.
func (s Settings) ProviderProgressLease() time.Duration {
	return s.ProviderIdleTimeout() + 2*s.rpcSlack()
}

func (s Settings) ProviderProgressLeaseCoalescing() time.Duration {
	return protosettings.Duration(s.GetProviderProgressLeaseCoalescing(), s.GetProviderProgressLeaseCoalescingSeconds(), time.Second)
}

func (s Settings) ProviderRetryInitialBackoff() time.Duration {
	return protosettings.Duration(s.GetProviderRetryInitialBackoff(), s.GetProviderRetryInitialBackoffSeconds(), time.Second)
}

func (s Settings) ProviderRetryMaxBackoff() time.Duration {
	return protosettings.Duration(s.GetProviderRetryMaxBackoff(), s.GetProviderRetryMaxBackoffSeconds(), time.Second)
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
	if window, ok := protosettings.OptionalDuration(s.GetProviderRetryWindow(), s.ProviderRetryWindowSeconds, time.Second); ok {
		return window
	}
	// Older deployed configurations use this key until their accepting images roll out.
	if s.ProviderCapacityRetryWindowSeconds != nil {
		return time.Duration(s.GetProviderCapacityRetryWindowSeconds()) * time.Second
	}
	return 10 * time.Minute
}

// TurnTimeout is the optional elapsed turn limit; ok is false when there is no maximum.
func (s Settings) TurnTimeout() (time.Duration, bool) {
	return protosettings.OptionalDuration(s.GetTurnTimeout(), s.TurnTimeoutSeconds, time.Second)
}

func (s Settings) ProviderAttemptLimit() int {
	return int(s.GetProviderAttemptBudget())
}

func (s Settings) ShutdownDrainTimeout() time.Duration {
	return protosettings.Duration(s.GetShutdownDrain(), s.GetShutdownDrainSeconds(), time.Second)
}

func (s Settings) ShutdownBudgetTimeout() time.Duration {
	return protosettings.Duration(s.GetShutdownBudget(), s.GetShutdownBudgetSeconds(), time.Second)
}
