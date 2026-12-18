package main

import (
	"errors"
	"slices"
	"strings"
	"testing"
	"time"

	"buf.build/go/protovalidate"
	"github.com/agentydragon/ducktape/agentplane/action_service/internal/admission/catalog"
)

// durationTestPeer is an orchestration group and the peers it calls, each with the given timeout entry.
func durationTestPeer(timeout string) string {
	return orchestrationGroup + durationPeer("session_dispatcher", "test-dispatcher:8080", timeout) +
		durationPeer("history_service", "test-history:8080", timeout)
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
		name          string
		legacy, typed string
		effective     func(*config) time.Duration
		want          time.Duration
	}{
		{"direct wait", "", "direct_wait: 1.5s\n", (*config).directWait, 1500 * time.Millisecond},
		{"argument pattern budget", "", "argument_pattern_budget: 0.25s\n", (*config).argumentPatternBudget, 250 * time.Millisecond},
		{"peer request timeout", "", durationTestPeer(`request_timeout: "1.5s"`), peerTimeout, 1500 * time.Millisecond},
		// CLEANUP(added 2026-12-17): drop the legacy form once max_timeout_seconds is reserved.
		{"pod max timeout", durationTestPod("max_timeout_seconds: 30"), durationTestPod(`max_timeout: "30s"`), podTimeout, 30 * time.Second},
	} {
		t.Run(test.name, func(t *testing.T) {
			for _, document := range []string{test.legacy, test.typed} {
				if document == "" {
					continue
				}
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

func TestDurationSettingsRefuseInvalidValues(t *testing.T) {
	for _, test := range []struct{ name, document, rule string }{
		{"negative direct wait", "direct_wait: -1s\n", "duration.gte"},
		{"zero argument pattern budget", "argument_pattern_budget: 0s\n", "duration.gt"},
		{"peer without a timeout", strings.Replace(durationPeer("session_dispatcher", "test-dispatcher:8080", "request_timeout: 1s"), "request_timeout: 1s, ", "", 1), "required"},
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
