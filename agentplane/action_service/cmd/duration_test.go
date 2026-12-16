package main

import (
	"errors"
	"slices"
	"testing"
	"time"

	"buf.build/go/protovalidate"
	"github.com/agentydragon/ducktape/agentplane/action_service/internal/admission/catalog"
)

// durationTestPeer is an orchestration group and the bearer peers it calls, each with the given timeout entry.
func durationTestPeer(timeout string) string {
	return orchestrationGroup + "session_dispatcher: {target: test-dispatcher:8080, token_file: /test/token, " + timeout + "}\n" +
		"history_service: {target: test-history:8080, token_file: /test/token, " + timeout + "}\n"
}

func durationTestPod(timeout string) string {
	return "action_groups:\n" + podGroup("test-pod", ", templates: {test-box: A box.}, "+timeout)
}

func TestDurationSettingsReadEitherForm(t *testing.T) {
	podTimeout := func(c *config) time.Duration {
		group, _ := c.actionGroups.Group("test-pod")
		return time.Duration(group.Executor.(catalog.PodBinding).MaxTimeoutSeconds) * time.Second
	}
	peerTimeout := func(c *config) time.Duration { return requestTimeout(c.settings.GetSessionDispatcher()) }
	for _, test := range []struct {
		name          string
		legacy, typed string
		effective     func(*config) time.Duration
		want          time.Duration
	}{
		{"direct wait", "direct_wait_seconds: 1.5\n", "direct_wait: 1.5s\n", (*config).directWait, 1500 * time.Millisecond},
		{"argument pattern budget", "argument_pattern_budget_seconds: 0.25\n", "argument_pattern_budget: 0.25s\n", (*config).argumentPatternBudget, 250 * time.Millisecond},
		{"peer request timeout", durationTestPeer("request_timeout_s: 1.5"), durationTestPeer(`request_timeout: "1.5s"`), peerTimeout, 1500 * time.Millisecond},
		{"pod max timeout", durationTestPod("max_timeout_seconds: 30"), durationTestPod(`max_timeout: "30s"`), podTimeout, 30 * time.Second},
	} {
		t.Run(test.name, func(t *testing.T) {
			for _, document := range []string{test.legacy, test.typed} {
				c, err := loadTestConfig(t, requiredFile+document)
				if err != nil {
					t.Fatalf("%s: %v", document, err)
				}
				if got := test.effective(&c); got != test.want {
					t.Errorf("%s: got %v, want %v", document, got, test.want)
				}
			}
		})
	}
}

func TestDurationSettingsRefuseBothFormsAndOutOfRangeValues(t *testing.T) {
	for _, test := range []struct{ name, document, rule string }{
		{"direct wait both forms", "direct_wait_seconds: 1\ndirect_wait: 1s\n", "settings.direct_wait.one_form"},
		{"negative direct wait", "direct_wait: -1s\n", "duration.gte"},
		{"argument pattern budget both forms", "argument_pattern_budget_seconds: 1\nargument_pattern_budget: 1s\n", "settings.argument_pattern_budget.one_form"},
		{"zero argument pattern budget", "argument_pattern_budget: 0s\n", "duration.gt"},
		{"peer timeout both forms", durationTestPeer("request_timeout_s: 1, request_timeout: 1s"), "service_peer.request_timeout.one_form"},
		{"peer without a timeout", "session_dispatcher: {target: test-dispatcher:8080, token_file: /test/token}\n", "service_peer.request_timeout.required"},
		{"zero peer timeout", durationTestPeer("request_timeout: 0s"), "duration.gt"},
		{"pod max timeout both forms", durationTestPod("max_timeout_seconds: 30, max_timeout: 30s"), "executor.max_timeout.one_form"},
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
