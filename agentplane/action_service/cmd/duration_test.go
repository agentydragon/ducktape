package main

import (
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"buf.build/go/protovalidate"
	"github.com/agentydragon/ducktape/agentplane/action_service/internal/admission/catalog"
	"github.com/agentydragon/ducktape/agentplane/action_service/internal/linkage"
	"github.com/agentydragon/ducktape/agentplane/action_service/internal/mcpexec"
	"github.com/agentydragon/ducktape/agentplane/action_service/internal/push"
	"github.com/agentydragon/ducktape/agentplane/action_service/internal/worker"
)

const customLinkageTiming = `linkage_timing:
  claim_ttl: 12s
  sweep_interval: 0.5s
  first_retry_delay: 3s
  max_retry_delay: 8s
  discovery_timeout: 4s
  token_timeout: 7s
`

func TestLinkageTiming(t *testing.T) {
	for _, tc := range []struct {
		document string
		want     linkage.Timing
	}{
		{"", linkage.Timing{
			ClaimTTL: 30 * time.Second, SweepInterval: 30 * time.Second,
			FirstRetryDelay: 30 * time.Second, MaxRetryDelay: 15 * time.Minute,
			DiscoveryTimeout: 10 * time.Second, TokenTimeout: 15 * time.Second,
		}},
		{customLinkageTiming, linkage.Timing{
			ClaimTTL: 12 * time.Second, SweepInterval: 500 * time.Millisecond,
			FirstRetryDelay: 3 * time.Second, MaxRetryDelay: 8 * time.Second,
			DiscoveryTimeout: 4 * time.Second, TokenTimeout: 7 * time.Second,
		}},
	} {
		c, err := loadTestConfig(t, requiredFile+tc.document)
		if err != nil {
			t.Fatal(err)
		}
		if got := linkage.TimingFromSettings(c.settings.GetLinkageTiming()); got != tc.want {
			t.Errorf("%q: got %+v, want %+v", tc.document, got, tc.want)
		}
	}
}

func TestInvalidLinkageTiming(t *testing.T) {
	for _, tc := range []struct{ from, to, rule string }{
		{"token_timeout: 7s", "", "required"},
		{"12s", "7s", "linkage_timing.claim"},
		{"8s", "2s", "linkage_timing.retry"},
		{"0.5s", "0s", "duration.gt_lte"},
		{"0.5s", "61s", "duration.gt_lte"},
		{"3s", "0.000000001s", "duration.gte"},
		{"4s", "-1s", "duration.gt"},
		{"7s", "0s", "duration.gt"},
	} {
		document := strings.Replace(customLinkageTiming, tc.from, tc.to, 1)
		if rules := violatedRules(t, document); !slices.Contains(rules, tc.rule) {
			t.Errorf("replacing %q with %q: violations %v, want %s", tc.from, tc.to, rules, tc.rule)
		}
	}
}

func durationTestPeer(timeout string) string {
	return durationPeer("subscription_dispatcher", "test-dispatcher:8080", timeout)
}

func durationPeer(field, target, timeout string) string {
	return field + ": {target: " + target + ", " + timeout + ", tls: {ca_file: /test/ca.pem, server_uri: \"spiffe://agentplane/session-dispatcher\", " +
		"cert_file: /test/actions.crt, key_file: /test/actions.key, client_uri: \"spiffe://agentplane/actions\"}}\n"
}

func durationTestPod(timeout string) string {
	return "action_groups:\n" + podGroup("test-pod", ", templates: {test-box: A box.}, "+timeout)
}

func TestDurationSettingsRead(t *testing.T) {
	podTimeout := func(c *config) time.Duration {
		group, _ := c.actionGroups.Group("test-pod")
		return time.Duration(group.Executor.(catalog.PodBinding).MaxTimeoutSeconds) * time.Second
	}
	peerTimeout := func(c *config) time.Duration { return requestTimeout(c.settings.GetSubscriptionDispatcher()) }
	for _, test := range []struct {
		name      string
		document  string
		effective func(*config) time.Duration
		want      time.Duration
	}{
		{"argument pattern budget", "argument_pattern_budget: 0.25s\n", (*config).argumentPatternBudget, 250 * time.Millisecond},
		{"peer request timeout", durationTestPeer(`request_timeout: "1.5s"`), peerTimeout, 1500 * time.Millisecond},
		{"pod max timeout", durationTestPod("max_timeout: 30s"), podTimeout, 30 * time.Second},
	} {
		t.Run(test.name, func(t *testing.T) {
			c, err := loadTestConfig(t, requiredFile+test.document)
			if err != nil {
				t.Fatalf("%s: %v", test.document, err)
			}
			if got := test.effective(&c); got != test.want {
				t.Errorf("%s: got %v, want %v", test.document, got, test.want)
			}
		})
	}
}

func TestDurationSettingsRefuseInvalidValues(t *testing.T) {
	for _, test := range []struct{ name, document, rule string }{
		{"zero argument pattern budget", "argument_pattern_budget: 0s\n", "duration.gt"},
		{"peer without a timeout", strings.Replace(durationTestPeer("request_timeout: 1s"), "request_timeout: 1s, ", "", 1), "required"},
		{"zero peer timeout", durationTestPeer("request_timeout: 0s"), "duration.gt"},
		{"pod max timeout over an hour", durationTestPod("max_timeout: 3601s"), "duration.gte_lte"},
		{"pod max timeout with a fraction", durationTestPod("max_timeout: 1.5s"), "executor.max_timeout.whole_seconds"},
		{"pod without a max timeout", "action_groups:\n" + podGroup("test-pod", ", templates: {test-box: A box.}"), "executor.pod_fields"},
	} {
		t.Run(test.name, func(t *testing.T) {
			_, err := loadTestConfig(t, requiredFile+test.document)
			var invalid *protovalidate.ValidationError
			if !errors.As(err, &invalid) {
				t.Fatalf("loadTestConfig() error = %v; want a validation error", err)
			}
			var rules []string
			for _, violation := range invalid.Violations {
				rules = append(rules, violation.Proto.GetRuleId())
			}
			if !slices.Contains(rules, test.rule) {
				t.Errorf("violations %v; want %s", rules, test.rule)
			}
		})
	}
}

const customWorkerTiming = `worker_timing:
  lease: 12s
  sweep: 0.5s
  executor_heartbeat: 2s
  executor_health_timeout: 16s
  drain: 8s
  stop: 3s
`

func TestWorkerTiming(t *testing.T) {
	c, err := loadTestConfig(t, requiredFile)
	if err != nil {
		t.Fatal(err)
	}
	want := worker.Timing{
		Lease: 12 * time.Second, Sweep: 500 * time.Millisecond,
		ExecutorHeartbeat: 2 * time.Second, ExecutorHealthTimeout: 16 * time.Second,
		Drain: 8 * time.Second, Stop: 3 * time.Second,
	}
	if got := c.workerTiming(); got != want {
		t.Errorf("worker timing = %+v, want %+v", got, want)
	}
}

func TestInvalidWorkerTiming(t *testing.T) {
	for _, tc := range []struct{ from, to, rule string }{
		{"stop: 3s", "", "required"},
		{"12s", "0.000000001s", "duration.gte"},
		{"0.5s", "0s", "duration.gt"},
		{"heartbeat: 2s", "heartbeat: -1s", "duration.gt"},
		{"16s", "0s", "duration.gt"},
		{"8s", "0s", "duration.gt"},
		{"3s", "-1s", "duration.gt"},
		{"0.5s", "12s", "worker_timing.sweep"},
		{"heartbeat: 2s", "heartbeat: 12s", "worker_timing.heartbeat"},
		{"16s", "12s", "worker_timing.health"},
		{"8s", "57s", "worker_timing.shutdown"},
	} {
		timing := strings.Replace(customWorkerTiming, tc.from, tc.to, 1)
		document := strings.Replace(schemaBase, customWorkerTiming, timing, 1)
		if rules := documentRules(t, document); !slices.Contains(rules, tc.rule) {
			t.Errorf("replacing %q with %q: violations %v, want %s", tc.from, tc.to, rules, tc.rule)
		}
	}
}

const customMCPExecutorTiming = `mcp_executor_timing:
  refresh: 19s
  lifecycle: 3s
  execution: 23s
  stable: 4s
`

const customPushTiming = `push_timing:
  sweep: 11s
  retry: 2s
  send: 7s
`

func TestMCPExecutorAndPushTiming(t *testing.T) {
	const s = time.Second
	for _, tc := range []struct {
		name, extra string
		mcp         mcpexec.Timing
		push        push.Timing
	}{
		{
			"old settings", "",
			mcpexec.Timing{Refresh: 300 * s, Lifecycle: 15 * s, Execution: 600 * s, Stable: 30 * s},
			push.Timing{Sweep: 30 * s, Retry: 5 * s, Send: 10 * s},
		},
		{
			"explicit settings", customMCPExecutorTiming + customPushTiming,
			mcpexec.Timing{Refresh: 19 * s, Lifecycle: 3 * s, Execution: 23 * s, Stable: 4 * s},
			push.Timing{Sweep: 11 * s, Retry: 2 * s, Send: 7 * s},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, err := loadTestConfig(t, requiredFile+tc.extra)
			if err != nil {
				t.Fatal(err)
			}
			if got := c.mcpExecutorTiming(); got != tc.mcp {
				t.Errorf("MCP executor timing = %+v, want %+v", got, tc.mcp)
			}
			if got := c.pushTiming(); got != tc.push {
				t.Errorf("push timing = %+v, want %+v", got, tc.push)
			}
		})
	}
}

func TestInvalidMCPExecutorAndPushTiming(t *testing.T) {
	const explicit = customMCPExecutorTiming + customPushTiming
	for _, tc := range []struct{ name, from, to, rule string }{
		{"MCP alone", customPushTiming, "", "settings.delivery_timing"},
		{"push alone", customMCPExecutorTiming, "", "settings.delivery_timing"},
		{"missing refresh", "  refresh: 19s\n", "", "required"},
		{"missing send", "  send: 7s\n", "", "required"},
		{"nonpositive execution", "execution: 23s", "execution: 0s", "duration.gt"},
		{"negative stable", "stable: 4s", "stable: -1s", "duration.gte"},
		{"slow lifecycle", "lifecycle: 3s", "lifecycle: 19s", "mcp_executor_timing.lifecycle"},
		{"nonpositive send", "send: 7s", "send: 0s", "duration.gt"},
		{"late retry", "retry: 2s", "retry: 12s", "push_timing.retry"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			doc := schemaBase + strings.Replace(explicit, tc.from, tc.to, 1)
			if rules := documentRules(t, doc); !slices.Contains(rules, tc.rule) {
				t.Errorf("violations %v, want %s", rules, tc.rule)
			}
		})
	}
}
