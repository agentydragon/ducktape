package settings

import (
	"errors"
	"slices"
	"testing"
	"time"

	"buf.build/go/protovalidate"
	"github.com/agentydragon/ducktape/agentplane/app/appconfig"
	"github.com/agentydragon/ducktape/agentplane/protosettings"
	"github.com/agentydragon/ducktape/agentplane/testing/configtest"
	"gopkg.in/yaml.v3"
)

// durationField is a Duration setting.
type durationField struct {
	section          string // "" for the top level
	field            string
	duration         string
	want             time.Duration
	resolve          func(Config) time.Duration
	outOfRange, rule string // a Duration the field's range refuses, and the rule refusing it
}

func oidcSeconds(get func(Config) int) func(Config) time.Duration {
	return func(c Config) time.Duration { return time.Duration(get(c)) * time.Second }
}

var durationFields = []durationField{
	{"", "session_dispatcher_request_timeout", "30s", 30 * time.Second, Config.SessionDispatcherRequestTimeout, "-1s", "duration.gt"},
	{"", "history_service_request_timeout", "2.25s", 2250 * time.Millisecond, Config.HistoryServiceRequestTimeout, "0s", "duration.gt"},
	{"", "system_status_timeout", "7s", 7 * time.Second, Config.SystemStatusTimeout, "61s", "duration.gte_lte"},
	{"", "http_read_header_timeout", "11s", 11 * time.Second, Config.HTTPReadHeaderTimeout, "0.5s", "duration.gte_lte"},
	{"", "egress_admin_request_timeout", "2.5s", 2500 * time.Millisecond, Config.EgressAdminRequestTimeout, "0s", "duration.gt"},
	{"", "shutdown_drain_timeout", "9s", 9 * time.Second, Config.ShutdownDrainTimeout, "-1s", "duration.gte"},
	{"environment_service", "request_timeout", "7.5s", 7500 * time.Millisecond, Config.EnvironmentServiceRequestTimeout, "0s", "duration.gt"},
	{"new_environment_defaults", "idle_suspend_after", "90s", 90 * time.Second, func(c Config) time.Duration {
		idle, _ := c.IdleSuspendAfter()
		return idle
	}, "59s", "duration.gte"},
	{"oidc", "session_max", "3600s", time.Hour, oidcSeconds(func(c Config) int { return c.OIDC.SessionMaxSeconds }), "0.5s", "duration.gte"},
	{"oidc", "session_idle", "600s", 10 * time.Minute, oidcSeconds(func(c Config) int { return c.OIDC.SessionIdleSeconds }), "0s", "duration.gte"},
	{"oidc", "session_activity_step", "60s", time.Minute, oidcSeconds(func(c Config) int { return c.OIDC.SessionActivityStepSeconds }), "0s", "duration.gte"},
	{"oidc", "token_renew_before", "45s", 45 * time.Second, oidcSeconds(func(c Config) int { return c.OIDC.TokenRenewBeforeSeconds }), "-1s", "duration.gte"},
}

// durationSettings is requiredSettings with an oidc section and its Secret inputs, and f unset.
func durationSettings(t *testing.T, f durationField) (settings, section map[string]any) {
	t.Helper()
	t.Setenv("AGENTPLANE_OIDC_CLIENT_ID", "client")
	t.Setenv("AGENTPLANE_OIDC_CLIENT_SECRET", "client-secret")
	t.Setenv("AGENTPLANE_OIDC_SESSION_SECRET", "session-secret")
	settings = requiredSettings()
	settings["oidc"] = map[string]any{
		"issuer": "https://auth.example.test/issuer/", "public_base_url": "https://app.example.test",
		"session_max": "3600s", "session_idle": "600s", "session_activity_step": "60s", "token_renew_before": "45s",
	}
	settings["new_environment_defaults"] = map[string]any{}
	section = settings
	if f.section != "" {
		section = settings[f.section].(map[string]any)
	}
	delete(section, f.field)
	return settings, section
}

func TestDurationFieldsResolve(t *testing.T) {
	for _, f := range durationFields {
		t.Run(f.field, func(t *testing.T) {
			settings, section := durationSettings(t, f)
			section[f.field] = f.duration
			writeSettings(t, settings)
			c, err := Load()
			if err != nil {
				t.Fatal(err)
			}
			if got := f.resolve(c); got != f.want {
				t.Fatalf("resolved to %v, want %v", got, f.want)
			}
		})
	}
}

// violations decodes settings through protosettings and returns the rule IDs their validation reports.
func violations(t *testing.T, settings map[string]any) []string {
	t.Helper()
	content, err := yaml.Marshal(settings)
	if err != nil {
		t.Fatal(err)
	}
	var message appconfig.Settings
	if err := protosettings.Decode(configtest.WriteSettings(t, string(content)), &message); err != nil {
		t.Fatal(err)
	}
	err = protosettings.Validate(&message)
	var invalid *protovalidate.ValidationError
	if !errors.As(err, &invalid) {
		t.Fatalf("validation error = %v", err)
	}
	var rules []string
	for _, violation := range invalid.Violations {
		rules = append(rules, violation.Proto.GetRuleId())
	}
	return rules
}

func TestRequiredDurationsAreRefusedWhenMissing(t *testing.T) {
	for _, field := range []string{
		"session_dispatcher_request_timeout", "history_service_request_timeout", "system_status_timeout",
		"http_read_header_timeout", "egress_admin_request_timeout", "shutdown_drain_timeout",
	} {
		t.Run(field, func(t *testing.T) {
			settings := requiredSettings()
			delete(settings, field)
			if got := violations(t, settings); !slices.Contains(got, "required") {
				t.Fatalf("without %s violated %v, want required", field, got)
			}
		})
	}
}

func TestDurationFieldsRefuseOutOfRangeValues(t *testing.T) {
	for _, f := range durationFields {
		t.Run(f.field, func(t *testing.T) {
			settings, section := durationSettings(t, f)
			section[f.field] = f.outOfRange
			if got := violations(t, settings); !slices.Contains(got, f.rule) {
				t.Fatalf("%s violated %v, want %q", f.outOfRange, got, f.rule)
			}
		})
	}
}

func TestLoginLifetimesAreRequired(t *testing.T) {
	for _, f := range durationFields {
		if f.section != "oidc" {
			continue
		}
		t.Run(f.field, func(t *testing.T) {
			settings, _ := durationSettings(t, f)
			if got := violations(t, settings); !slices.Contains(got, "required") {
				t.Fatalf("without oidc.%s violated %v, want required", f.field, got)
			}
		})
	}
}
