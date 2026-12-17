package settings

import (
	"encoding/json"
	"errors"
	"io"
	"math"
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

	"github.com/agentydragon/ducktape/agentplane/history_service/historyconfig"
	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	"github.com/agentydragon/ducktape/agentplane/net/peertls/peertlsconfig"
	"github.com/agentydragon/ducktape/agentplane/sampler/providers/chatcompletions"
	"github.com/agentydragon/ducktape/agentplane/sampler/samplerconfig"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/types/known/durationpb"
	"google.golang.org/protobuf/types/known/structpb"
)

func newSettings(mutate func(*samplerconfig.Settings)) (Settings, error) {
	config := fixtureConfig()
	mutate(config)
	return New(config)
}

// validationError asserts that err is a *ValidationError and returns its fields and rules.
func validationError(t *testing.T, err error) (fields, rules []string) {
	t.Helper()
	var invalid *ValidationError
	if !errors.As(err, &invalid) {
		t.Fatalf("error %v (%T), want *ValidationError", err, err)
	}
	return strings.Split(invalid.Field(), ","), strings.Split(invalid.Rule(), ",")
}

func routes(names ...any) *structpb.ListValue {
	list, err := structpb.NewList(names)
	if err != nil {
		panic(err)
	}
	return list
}

func svid(server string) *peertlsconfig.ClientTLS {
	return &peertlsconfig.ClientTLS{
		CaFile: proto.String("/fixture/ca.pem"), ServerUri: proto.String(server),
		CertFile: proto.String("/fixture/svid/tls.crt"), KeyFile: proto.String("/fixture/svid/tls.key"), ClientUri: proto.String(peertls.CentralSamplerURI),
	}
}

func useGateway(c *samplerconfig.Settings) {
	c.DirectExecutorTarget = nil
	c.DirectExecutorInsecureLocaltest = nil
	c.GatewayTarget = proto.String("runner-gateway.fixture.invalid:8080")
	c.GatewayTls = svid(peertls.SessionDispatcherURI)
}

func ingressConnection(c *samplerconfig.Settings) *samplerconfig.Connection {
	connection := c.Connections["provider"]
	connection.Auth = &samplerconfig.Auth{Type: proto.String(AuthTypeAgentplaneIngress)}
	connection.Tls = svid(peertls.LLMIngressURI)
	return connection
}

func TestSettingsAcceptSupportedConfigurations(t *testing.T) {
	for name, mutate := range map[string]func(*samplerconfig.Settings){
		"fixture": func(*samplerconfig.Settings) {},
		"History and Gateway over the central Sampler SVID": func(c *samplerconfig.Settings) {
			useGateway(c)
			c.HistoryTarget = proto.String("history.fixture.invalid:8080")
			c.HistoryTls = svid(peertls.HistoryIngressURI)
		},
		"Gateway through the Environments Runtime proxy": func(c *samplerconfig.Settings) {
			useGateway(c)
			c.GatewayTls = svid(peertls.SandboxControllerURI)
		},
		"ingress over the central Sampler SVID": func(c *samplerconfig.Settings) { ingressConnection(c) },
		"ingress with a bearer token": func(c *samplerconfig.Settings) {
			c.Connections["provider"].Auth.Type = proto.String(AuthTypeAgentplaneIngress)
		},
		"Anthropic route": func(c *samplerconfig.Settings) { c.Models["claude"] = anthropicModel() },
		"chat route":      func(c *samplerconfig.Settings) { c.Models["chat"] = chatModel() },
		"admin callers with a CA": func(c *samplerconfig.Settings) {
			c.ListenTls.ClientCaFile = proto.String("/fixture/ca.crt")
			c.AdminServiceCallers = []string{peertls.ActionsURI}
			c.ServiceCallers = []string{peertls.AppURI}
		},
		"Actions over files": func(c *samplerconfig.Settings) {
			c.Actions = &samplerconfig.Actions{Target: proto.String("actions.fixture.invalid:8081"), Tls: &peertlsconfig.TLS{
				CertFile: proto.String("/fixture/svid/cert.pem"), KeyFile: proto.String("/fixture/svid/key.pem"), CaFile: proto.String("/fixture/svid/bundle.pem"),
			}}
		},
		"Actions over the Workload API": func(c *samplerconfig.Settings) {
			c.Actions = &samplerconfig.Actions{Target: proto.String("actions.fixture.invalid:8081"), Tls: &peertlsconfig.TLS{WorkloadApiSocket: proto.String("unix:///fixture/api.sock")}}
		},
		"context group of one API shape": func(c *samplerconfig.Settings) {
			other := responsesModel()
			other.ProviderModel = proto.String("other-model")
			c.Models["other"] = other
			c.ContextCompatibilityGroups = map[string]*structpb.ListValue{"fixture": routes("test-model", "other")}
		},
		"automatic compaction on lite Responses": func(c *samplerconfig.Settings) { c.Models["test-model"].AutoCompactTokens = proto.Int32(250) },
		"bounds": func(c *samplerconfig.Settings) {
			c.ProviderBatchEvents, c.ProviderReadBufferBytes = proto.Int32(4096), proto.Int32(1048576)
			c.HttpBodyGcBatchSize, c.HttpBodyGcIntervalS = proto.Int32(4096), proto.Int32(86400)
			c.ProviderAttemptBudget = proto.Int32(16)
			c.ShutdownDrainSeconds = proto.Int32(40)
		},
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := newSettings(mutate); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestSchemaRulesRejectInconsistentSettings(t *testing.T) {
	for _, tc := range []struct {
		name   string
		mutate func(*samplerconfig.Settings)
		field  string // "" for message-level rules
		rule   string
	}{
		{"missing namespace", func(c *samplerconfig.Settings) { c.EnvironmentNamespace = nil }, "environment_namespace", "required"},
		{"invalid namespace", func(c *samplerconfig.Settings) { c.EnvironmentNamespace = proto.String("Upper") }, "environment_namespace", "string.pattern"},
		{"long namespace", func(c *samplerconfig.Settings) { c.EnvironmentNamespace = proto.String(strings.Repeat("a", 64)) }, "environment_namespace", "string.max_len"},
		{"missing database", func(c *samplerconfig.Settings) { c.DatabaseUrl = nil }, "database_url", "required"},
		{"empty platform guide", func(c *samplerconfig.Settings) { c.PlatformInstructions = proto.String(" \n\t") }, "platform_instructions", "string.pattern"},
		{"empty health listener", func(c *samplerconfig.Settings) { c.HealthListen = proto.String("") }, "health_listen", "string.pattern"},
		{"missing TLS listener", func(c *samplerconfig.Settings) { c.ListenTls = nil }, "listen_tls", "required"},
		{"relative listener certificate", func(c *samplerconfig.Settings) { c.ListenTls.CertFile = proto.String("relative.pem") }, "listen_tls.cert_file", "string.prefix"},
		{"unknown admin caller", func(c *samplerconfig.Settings) {
			c.ListenTls.ClientCaFile = proto.String("/fixture/ca.crt")
			c.AdminServiceCallers = []string{"not-a-service"}
		}, "admin_service_callers", "string.service_spiffe_id"},
		{"no connections", func(c *samplerconfig.Settings) { c.Connections = nil }, "connections", "map.min_pairs"},
		{"no models", func(c *samplerconfig.Settings) { c.Models = nil }, "models", "map.min_pairs"},
		{"no capacity", func(c *samplerconfig.Settings) { c.MaxLiveSessions = proto.Int32(0) }, "max_live_sessions", "int32.gt"},
		{"short lease", func(c *samplerconfig.Settings) { c.LeaseSeconds = proto.Int32(30) }, "lease_seconds", "int32.gt"},
		{"gateway placeholder", func(c *samplerconfig.Settings) {
			useGateway(c)
			c.GatewayTarget = proto.String("runner-gateway.{namespace}.svc:8080")
		}, "gateway_target", "string.pattern"},
		{"zero turn timeout", func(c *samplerconfig.Settings) { c.TurnTimeoutSeconds = proto.Int32(0) }, "turn_timeout_seconds", "int32.gt"},
		{"zero reconnect timeout", func(c *samplerconfig.Settings) { c.ExecutorReconnectTimeoutSeconds = proto.Int32(0) }, "executor_reconnect_timeout_seconds", "int32.gt"},
		{"negative retry window", func(c *samplerconfig.Settings) { c.ProviderRetryWindowSeconds = proto.Int32(-1) }, "provider_retry_window_seconds", "int32.gte"},
		{"attempt budget", func(c *samplerconfig.Settings) { c.ProviderAttemptBudget = proto.Int32(17) }, "provider_attempt_budget", "int32.gte_lte"},
		{"batch events", func(c *samplerconfig.Settings) { c.ProviderBatchEvents = proto.Int32(4097) }, "provider_batch_events", "int32.gte_lte"},
		{"read buffer", func(c *samplerconfig.Settings) { c.ProviderReadBufferBytes = proto.Int32(15) }, "provider_read_buffer_bytes", "int32.gte_lte"},
		{"HTTP body batch", func(c *samplerconfig.Settings) { c.HttpBodyGcBatchSize = proto.Int32(4097) }, "http_body_gc_batch_size", "int32.gte_lte"},
		{"HTTP body interval", func(c *samplerconfig.Settings) { c.HttpBodyGcIntervalS = proto.Int32(0) }, "http_body_gc_interval_s", "int32.gte_lte"},
		{"export page", func(c *samplerconfig.Settings) { c.HistoryExportPageEntries = proto.Int32(0) }, "history_export_page_entries", "int32.gte_lte"},
		{"coalesce window", func(c *samplerconfig.Settings) { c.HistoryExportCoalesceWindowMs = proto.Int32(1001) }, "history_export_coalesce_window_ms", "int32.gte_lte"},
		{"event block level", func(c *samplerconfig.Settings) {
			c.EventBlockProfile = &historyconfig.EventBlockProfile{Level: proto.Int32(5)}
		}, "event_block_profile.level", "int32.gte_lte"},
		{"event block codec", func(c *samplerconfig.Settings) {
			c.EventBlockProfile = &historyconfig.EventBlockProfile{Codec: proto.String("gzip")}
		}, "event_block_profile.codec", "string.in"},
		{"model header timeout", func(c *samplerconfig.Settings) { c.Models["test-model"].ResponseHeaderTimeoutSeconds = proto.Int32(0) }, "models.response_header_timeout_seconds", "int32.gt"},
		{"unsupported api", func(c *samplerconfig.Settings) { c.Models["test-model"].Api = proto.String("unknown") }, "models.api", "string.in"},
		{"unsupported dialect", func(c *samplerconfig.Settings) { c.Models["test-model"].Responses.Dialect = proto.String("unknown") }, "models.responses.dialect", "string.in"},
		{"unsupported exec encoding", func(c *samplerconfig.Settings) { c.Models["test-model"].ExecEncoding = proto.String("yaml") }, "models.exec_encoding", "string.in"},
		{"no efforts", func(c *samplerconfig.Settings) { c.Models["test-model"].ReasoningEfforts = nil }, "models.reasoning_efforts", "repeated.min_items"},
		{"missing provider model", func(c *samplerconfig.Settings) { c.Models["test-model"].ProviderModel = nil }, "models.provider_model", "required"},
		{"unsupported auth", func(c *samplerconfig.Settings) { c.Connections["provider"].Auth.Type = proto.String("basic") }, "connections.auth.type", "string.in"},
		{"missing base URL", func(c *samplerconfig.Settings) { c.Connections["provider"].BaseUrl = nil }, "connections.base_url", "required"},
		{"prompt cache TTL", func(c *samplerconfig.Settings) {
			c.Models["claude"] = anthropicModel()
			c.Models["claude"].AnthropicMessages.PromptCache.Ttl = proto.String("30m")
		}, "models.anthropic_messages.prompt_cache.ttl", "string.in"},
		{"block binding mode", func(c *samplerconfig.Settings) {
			c.Models["claude"] = anthropicModel()
			c.Models["claude"].AnthropicMessages.Thinking.BlockBinding.PrefixMismatchBehavior = proto.String("ignore")
		}, "models.anthropic_messages.thinking.block_binding.prefix_mismatch_behavior", "string.in"},
		{"negative recent turns", func(c *samplerconfig.Settings) {
			c.Models["claude"] = anthropicModel()
			c.Models["claude"].AnthropicMessages.Compaction.KeepRecentTurns = proto.Int32(-1)
		}, "models.anthropic_messages.compaction.keep_recent_turns", "int32.gte"},
		{"Actions without TLS", func(c *samplerconfig.Settings) {
			c.Actions = &samplerconfig.Actions{Target: proto.String("actions.fixture.invalid:8081")}
		}, "actions.tls", "required"},
		{"Actions without target", func(c *samplerconfig.Settings) {
			c.Actions = &samplerconfig.Actions{Target: proto.String(""), Tls: &peertlsconfig.TLS{WorkloadApiSocket: proto.String("unix:///fixture/api.sock")}}
		}, "actions.target", "string.pattern"},
		{"Actions with an incomplete certificate source", func(c *samplerconfig.Settings) {
			c.Actions = &samplerconfig.Actions{Target: proto.String("actions.fixture.invalid:8081"), Tls: &peertlsconfig.TLS{}}
		}, "", "tls.one_source"},

		{"shared listener", func(c *samplerconfig.Settings) { c.ListenTls.Listen = proto.String(":8081") }, "", "settings.listeners"},
		{"callers without client CA", func(c *samplerconfig.Settings) { c.AdminServiceCallers = []string{peertls.ActionsURI} }, "", "settings.service_callers_client_ca"},
		{"unknown model connection", func(c *samplerconfig.Settings) { c.Models["test-model"].Connection = proto.String("missing") }, "", "settings.model_connection"},
		{"incompatible connection auth", func(c *samplerconfig.Settings) { c.Models["test-model"].Connection = proto.String("anthropic") }, "", "settings.model_auth"},
		{"omit capture while keeping bodies", func(c *samplerconfig.Settings) { c.OmitHttpBodyCapture = proto.Bool(true) }, "", "settings.omit_http_body_capture"},
		{"History TLS without target", func(c *samplerconfig.Settings) { c.HistoryTls = svid(peertls.HistoryIngressURI) }, "", "settings.history_target"},
		{"History target without caller", func(c *samplerconfig.Settings) { c.HistoryTarget = proto.String("history.fixture.invalid:8080") }, "", "settings.history_caller"},
		{"History wrong server", func(c *samplerconfig.Settings) {
			c.HistoryTarget = proto.String("history.fixture.invalid:8080")
			c.HistoryTls = svid(peertls.GatewayURI)
		}, "", "settings.history_server"},
		{"Gateway TLS without target", func(c *samplerconfig.Settings) { c.GatewayTls = svid(peertls.SessionDispatcherURI) }, "", "settings.gateway_target"},
		{"Gateway wrong caller", func(c *samplerconfig.Settings) {
			useGateway(c)
			c.GatewayTls.ClientUri = proto.String(peertls.AppURI)
		}, "", "settings.gateway_caller"},
		{"Gateway wrong server", func(c *samplerconfig.Settings) {
			useGateway(c)
			c.GatewayTls = svid(peertls.GatewayURI)
		}, "", "settings.gateway_server"},
		{"two executor transports", func(c *samplerconfig.Settings) {
			c.GatewayTarget = proto.String("runner-gateway.fixture.invalid:8080")
			c.GatewayTls = svid(peertls.SessionDispatcherURI)
		}, "", "settings.execution_target"},
		{"direct target without localtest mode", func(c *samplerconfig.Settings) { c.DirectExecutorInsecureLocaltest = nil }, "", "settings.direct_executor_insecure_localtest"},
		{"initial backoff above maximum", func(c *samplerconfig.Settings) { c.ProviderRetryInitialBackoffSeconds = proto.Int32(31) }, "", "settings.provider_retry_backoff"},
		{"drain leaves no cleanup", func(c *samplerconfig.Settings) { c.ShutdownDrainSeconds = proto.Int32(41) }, "", "settings.shutdown_cleanup"},
		{"initial backoff above maximum, as Durations", func(c *samplerconfig.Settings) {
			c.ProviderRetryInitialBackoff, c.ProviderRetryMaxBackoff = durationpb.New(1500*time.Millisecond), durationpb.New(time.Second)
		}, "", "settings.provider_retry_backoff"},
		{"drain leaves no cleanup, mixing forms", func(c *samplerconfig.Settings) {
			c.ShutdownDrain, c.ShutdownBudgetSeconds = durationpb.New(40500*time.Millisecond), proto.Int32(55)
		}, "", "settings.shutdown_cleanup"},

		{"TLS on plain HTTP", func(c *samplerconfig.Settings) {
			ingressConnection(c).BaseUrl = proto.String("http://model.invalid")
		}, "", "connection.tls_https"},
		{"duplicate credentials", func(c *samplerconfig.Settings) {
			c.Connections["provider"].Auth.CredentialFile = proto.String("/fixture/token")
		}, "", "connection.credential"},
		{"missing credential", func(c *samplerconfig.Settings) { c.Connections["provider"].Auth.Credential = nil }, "", "connection.credential"},
		{"SVID on bearer auth", func(c *samplerconfig.Settings) {
			c.Connections["provider"].Tls = svid(peertls.LLMIngressURI)
		}, "", "connection.service_svid"},
		{"ingress wrong server", func(c *samplerconfig.Settings) {
			ingressConnection(c).Tls.ServerUri = proto.String(peertls.HistoryIngressURI)
		}, "", "connection.ingress_server"},
		{"ingress without caller", func(c *samplerconfig.Settings) { ingressConnection(c).Tls = nil }, "", "connection.ingress_caller"},
		{"ingress mixed credentials", func(c *samplerconfig.Settings) {
			ingressConnection(c).Auth.Credential = proto.String("test-token")
		}, "", "connection.ingress_caller"},
		{"ingress wrong caller", func(c *samplerconfig.Settings) {
			ingressConnection(c).Tls.ClientUri = proto.String(peertls.AppURI)
		}, "", "connection.ingress_caller"},

		{"chat compaction on Responses", func(c *samplerconfig.Settings) {
			c.Models["test-model"].ChatCompaction = chatModel().ChatCompaction
		}, "", "model.chat_compaction_api"},
		{"chat sampling on Responses", func(c *samplerconfig.Settings) {
			c.Models["test-model"].ChatSampling = chatModel().ChatSampling
		}, "", "model.chat_sampling_api"},
		{"Responses without dialect", func(c *samplerconfig.Settings) { c.Models["test-model"].Responses = nil }, "", "model.responses_api"},
		{"Anthropic without settings", func(c *samplerconfig.Settings) {
			c.Models["claude"] = anthropicModel()
			c.Models["claude"].AnthropicMessages = nil
		}, "", "model.anthropic_messages_api"},
		{"chat with freeform exec", func(c *samplerconfig.Settings) {
			c.Models["chat"] = chatModel()
			c.Models["chat"].ExecEncoding = proto.String("freeform")
		}, "", "model.json_exec_encoding"},
		{"Anthropic default effort", func(c *samplerconfig.Settings) {
			c.Models["claude"] = anthropicModel()
			c.Models["claude"].ReasoningEfforts = []string{""}
		}, "", "model.anthropic_reasoning_efforts"},
		{"automatic compaction on standard Responses", func(c *samplerconfig.Settings) {
			c.Models["test-model"].Responses.Dialect = proto.String("standard")
			c.Models["test-model"].AutoCompactTokens = proto.Int32(250)
		}, "", "model.auto_compact_tokens"},
		{"thinking budget at the output limit", func(c *samplerconfig.Settings) {
			c.Models["claude"] = anthropicModel()
			c.Models["claude"].AnthropicMessages.Thinking = &samplerconfig.AnthropicThinking{Type: proto.String("enabled"), BudgetTokens: proto.Int32(4096)}
		}, "", "anthropic_messages.thinking_budget"},
		{"block binding without adaptive thinking", func(c *samplerconfig.Settings) {
			c.Models["claude"] = anthropicModel()
			c.Models["claude"].AnthropicMessages.Thinking.Type = proto.String("disabled")
		}, "", "anthropic_messages.block_binding"},
		{"per-message effort without adaptive thinking", func(c *samplerconfig.Settings) {
			c.Models["claude"] = anthropicModel()
			c.Models["claude"].AnthropicMessages.PerMessageEffort = proto.Bool(true)
			c.Models["claude"].AnthropicMessages.Thinking = &samplerconfig.AnthropicThinking{Type: proto.String("disabled")}
		}, "", "anthropic_messages.per_message_effort"},
		{"enabled thinking without budget", func(c *samplerconfig.Settings) {
			c.Models["claude"] = anthropicModel()
			c.Models["claude"].AnthropicMessages.Thinking = &samplerconfig.AnthropicThinking{Type: proto.String("enabled")}
		}, "", "anthropic_thinking.budget_tokens"},
		{"empty chat sampling", func(c *samplerconfig.Settings) {
			c.Models["chat"] = chatModel()
			c.Models["chat"].ChatSampling = &samplerconfig.ChatSampling{}
		}, "", "chat_sampling.parameter"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := newSettings(tc.mutate)
			fields, rules := validationError(t, err)
			if !slices.Contains(rules, tc.rule) {
				t.Fatalf("rules %v, want %s", rules, tc.rule)
			}
			if tc.field != "" && !slices.Contains(fields, tc.field) {
				t.Fatalf("fields %v, want %s", fields, tc.field)
			}
		})
	}
}

func TestGoChecksRejectWhatTheSchemaCannotState(t *testing.T) {
	baseURL := func(url string) func(*samplerconfig.Settings) {
		return func(c *samplerconfig.Settings) { c.Connections["provider"].BaseUrl = proto.String(url) }
	}
	header := func(name, value string) func(*samplerconfig.Settings) {
		return func(c *samplerconfig.Settings) { c.Models["test-model"].ExtraHeaders = map[string]string{name: value} }
	}
	directTarget := func(target string) func(*samplerconfig.Settings) {
		return func(c *samplerconfig.Settings) { c.DirectExecutorTarget = proto.String(target) }
	}
	groups := func(members map[string]*structpb.ListValue) func(*samplerconfig.Settings) {
		return func(c *samplerconfig.Settings) {
			c.Models["chat"] = chatModel()
			c.ContextCompatibilityGroups = members
		}
	}
	type check struct {
		mutate func(*samplerconfig.Settings)
		field  string
	}
	cases := map[string]check{
		"base URL with credentials":    {baseURL("https://user:password@model.invalid"), "connections.*.base_url"},
		"base URL with query":          {baseURL("https://model.invalid/?token=secret"), "connections.*.base_url"},
		"base URL with fragment":       {baseURL("https://model.invalid/#fragment"), "connections.*.base_url"},
		"base URL with another scheme": {baseURL("ftp://model.invalid"), "connections.*.base_url"},
		"base URL with port zero":      {baseURL("https://model.invalid:0"), "connections.*.base_url"},
		"header value padded":          {header("option", " padded"), "extra_headers"},
		"header value empty":           {header("option", ""), "extra_headers"},
		"header value with CRLF":       {header("option", "a\r\nb: c"), "extra_headers"},
		"direct target hostname":       {directTarget("localhost:4501"), "direct_executor_target"},
		"direct target remote":         {directTarget("192.0.2.1:4501"), "direct_executor_target"},
		"direct target named port":     {directTarget("127.0.0.1:grpc"), "direct_executor_target"},
		"chat replacement without summary": {func(c *samplerconfig.Settings) {
			c.Models["chat"] = chatModel()
			c.Models["chat"].ChatCompaction.Replacement.Template = proto.String("Earlier context elided.")
		}, "models.*.chat_compaction"},
		"chat prompt with unknown field": {func(c *samplerconfig.Settings) {
			c.Models["chat"] = chatModel()
			c.Models["chat"].ChatCompaction.SummaryPromptTemplate = proto.String("{{.Unknown}}")
		}, "models.*.chat_compaction"},
		"Actions socket with a query": {func(c *samplerconfig.Settings) {
			c.Actions = &samplerconfig.Actions{Target: proto.String("actions.fixture.invalid:8081"), Tls: &peertlsconfig.TLS{WorkloadApiSocket: proto.String("unix:///fixture/api.sock?x=1")}}
		}, "actions.tls"},
		"group with unknown route": {groups(map[string]*structpb.ListValue{"a": routes("unknown")}), "context_compatibility_groups"},
		"group repeats a route":    {groups(map[string]*structpb.ListValue{"a": routes("test-model", "test-model")}), "context_compatibility_groups"},
		"route in two groups":      {groups(map[string]*structpb.ListValue{"a": routes("test-model"), "b": routes("test-model")}), "context_compatibility_groups"},
		"group mixes APIs":         {groups(map[string]*structpb.ListValue{"a": routes("test-model", "chat")}), "context_compatibility_groups"},
		"group lists a non-string": {groups(map[string]*structpb.ListValue{"a": routes(1.0)}), "context_compatibility_groups"},
		"group name untrimmed":     {groups(map[string]*structpb.ListValue{" a": routes("test-model")}), "context_compatibility_groups"},
		"group mixes Responses dialects": {func(c *samplerconfig.Settings) {
			standard := responsesModel()
			standard.Responses.Dialect = proto.String("standard")
			c.Models["standard"] = standard
			c.ContextCompatibilityGroups = map[string]*structpb.ListValue{"a": routes("test-model", "standard")}
		}, "context_compatibility_groups"},
		"provider lease overflows time.Duration": {func(c *samplerconfig.Settings) {
			c.ProviderResponseHeaderTimeoutSeconds = proto.Int32(math.MaxInt32)
			c.ProviderIdleTimeoutSeconds = proto.Int32(math.MaxInt32)
			c.RpcTimeoutSeconds = proto.Int32(math.MaxInt32)
		}, "provider_response_header_timeout_seconds,provider_idle_timeout_seconds,rpc_timeout_seconds,database_operation_timeout_seconds"},
		"route header budget overflows time.Duration": {func(c *samplerconfig.Settings) {
			c.Models["test-model"].ResponseHeaderTimeoutSeconds = proto.Int32(math.MaxInt32)
			c.ProviderIdleTimeoutSeconds = proto.Int32(math.MaxInt32)
			c.DatabaseOperationTimeoutSeconds = proto.Int32(math.MaxInt32)
		}, "provider_response_header_timeout_seconds,provider_idle_timeout_seconds,rpc_timeout_seconds,database_operation_timeout_seconds"},
	}
	for _, name := range []string{
		"authorization", "Authorization", "x-api-key", "cookie", "agentplane-delegation-bin", "x-agentplane-session-id",
		"x-litellm-spend-logs-metadata", "x-forwarded-for", "baggage", "connection", "content-length", "anthropic-beta",
		"x-codex-beta-features", "x-openai-internal-codex-responses-lite", "bad name",
	} {
		cases["reserved or malformed header "+name] = check{header(name, "fixture-value"), "extra_headers"}
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			_, err := newSettings(tc.mutate)
			var invalid *ValidationError
			if !errors.As(err, &invalid) || invalid.Field() != tc.field {
				t.Fatalf("error %v, want a %s validation error", err, tc.field)
			}
		})
	}
	if _, err := newSettings(header("x-codex-exclude", "tools,usage.attribution")); err != nil {
		t.Fatalf("public provider header rejected: %v", err)
	}
}

func TestValidationErrorDoesNotNameValues(t *testing.T) {
	_, err := newSettings(func(c *samplerconfig.Settings) {
		c.Connections["provider"].Auth.CredentialFile = proto.String("/fixture/secret-path")
	})
	var invalid *ValidationError
	if !errors.As(err, &invalid) {
		t.Fatalf("error %v, want *ValidationError", err)
	}
	if strings.Contains(invalid.Field()+invalid.Rule(), "secret-path") {
		t.Fatalf("diagnostic %q/%q carries a configured value", invalid.Field(), invalid.Rule())
	}
}

func TestDurationDefaultsAndOverrides(t *testing.T) {
	accessors := func(s Settings) []time.Duration {
		return []time.Duration{
			s.RPCTimeout(), s.Lease(), s.SetupTimeout(), s.EffectJournalTimeout(), s.DatabaseOperationTimeout(),
			s.ExecutorCleanupTimeout(), s.InterruptCleanupTimeout(), s.HistoryExportTimeout(), s.CodeModeObservationTimeout(),
			s.ExecutorInitializeTimeout(), s.ExecutorReconnectTimeout(), s.ProviderResponseHeaderTimeout(nil), s.ProviderIdleTimeout(),
			s.ProviderProgressLeaseCoalescing(), s.ProviderRetryInitialBackoff(), s.ProviderRetryMaxBackoff(),
			s.ShutdownDrainTimeout(), s.ShutdownBudgetTimeout(), s.ExportCoalesceWindow(),
		}
	}
	defaults := []time.Duration{
		10 * time.Second, time.Minute, time.Hour, 5 * time.Second, 10 * time.Second,
		5 * time.Second, 15 * time.Second, 30 * time.Second, 300 * time.Second,
		30 * time.Second, 120 * time.Second, 120 * time.Second, 600 * time.Second,
		30 * time.Second, time.Second, 30 * time.Second,
		40 * time.Second, 55 * time.Second, 0,
	}
	if got := accessors(fixtureSettings()); !slices.Equal(got, defaults) {
		t.Fatalf("defaults %v, want %v", got, defaults)
	}
	configured := fixtureSettings()
	c := configured.Settings
	c.RpcTimeoutSeconds, c.LeaseSeconds, c.SetupTimeoutSeconds, c.EffectJournalTimeoutSeconds = proto.Int32(11), proto.Int32(61), proto.Int32(12), proto.Int32(13)
	c.DatabaseOperationTimeoutSeconds, c.ExecutorCleanupTimeoutSeconds, c.InterruptCleanupTimeoutSeconds = proto.Int32(14), proto.Int32(15), proto.Int32(16)
	c.HistoryExportTimeoutSeconds, c.CodeModeObservationTimeoutSeconds, c.ExecutorInitializeTimeoutSeconds = proto.Int32(17), proto.Int32(18), proto.Int32(19)
	c.ExecutorReconnectTimeoutSeconds, c.ProviderResponseHeaderTimeoutSeconds, c.ProviderIdleTimeoutSeconds = proto.Int32(20), proto.Int32(21), proto.Int32(22)
	c.ProviderProgressLeaseCoalescingSeconds, c.ProviderRetryInitialBackoffSeconds, c.ProviderRetryMaxBackoffSeconds = proto.Int32(23), proto.Int32(2), proto.Int32(24)
	c.ShutdownDrainSeconds, c.ShutdownBudgetSeconds, c.HistoryExportCoalesceWindowMs = proto.Int32(25), proto.Int32(40), proto.Int32(50)
	want := []time.Duration{
		11 * time.Second, 61 * time.Second, 12 * time.Second, 13 * time.Second, 14 * time.Second,
		15 * time.Second, 16 * time.Second, 17 * time.Second, 18 * time.Second,
		19 * time.Second, 20 * time.Second, 21 * time.Second, 22 * time.Second,
		23 * time.Second, 2 * time.Second, 24 * time.Second,
		25 * time.Second, 40 * time.Second, 50 * time.Millisecond,
	}
	if got := accessors(configured); !slices.Equal(got, want) {
		t.Fatalf("configured %v, want %v", got, want)
	}
}

func TestProviderLeasesCoverPhasesAndTheLongerDatabaseSlack(t *testing.T) {
	s := fixtureSettings()
	route := s.Models["test-model"]
	if got, want := s.ProviderAttemptLease(route), 750*time.Second; got != want {
		t.Fatalf("attempt lease %s, want header + idle + three RPC intervals %s", got, want)
	}
	if got, want := s.ProviderProgressLease(), 620*time.Second; got != want {
		t.Fatalf("progress lease %s, want idle + two RPC intervals %s", got, want)
	}
	s.DatabaseOperationTimeoutSeconds = proto.Int32(40)
	route.ResponseHeaderTimeoutSeconds = proto.Int32(360)
	if got, want := s.ProviderAttemptLease(route), 1080*time.Second; got != want {
		t.Fatalf("route attempt lease %s, want route header + idle + three database intervals %s", got, want)
	}
	if got, want := s.ProviderAttemptLease(responsesModel()), 840*time.Second; got != want {
		t.Fatalf("other route attempt lease %s, want %s", got, want)
	}
}

func TestProviderRetryWindowPrefersTheUnifiedSetting(t *testing.T) {
	for _, tc := range []struct {
		unified, legacy *int32
		want            time.Duration
	}{
		{nil, nil, 10 * time.Minute},
		{nil, proto.Int32(90), 90 * time.Second},
		{proto.Int32(75), proto.Int32(90), 75 * time.Second},
		{proto.Int32(0), nil, 0},
	} {
		s := fixtureSettings()
		s.ProviderRetryWindowSeconds, s.ProviderCapacityRetryWindowSeconds = tc.unified, tc.legacy
		if got := s.ProviderRetryWindow(); got != tc.want {
			t.Errorf("unified=%v legacy=%v: window %s, want %s", tc.unified, tc.legacy, got, tc.want)
		}
	}
}

func TestPackingProfileUsesTheSamplerEntryDefault(t *testing.T) {
	for _, tc := range []struct {
		name    string
		profile *historyconfig.EventBlockProfile
		bytes   int
		entries int
		level   int
	}{
		{"unset", nil, 64 << 10, 128, 3},
		{"partial", &historyconfig.EventBlockProfile{TargetBytes: proto.Int32(32 << 10), Level: proto.Int32(2)}, 32 << 10, 128, 2},
		{"explicit entries", &historyconfig.EventBlockProfile{TargetEntries: proto.Int32(96)}, 64 << 10, 96, 3},
		// CLEANUP(added 2026-12-17): drop the codec case once the field is reserved.
		{"legacy codec", &historyconfig.EventBlockProfile{Codec: proto.String("zstd")}, 64 << 10, 128, 3},
		{"compression", &historyconfig.EventBlockProfile{Compression: historyconfig.EventBlockCompression_EVENT_BLOCK_COMPRESSION_ZSTD.Enum()}, 64 << 10, 128, 3},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := fixtureSettings()
			s.EventBlockProfile = tc.profile
			p := s.PackingProfile()
			if p.TargetBytes != tc.bytes || p.TargetEntries != tc.entries || p.Level != tc.level || p.Codec != "zstd" {
				t.Fatalf("profile %+v", p)
			}
			if err := p.Validate(); err != nil {
				t.Fatal(err)
			}
		})
	}
}

// CLEANUP(added 2026-12-17): drop the legacy forms once gateway_target and direct_executor_target are reserved.
func TestExecutorTargetForms(t *testing.T) {
	gateway := func() *samplerconfig.Gateway {
		return &samplerconfig.Gateway{Target: proto.String("runner-gateway.fixture.invalid:8080"), Tls: svid(peertls.SessionDispatcherURI)}
	}
	useNewGateway := func(c *samplerconfig.Settings) *samplerconfig.Gateway {
		c.DirectExecutorTarget, c.DirectExecutorInsecureLocaltest = nil, nil
		c.Executor = &samplerconfig.Settings_Gateway{Gateway: gateway()}
		return c.GetGateway()
	}
	useNewDirect := func(c *samplerconfig.Settings) {
		c.DirectExecutorTarget, c.DirectExecutorInsecureLocaltest = nil, nil
		c.Executor = &samplerconfig.Settings_InsecureLocaltestDirectExecutor{
			InsecureLocaltestDirectExecutor: &samplerconfig.DirectExecutor{Target: proto.String("127.0.0.1:4501")},
		}
	}
	for form, mutate := range map[string]func(*samplerconfig.Settings){"legacy": useGateway, "gateway": func(c *samplerconfig.Settings) { useNewGateway(c) }} {
		s, err := newSettings(mutate)
		if err != nil {
			t.Fatalf("%s gateway: %v", form, err)
		}
		if got := s.ExecutorGateway(); !proto.Equal(got, gateway()) || s.DirectExecutorAddress() != "" {
			t.Errorf("%s gateway read as %v, direct %q", form, got, s.DirectExecutorAddress())
		}
	}
	for form, mutate := range map[string]func(*samplerconfig.Settings){"legacy": func(*samplerconfig.Settings) {}, "direct": useNewDirect} {
		s, err := newSettings(mutate)
		if err != nil {
			t.Fatalf("%s direct executor: %v", form, err)
		}
		if s.ExecutorGateway() != nil || s.DirectExecutorAddress() != "127.0.0.1:4501" {
			t.Errorf("%s direct executor read as gateway %v, direct %q", form, s.ExecutorGateway(), s.DirectExecutorAddress())
		}
	}
	for _, tc := range []struct {
		name   string
		mutate func(*samplerconfig.Settings)
		rules  []string
	}{
		{"no executor", func(c *samplerconfig.Settings) {
			c.DirectExecutorTarget, c.DirectExecutorInsecureLocaltest = nil, nil
		}, []string{"settings.execution_target"}},
		{"gateway beside gateway_target", func(c *samplerconfig.Settings) {
			useNewGateway(c)
			c.GatewayTarget, c.GatewayTls = proto.String("runner-gateway.fixture.invalid:8080"), svid(peertls.SessionDispatcherURI)
		}, []string{"settings.execution_target"}},
		{"gateway beside gateway_tls", func(c *samplerconfig.Settings) {
			useNewGateway(c)
			c.GatewayTls = svid(peertls.SessionDispatcherURI)
		}, []string{"settings.gateway_target"}},
		{"direct executor beside direct_executor_target", func(c *samplerconfig.Settings) {
			useNewDirect(c)
			c.DirectExecutorTarget = proto.String("127.0.0.1:4501")
		}, []string{"settings.execution_target", "settings.direct_executor_insecure_localtest"}},
		{"direct executor beside direct_executor_insecure_localtest", func(c *samplerconfig.Settings) {
			useNewDirect(c)
			c.DirectExecutorInsecureLocaltest = proto.Bool(true)
		}, []string{"settings.direct_executor_insecure_localtest"}},
		{"gateway without TLS", func(c *samplerconfig.Settings) { useNewGateway(c).Tls = nil }, []string{"gateway.caller", "gateway.server", "required"}},
		{"gateway wrong caller", func(c *samplerconfig.Settings) {
			useNewGateway(c).Tls.ClientUri = proto.String(peertls.AppURI)
		}, []string{"gateway.caller"}},
		{"gateway wrong server", func(c *samplerconfig.Settings) {
			useNewGateway(c).Tls = svid(peertls.GatewayURI)
		}, []string{"gateway.server"}},
		{"gateway target placeholder", func(c *samplerconfig.Settings) {
			useNewGateway(c).Target = proto.String("runner-gateway.{namespace}.svc:8080")
		}, []string{"string.pattern"}},
		{"direct executor without target", func(c *samplerconfig.Settings) {
			useNewDirect(c)
			c.GetInsecureLocaltestDirectExecutor().Target = nil
		}, []string{"required"}},
	} {
		_, err := newSettings(tc.mutate)
		if _, rules := validationError(t, err); !slices.Equal(rules, tc.rules) {
			t.Errorf("%s: violated rules %v, want %v", tc.name, rules, tc.rules)
		}
	}
	_, err := newSettings(func(c *samplerconfig.Settings) {
		useNewDirect(c)
		c.GetInsecureLocaltestDirectExecutor().Target = proto.String("192.0.2.1:4501")
	})
	if fields, _ := validationError(t, err); !slices.Equal(fields, []string{"insecure_localtest_direct_executor.target"}) {
		t.Errorf("remote direct executor violated %v", fields)
	}
}

func TestHTTPBodyPolicy(t *testing.T) {
	const (
		keep    = samplerconfig.HttpBodyCapture_HTTP_BODY_CAPTURE_KEEP
		release = samplerconfig.HttpBodyCapture_HTTP_BODY_CAPTURE_RELEASE_AFTER_EXPORT
		omit    = samplerconfig.HttpBodyCapture_HTTP_BODY_CAPTURE_OMIT
	)
	for _, tc := range []struct {
		name       string
		target     *string
		keep, omit *bool
		capture    samplerconfig.HttpBodyCapture
		skip       bool
		release    string
		gcInterval time.Duration
	}{
		{name: "keeps local bodies by default", capture: keep, gcInterval: 0},
		{name: "keeps local bodies with History", target: proto.String("history"), capture: keep},
		{name: "no export and no local copy skips capture", keep: proto.Bool(false), capture: release, skip: true},
		{name: "release to History captures until acknowledged", target: proto.String("history"), keep: proto.Bool(false), capture: release, release: "history", gcInterval: time.Minute},
		{name: "both services opt out", target: proto.String("history"), keep: proto.Bool(false), omit: proto.Bool(true), capture: omit, skip: true, release: "history", gcInterval: time.Minute},
	} {
		// CLEANUP(added 2026-12-17): drop the legacy form once keep_http_bodies_after_export is reserved.
		for form, set := range map[string]func(*samplerconfig.Settings){
			"legacy": func(s *samplerconfig.Settings) { s.KeepHttpBodiesAfterExport, s.OmitHttpBodyCapture = tc.keep, tc.omit },
			"enum":   func(s *samplerconfig.Settings) { s.HttpBodyCapture = tc.capture.Enum() },
		} {
			t.Run(tc.name+"/"+form, func(t *testing.T) {
				s, err := newSettings(func(c *samplerconfig.Settings) {
					c.HistoryTarget = tc.target
					if tc.target != nil {
						c.HistoryTls = svid(peertls.HistoryIngressURI)
					}
					c.HttpBodyGcIntervalS = proto.Int32(60)
					set(c)
				})
				if err != nil {
					t.Fatal(err)
				}
				if s.HTTPBodyCapture() != tc.capture || s.SkipHTTPBodyCapture() != tc.skip || s.HTTPBodyReleaseTarget() != tc.release || s.HTTPBodyGCInterval() != tc.gcInterval {
					t.Fatalf("capture=%v skip=%v release=%q interval=%s", s.HTTPBodyCapture(), s.SkipHTTPBodyCapture(), s.HTTPBodyReleaseTarget(), s.HTTPBodyGCInterval())
				}
			})
		}
	}
}

// CLEANUP(added 2026-12-17): drop with keep_http_bodies_after_export and omit_http_body_capture.
func TestHTTPBodyCaptureRefusesTheLegacyFormBeside(t *testing.T) {
	for _, tc := range []struct {
		name   string
		mutate func(*samplerconfig.Settings)
		rule   string
	}{
		{"with keep_http_bodies_after_export", func(c *samplerconfig.Settings) {
			c.HttpBodyCapture, c.KeepHttpBodiesAfterExport = samplerconfig.HttpBodyCapture_HTTP_BODY_CAPTURE_KEEP.Enum(), proto.Bool(true)
		}, "settings.http_body_capture"},
		{"with omit_http_body_capture", func(c *samplerconfig.Settings) {
			c.HttpBodyCapture, c.OmitHttpBodyCapture = samplerconfig.HttpBodyCapture_HTTP_BODY_CAPTURE_OMIT.Enum(), proto.Bool(false)
		}, "settings.http_body_capture"},
		{"undefined", func(c *samplerconfig.Settings) { c.HttpBodyCapture = samplerconfig.HttpBodyCapture(99).Enum() }, "enum.defined_only"},
		{"unspecified", func(c *samplerconfig.Settings) {
			c.HttpBodyCapture = samplerconfig.HttpBodyCapture_HTTP_BODY_CAPTURE_UNSPECIFIED.Enum()
		}, "enum.not_in"},
	} {
		_, err := newSettings(tc.mutate)
		if _, rules := validationError(t, err); !slices.Equal(rules, []string{tc.rule}) {
			t.Errorf("%s: violated rules %v, want [%s]", tc.name, rules, tc.rule)
		}
	}
}

func TestExportPagingDefaultsAndDeleteBatchFallback(t *testing.T) {
	s := fixtureSettings()
	if got := []int{s.ExportPageEntries(), s.ExportPagesPerTurn(), s.ExportCoalesceEntries(), s.HTTPBodyDeleteBatchSize()}; !slices.Equal(got, []int{16, 16, 64, 16}) {
		t.Fatalf("defaults %v", got)
	}
	s.HistoryExportPageEntries, s.HistoryExportPagesPerTurn, s.HistoryExportCoalesceEntries = proto.Int32(64), proto.Int32(4), proto.Int32(96)
	if got := s.HTTPBodyDeleteBatchSize(); got != 64 {
		t.Fatalf("delete batch %d, want the export page size", got)
	}
	s.HttpBodyGcBatchSize = proto.Int32(8)
	if got := []int{s.ExportPageEntries(), s.ExportPagesPerTurn(), s.ExportCoalesceEntries(), s.HTTPBodyDeleteBatchSize()}; !slices.Equal(got, []int{64, 4, 96, 8}) {
		t.Fatalf("configured %v", got)
	}
}

// CLEANUP(added 2026-12-17): drop the legacy form once context_compatibility_groups is reserved.
func TestContextCompatibleRoutes(t *testing.T) {
	for form, set := range map[string]func(*samplerconfig.Settings){
		"legacy": func(c *samplerconfig.Settings) {
			c.ContextCompatibilityGroups = map[string]*structpb.ListValue{"a": routes("left", "right"), "b": routes("other")}
		},
		"route groups": func(c *samplerconfig.Settings) {
			c.ContextCompatibilityRouteGroups = map[string]*samplerconfig.RouteGroup{
				"a": {Routes: []string{"left", "right"}}, "b": {Routes: []string{"other"}},
			}
		},
	} {
		s := fixtureSettings()
		set(s.Settings)
		if got := s.ContextCompatibleRoutes("right"); !slices.Equal(got, []string{"left", "right"}) {
			t.Errorf("%s: routes %v", form, got)
		}
		if got := s.ContextCompatibleRoutes("absent"); got != nil {
			t.Errorf("%s: ungrouped route has group %v", form, got)
		}
	}
}

func TestContextCompatibilityRouteGroupRules(t *testing.T) {
	groups := func(members map[string][]string) func(*samplerconfig.Settings) {
		return func(c *samplerconfig.Settings) {
			other, standard, enumLite := responsesModel(), responsesModel(), responsesModel()
			standard.Responses.Dialect = proto.String("standard")
			enumLite.Responses.Dialect, enumLite.Responses.ApiDialect = nil, samplerconfig.ResponsesDialect_RESPONSES_DIALECT_LITE.Enum()
			c.Models["other"], c.Models["standard"], c.Models["enum-lite"], c.Models["chat"] = other, standard, enumLite, chatModel()
			c.ContextCompatibilityRouteGroups = map[string]*samplerconfig.RouteGroup{}
			for name, routes := range members {
				c.ContextCompatibilityRouteGroups[name] = &samplerconfig.RouteGroup{Routes: routes}
			}
		}
	}
	for _, tc := range []struct {
		name   string
		mutate func(*samplerconfig.Settings)
		rule   string
	}{
		{"one API shape", groups(map[string][]string{"a": {"test-model", "other"}, "b": {"chat"}}), ""},
		{"one dialect in both forms", groups(map[string][]string{"a": {"test-model", "enum-lite"}}), ""},
		{"beside the legacy form", func(c *samplerconfig.Settings) {
			groups(map[string][]string{"a": {"test-model"}})(c)
			c.ContextCompatibilityGroups = map[string]*structpb.ListValue{"b": routes("other")}
		}, "settings.context_groups_form"},
		{"unknown route", groups(map[string][]string{"a": {"unknown"}}), "settings.context_group_routes"},
		{"route in two groups", groups(map[string][]string{"a": {"test-model"}, "b": {"test-model"}}), "settings.context_group_membership"},
		{"group mixes APIs", groups(map[string][]string{"a": {"test-model", "chat"}}), "settings.context_group_shape"},
		{"group mixes Responses dialects", groups(map[string][]string{"a": {"enum-lite", "standard"}}), "settings.context_group_shape"},
		{"group repeats a route", groups(map[string][]string{"a": {"test-model", "test-model"}}), "repeated.unique"},
		{"empty group", groups(map[string][]string{"a": {}}), "repeated.min_items"},
		{"group name untrimmed", groups(map[string][]string{" a": {"test-model"}}), "string.pattern"},
		{"group name empty", groups(map[string][]string{"": {"test-model"}}), "string.pattern"},
	} {
		_, err := newSettings(tc.mutate)
		if tc.rule == "" {
			if err != nil {
				t.Errorf("%s: %v", tc.name, err)
			}
			continue
		}
		if _, rules := validationError(t, err); !slices.Equal(rules, []string{tc.rule}) {
			t.Errorf("%s: violated rules %v, want [%s]", tc.name, rules, tc.rule)
		}
	}
}

func TestReadCredential(t *testing.T) {
	path := filepath.Join(t.TempDir(), "token")
	auth := &samplerconfig.Auth{Type: proto.String(AuthTypeBearer), CredentialFile: proto.String(path)}
	for _, token := range []string{"first-token", "second-token"} {
		if err := os.WriteFile(path, []byte(token+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		got, err := ReadCredential(auth)
		if err != nil || got != token {
			t.Fatalf("credential %q, %v; want the rotated %q", got, err, token)
		}
	}
	if got, err := ReadCredential(&samplerconfig.Auth{Credential: proto.String("inline")}); err != nil || got != "inline" {
		t.Fatalf("inline credential %q, %v", got, err)
	}
	if err := os.WriteFile(path, []byte(" \n"), 0o600); err != nil {
		t.Fatal(err)
	}
	for name, invalid := range map[string]*samplerconfig.Auth{
		"neither":    {},
		"both":       {Credential: proto.String("inline"), CredentialFile: proto.String(path)},
		"empty file": {CredentialFile: proto.String(path)},
		"missing":    {CredentialFile: proto.String(filepath.Join(t.TempDir(), "absent"))},
	} {
		if _, err := ReadCredential(invalid); err == nil {
			t.Errorf("%s: read a credential", name)
		}
	}
}

// CLEANUP(added 2026-12-17): drop the legacy form once Auth.type is reserved.
func TestReadCredentialFromTheMethodForm(t *testing.T) {
	path := filepath.Join(t.TempDir(), "token")
	if err := os.WriteFile(path, []byte("file-token\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	for name, tc := range map[string]struct {
		auth *samplerconfig.Auth
		want string
	}{
		"bearer inline": {&samplerconfig.Auth{Method: &samplerconfig.Auth_Bearer{Bearer: &samplerconfig.BearerAuth{
			Source: &samplerconfig.BearerAuth_Credential{Credential: "inline"},
		}}}, "inline"},
		"Anthropic key file": {&samplerconfig.Auth{Method: &samplerconfig.Auth_AnthropicApiKey{AnthropicApiKey: &samplerconfig.AnthropicApiKeyAuth{
			Source: &samplerconfig.AnthropicApiKeyAuth_CredentialFile{CredentialFile: path},
		}}}, "file-token"},
		"ingress workload token": {&samplerconfig.Auth{Method: &samplerconfig.Auth_AgentplaneIngress{AgentplaneIngress: &samplerconfig.AgentplaneIngressAuth{
			Source: &samplerconfig.AgentplaneIngressAuth_CredentialFile{CredentialFile: path},
		}}}, "file-token"},
	} {
		if got, err := ReadCredential(tc.auth); err != nil || got != tc.want {
			t.Errorf("%s: credential %q, %v; want %q", name, got, err, tc.want)
		}
	}
	if _, err := ReadCredential(&samplerconfig.Auth{Method: &samplerconfig.Auth_AgentplaneIngress{AgentplaneIngress: &samplerconfig.AgentplaneIngressAuth{}}}); err == nil {
		t.Error("read a credential from SVID-only ingress auth")
	}
}

// CLEANUP(added 2026-12-17): drop the legacy form once Auth.type is reserved.
func TestAuthMethodForms(t *testing.T) {
	bearer := func(c *samplerconfig.Settings) *samplerconfig.Auth {
		auth := &samplerconfig.Auth{Method: &samplerconfig.Auth_Bearer{Bearer: &samplerconfig.BearerAuth{
			Source: &samplerconfig.BearerAuth_CredentialFile{CredentialFile: "/fixture/token"},
		}}}
		c.Connections["provider"].Auth = auth
		return auth
	}
	anthropicKey := func(c *samplerconfig.Settings) *samplerconfig.Auth {
		auth := &samplerconfig.Auth{Method: &samplerconfig.Auth_AnthropicApiKey{AnthropicApiKey: &samplerconfig.AnthropicApiKeyAuth{
			Source: &samplerconfig.AnthropicApiKeyAuth_Credential{Credential: "test-anthropic-key"},
		}}}
		c.Connections["anthropic"].Auth = auth
		return auth
	}
	// ingress uses the central Sampler SVID, like ingressConnection.
	ingress := func(c *samplerconfig.Settings) *samplerconfig.AgentplaneIngressAuth {
		method := &samplerconfig.AgentplaneIngressAuth{}
		connection := ingressConnection(c)
		connection.Auth = &samplerconfig.Auth{Method: &samplerconfig.Auth_AgentplaneIngress{AgentplaneIngress: method}}
		return method
	}
	for _, tc := range []struct {
		name     string
		mutate   func(*samplerconfig.Settings)
		authType string // of the "provider" connection, or "anthropic" for AuthTypeAnthropicAPIKey
		rules    []string
	}{
		{"bearer", func(c *samplerconfig.Settings) { bearer(c) }, AuthTypeBearer, nil},
		{"Anthropic API key", func(c *samplerconfig.Settings) {
			c.Models["claude"] = anthropicModel()
			anthropicKey(c)
		}, AuthTypeAnthropicAPIKey, nil},
		{"ingress over the service SVID", func(c *samplerconfig.Settings) { ingress(c) }, AuthTypeAgentplaneIngress, nil},
		{"ingress with a workload token", func(c *samplerconfig.Settings) {
			ingress(c).Source = &samplerconfig.AgentplaneIngressAuth_CredentialFile{CredentialFile: "/fixture/token"}
			c.Connections["provider"].Tls = nil
		}, AuthTypeAgentplaneIngress, nil},

		{"no method", func(c *samplerconfig.Settings) { c.Connections["provider"].Auth = &samplerconfig.Auth{} }, "", []string{"settings.model_auth", "auth.method"}},
		// The legacy credential rule also sees a type without its credential.
		{"method beside type", func(c *samplerconfig.Settings) { bearer(c).Type = proto.String(AuthTypeBearer) }, "", []string{"connection.credential", "auth.method"}},
		{"method beside a legacy credential", func(c *samplerconfig.Settings) {
			bearer(c).Credential = proto.String("test-credential")
		}, "", []string{"auth.legacy_credential"}},
		{"bearer without a credential", func(c *samplerconfig.Settings) {
			bearer(c).GetBearer().Source = nil
		}, "", []string{"required"}},
		{"SVID on bearer auth", func(c *samplerconfig.Settings) {
			bearer(c)
			c.Connections["provider"].Tls = svid(peertls.LLMIngressURI)
		}, "", []string{"connection.service_svid"}},
		{"ingress wrong server", func(c *samplerconfig.Settings) {
			ingress(c)
			c.Connections["provider"].Tls.ServerUri = proto.String(peertls.HistoryIngressURI)
		}, "", []string{"connection.ingress_server"}},
		{"ingress without caller", func(c *samplerconfig.Settings) {
			ingress(c)
			c.Connections["provider"].Tls = nil
		}, "", []string{"connection.ingress_caller"}},
		{"ingress mixed credentials", func(c *samplerconfig.Settings) {
			ingress(c).Source = &samplerconfig.AgentplaneIngressAuth_Credential{Credential: "test-token"}
		}, "", []string{"connection.ingress_caller"}},
		{"Responses route on an Anthropic key", func(c *samplerconfig.Settings) {
			anthropicKey(c)
			c.Models["test-model"].Connection = proto.String("anthropic")
		}, "", []string{"settings.model_auth"}},
		{"Anthropic route on bearer auth", func(c *samplerconfig.Settings) {
			c.Models["claude"] = anthropicModel()
			c.Models["claude"].Connection = proto.String("provider")
			bearer(c)
		}, "", []string{"settings.model_auth"}},
	} {
		s, err := newSettings(tc.mutate)
		if tc.rules != nil {
			if _, rules := validationError(t, err); !slices.Equal(rules, tc.rules) {
				t.Errorf("%s: violated rules %v, want %v", tc.name, rules, tc.rules)
			}
			continue
		}
		if err != nil {
			t.Errorf("%s: %v", tc.name, err)
			continue
		}
		connection := "provider"
		if tc.authType == AuthTypeAnthropicAPIKey {
			connection = "anthropic"
		}
		if got := AuthType(s.Connections[connection].GetAuth()); got != tc.authType {
			t.Errorf("%s: auth type %q, want %q", tc.name, got, tc.authType)
		}
	}
	if got := AuthType(fixtureConfig().Connections["anthropic"].GetAuth()); got != AuthTypeAnthropicAPIKey {
		t.Errorf("legacy auth type %q", got)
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
	clients := NewProviderClients(map[string]*samplerconfig.Connection{"provider": {BaseUrl: proto.String(server.URL)}})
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

func TestLoadSettingsReadsTheFileAndTheDatabaseURLEnvironment(t *testing.T) {
	config := fixtureConfig()
	config.DatabaseUrl = nil
	encoded, err := protojson.MarshalOptions{UseProtoNames: true}.Marshal(config)
	if err != nil {
		t.Fatal(err)
	}
	var document map[string]any
	if err := json.Unmarshal(encoded, &document); err != nil {
		t.Fatal(err)
	}
	document["future_setting"] = map[string]any{"mode": "newer"}
	encoded, err = json.Marshal(document)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "settings.json")
	if err := os.WriteFile(path, encoded, 0o600); err != nil {
		t.Fatal(err)
	}

	t.Run("without database_url", func(t *testing.T) {
		_, err := LoadSettings(path)
		fields, rules := validationError(t, err)
		if !slices.Contains(fields, "database_url") || !slices.Contains(rules, "required") {
			t.Fatalf("fields %v rules %v, want database_url required", fields, rules)
		}
	})
	t.Run("from the environment", func(t *testing.T) {
		want := "postgresql://rotated-user:rotated-password@database.invalid/sampler"
		t.Setenv(databaseURLEnv, want)
		got, err := LoadSettings(path)
		if err != nil {
			t.Fatal(err)
		}
		if got.GetDatabaseUrl() != want || got.GetHealthListen() != ":8081" || !proto.Equal(got.GetModels()["test-model"], responsesModel()) {
			t.Fatalf("loaded %v", got.Settings)
		}
		// The fixture file has no keep_http_bodies_after_export key; config.proto's default keeps bodies.
		if got.KeepHttpBodiesAfterExport != nil || !got.GetKeepHttpBodiesAfterExport() {
			t.Fatalf("keep_http_bodies_after_export present=%v value=%v", got.KeepHttpBodiesAfterExport != nil, got.GetKeepHttpBodiesAfterExport())
		}
	})
}

// CLEANUP(added 2026-12-16): drop the legacy form once the bare-number duration fields are removed.
func TestDurationSettingsReadEitherFormButNotBoth(t *testing.T) {
	releaseBodies := func(s Settings) time.Duration {
		s.HistoryTarget, s.HttpBodyCapture = proto.String("history.fixture.invalid:8080"), samplerconfig.HttpBodyCapture_HTTP_BODY_CAPTURE_RELEASE_AFTER_EXPORT.Enum()
		return s.HTTPBodyGCInterval()
	}
	turnTimeout := func(s Settings) time.Duration {
		timeout, _ := s.TurnTimeout()
		return timeout
	}
	routeHeader := func(s Settings) time.Duration { return s.ProviderResponseHeaderTimeout(s.Models["test-model"]) }
	for _, tc := range []struct {
		legacy, duration string
		unit, want       time.Duration
		invalid          time.Duration
		rule             string
		read             func(Settings) time.Duration
	}{
		{"http_body_gc_interval_s", "http_body_gc_interval", time.Second, 7 * time.Second, 0, "duration.gte_lte", releaseBodies},
		{"history_export_coalesce_window_ms", "history_export_coalesce_window", time.Millisecond, 450 * time.Millisecond, 2 * time.Second, "duration.gte_lte", Settings.ExportCoalesceWindow},
		{"provider_response_header_timeout_seconds", "provider_response_header_timeout", time.Second, 7 * time.Second, 0, "duration.gt", func(s Settings) time.Duration { return s.ProviderResponseHeaderTimeout(nil) }},
		{"provider_idle_timeout_seconds", "provider_idle_timeout", time.Second, 7 * time.Second, 0, "duration.gt", Settings.ProviderIdleTimeout},
		{"provider_progress_lease_coalescing_seconds", "provider_progress_lease_coalescing", time.Second, 7 * time.Second, 0, "duration.gt", Settings.ProviderProgressLeaseCoalescing},
		{"provider_retry_initial_backoff_seconds", "provider_retry_initial_backoff", time.Second, 7 * time.Second, 0, "duration.gt", Settings.ProviderRetryInitialBackoff},
		{"provider_retry_max_backoff_seconds", "provider_retry_max_backoff", time.Second, 7 * time.Second, 0, "duration.gt", Settings.ProviderRetryMaxBackoff},
		{"provider_retry_window_seconds", "provider_retry_window", time.Second, 7 * time.Second, -time.Second, "duration.gte", Settings.ProviderRetryWindow},
		{"turn_timeout_seconds", "turn_timeout", time.Second, 7 * time.Second, 0, "duration.gt", turnTimeout},
		{"setup_timeout_seconds", "setup_timeout", time.Second, 7 * time.Second, 0, "duration.gt", Settings.SetupTimeout},
		{"rpc_timeout_seconds", "rpc_timeout", time.Second, 7 * time.Second, 0, "duration.gt", Settings.RPCTimeout},
		{"effect_journal_timeout_seconds", "effect_journal_timeout", time.Second, 7 * time.Second, 0, "duration.gt", Settings.EffectJournalTimeout},
		{"database_operation_timeout_seconds", "database_operation_timeout", time.Second, 7 * time.Second, 0, "duration.gt", Settings.DatabaseOperationTimeout},
		{"executor_cleanup_timeout_seconds", "executor_cleanup_timeout", time.Second, 7 * time.Second, 0, "duration.gt", Settings.ExecutorCleanupTimeout},
		{"interrupt_cleanup_timeout_seconds", "interrupt_cleanup_timeout", time.Second, 7 * time.Second, 0, "duration.gt", Settings.InterruptCleanupTimeout},
		{"history_export_timeout_seconds", "history_export_timeout", time.Second, 7 * time.Second, 0, "duration.gt", Settings.HistoryExportTimeout},
		{"code_mode_observation_timeout_seconds", "code_mode_observation_timeout", time.Second, 7 * time.Second, 0, "duration.gt", Settings.CodeModeObservationTimeout},
		{"executor_initialize_timeout_seconds", "executor_initialize_timeout", time.Second, 7 * time.Second, 0, "duration.gt", Settings.ExecutorInitializeTimeout},
		{"executor_reconnect_timeout_seconds", "executor_reconnect_timeout", time.Second, 7 * time.Second, 0, "duration.gt", Settings.ExecutorReconnectTimeout},
		{"shutdown_drain_seconds", "shutdown_drain", time.Second, 7 * time.Second, 0, "duration.gt", Settings.ShutdownDrainTimeout},
		{"shutdown_budget_seconds", "shutdown_budget", time.Second, 60 * time.Second, 0, "duration.gt", Settings.ShutdownBudgetTimeout},
		{"lease_seconds", "lease", time.Second, 45 * time.Second, 30 * time.Second, "duration.gt", Settings.Lease},
		{"models.response_header_timeout_seconds", "models.response_header_timeout", time.Second, 7 * time.Second, 0, "duration.gt", routeHeader},
	} {
		t.Run(tc.duration, func(t *testing.T) {
			// set clears both forms on the message that holds them, then sets those given.
			set := func(legacy *int32, duration *time.Duration) func(*samplerconfig.Settings) {
				return func(c *samplerconfig.Settings) {
					message, legacyName, durationName := c.ProtoReflect(), tc.legacy, tc.duration
					if route, ok := strings.CutPrefix(legacyName, "models."); ok {
						message, legacyName, durationName = c.Models["test-model"].ProtoReflect(), route, strings.TrimPrefix(durationName, "models.")
					}
					fields := message.Descriptor().Fields()
					legacyField, durationField := fields.ByName(protoreflect.Name(legacyName)), fields.ByName(protoreflect.Name(durationName))
					message.Clear(legacyField)
					message.Clear(durationField)
					if legacy != nil {
						message.Set(legacyField, protoreflect.ValueOfInt32(*legacy))
					}
					if duration != nil {
						message.Set(durationField, protoreflect.ValueOfMessage(durationpb.New(*duration).ProtoReflect()))
					}
				}
			}
			units := int32(tc.want / tc.unit)
			for form, mutate := range map[string]func(*samplerconfig.Settings){
				"legacy": set(&units, nil), "duration": set(nil, &tc.want),
			} {
				s, err := newSettings(mutate)
				if err != nil {
					t.Fatalf("%s form: %v", form, err)
				}
				if got := tc.read(s); got != tc.want {
					t.Errorf("%s form read as %s, want %s", form, got, tc.want)
				}
			}
			for _, refused := range []struct {
				mutate func(*samplerconfig.Settings)
				rule   string
			}{{set(&units, &tc.want), "message.oneof"}, {set(nil, &tc.invalid), tc.rule}} {
				_, err := newSettings(refused.mutate)
				if _, rules := validationError(t, err); !slices.Contains(rules, refused.rule) {
					t.Errorf("violated rules %v, want %s", rules, refused.rule)
				}
			}
		})
	}
	_, err := newSettings(func(c *samplerconfig.Settings) { c.RpcTimeoutSeconds = nil })
	if _, rules := validationError(t, err); !slices.Equal(rules, []string{"message.oneof"}) {
		t.Errorf("settings without an RPC timeout violated %v, want [message.oneof]", rules)
	}
}

// CLEANUP(added 2026-12-17): drop the legacy forms once the deprecated strings are reserved.
func TestEnumSettingsReadEitherFormButNotBoth(t *testing.T) {
	route := func(c *samplerconfig.Settings) *samplerconfig.Model { return c.Models["test-model"] }
	chat := func(c *samplerconfig.Settings) *samplerconfig.ChatCompactionReplacement {
		if c.Models["test-model"].GetChatCompaction() == nil {
			c.Models["test-model"] = chatModel()
		}
		return c.Models["test-model"].GetChatCompaction().GetReplacement()
	}
	for _, tc := range []struct {
		name         string
		legacy, enum func(*samplerconfig.Settings)
		clear        func(*samplerconfig.Settings)
		undefined    func(*samplerconfig.Settings)
		unspecified  func(*samplerconfig.Settings)
		read         func(*samplerconfig.Model) string
		want         string
	}{
		{
			name:   "exec_tool_encoding",
			legacy: func(c *samplerconfig.Settings) { route(c).ExecEncoding = proto.String("json") },
			enum: func(c *samplerconfig.Settings) {
				route(c).ExecToolEncoding = samplerconfig.ExecEncoding_EXEC_ENCODING_JSON.Enum()
			},
			clear:     func(c *samplerconfig.Settings) { route(c).ExecEncoding = nil },
			undefined: func(c *samplerconfig.Settings) { route(c).ExecToolEncoding = samplerconfig.ExecEncoding(99).Enum() },
			unspecified: func(c *samplerconfig.Settings) {
				route(c).ExecToolEncoding = samplerconfig.ExecEncoding_EXEC_ENCODING_UNSPECIFIED.Enum()
			},
			read: func(m *samplerconfig.Model) string { return string(ExecEncoding(m)) },
			want: "json",
		},
		{
			name:   "api_dialect",
			legacy: func(c *samplerconfig.Settings) { route(c).Responses.Dialect = proto.String("standard") },
			enum: func(c *samplerconfig.Settings) {
				route(c).Responses.ApiDialect = samplerconfig.ResponsesDialect_RESPONSES_DIALECT_STANDARD.Enum()
			},
			clear: func(c *samplerconfig.Settings) { route(c).Responses.Dialect = nil },
			undefined: func(c *samplerconfig.Settings) {
				route(c).Responses.ApiDialect = samplerconfig.ResponsesDialect(99).Enum()
			},
			unspecified: func(c *samplerconfig.Settings) {
				route(c).Responses.ApiDialect = samplerconfig.ResponsesDialect_RESPONSES_DIALECT_UNSPECIFIED.Enum()
			},
			read: func(m *samplerconfig.Model) string { return string(Dialect(m)) },
			want: "standard",
		},
		{
			name:   "message_role",
			legacy: func(c *samplerconfig.Settings) { chat(c).Role = proto.String("assistant") },
			enum: func(c *samplerconfig.Settings) {
				chat(c).MessageRole = samplerconfig.ChatRole_CHAT_ROLE_ASSISTANT.Enum()
			},
			clear:     func(c *samplerconfig.Settings) { chat(c).Role = nil },
			undefined: func(c *samplerconfig.Settings) { chat(c).MessageRole = samplerconfig.ChatRole(99).Enum() },
			unspecified: func(c *samplerconfig.Settings) {
				chat(c).MessageRole = samplerconfig.ChatRole_CHAT_ROLE_UNSPECIFIED.Enum()
			},
			read: func(m *samplerconfig.Model) string {
				return string(chatcompletions.ReplacementRole(m.GetChatCompaction().GetReplacement()))
			},
			want: "assistant",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			then := func(steps ...func(*samplerconfig.Settings)) func(*samplerconfig.Settings) {
				return func(c *samplerconfig.Settings) {
					for _, step := range steps {
						step(c)
					}
				}
			}
			for form, mutate := range map[string]func(*samplerconfig.Settings){
				"legacy": tc.legacy, "enum": then(tc.clear, tc.enum),
			} {
				s, err := newSettings(mutate)
				if err != nil {
					t.Fatalf("%s form: %v", form, err)
				}
				if got := tc.read(s.Models["test-model"]); got != tc.want {
					t.Errorf("%s form read as %q, want %q", form, got, tc.want)
				}
			}
			for _, refused := range []struct {
				mutate func(*samplerconfig.Settings)
				rule   string
			}{
				{tc.enum, "message.oneof"},
				{tc.clear, "message.oneof"},
				{then(tc.clear, tc.undefined), "enum.defined_only"},
				{then(tc.clear, tc.unspecified), "enum.not_in"},
			} {
				_, err := newSettings(refused.mutate)
				if _, rules := validationError(t, err); !slices.Equal(rules, []string{refused.rule}) {
					t.Errorf("violated rules %v, want [%s]", rules, refused.rule)
				}
			}
		})
	}
}

// CLEANUP(added 2026-12-17): drop the legacy form once AnthropicThinking.type is reserved.
func TestAnthropicThinkingModeRules(t *testing.T) {
	adaptive := func(binding *samplerconfig.AnthropicBlockBinding) *samplerconfig.AnthropicThinking {
		return &samplerconfig.AnthropicThinking{Mode: &samplerconfig.AnthropicThinking_Adaptive{Adaptive: &samplerconfig.AnthropicAdaptiveThinking{BlockBinding: binding}}}
	}
	disabled := func() *samplerconfig.AnthropicThinking {
		return &samplerconfig.AnthropicThinking{Mode: &samplerconfig.AnthropicThinking_Disabled{Disabled: &samplerconfig.AnthropicDisabledThinking{}}}
	}
	enabled := func(budget *int32) *samplerconfig.AnthropicThinking {
		return &samplerconfig.AnthropicThinking{Mode: &samplerconfig.AnthropicThinking_Enabled{Enabled: &samplerconfig.AnthropicEnabledThinking{BudgetTokens: budget}}}
	}
	for _, tc := range []struct {
		name   string
		mutate func(*samplerconfig.AnthropicMessages)
		rules  []string
	}{
		{"adaptive with block binding", func(m *samplerconfig.AnthropicMessages) {
			m.Thinking = adaptive(&samplerconfig.AnthropicBlockBinding{PrefixMismatchBehavior: proto.String("error")})
		}, nil},
		{"per-message effort with adaptive", func(m *samplerconfig.AnthropicMessages) {
			m.Thinking, m.PerMessageEffort = adaptive(nil), proto.Bool(true)
		}, nil},
		{"disabled", func(m *samplerconfig.AnthropicMessages) { m.Thinking = disabled() }, nil},
		{"enabled", func(m *samplerconfig.AnthropicMessages) { m.Thinking = enabled(proto.Int32(2048)) }, nil},
		{"no mode", func(m *samplerconfig.AnthropicMessages) { m.Thinking = &samplerconfig.AnthropicThinking{} }, []string{"anthropic_thinking.mode"}},
		{"mode beside type", func(m *samplerconfig.AnthropicMessages) {
			m.Thinking = disabled()
			m.Thinking.Type = proto.String("disabled")
		}, []string{"anthropic_thinking.mode"}},
		{"mode beside legacy budget", func(m *samplerconfig.AnthropicMessages) {
			m.Thinking = enabled(proto.Int32(2048))
			m.Thinking.BudgetTokens = proto.Int32(2048)
		}, []string{"anthropic_thinking.budget_tokens"}},
		{"mode beside legacy block binding", func(m *samplerconfig.AnthropicMessages) {
			m.Thinking = adaptive(nil)
			m.Thinking.BlockBinding = &samplerconfig.AnthropicBlockBinding{PrefixMismatchBehavior: proto.String("error")}
		}, []string{"anthropic_messages.block_binding"}},
		{"enabled without budget", func(m *samplerconfig.AnthropicMessages) { m.Thinking = enabled(nil) }, []string{"required"}},
		{"enabled budget at the output limit", func(m *samplerconfig.AnthropicMessages) { m.Thinking = enabled(proto.Int32(4096)) }, []string{"anthropic_messages.thinking_budget"}},
		{"per-message effort with disabled", func(m *samplerconfig.AnthropicMessages) {
			m.Thinking, m.PerMessageEffort = disabled(), proto.Bool(true)
		}, []string{"anthropic_messages.per_message_effort"}},
	} {
		_, err := newSettings(func(c *samplerconfig.Settings) {
			c.Models["claude"] = anthropicModel()
			tc.mutate(c.Models["claude"].AnthropicMessages)
		})
		if tc.rules == nil {
			if err != nil {
				t.Errorf("%s: %v", tc.name, err)
			}
			continue
		}
		if _, rules := validationError(t, err); !slices.Equal(rules, tc.rules) {
			t.Errorf("%s: violated rules %v, want %v", tc.name, rules, tc.rules)
		}
	}
}

func TestModelRulesReadTheEnumForms(t *testing.T) {
	for _, tc := range []struct {
		name   string
		mutate func(*samplerconfig.Model)
		rule   string
	}{
		{"freeform Anthropic", func(m *samplerconfig.Model) {
			*m = *anthropicModel()
			m.ExecEncoding, m.ExecToolEncoding = nil, samplerconfig.ExecEncoding_EXEC_ENCODING_FREEFORM.Enum()
		}, "model.json_exec_encoding"},
		{"JSON Anthropic", func(m *samplerconfig.Model) {
			*m = *anthropicModel()
			m.ExecEncoding, m.ExecToolEncoding = nil, samplerconfig.ExecEncoding_EXEC_ENCODING_JSON.Enum()
		}, ""},
		{"standard dialect compaction", func(m *samplerconfig.Model) {
			m.AutoCompactTokens = proto.Int32(1000)
			m.Responses.Dialect, m.Responses.ApiDialect = nil, samplerconfig.ResponsesDialect_RESPONSES_DIALECT_STANDARD.Enum()
		}, "model.auto_compact_tokens"},
		{"lite dialect compaction", func(m *samplerconfig.Model) {
			m.AutoCompactTokens = proto.Int32(1000)
			m.Responses.Dialect, m.Responses.ApiDialect = nil, samplerconfig.ResponsesDialect_RESPONSES_DIALECT_LITE.Enum()
		}, ""},
	} {
		_, err := newSettings(func(c *samplerconfig.Settings) { tc.mutate(c.Models["test-model"]) })
		if tc.rule == "" {
			if err != nil {
				t.Errorf("%s: %v", tc.name, err)
			}
			continue
		}
		if _, rules := validationError(t, err); !slices.Equal(rules, []string{tc.rule}) {
			t.Errorf("%s: violated rules %v, want [%s]", tc.name, rules, tc.rule)
		}
	}
}

func TestDurationSettingsDecodeFromTheFile(t *testing.T) {
	config := fixtureConfig()
	config.RpcTimeoutSeconds, config.LeaseSeconds = nil, nil
	encoded, err := protojson.MarshalOptions{UseProtoNames: true}.Marshal(config)
	if err != nil {
		t.Fatal(err)
	}
	var document map[string]any
	if err := json.Unmarshal(encoded, &document); err != nil {
		t.Fatal(err)
	}
	document["rpc_timeout"], document["lease"] = "1.5s", "45s"
	document["models"].(map[string]any)["test-model"].(map[string]any)["response_header_timeout"] = "90s"
	encoded, err = json.Marshal(document)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "settings.json")
	if err := os.WriteFile(path, encoded, 0o600); err != nil {
		t.Fatal(err)
	}
	s, err := LoadSettings(path)
	if err != nil {
		t.Fatal(err)
	}
	if s.RPCTimeout() != 1500*time.Millisecond || s.Lease() != 45*time.Second || s.ProviderResponseHeaderTimeout(s.Models["test-model"]) != 90*time.Second {
		t.Fatalf("rpc timeout %s, lease %s, route header timeout %s", s.RPCTimeout(), s.Lease(), s.ProviderResponseHeaderTimeout(s.Models["test-model"]))
	}
}
