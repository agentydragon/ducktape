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

	"github.com/agentydragon/ducktape/agentplane/code_mode/codemodepb"
	"github.com/agentydragon/ducktape/agentplane/history_service/historyconfig"
	"github.com/agentydragon/ducktape/agentplane/net/peertls"
	"github.com/agentydragon/ducktape/agentplane/net/peertls/peertlsconfig"
	backoffpb "github.com/agentydragon/ducktape/agentplane/proto/backoff"
	"github.com/agentydragon/ducktape/agentplane/sampler/internal/testsupport"
	"github.com/agentydragon/ducktape/agentplane/sampler/samplerconfig"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/durationpb"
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

func svid(server string) *peertlsconfig.ClientTLS {
	return &peertlsconfig.ClientTLS{
		CaFile: proto.String("/fixture/ca.pem"), ServerUri: proto.String(server),
		CertFile: proto.String("/fixture/svid/tls.crt"), KeyFile: proto.String("/fixture/svid/tls.key"), ClientUri: proto.String(peertls.CentralSamplerURI),
	}
}

func useIdentityExecutor(c *samplerconfig.Settings) *samplerconfig.IdentityExecutor {
	c.Executor = &samplerconfig.Settings_IdentityExecutor{IdentityExecutor: &samplerconfig.IdentityExecutor{Target: proto.String("test-environments.fixture.invalid:8080"), Tls: svid(peertls.SessionDispatcherURI)}}
	return c.GetIdentityExecutor()
}

func ingressConnection(c *samplerconfig.Settings) *samplerconfig.Connection {
	connection := c.Connections["provider"]
	connection.Auth = testsupport.AgentplaneIngressAuth()
	connection.Tls = svid(peertls.LLMIngressURI)
	return connection
}

func TestSettingsAcceptSupportedConfigurations(t *testing.T) {
	for name, mutate := range map[string]func(*samplerconfig.Settings){
		"fixture":                       func(*samplerconfig.Settings) {},
		"Executor through Environments": func(c *samplerconfig.Settings) { useIdentityExecutor(c) },
		"History and Executor over the central Sampler SVID": func(c *samplerconfig.Settings) {
			useIdentityExecutor(c)
			c.HistoryTarget = proto.String("history.fixture.invalid:8080")
			c.HistoryTls = svid(peertls.HistoryIngressURI)
		},
		"ingress over the central Sampler SVID": func(c *samplerconfig.Settings) { ingressConnection(c) },
		"Anthropic route":                       func(c *samplerconfig.Settings) { c.Models["claude"] = anthropicModel() },
		"chat route":                            func(c *samplerconfig.Settings) { c.Models["chat"] = chatModel() },
		"Actions over files": func(c *samplerconfig.Settings) {
			c.Actions = &samplerconfig.Actions{Target: proto.String("actions.fixture.invalid:8081"), Tls: &peertlsconfig.TLS{
				CertFile: proto.String("/fixture/svid/cert.pem"), KeyFile: proto.String("/fixture/svid/key.pem"), CaFile: proto.String("/fixture/svid/bundle.pem"),
			}}
		},
		"Actions over the Workload API": func(c *samplerconfig.Settings) {
			c.Actions = &samplerconfig.Actions{Target: proto.String("actions.fixture.invalid:8081"), Tls: &peertlsconfig.TLS{WorkloadApiSocket: proto.String("unix:///fixture/api.sock")}}
		},
		"context group of one API shape": func(c *samplerconfig.Settings) {
			other := testsupport.ResponsesModel()
			other.ProviderModel = proto.String("other-model")
			c.Models["other"] = other
			c.ContextCompatibilityRouteGroups = map[string]*samplerconfig.RouteGroup{"fixture": {Routes: []string{"test-model", "other"}}}
		},
		"automatic compaction on lite Responses": func(c *samplerconfig.Settings) { c.Models["test-model"].AutoCompactTokens = proto.Int32(250) },
		"continuation over a WebSocket without store": func(c *samplerconfig.Settings) {
			c.Models["test-model"].Responses.Continuation = samplerconfig.ResponsesContinuation_RESPONSES_CONTINUATION_PREVIOUS_RESPONSE.Enum()
			c.Models["test-model"].Responses.Transport = samplerconfig.ResponsesTransport_RESPONSES_TRANSPORT_WEBSOCKET.Enum()
		},
		"lease that outlasts a renewal": func(c *samplerconfig.Settings) {
			c.RpcTimeout, c.Lease = durationpb.New(10*time.Second), durationpb.New(16*time.Second)
		},
		"bounds": func(c *samplerconfig.Settings) {
			c.ProviderBatchEvents, c.ProviderReadBufferBytes = proto.Int32(4096), proto.Int32(1048576)
			c.ProviderAttemptBudget = proto.Int32(16)
			c.ShutdownDrainTimeout = durationpb.New(40 * time.Second)
		},
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := newSettings(mutate); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestDirectCallerMapRejectsUnknownOrUnservedRPCs(t *testing.T) {
	const caller = "spiffe://agentplane/system-test-runtime-proxy-reader"
	const create = "/agentplane.harness_host.HarnessHost/CreateSession"
	for _, tc := range []struct{ name, method string }{
		{name: "unknown", method: create + "Typo"},
		{name: "unserved by Sampler", method: strings.TrimSuffix(create, "CreateSession") + "RestoreHandoff"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := newSettings(func(c *samplerconfig.Settings) {
				c.ServiceCallerMethods = &samplerconfig.ServiceCallerMethods{
					Callers: map[string]*samplerconfig.ServiceCallerMethods_Grant{
						caller: {Methods: []string{tc.method}},
					},
				}
			})
			if fields, _ := validationError(t, err); !slices.Contains(fields, "service_caller_methods") {
				t.Fatalf("wrong validation field: %v", err)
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
		{"empty platform guide", func(c *samplerconfig.Settings) { c.PlatformInstructions = proto.String(" \n\t") }, "platform_instructions", "string.pattern"},
		{"empty health listener", func(c *samplerconfig.Settings) { c.HealthListen = proto.String("") }, "health_listen", "string.pattern"},
		{"missing TLS listener", func(c *samplerconfig.Settings) { c.Rpc = nil }, "rpc", "required"},
		{"rpc without spiffe", func(c *samplerconfig.Settings) { c.Rpc.Spiffe = nil }, "rpc.spiffe", "required"},
		{"relative listener certificate", func(c *samplerconfig.Settings) { c.Rpc.Tls.CertFile = proto.String("relative.pem") }, "rpc.tls.cert_file", "string.prefix"},
		{"no connections", func(c *samplerconfig.Settings) { c.Connections = nil }, "connections", "map.min_pairs"},
		{"no models", func(c *samplerconfig.Settings) { c.Models = nil }, "models", "map.min_pairs"},
		{"missing pool", func(c *samplerconfig.Settings) { c.DatabasePool = nil }, "database_pool", "required"},
		{"no capacity", func(c *samplerconfig.Settings) { c.MaxLiveSessions = proto.Int32(0) }, "max_live_sessions", "int32.gt"},
		{"zero lease", func(c *samplerconfig.Settings) { c.Lease = durationpb.New(0) }, "lease", "duration.gt"},
		{"zero turn timeout", func(c *samplerconfig.Settings) { c.TurnTimeout = durationpb.New(0) }, "turn_timeout", "duration.gt"},
		{"zero reconnect timeout", func(c *samplerconfig.Settings) { c.ExecutorReconnectTimeout = durationpb.New(0) }, "executor_reconnect_timeout", "duration.gt"},
		{"negative retry window", func(c *samplerconfig.Settings) { c.ProviderRetryWindow = durationpb.New(-time.Second) }, "provider_retry_window", "duration.gte"},
		{"attempt budget", func(c *samplerconfig.Settings) { c.ProviderAttemptBudget = proto.Int32(17) }, "provider_attempt_budget", "int32.gte_lte"},
		{"batch events", func(c *samplerconfig.Settings) { c.ProviderBatchEvents = proto.Int32(4097) }, "provider_batch_events", "int32.gte_lte"},
		{"read buffer", func(c *samplerconfig.Settings) { c.ProviderReadBufferBytes = proto.Int32(15) }, "provider_read_buffer_bytes", "int32.gte_lte"},
		{"export page", func(c *samplerconfig.Settings) { c.HistoryExportPageEntries = proto.Int32(0) }, "history_export_page_entries", "int32.gte_lte"},
		{"coalesce window", func(c *samplerconfig.Settings) {
			c.HistoryExportCoalesceWindow = durationpb.New(1001 * time.Millisecond)
		}, "history_export_coalesce_window", "duration.gte_lte"},
		{"event block level", func(c *samplerconfig.Settings) {
			c.EventBlockProfile = &historyconfig.EventBlockProfile{Level: proto.Int32(5)}
		}, "event_block_profile.level", "int32.gte_lte"},
		{"event block compression", func(c *samplerconfig.Settings) {
			c.EventBlockProfile = &historyconfig.EventBlockProfile{Compression: historyconfig.EventBlockCompression(99).Enum()}
		}, "event_block_profile.compression", "enum.defined_only"},
		{"model header timeout", func(c *samplerconfig.Settings) { c.Models["test-model"].ResponseHeaderTimeout = durationpb.New(0) }, "models.response_header_timeout", "duration.gt"},
		{"unsupported api", func(c *samplerconfig.Settings) { c.Models["test-model"].Api = proto.String("unknown") }, "models.api", "string.in"},
		{"missing dialect", func(c *samplerconfig.Settings) { c.Models["test-model"].Responses.ApiDialect = nil }, "models.responses.api_dialect", "required"},
		{"unspecified dialect", func(c *samplerconfig.Settings) {
			c.Models["test-model"].Responses.ApiDialect = samplerconfig.ResponsesDialect_RESPONSES_DIALECT_UNSPECIFIED.Enum()
		}, "models.responses.api_dialect", "enum.not_in"},
		{"unsupported dialect", func(c *samplerconfig.Settings) {
			c.Models["test-model"].Responses.ApiDialect = samplerconfig.ResponsesDialect(99).Enum()
		}, "models.responses.api_dialect", "enum.defined_only"},
		{"missing exec encoding", func(c *samplerconfig.Settings) { c.Models["test-model"].ExecToolEncoding = nil }, "models.exec_tool_encoding", "required"},
		{"unspecified exec encoding", func(c *samplerconfig.Settings) {
			c.Models["test-model"].ExecToolEncoding = samplerconfig.ExecEncoding_EXEC_ENCODING_UNSPECIFIED.Enum()
		}, "models.exec_tool_encoding", "enum.not_in"},
		{"unsupported exec encoding", func(c *samplerconfig.Settings) {
			c.Models["test-model"].ExecToolEncoding = samplerconfig.ExecEncoding(99).Enum()
		}, "models.exec_tool_encoding", "enum.defined_only"},
		{"no efforts", func(c *samplerconfig.Settings) { c.Models["test-model"].ReasoningEfforts = nil }, "models.reasoning_efforts", "repeated.min_items"},
		{"missing provider model", func(c *samplerconfig.Settings) { c.Models["test-model"].ProviderModel = nil }, "models.provider_model", "required"},
		{"missing base URL", func(c *samplerconfig.Settings) { c.Connections["provider"].BaseUrl = nil }, "connections.base_url", "required"},
		{"prompt cache TTL", func(c *samplerconfig.Settings) {
			c.Models["claude"] = anthropicModel()
			c.Models["claude"].AnthropicMessages.PromptCache.Ttl = proto.String("30m")
		}, "models.anthropic_messages.prompt_cache.ttl", "string.in"},
		{"block binding mode", func(c *samplerconfig.Settings) {
			c.Models["claude"] = anthropicModel()
			c.Models["claude"].AnthropicMessages.Thinking.GetAdaptive().BlockBinding.PrefixMismatchBehavior = proto.String("ignore")
		}, "models.anthropic_messages.thinking.adaptive.block_binding.prefix_mismatch_behavior", "string.in"},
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

		{"shared listener", func(c *samplerconfig.Settings) { c.Rpc.ListenAddress = proto.String(":8081") }, "", "settings.listeners"},
		{"unknown model connection", func(c *samplerconfig.Settings) { c.Models["test-model"].Connection = proto.String("missing") }, "", "settings.model_connection"},
		{"incompatible connection auth", func(c *samplerconfig.Settings) { c.Models["test-model"].Connection = proto.String("anthropic") }, "", "settings.model_auth"},
		{"History TLS without target", func(c *samplerconfig.Settings) { c.HistoryTls = svid(peertls.HistoryIngressURI) }, "", "settings.history_target"},
		{"History target without caller", func(c *samplerconfig.Settings) { c.HistoryTarget = proto.String("history.fixture.invalid:8080") }, "", "settings.history_caller"},
		{"History wrong server", func(c *samplerconfig.Settings) {
			c.HistoryTarget = proto.String("history.fixture.invalid:8080")
			c.HistoryTls = svid(peertls.ActionsURI)
		}, "", "settings.history_server"},
		{"initial backoff above maximum", func(c *samplerconfig.Settings) {
			c.ProviderRetry = &backoffpb.ExponentialBackoff{Initial: durationpb.New(1500 * time.Millisecond), Max: durationpb.New(time.Second)}
		}, "", "exponential_backoff.bounds"},
		{"lease expires during a renewal", func(c *samplerconfig.Settings) {
			c.RpcTimeout, c.Lease = durationpb.New(10*time.Second), durationpb.New(15*time.Second)
		}, "", "settings.lease_renewal"},
		{"drain leaves no cleanup", func(c *samplerconfig.Settings) {
			c.ShutdownDrainTimeout = durationpb.New(40500 * time.Millisecond)
		}, "", "settings.shutdown_cleanup"},

		{"TLS on plain HTTP", func(c *samplerconfig.Settings) {
			ingressConnection(c).BaseUrl = proto.String("http://model.invalid")
		}, "", "connection.tls_https"},
		{"SVID on bearer auth", func(c *samplerconfig.Settings) {
			c.Connections["provider"].Tls = svid(peertls.LLMIngressURI)
		}, "", "connection.service_svid"},
		{"ingress wrong server", func(c *samplerconfig.Settings) {
			ingressConnection(c).Tls.ServerUri = proto.String(peertls.HistoryIngressURI)
		}, "", "connection.ingress_server"},
		{"ingress without caller", func(c *samplerconfig.Settings) { ingressConnection(c).Tls = nil }, "", "connection.ingress_caller"},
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
			c.Models["chat"].ExecToolEncoding = samplerconfig.ExecEncoding_EXEC_ENCODING_FREEFORM.Enum()
		}, "", "model.json_exec_encoding"},
		{"Anthropic default effort", func(c *samplerconfig.Settings) {
			c.Models["claude"] = anthropicModel()
			c.Models["claude"].ReasoningEfforts = []string{""}
		}, "", "model.anthropic_reasoning_efforts"},
		{"continuation without store", func(c *samplerconfig.Settings) {
			c.Models["test-model"].Responses.Continuation = samplerconfig.ResponsesContinuation_RESPONSES_CONTINUATION_PREVIOUS_RESPONSE.Enum()
		}, "", "responses.continuation_store"},
		{"automatic compaction on standard Responses", func(c *samplerconfig.Settings) {
			c.Models["test-model"].Responses.ApiDialect = samplerconfig.ResponsesDialect_RESPONSES_DIALECT_STANDARD.Enum()
			c.Models["test-model"].AutoCompactTokens = proto.Int32(250)
		}, "", "model.auto_compact_tokens"},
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
		return func(c *samplerconfig.Settings) { c.GetInsecureLocaltestDirectExecutor().Target = proto.String(target) }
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
		"direct target hostname":       {directTarget("localhost:4501"), "insecure_localtest_direct_executor.target"},
		"direct target remote":         {directTarget("192.0.2.1:4501"), "insecure_localtest_direct_executor.target"},
		"direct target named port":     {directTarget("127.0.0.1:grpc"), "insecure_localtest_direct_executor.target"},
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
		"provider lease overflows time.Duration": {func(c *samplerconfig.Settings) {
			c.ProviderResponseHeaderTimeout = durationpb.New(math.MaxInt32 * time.Second)
			c.ProviderIdleTimeout = durationpb.New(math.MaxInt32 * time.Second)
			c.RpcTimeout = durationpb.New(math.MaxInt32 * time.Second)
			c.Lease = durationpb.New(2 * math.MaxInt32 * time.Second)
		}, "provider_response_header_timeout,provider_idle_timeout,rpc_timeout,database_operation_timeout"},
		"route header budget overflows time.Duration": {func(c *samplerconfig.Settings) {
			c.Models["test-model"].ResponseHeaderTimeout = durationpb.New(math.MaxInt32 * time.Second)
			c.ProviderIdleTimeout = durationpb.New(math.MaxInt32 * time.Second)
			c.DatabaseOperationTimeout = durationpb.New(math.MaxInt32 * time.Second)
		}, "provider_response_header_timeout,provider_idle_timeout,rpc_timeout,database_operation_timeout"},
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
		ingressConnection(c).Auth = testsupport.AgentplaneIngressAuthFile("/fixture/secret-path")
	})
	var invalid *ValidationError
	if !errors.As(err, &invalid) {
		t.Fatalf("error %v, want *ValidationError", err)
	}
	if strings.Contains(invalid.Field()+invalid.Rule(), "secret-path") {
		t.Fatalf("diagnostic %q/%q carries a configured value", invalid.Field(), invalid.Rule())
	}
}

func TestDurationOverrides(t *testing.T) {
	accessors := func(s Settings) []time.Duration {
		return []time.Duration{
			s.RPCTimeout(), s.Lease(), s.SetupScriptTimeout(), s.EffectJournalTimeout(), s.DatabaseOperationTimeout(),
			s.ExecutorCleanupTimeout(), s.InterruptCleanupTimeout(), s.HistoryExportTimeout(), s.CodeModeMaxYieldTime(),
			s.ExecutorInitializeTimeout(), s.ExecutorReconnectTimeout(), s.ProviderResponseHeaderTimeout(nil), s.ProviderIdleTimeout(),
			s.ProviderProgressLeaseCoalescing(), s.ProviderRetry().Initial, s.ProviderRetry().Max,
			s.ShutdownDrainTimeout(), s.ShutdownBudgetTimeout(), s.ExportCoalesceWindow(),
		}
	}
	unset := fixtureSettings()
	unset.Settings.HistoryExportCoalesceWindow = nil
	if got := unset.ExportCoalesceWindow(); got != 0 {
		t.Fatalf("unset export coalesce window %v, want 0", got)
	}
	configured := fixtureSettings()
	c := configured.Settings
	seconds := func(n time.Duration) *durationpb.Duration { return durationpb.New(n * time.Second) }
	c.RpcTimeout, c.Lease, c.SetupScriptTimeout, c.EffectJournalTimeout = seconds(11), seconds(61), seconds(12), seconds(13)
	c.DatabaseOperationTimeout, c.ExecutorCleanupTimeout, c.InterruptCleanupTimeout = seconds(14), seconds(15), seconds(16)
	c.HistoryExportTimeout, c.CodeModeMaxYieldTime, c.ExecutorInitializeTimeout = seconds(17), seconds(18), seconds(19)
	c.ExecutorReconnectTimeout, c.ProviderResponseHeaderTimeout, c.ProviderIdleTimeout = seconds(20), seconds(21), seconds(22)
	c.ProviderProgressLeaseCoalescing = seconds(23)
	c.ProviderRetry = &backoffpb.ExponentialBackoff{Initial: seconds(2), Max: seconds(24)}
	c.ShutdownDrainTimeout, c.ShutdownBudget, c.HistoryExportCoalesceWindow = seconds(25), seconds(40), durationpb.New(50*time.Millisecond)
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
	s.Settings.DatabaseOperationTimeout = durationpb.New(40 * time.Second)
	route.ResponseHeaderTimeout = durationpb.New(360 * time.Second)
	if got, want := s.ProviderAttemptLease(route), 1080*time.Second; got != want {
		t.Fatalf("route attempt lease %s, want route header + idle + three database intervals %s", got, want)
	}
	if got, want := s.ProviderAttemptLease(testsupport.ResponsesModel()), 840*time.Second; got != want {
		t.Fatalf("other route attempt lease %s, want %s", got, want)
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
		{"empty", &historyconfig.EventBlockProfile{}, 64 << 10, 128, 3},
		{"partial", &historyconfig.EventBlockProfile{TargetBytes: proto.Int32(32 << 10), Level: proto.Int32(2)}, 32 << 10, 128, 2},
		{"explicit entries", &historyconfig.EventBlockProfile{TargetEntries: proto.Int32(96)}, 64 << 10, 96, 3},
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

func TestExecutorRules(t *testing.T) {
	for _, tc := range []struct {
		name   string
		mutate func(*samplerconfig.Settings)
		rules  []string
	}{
		{"no executor", func(c *samplerconfig.Settings) { c.Executor = nil }, []string{"required"}},
		{"Identity Executor on Gateway listener", func(c *samplerconfig.Settings) { useIdentityExecutor(c).Tls = svid(peertls.RuntimeProxyURI) }, []string{"identity_executor.server"}},
		{"Identity Executor with wrong caller", func(c *samplerconfig.Settings) { useIdentityExecutor(c).Tls.ClientUri = proto.String(peertls.AppURI) }, []string{"identity_executor.caller"}},
		{"Identity Executor without TLS", func(c *samplerconfig.Settings) { useIdentityExecutor(c).Tls = nil }, []string{"identity_executor.caller", "identity_executor.server", "required"}},
		{"Identity Executor target placeholder", func(c *samplerconfig.Settings) {
			useIdentityExecutor(c).Target = proto.String("test-environments.{namespace}.svc:8080")
		}, []string{"string.pattern"}},
		{"direct executor without target", func(c *samplerconfig.Settings) {
			c.GetInsecureLocaltestDirectExecutor().Target = nil
		}, []string{"required"}},
	} {
		_, err := newSettings(tc.mutate)
		if _, rules := validationError(t, err); !slices.Equal(rules, tc.rules) {
			t.Errorf("%s: violated rules %v, want %v", tc.name, rules, tc.rules)
		}
	}
}

func TestExportPagingSettings(t *testing.T) {
	s := fixtureSettings()
	if got := []int{s.ExportPageEntries(), s.ExportPagesPerTurn(), s.ExportCoalesceEntries()}; !slices.Equal(got, []int{16, 16, 64}) {
		t.Fatalf("defaults %v", got)
	}
	s.HistoryExportPageEntries, s.HistoryExportPagesPerTurn, s.HistoryExportCoalesceEntries = proto.Int32(64), proto.Int32(4), proto.Int32(96)
	if got := []int{s.ExportPageEntries(), s.ExportPagesPerTurn(), s.ExportCoalesceEntries()}; !slices.Equal(got, []int{64, 4, 96}) {
		t.Fatalf("configured %v", got)
	}
}

func TestContextCompatibleRoutes(t *testing.T) {
	s := fixtureSettings()
	s.ContextCompatibilityRouteGroups = map[string]*samplerconfig.RouteGroup{
		"a": {Routes: []string{"left", "right"}}, "b": {Routes: []string{"other"}},
	}
	if got := s.ContextCompatibleRoutes("right"); !slices.Equal(got, []string{"left", "right"}) {
		t.Errorf("routes %v", got)
	}
	if got := s.ContextCompatibleRoutes("absent"); got != nil {
		t.Errorf("ungrouped route has group %v", got)
	}
}

func TestContextCompatibilityRouteGroupRules(t *testing.T) {
	groups := func(members map[string][]string) func(*samplerconfig.Settings) {
		return func(c *samplerconfig.Settings) {
			other, standard := testsupport.ResponsesModel(), testsupport.ResponsesModel()
			standard.Responses.ApiDialect = samplerconfig.ResponsesDialect_RESPONSES_DIALECT_STANDARD.Enum()
			c.Models["other"], c.Models["standard"], c.Models["chat"] = other, standard, chatModel()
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
		{"unknown route", groups(map[string][]string{"a": {"unknown"}}), "settings.context_group_routes"},
		{"route in two groups", groups(map[string][]string{"a": {"test-model"}, "b": {"test-model"}}), "settings.context_group_membership"},
		{"group mixes APIs", groups(map[string][]string{"a": {"test-model", "chat"}}), "settings.context_group_shape"},
		{"group mixes Responses dialects", groups(map[string][]string{"a": {"test-model", "standard"}}), "settings.context_group_shape"},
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
	auth := testsupport.BearerAuthFile(path)
	for _, token := range []string{"first-token", "second-token"} {
		if err := os.WriteFile(path, []byte(token+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		got, err := ReadCredential(auth)
		if err != nil || got != token {
			t.Fatalf("credential %q, %v; want the rotated %q", got, err, token)
		}
	}
	if got, err := ReadCredential(testsupport.BearerAuth("inline")); err != nil || got != "inline" {
		t.Fatalf("inline credential %q, %v", got, err)
	}
	if err := os.WriteFile(path, []byte(" \n"), 0o600); err != nil {
		t.Fatal(err)
	}
	for name, invalid := range map[string]*samplerconfig.Auth{
		"neither":    {},
		"empty file": testsupport.BearerAuthFile(path),
		"missing":    testsupport.BearerAuthFile(filepath.Join(t.TempDir(), "absent")),
	} {
		if _, err := ReadCredential(invalid); err == nil {
			t.Errorf("%s: read a credential", name)
		}
	}
}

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
		{"Anthropic through ingress over the service SVID", func(c *samplerconfig.Settings) {
			c.Models["claude"] = anthropicModel()
			c.Models["claude"].Connection = proto.String("provider")
			ingress(c)
		}, AuthTypeAgentplaneIngress, nil},
		{"ingress over the service SVID", func(c *samplerconfig.Settings) { ingress(c) }, AuthTypeAgentplaneIngress, nil},
		{"ingress with a workload token", func(c *samplerconfig.Settings) {
			ingress(c).Source = &samplerconfig.AgentplaneIngressAuth_CredentialFile{CredentialFile: "/fixture/token"}
			c.Connections["provider"].Tls = nil
		}, AuthTypeAgentplaneIngress, nil},

		{"no method", func(c *samplerconfig.Settings) { c.Connections["provider"].Auth = &samplerconfig.Auth{} }, "", []string{"settings.model_auth", "required"}},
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

func TestServiceSettingsAcceptLegacyKeysBeforeTheRenderStopsWritingThem(t *testing.T) {
	for _, withLegacyKeys := range []bool{true, false} {
		name := "no_legacy_keys"
		if withLegacyKeys {
			name = "legacy_keys"
		}
		t.Run(name, func(t *testing.T) {
			config := fixtureConfig()
			config.CodeModePoolReader = &samplerconfig.CodeModePoolReaderLimits{
				RecoveryBatch: proto.Int32(4), MaxEventWindow: proto.Int32(8),
			}
			config.CodeModePoolCalls = &samplerconfig.CodeModePoolCallLimits{
				MaxInFlight: proto.Int32(4), RescanInterval: durationpb.New(time.Second),
			}
			config.CodeModeCellLimits = &codemodepb.CellLimits{
				HeapBytes: 16 << 20, ExternalBytes: 1 << 20, RunTime: durationpb.New(time.Minute),
				UnreadOutputBytes: 512, StoreValueBytes: 64, StoreSessionKeys: 4, StoreSessionBytes: 128, CallResultBytes: 512,
			}
			if withLegacyKeys {
				config.CodeModeHost = proto.String("/fixture/unused-host")
				config.CodeModeBackend = samplerconfig.CodeModeBackend_CODE_MODE_BACKEND_POSTGRES_POOL.Enum()
			} else {
				config.CodeModeHost, config.CodeModeBackend = nil, nil
			}
			path := filepath.Join(t.TempDir(), "settings.json")
			write := func(config *samplerconfig.Settings) {
				t.Helper()
				encoded, err := protojson.MarshalOptions{UseProtoNames: true}.Marshal(config)
				if err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(path, encoded, 0o600); err != nil {
					t.Fatal(err)
				}
			}
			write(config)
			if s, err := LoadServiceSettings(path); err != nil || !s.PoolOnly() {
				t.Fatalf("serving settings = %+v, %v; want the pool enabled", s, err)
			}
			var invalid *ValidationError
			config.CodeModeBackend = samplerconfig.CodeModeBackend_CODE_MODE_BACKEND_CODEX_STDIO.Enum()
			write(config)
			if _, err := LoadServiceSettings(path); !errors.As(err, &invalid) || invalid.Field() != "code_mode_backend" {
				t.Fatalf("explicit stdio backend: got %v, want settings validation failure", err)
			}
			config.CodeModeBackend = nil
			config.CodeModePoolCalls = nil
			write(config)
			if _, err := LoadServiceSettings(path); !errors.As(err, &invalid) || !strings.Contains(invalid.Error(), "code_mode_pool_calls") {
				t.Fatalf("missing pool callback limits: got %v, want settings validation failure", err)
			}
		})
	}
}

func TestLoadSettingsReadsTheFile(t *testing.T) {
	config := fixtureConfig()
	encoded, err := protojson.MarshalOptions{UseProtoNames: true}.Marshal(config)
	if err != nil {
		t.Fatal(err)
	}
	var document map[string]any
	if err := json.Unmarshal(encoded, &document); err != nil {
		t.Fatal(err)
	}
	document["environment_namespace"] = "old-deployment"
	document["future_setting"] = map[string]any{"mode": "newer"}
	const retiredCaller = "spiffe://agentplane/system-test-runtime-proxy-reader"
	document["service_callers"] = []string{retiredCaller}
	document["admin_service_callers"] = []string{retiredCaller}
	encoded, err = json.Marshal(document)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "settings.json")
	if err := os.WriteFile(path, encoded, 0o600); err != nil {
		t.Fatal(err)
	}

	got, err := LoadSettings(path)
	if err != nil {
		t.Fatal(err)
	}
	for _, method := range []string{
		"/agentplane.harness_host.HarnessHost/CreateSession",
		"/agentplane.sampler_admin.SamplerAdminService/RecoverSession",
	} {
		if callers := got.ServiceCallersFor(method); len(callers) != 0 {
			t.Fatalf("retired caller settings granted %s to %v", method, callers)
		}
	}
	if got.GetHealthListen() != ":8081" || !proto.Equal(got.Settings, config) {
		t.Fatalf("loaded %v", got.Settings)
	}
}

func TestDatabaseURLComesOnlyFromTheEnvironment(t *testing.T) {
	t.Setenv(DatabaseURLEnv, "")
	if _, err := DatabaseURL(); err == nil || !strings.Contains(err.Error(), DatabaseURLEnv) {
		t.Fatalf("an unset database URL: %v; want an error naming %s", err, DatabaseURLEnv)
	}
	want := "postgresql://test-user:test-password@database.invalid/sampler"
	t.Setenv(DatabaseURLEnv, want)
	if got, err := DatabaseURL(); err != nil || got != want {
		t.Fatalf("DatabaseURL() = %q, %v; want %q", got, err, want)
	}
}

func TestRequiredDurations(t *testing.T) {
	_, err := newSettings(func(c *samplerconfig.Settings) {
		c.RpcTimeout, c.Lease, c.SetupScriptTimeout, c.EffectJournalTimeout, c.DatabaseOperationTimeout = nil, nil, nil, nil, nil
		c.ExecutorCleanupTimeout, c.InterruptCleanupTimeout, c.HistoryExportTimeout, c.CodeModeMaxYieldTime = nil, nil, nil, nil
		c.ExecutorInitializeTimeout, c.ExecutorReconnectTimeout, c.ProviderResponseHeaderTimeout = nil, nil, nil
		c.ProviderIdleTimeout, c.ShutdownDrainTimeout, c.ShutdownBudget = nil, nil, nil
		c.ProviderProgressLeaseCoalescing, c.ProviderRetry, c.ProviderRetryWindow = nil, nil, nil
	})
	fields, _ := validationError(t, err)
	want := []string{
		"rpc_timeout", "lease", "setup_script_timeout", "effect_journal_timeout", "database_operation_timeout",
		"executor_cleanup_timeout", "interrupt_cleanup_timeout", "history_export_timeout", "code_mode_max_yield_time",
		"executor_initialize_timeout", "executor_reconnect_timeout", "provider_response_header_timeout",
		"provider_idle_timeout", "shutdown_drain_timeout", "shutdown_budget",
		"provider_progress_lease_coalescing", "provider_retry", "provider_retry_window",
	}
	slices.Sort(fields)
	slices.Sort(want)
	if !slices.Equal(fields, want) {
		t.Errorf("settings without their timeouts violated %v, want %v", fields, want)
	}
}

func TestChatReplacementRoleRules(t *testing.T) {
	for _, tc := range []struct {
		role *samplerconfig.ChatRole
		rule string
	}{
		{nil, "required"},
		{samplerconfig.ChatRole_CHAT_ROLE_UNSPECIFIED.Enum(), "enum.not_in"},
		{samplerconfig.ChatRole(99).Enum(), "enum.defined_only"},
	} {
		_, err := newSettings(func(c *samplerconfig.Settings) {
			c.Models["test-model"] = chatModel()
			c.Models["test-model"].GetChatCompaction().GetReplacement().MessageRole = tc.role
		})
		if _, rules := validationError(t, err); !slices.Equal(rules, []string{tc.rule}) {
			t.Errorf("message_role %v violated %v, want [%s]", tc.role, rules, tc.rule)
		}
	}
}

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
		{"no mode", func(m *samplerconfig.AnthropicMessages) { m.Thinking = &samplerconfig.AnthropicThinking{} }, []string{"required"}},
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

func TestDurationSettingsDecodeFromTheFile(t *testing.T) {
	config := fixtureConfig()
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

func TestBufferLimits(t *testing.T) {
	configured, err := newSettings(func(c *samplerconfig.Settings) {
		c.BufferLimits.CodeModeJournalQueueEvents = proto.Int32(2)
		c.BufferLimits.ContentWorkingSetBytes = proto.Int32(2048)
		c.BufferLimits.ContentWorkingSetEntries = proto.Int32(5)
	})
	if err != nil {
		t.Fatal(err)
	}
	if got := configured.Buffers(); got != (BufferLimits{JournalQueueEvents: 2, WorkingSetBytes: 2048, WorkingSetEntries: 5}) {
		t.Fatalf("configured limits: %+v", got)
	}
	for _, invalid := range []*int32{nil, proto.Int32(0), proto.Int32(-1), proto.Int32(1 << 30)} {
		for name, mutate := range map[string]func(*samplerconfig.Settings){
			"queue":   func(c *samplerconfig.Settings) { c.BufferLimits.CodeModeJournalQueueEvents = invalid },
			"bytes":   func(c *samplerconfig.Settings) { c.BufferLimits.ContentWorkingSetBytes = invalid },
			"entries": func(c *samplerconfig.Settings) { c.BufferLimits.ContentWorkingSetEntries = invalid },
		} {
			if _, err := newSettings(mutate); err == nil {
				t.Errorf("accepted invalid %s limit: %v", name, invalid)
			}
		}
	}
}

func TestToolBudgets(t *testing.T) {
	configured, err := newSettings(func(c *samplerconfig.Settings) {
		c.ToolBudgets = &samplerconfig.ToolBudgets{ForegroundYieldMs: proto.Int32(350), BackgroundYieldMs: proto.Int32(6000), ViewImageBytes: proto.Int32(2048), PromptImageInputBytes: proto.Int32(4096), CodeModeDefaultOutputTokens: proto.Int32(1234)}
	})
	if err != nil || configured.Tools() != (ToolBudgets{ForegroundYieldMS: 350, BackgroundYieldMS: 6000, ViewImageBytes: 2048, PromptImageInputBytes: 4096, CodeModeDefaultOutputTokens: 1234}) {
		t.Fatalf("custom budgets: %+v %v", configured.Tools(), err)
	}
	for _, mutate := range []func(*samplerconfig.ToolBudgets){
		func(b *samplerconfig.ToolBudgets) { b.ForegroundYieldMs = nil },
		func(b *samplerconfig.ToolBudgets) { b.ForegroundYieldMs = proto.Int32(249) },
		func(b *samplerconfig.ToolBudgets) { b.BackgroundYieldMs = proto.Int32(4999) },
		func(b *samplerconfig.ToolBudgets) { b.ViewImageBytes = proto.Int32(0) },
		func(b *samplerconfig.ToolBudgets) { b.ViewImageBytes = proto.Int32(32<<20 + 1) },
		func(b *samplerconfig.ToolBudgets) { b.PromptImageInputBytes = proto.Int32(-1) },
		func(b *samplerconfig.ToolBudgets) { b.PromptImageInputBytes = proto.Int32(1<<30 + 1) },
		func(b *samplerconfig.ToolBudgets) { b.CodeModeDefaultOutputTokens = nil },
		func(b *samplerconfig.ToolBudgets) { b.CodeModeDefaultOutputTokens = proto.Int32(0) },
	} {
		if c, err := newSettings(func(c *samplerconfig.Settings) { mutate(c.ToolBudgets) }); err == nil {
			t.Errorf("accepted invalid budgets %v", c.GetToolBudgets())
		}
	}
}

func TestBlockLimits(t *testing.T) {
	profile := &historyconfig.EventBlockProfile{
		ReadLimits:  &historyconfig.EventBlockLimits{MaxEntries: proto.Int32(12)},
		WriteLimits: &historyconfig.EventBlockLimits{MaxEntries: proto.Int32(6), MaxBytes: proto.Int32(1024)},
	}
	configure := func(c *samplerconfig.Settings) { c.EventBlockProfile = profile }
	s, err := newSettings(configure)
	if err != nil {
		t.Fatal(err)
	}
	p := s.PackingProfile()
	if p.ReadLimits.MaxEntries != 12 || p.WriteLimits.MaxEntries != 6 || p.WriteLimits.MaxBytes != 1024 {
		t.Fatalf("wrong limits: %+v", p)
	}
	profile.WriteLimits.MaxEntries = proto.Int32(13)
	if _, err := newSettings(configure); err == nil {
		t.Fatal("accepted writer exceeding reader capacity")
	}
}
