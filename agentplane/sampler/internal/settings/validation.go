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
	"github.com/agentydragon/ducktape/agentplane/protosettings/backoff"
	"github.com/agentydragon/ducktape/agentplane/sampler/providers/chatcompletions"
	"github.com/agentydragon/ducktape/agentplane/sampler/samplerconfig"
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
	if s.GetCodeModeBackend() == samplerconfig.CodeModeBackend_CODE_MODE_BACKEND_POSTGRES_POOL ||
		s.GetCodeModeCellLimits() != nil || s.GetCodeModePoolCalls() != nil {
		if s.GetCodeModePoolReader() == nil || s.GetCodeModeCellLimits() == nil || s.GetCodeModePoolCalls() == nil {
			return invalidSetting("code_mode_backend", "pool callbacks require code_mode_pool_reader, code_mode_cell_limits, and code_mode_pool_calls")
		}
	}
	if err := s.PackingProfile().Validate(); err != nil {
		return err
	}
	if err := auth.ValidateServiceCallers(s.GetServiceCallers()); err != nil {
		return invalidSettingWithCause("service_callers", "unsupported or repeated service SPIFFE ID", err)
	}
	if err := auth.ValidateServiceCallers(s.GetAdminServiceCallers()); err != nil {
		return invalidSettingWithCause("admin_service_callers", "unsupported or repeated service SPIFFE ID", err)
	}
	if grants := s.GetServiceCallerMethods(); grants != nil {
		if len(s.GetServiceCallers()) != 0 || len(s.GetAdminServiceCallers()) != 0 {
			return invalidSetting("service_caller_methods", "cannot be combined with service_callers or admin_service_callers")
		}
		for _, grant := range grants.GetCallers() {
			for _, method := range grant.GetMethods() {
				if groupForMethod(method) == noCallerGroup {
					return invalidSettingWithCause("service_caller_methods", "unknown Sampler RPC", fmt.Errorf("%q", method))
				}
			}
		}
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
	if direct := s.GetInsecureLocaltestDirectExecutor(); direct != nil {
		address, err := netip.ParseAddrPort(direct.GetTarget())
		if err != nil || !address.Addr().IsLoopback() {
			return invalidSetting("insecure_localtest_direct_executor.target", "must use a loopback IP address")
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
			return invalidSetting("provider_response_header_timeout,provider_idle_timeout,rpc_timeout,database_operation_timeout", "provider response-header timeout, idle timeout, and three RPC or database slack intervals must fit together in time.Duration")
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
	return s.GetRpcTimeout().AsDuration()
}

func (s Settings) Lease() time.Duration {
	return s.GetLease().AsDuration()
}

func (s Settings) SetupScriptTimeout() time.Duration {
	return s.GetSetupScriptTimeout().AsDuration()
}

func (s Settings) EffectJournalTimeout() time.Duration {
	return s.GetEffectJournalTimeout().AsDuration()
}

func (s Settings) DatabaseOperationTimeout() time.Duration {
	return s.GetDatabaseOperationTimeout().AsDuration()
}

// rpcSlack is the longer of the RPC and database deadlines, the headroom a provider lease keeps for durable writes.
func (s Settings) rpcSlack() time.Duration {
	return max(s.RPCTimeout(), s.DatabaseOperationTimeout())
}

func (s Settings) ExecutorCleanupTimeout() time.Duration {
	return s.GetExecutorCleanupTimeout().AsDuration()
}

func (s Settings) InterruptCleanupTimeout() time.Duration {
	return s.GetInterruptCleanupTimeout().AsDuration()
}

func (s Settings) HistoryExportTimeout() time.Duration {
	return s.GetHistoryExportTimeout().AsDuration()
}

func (s Settings) CodeModeMaxYieldTime() time.Duration {
	return s.GetCodeModeMaxYieldTime().AsDuration()
}

func (s Settings) ExecutorInitializeTimeout() time.Duration {
	return s.GetExecutorInitializeTimeout().AsDuration()
}

func (s Settings) ExecutorReconnectTimeout() time.Duration {
	return s.GetExecutorReconnectTimeout().AsDuration()
}

// ProviderResponseHeaderTimeout is the route's override, or the service-wide value; a nil model takes the latter.
func (s Settings) ProviderResponseHeaderTimeout(model *samplerconfig.Model) time.Duration {
	if model != nil {
		if timeout := model.GetResponseHeaderTimeout(); timeout != nil {
			return timeout.AsDuration()
		}
	}
	return s.GetProviderResponseHeaderTimeout().AsDuration()
}

func (s Settings) ProviderIdleTimeout() time.Duration {
	return s.GetProviderIdleTimeout().AsDuration()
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
	return s.GetProviderProgressLeaseCoalescing().AsDuration()
}

func (s Settings) ProviderRetry() backoff.Backoff { return backoff.From(s.GetProviderRetry()) }

func (s Settings) ProviderRetryWindow() time.Duration { return s.GetProviderRetryWindow().AsDuration() }

// TurnTimeout is the optional elapsed turn limit; ok is false when there is no maximum.
func (s Settings) TurnTimeout() (time.Duration, bool) {
	timeout := s.GetTurnTimeout()
	return timeout.AsDuration(), timeout != nil
}

func (s Settings) ProviderAttemptLimit() int {
	return int(s.GetProviderAttemptBudget())
}

func (s Settings) ShutdownDrainTimeout() time.Duration {
	return s.GetShutdownDrainTimeout().AsDuration()
}

func (s Settings) ShutdownBudgetTimeout() time.Duration {
	return s.GetShutdownBudget().AsDuration()
}
