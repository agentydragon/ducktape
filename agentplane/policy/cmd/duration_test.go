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
	delete(settings, "binding_sweep_interval")
	for key, value := range sweep {
		settings[key] = value
	}
	peer := environmentServicePeer(peertls.EnvironmentControllerURI, peertls.PolicyControllerURI, 0)
	delete(peer, "request_timeout")
	for key, value := range timeout {
		peer[key] = value
	}
	kubernetesSettings(settings)["environment_service"] = peer
	return settings
}

func TestDurationSettingsRead(t *testing.T) {
	writeSettings(t, durationSettings(map[string]any{"binding_sweep_interval": "30s"}, map[string]any{"request_timeout": "1.5s"}))
	c, err := loadConfig()
	if err != nil {
		t.Fatal(err)
	}
	if got := c.settings.GetBindingSweepInterval().AsDuration(); got != 30*time.Second {
		t.Errorf("sweep interval = %v, want 30s", got)
	}
	if got := c.environmentService().GetRequestTimeout().AsDuration(); got != 1500*time.Millisecond {
		t.Errorf("EnvironmentService timeout = %v, want 1.5s", got)
	}
}

func TestPolicyExpiryIntervalSettings(t *testing.T) {
	for _, test := range []struct {
		name     string
		expiry   string
		want     time.Duration
		wantRule string
	}{
		{name: "missing expiry interval", wantRule: "required"},
		{name: "independent expiry cadence", expiry: "45s", want: 45 * time.Second},
		{name: "zero expiry", expiry: "0s", wantRule: "duration.gte_lte"},
		{name: "expiry over an hour", expiry: "3601s", wantRule: "duration.gte_lte"},
	} {
		t.Run(test.name, func(t *testing.T) {
			settings := requiredSettings()
			settings["binding_sweep_interval"] = "30s"
			if test.expiry == "" {
				delete(settings, "policy_expiry_interval")
			} else {
				settings["policy_expiry_interval"] = test.expiry
			}
			writeSettings(t, settings)
			c, err := loadConfig()
			if test.wantRule != "" {
				var invalid *protovalidate.ValidationError
				if !errors.As(err, &invalid) {
					t.Fatalf("loadConfig() error = %v; want a validation error", err)
				}
				if !slices.ContainsFunc(invalid.Violations, func(v *protovalidate.Violation) bool {
					return v.Proto.GetRuleId() == test.wantRule
				}) {
					t.Fatalf("violations %v; want %s", invalid.Violations, test.wantRule)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if got := c.settings.GetPolicyExpiryInterval().AsDuration(); got != test.want {
				t.Errorf("Policy expiry interval = %v, want %v", got, test.want)
			}
			if got := c.settings.GetBindingSweepInterval().AsDuration(); got != 30*time.Second {
				t.Errorf("binding sweep interval = %v, want 30s", got)
			}
		})
	}
}

func TestDurationSettingsRefuseMissingAndOutOfRangeValues(t *testing.T) {
	timeout := map[string]any{"request_timeout": "5s"}
	sweep := map[string]any{"binding_sweep_interval": "60s"}
	for _, test := range []struct {
		name     string
		settings map[string]any
		rule     string
	}{
		{"no sweep", durationSettings(nil, timeout), "required"},
		{"sweep over an hour", durationSettings(map[string]any{"binding_sweep_interval": "3601s"}, timeout), "duration.gte_lte"},
		{"no timeout", durationSettings(sweep, nil), "required"},
		{"zero timeout", durationSettings(sweep, map[string]any{"request_timeout": "0s"}), "duration.gt"},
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
