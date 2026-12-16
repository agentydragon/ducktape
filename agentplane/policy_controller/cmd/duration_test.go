package main

import (
	"errors"
	"slices"
	"testing"
	"time"

	"buf.build/go/protovalidate"
	"github.com/agentydragon/ducktape/agentplane/net/peertls"
)

// durationSettings is requiredSettings with the sweep interval and EnvironmentService timeout entries replaced.
func durationSettings(sweep, timeout map[string]any) map[string]any {
	settings := requiredSettings()
	delete(settings, "binding_sweep_interval_seconds")
	for key, value := range sweep {
		settings[key] = value
	}
	peer := environmentServicePeer(peertls.SandboxControllerURI, peertls.PolicyControllerURI, 0)
	delete(peer, "request_timeout_s")
	for key, value := range timeout {
		peer[key] = value
	}
	settings["environment_service"] = peer
	return settings
}

func TestDurationSettingsReadEitherForm(t *testing.T) {
	for name, settings := range map[string]map[string]any{
		"legacy": durationSettings(map[string]any{"binding_sweep_interval_seconds": 30}, map[string]any{"request_timeout_s": 1.5}),
		"typed":  durationSettings(map[string]any{"binding_sweep_interval": "30s"}, map[string]any{"request_timeout": "1.5s"}),
	} {
		t.Run(name, func(t *testing.T) {
			writeSettings(t, settings)
			c, err := loadConfig()
			if err != nil {
				t.Fatal(err)
			}
			if got := bindingSweepInterval(c.settings); got != 30*time.Second {
				t.Errorf("sweep interval = %v, want 30s", got)
			}
			if got := environmentRequestTimeout(c.settings.GetEnvironmentService()); got != 1500*time.Millisecond {
				t.Errorf("EnvironmentService timeout = %v, want 1.5s", got)
			}
		})
	}
}

func TestDurationSettingsRefuseBothFormsAndOutOfRangeValues(t *testing.T) {
	legacyTimeout := map[string]any{"request_timeout_s": 5}
	legacySweep := map[string]any{"binding_sweep_interval_seconds": 60}
	for _, test := range []struct {
		name     string
		settings map[string]any
		rule     string
	}{
		{"sweep both forms", durationSettings(map[string]any{"binding_sweep_interval_seconds": 60, "binding_sweep_interval": "60s"}, legacyTimeout), "settings.binding_sweep_interval.one_form"},
		{"no sweep", durationSettings(nil, legacyTimeout), "settings.binding_sweep_interval.required"},
		{"sweep over an hour", durationSettings(map[string]any{"binding_sweep_interval": "3601s"}, legacyTimeout), "duration.gte_lte"},
		{"timeout both forms", durationSettings(legacySweep, map[string]any{"request_timeout_s": 5, "request_timeout": "5s"}), "environment_service.request_timeout.one_form"},
		{"no timeout", durationSettings(legacySweep, nil), "environment_service.request_timeout.required"},
		{"zero timeout", durationSettings(legacySweep, map[string]any{"request_timeout": "0s"}), "duration.gt"},
	} {
		t.Run(test.name, func(t *testing.T) {
			writeSettings(t, test.settings)
			_, err := loadConfig()
			var invalid *protovalidate.ValidationError
			if !errors.As(err, &invalid) {
				t.Fatalf("loadConfig() error = %v; want a validation error", err)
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
