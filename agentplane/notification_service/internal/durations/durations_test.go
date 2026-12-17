package durations

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"buf.build/go/protovalidate"
	"github.com/agentydragon/ducktape/agentplane/notification_service/notificationconfig"
	"github.com/agentydragon/ducktape/agentplane/protosettings"
)

// decode reads document through protosettings without validating it.
func decode(t *testing.T, document string) *notificationconfig.Settings {
	t.Helper()
	path := filepath.Join(t.TempDir(), "settings.yaml")
	if err := os.WriteFile(path, []byte(document), 0o600); err != nil {
		t.Fatal(err)
	}
	settings := &notificationconfig.Settings{}
	if err := protosettings.Decode(path, settings); err != nil {
		t.Fatalf("decode %q: %v", document, err)
	}
	return settings
}

// violatedRules is the rule IDs document violates; the documents here omit required settings, so callers look for
// one rule among others.
func violatedRules(t *testing.T, document string) []string {
	t.Helper()
	err := protosettings.Validate(decode(t, document))
	var invalid *protovalidate.ValidationError
	if !errors.As(err, &invalid) {
		t.Fatalf("validate %q: %v", document, err)
	}
	var rules []string
	for _, violation := range invalid.Violations {
		rules = append(rules, violation.Proto.GetRuleId())
	}
	return rules
}

func section(block, body string) string {
	if block == "" {
		return body
	}
	return block + ":\n  " + body
}

func TestEachDurationTakesTheDurationFormOrTheNumberItReplaces(t *testing.T) {
	for _, tc := range []struct {
		block, rulePrefix          string
		field, value               string
		legacyField, legacyValue   string
		outOfRange, outOfRangeRule string
		resolve                    func(*notificationconfig.Settings) time.Duration
		want                       time.Duration
	}{
		{
			"", "settings", "request_timeout", `"1.5s"`, "request_timeout_s", "1.5", `"0s"`, "duration.gt",
			RequestTimeout, 1500 * time.Millisecond,
		},
		{
			"actions", "actions", "request_timeout", `"30s"`, "request_timeout_s", "30", `"0s"`, "duration.gt",
			func(s *notificationconfig.Settings) time.Duration { return ActionsRequestTimeout(s.GetActions()) }, 30 * time.Second,
		},
		{
			"session_dispatcher", "session_dispatcher", "request_timeout", `"1.5s"`, "request_timeout_s", "1.5", `"0s"`, "duration.gt",
			func(s *notificationconfig.Settings) time.Duration {
				return DispatcherRequestTimeout(s.GetSessionDispatcher())
			},
			1500 * time.Millisecond,
		},
		{
			"github", "github", "request_timeout", `"2.5s"`, "request_timeout_s", "2.5", `"0s"`, "duration.gt",
			func(s *notificationconfig.Settings) time.Duration { return GitHubRequestTimeout(s.GetGithub()) }, 2500 * time.Millisecond,
		},
		{
			"github", "github", "fact_retention", `"36h"`, "fact_retention_hours", "36", `"30m"`, "duration.gte_lte",
			func(s *notificationconfig.Settings) time.Duration { return FactRetention(s.GetGithub()) }, 36 * time.Hour,
		},
		{
			"github", "github", "raw_body_retention", `"2h"`, "raw_body_retention_hours", "2", `"-1s"`, "duration.gte_lte",
			func(s *notificationconfig.Settings) time.Duration { return RawBodyRetention(s.GetGithub()) }, 2 * time.Hour,
		},
		{
			"github", "github", "freshness", `"90s"`, "freshness_seconds", "90", `"2h"`, "duration.gte_lte",
			func(s *notificationconfig.Settings) time.Duration { return Freshness(s.GetGithub()) }, 90 * time.Second,
		},
		{
			"github", "github", "pr_repair_interval", `"1200s"`, "pr_repair_interval_seconds", "1200", `"30s"`, "duration.gte_lte",
			func(s *notificationconfig.Settings) time.Duration { return PRRepairInterval(s.GetGithub()) }, 20 * time.Minute,
		},
		{
			"github", "github", "webhook_queue_wait", `"175ms"`, "webhook_queue_wait_ms", "175", `"11s"`, "duration.gte_lte",
			func(s *notificationconfig.Settings) time.Duration { return WebhookQueueWait(s.GetGithub()) }, 175 * time.Millisecond,
		},
		{
			"github", "github", "webhook_timeout", `"9s"`, "webhook_timeout_ms", "9000", `"0s"`, "duration.gte_lte",
			func(s *notificationconfig.Settings) time.Duration { return WebhookTimeout(s.GetGithub()) }, 9 * time.Second,
		},
	} {
		t.Run(tc.rulePrefix+"."+tc.field, func(t *testing.T) {
			form := section(tc.block, tc.field+": "+tc.value+"\n")
			legacy := section(tc.block, tc.legacyField+": "+tc.legacyValue+"\n")
			if got, legacyGot := tc.resolve(decode(t, form)), tc.resolve(decode(t, legacy)); got != tc.want || legacyGot != tc.want {
				t.Errorf("Duration form = %v, legacy form = %v, want %v", got, legacyGot, tc.want)
			}
			bothRule := tc.rulePrefix + "." + tc.field + ".one_form"
			if rules := violatedRules(t, form); slices.Contains(rules, bothRule) {
				t.Errorf("the Duration form alone violates %s", bothRule)
			}
			both := section(tc.block, tc.field+": "+tc.value+"\n  "+tc.legacyField+": "+tc.legacyValue+"\n")
			if tc.block == "" {
				both = tc.field + ": " + tc.value + "\n" + tc.legacyField + ": " + tc.legacyValue + "\n"
			}
			if rules := violatedRules(t, both); !slices.Contains(rules, bothRule) {
				t.Errorf("both forms violate %v, want %s", rules, bothRule)
			}
			if rules := violatedRules(t, section(tc.block, tc.field+": "+tc.outOfRange+"\n")); !slices.Contains(rules, tc.outOfRangeRule) {
				t.Errorf("%s: %s violates %v, want %s", tc.field, tc.outOfRange, rules, tc.outOfRangeRule)
			}
		})
	}
}

// The GitHub block's rules relating two durations compare effective values, whichever form sets each.
func TestGitHubDurationRelationsMixForms(t *testing.T) {
	for _, tc := range []struct{ body, rule string }{
		{"webhook_queue_wait: 10s\n  webhook_timeout_ms: 5000\n", "github.webhook_deadlines"},
		{"pr_repair_interval: 120s\n", "github.pr_repair_interval"},
		{"retain_facts_indefinitely: false\n  raw_body_retention: 200h\n", "github.raw_bodies_within_facts"},
		{"retain_facts_indefinitely: true\n  fact_retention: 24h\n", "github.fact_retention"},
	} {
		if rules := violatedRules(t, "github:\n  "+tc.body); !slices.Contains(rules, tc.rule) {
			t.Errorf("%q violates %v, want %s", tc.body, rules, tc.rule)
		}
	}
}

// CLEANUP(added 2026-12-17): drop the legacy forms once the fields retention replaces are reserved.
func TestRetentionReadsEitherFormButNotBoth(t *testing.T) {
	type resolved struct {
		factsForever, bodiesForever bool
		facts, bodies               time.Duration
	}
	resolve := func(t *testing.T, body string) resolved {
		t.Helper()
		document := "github:\n  " + body
		// The document omits unrelated required settings; only a GitHub retention rule would matter here.
		if rules := violatedRules(t, document); slices.ContainsFunc(rules, func(rule string) bool { return strings.HasPrefix(rule, "github.") }) {
			t.Fatalf("%q violates %v", body, rules)
		}
		github := decode(t, document).GetGithub()
		return resolved{FactsKeptIndefinitely(github), RawBodiesKeptIndefinitely(github), FactRetention(github), RawBodyRetention(github)}
	}
	for _, forms := range [][2]string{
		{"fact_retention_hours: 36\n  raw_body_retention_hours: 2\n", "retention: {facts: {duration: 36h}, raw_bodies: {duration: 2h}}\n"},
		{"fact_retention: 36h\n  raw_body_retention: 0s\n", "retention: {facts: {duration: 36h}, raw_bodies: {duration: 0s}}\n"},
		{"retain_facts_indefinitely: true\n  raw_body_retention_hours: 2\n", "retention: {facts: {indefinite: {}}, raw_bodies: {duration: 2h}}\n"},
		{"retain_facts_indefinitely: true\n  retain_raw_bodies_indefinitely: true\n", "retention: {facts: {indefinite: {}}, raw_bodies: {indefinite: {}}}\n"},
	} {
		if legacy, current := resolve(t, forms[0]), resolve(t, forms[1]); legacy != current {
			t.Errorf("%q read as %+v, %q as %+v", forms[0], legacy, forms[1], current)
		}
	}
	for body, rule := range map[string]string{
		"retention: {facts: {duration: 36h}}\n  fact_retention_hours: 36\n":         "github.retention.one_form",
		"retention: {facts: {indefinite: {}}}\n  retain_facts_indefinitely: true\n": "github.retention.one_form",
		"retention: {raw_bodies: {duration: 2h}}\n  raw_body_retention: 2h\n":       "github.retention.one_form",
		"retention: {}\n  retain_raw_bodies_indefinitely: true\n":                   "github.retention.one_form",
		"retention: {facts: {duration: 30m}}\n":                                     "github_retention.facts.range",
		"retention: {raw_bodies: {duration: 87601h}}\n":                             "github_retention.raw_bodies.range",
		"retention: {facts: {duration: 1h}, raw_bodies: {duration: 2h}}\n":          "github.raw_bodies_within_facts",
		"retention: {raw_bodies: {indefinite: {}}}\n":                               "github.raw_bodies_within_facts",
		"retention: {facts: {}}\n":                                                  "required",
	} {
		if rules := violatedRules(t, "github:\n  "+body); !slices.Contains(rules, rule) {
			t.Errorf("%q violates %v, want %s", body, rules, rule)
		}
	}
}
