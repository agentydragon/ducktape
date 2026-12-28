package main

import (
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"buf.build/go/protovalidate"
	"github.com/agentydragon/ducktape/agentplane/action_service/internal/admission/catalog"
	"github.com/agentydragon/ducktape/agentplane/action_service/internal/worker"
)

// durationTestPeer is an orchestration group and the peer it calls, with the given timeout entry.
func durationTestPeer(timeout string) string {
	return orchestrationGroup + durationPeer("session_dispatcher", "test-dispatcher:8080", timeout)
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
	peerTimeout := func(c *config) time.Duration { return requestTimeout(c.settings.GetSessionDispatcher()) }
	for _, test := range []struct {
		name      string
		document  string
		effective func(*config) time.Duration
		want      time.Duration
	}{
		{"direct wait", "direct_wait: 1.5s\n", (*config).directWait, 1500 * time.Millisecond},
		{"argument pattern budget", "argument_pattern_budget: 0.25s\n", (*config).argumentPatternBudget, 250 * time.Millisecond},
		{"peer request timeout", durationTestPeer(`request_timeout: "1.5s"`), peerTimeout, 1500 * time.Millisecond},
		{"pod max timeout", durationTestPod("max_timeout: 30s"), podTimeout, 30 * time.Second},
		{"default pod max timeout", "action_groups:\n" + podGroup("test-pod", ", templates: {test-box: A box.}"), podTimeout, 30 * time.Minute},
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
		{"negative direct wait", "direct_wait: -1s\n", "duration.gte"},
		{"zero argument pattern budget", "argument_pattern_budget: 0s\n", "duration.gt"},
		{"peer without a timeout", strings.Replace(durationPeer("session_dispatcher", "test-dispatcher:8080", "request_timeout: 1s"), "request_timeout: 1s, ", "", 1), "required"},
		{"zero peer timeout", durationTestPeer("request_timeout: 0s"), "duration.gt"},
		{"pod max timeout over an hour", durationTestPod("max_timeout: 3601s"), "duration.gte_lte"},
		{"pod max timeout with a fraction", durationTestPod("max_timeout: 1.5s"), "executor.max_timeout.whole_seconds"},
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
	for _, tc := range []struct {
		name, document string
		want           worker.Timing
	}{
		{"pre-rollout file", "", worker.DefaultTiming()},
		{"configured", customWorkerTiming, worker.Timing{
			Lease: 12 * time.Second, Sweep: 500 * time.Millisecond,
			ExecutorHeartbeat: 2 * time.Second, ExecutorHealthTimeout: 16 * time.Second,
			Drain: 8 * time.Second, Stop: 3 * time.Second,
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c, err := loadTestConfig(t, requiredFile+tc.document)
			if err != nil {
				t.Fatal(err)
			}
			if got := c.workerTiming(); got != tc.want {
				t.Errorf("worker timing = %+v, want %+v", got, tc.want)
			}
		})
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
		document := strings.Replace(customWorkerTiming, tc.from, tc.to, 1)
		if rules := violatedRules(t, document); !slices.Contains(rules, tc.rule) {
			t.Errorf("replacing %q with %q: violations %v, want %s", tc.from, tc.to, rules, tc.rule)
		}
	}
}
