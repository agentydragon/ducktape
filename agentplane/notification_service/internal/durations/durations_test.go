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

func TestRequestTimeoutsReadTheDurationOrDefaultTo15s(t *testing.T) {
	for document, want := range map[string][2]time.Duration{
		"namespace: test\n": {15 * time.Second, 15 * time.Second},
		"request_timeout: 1.5s\nsession_dispatcher:\n  request_timeout: 2.5s\n": {1500 * time.Millisecond, 2500 * time.Millisecond},
	} {
		s := decode(t, document)
		if got := [2]time.Duration{RequestTimeout(s), DispatcherRequestTimeout(s.GetSessionDispatcher())}; got != want {
			t.Errorf("%q read as %v, want %v", document, got, want)
		}
	}
	for _, document := range []string{"request_timeout: 0s\n", "session_dispatcher:\n  request_timeout: 0s\n"} {
		if rules := violatedRules(t, document); !slices.Contains(rules, "duration.gt") {
			t.Errorf("%q violates %v, want duration.gt", document, rules)
		}
	}
}

func TestRetentionReadsTheRetentionMessage(t *testing.T) {
	type resolved struct {
		factsForever, bodiesForever bool
		facts, bodies               time.Duration
	}
	for body, want := range map[string]resolved{
		"": {facts: 168 * time.Hour, bodies: 72 * time.Hour},
		"retention: {facts: {duration: 36h}, raw_bodies: {duration: 2h}}\n":  {facts: 36 * time.Hour, bodies: 2 * time.Hour},
		"retention: {facts: {duration: 36h}, raw_bodies: {duration: 0s}}\n":  {facts: 36 * time.Hour},
		"retention: {facts: {indefinite: {}}, raw_bodies: {duration: 2h}}\n": {factsForever: true, facts: 168 * time.Hour, bodies: 2 * time.Hour},
		"retention: {facts: {indefinite: {}}, raw_bodies: {indefinite: {}}}\n": {
			factsForever: true, bodiesForever: true, facts: 168 * time.Hour, bodies: 72 * time.Hour,
		},
	} {
		document := "github:\n  " + body
		// The document omits unrelated required settings; only a GitHub retention rule would matter here.
		if rules := violatedRules(t, document); slices.ContainsFunc(rules, func(rule string) bool { return strings.HasPrefix(rule, "github") }) {
			t.Fatalf("%q violates %v", body, rules)
		}
		github := decode(t, document).GetGithub()
		if got := (resolved{FactsKeptIndefinitely(github), RawBodiesKeptIndefinitely(github), FactRetention(github), RawBodyRetention(github)}); got != want {
			t.Errorf("%q read as %+v, want %+v", body, got, want)
		}
	}
	for body, rule := range map[string]string{
		"retention: {facts: {duration: 30m}}\n":                            "github_retention.facts.range",
		"retention: {raw_bodies: {duration: 87601h}}\n":                    "github_retention.raw_bodies.range",
		"retention: {facts: {duration: 1h}, raw_bodies: {duration: 2h}}\n": "github.raw_bodies_within_facts",
		"retention: {facts: {duration: 71h}}\n":                            "github.raw_bodies_within_facts",
		"retention: {raw_bodies: {indefinite: {}}}\n":                      "github.raw_bodies_within_facts",
		"retention: {facts: {}}\n":                                         "required",
	} {
		if rules := violatedRules(t, "github:\n  "+body); !slices.Contains(rules, rule) {
			t.Errorf("%q violates %v, want %s", body, rules, rule)
		}
	}
}
