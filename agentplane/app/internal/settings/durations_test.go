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

// durationField is a setting with a Duration field beside its deprecated bare-number one.
type durationField struct {
	section          string // "" for the top level
	field, legacy    string
	duration         string
	legacyValue      any
	want             time.Duration
	resolve          func(Config) time.Duration
	outOfRange, rule string // a Duration the field's range refuses, and the rule refusing it
}

func oidcSeconds(get func(Config) int) func(Config) time.Duration {
	return func(c Config) time.Duration { return time.Duration(get(c)) * time.Second }
}

var durationFields = []durationField{
	{"", "notifications_request_timeout", "notifications_request_timeout_s", "1.5s", 1.5, 1500 * time.Millisecond, Config.NotificationsRequestTimeout, "0s", "duration.gt"},
	{"", "session_dispatcher_request_timeout", "session_dispatcher_request_timeout_s", "30s", 30, 30 * time.Second, Config.SessionDispatcherRequestTimeout, "-1s", "duration.gt"},
	{"", "history_service_request_timeout", "history_service_request_timeout_s", "2.25s", 2.25, 2250 * time.Millisecond, Config.HistoryServiceRequestTimeout, "0s", "duration.gt"},
	{"", "system_status_timeout", "system_status_timeout_s", "7s", 7, 7 * time.Second, Config.SystemStatusTimeout, "61s", "duration.gte_lte"},
	{"", "http_read_header_timeout", "http_read_header_timeout_s", "11s", 11, 11 * time.Second, Config.HTTPReadHeaderTimeout, "0.5s", "duration.gte_lte"},
	{"", "egress_admin_request_timeout", "egress_admin_timeout", "2.5s", 2.5, 2500 * time.Millisecond, Config.EgressAdminRequestTimeout, "0s", "duration.gt"},
	{"", "shutdown_drain_timeout", "shutdown_timeout", "9s", 9, 9 * time.Second, Config.ShutdownDrainTimeout, "-1s", "duration.gte"},
	{"environment_service", "request_timeout", "request_timeout_s", "7.5s", 7.5, 7500 * time.Millisecond, Config.EnvironmentServiceRequestTimeout, "0s", "duration.gt"},
	{"new_sandbox_defaults", "idle_suspend_after", "idle_suspend_after_seconds", "90s", 90, 90 * time.Second, func(c Config) time.Duration {
		idle, _ := c.IdleSuspendAfter()
		return idle
	}, "59s", "duration.gte"},
	{"oidc", "session_max", "session_max_seconds", "3600s", 3600, time.Hour, oidcSeconds(func(c Config) int { return c.OIDC.SessionMaxSeconds }), "0.5s", "duration.gte"},
	{"oidc", "session_idle", "session_idle_seconds", "600s", 600, 10 * time.Minute, oidcSeconds(func(c Config) int { return c.OIDC.SessionIdleSeconds }), "0s", "duration.gte"},
	{"oidc", "session_activity_step", "session_activity_step_seconds", "60s", 60, time.Minute, oidcSeconds(func(c Config) int { return c.OIDC.SessionActivityStepSeconds }), "0s", "duration.gte"},
	{"oidc", "token_renew_before", "token_renew_before_seconds", "45s", 45, 45 * time.Second, oidcSeconds(func(c Config) int { return c.OIDC.TokenRenewBeforeSeconds }), "-1s", "duration.gte"},
}

// durationSettings is requiredSettings with an oidc section and its Secret inputs, and f's section unset.
func durationSettings(t *testing.T, f durationField) (settings, section map[string]any) {
	t.Helper()
	t.Setenv("AGENTPLANE_OIDC_CLIENT_ID", "client")
	t.Setenv("AGENTPLANE_OIDC_CLIENT_SECRET", "client-secret")
	t.Setenv("AGENTPLANE_OIDC_SESSION_SECRET", "session-secret")
	settings = requiredSettings()
	settings["oidc"] = map[string]any{"issuer": "https://auth.example.test/issuer/", "public_base_url": "https://app.example.test"}
	settings["new_sandbox_defaults"] = map[string]any{}
	section = settings
	if f.section != "" {
		section = settings[f.section].(map[string]any)
	}
	delete(section, f.legacy)
	return settings, section
}

func TestDurationAndLegacyFormsResolveAlike(t *testing.T) {
	for _, f := range durationFields {
		t.Run(f.field, func(t *testing.T) {
			for form, set := range map[string]func(map[string]any){
				"duration": func(s map[string]any) { s[f.field] = f.duration },
				"legacy":   func(s map[string]any) { s[f.legacy] = f.legacyValue },
			} {
				settings, section := durationSettings(t, f)
				set(section)
				writeSettings(t, settings)
				c, err := Load()
				if err != nil {
					t.Fatalf("%s form: %v", form, err)
				}
				if got := f.resolve(c); got != f.want {
					t.Fatalf("%s form resolved to %v, want %v", form, got, f.want)
				}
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

func TestDurationFieldsRefuseBothFormsAndOutOfRangeValues(t *testing.T) {
	for _, f := range durationFields {
		t.Run(f.field, func(t *testing.T) {
			prefix := f.section
			if prefix == "" {
				prefix = "settings"
			}
			settings, section := durationSettings(t, f)
			section[f.field], section[f.legacy] = f.duration, f.legacyValue
			if want, got := prefix+"."+f.field+".one_form", violations(t, settings); !slices.Contains(got, want) {
				t.Fatalf("both forms violated %v, want %q", got, want)
			}
			settings, section = durationSettings(t, f)
			section[f.field] = f.outOfRange
			if got := violations(t, settings); !slices.Contains(got, f.rule) {
				t.Fatalf("%s violated %v, want %q", f.outOfRange, got, f.rule)
			}
		})
	}
}
